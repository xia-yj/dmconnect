// Package backend 实现前端调用的全部方法，方法名和返回结构沿用旧版 Java 后端。
package backend

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"sync"

	"github.com/google/uuid"

	"dmconnect/internal/apperr"
	"dmconnect/internal/dm"
	"dmconnect/internal/store"
)

// Version 在发布构建时由 -ldflags "-X dmconnect/internal/backend.Version=x.y.z" 注入；
// 本地构建保持这个无法解析的开发版标记，不会被提示更新。
var Version = "0.0.0-dev"

type workspace struct {
	profile store.Profile
	db      *sql.DB
}

type Service struct {
	store         *store.Store
	recordHistory bool

	mu         sync.Mutex
	workspaces map[string]*workspace
	queries    map[string]*querySession
	tables     map[string]*tableSession
}

// New 创建服务。recordHistory 为 false 时不写 SQL 历史（MCP 进程使用，避免和桌面端同时写文件）。
func New(s *store.Store, recordHistory bool) *Service {
	return &Service{store: s, recordHistory: recordHistory,
		workspaces: map[string]*workspace{}, queries: map[string]*querySession{}, tables: map[string]*tableSession{}}
}

type handler func(ctx context.Context, params json.RawMessage) (any, error)

func (s *Service) handlers() map[string]handler {
	return map[string]handler{
		"app.bootstrap": s.bootstrap,
		"app.ping": func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"ok": true, "version": Version}, nil
		},
		"storage.reset":         s.resetLocalData,
		"driver.list":           func(context.Context, json.RawMessage) (any, error) { return []any{}, nil },
		"profile.list":          func(context.Context, json.RawMessage) (any, error) { return s.profileViews() },
		"profile.save":          s.saveProfile,
		"profile.copy":          s.copyProfile,
		"profile.delete":        s.deleteProfile,
		"profile.test":          s.testProfile,
		"connection.connect":    s.connect,
		"connection.disconnect": s.disconnectMethod,
		"connection.schemas":    s.schemasMethod,
		"objects.list":          s.listObjects,
		"table.create":          s.createTable,
		"table.alter":           s.alterTable,
		"table.longRowStatus":   s.longRowStatus,
		"table.setLongRow":      s.setLongRow,
		"object.load":           s.loadObject,
		"object.preview":        s.objectPreview,
		"object.updateCell":     s.updateObjectCell,
		"object.updateCells":    s.updateObjectCells,
		"object.deleteRow":      s.deleteObjectRow,
		"table.open":            s.openTable,
		"table.status":          s.tableStatus,
		"table.preview":         s.tablePreview,
		"table.saveChanges":     s.saveTableChanges,
		"table.autoCommit":      s.tableAutoCommit,
		"table.commit":          func(ctx context.Context, p json.RawMessage) (any, error) { return s.tableFinish(ctx, p, true) },
		"table.rollback":        func(ctx context.Context, p json.RawMessage) (any, error) { return s.tableFinish(ctx, p, false) },
		"table.close":           s.closeTable,
		"query.open":            s.openQuery,
		"query.status":          s.queryStatus,
		"query.execute":         s.executeQuery,
		"query.cancel":          s.cancelQuery,
		"query.autoCommit":      s.queryAutoCommit,
		"query.commit":          func(ctx context.Context, p json.RawMessage) (any, error) { return s.queryFinish(ctx, p, true) },
		"query.rollback":        func(ctx context.Context, p json.RawMessage) (any, error) { return s.queryFinish(ctx, p, false) },
		"query.close":           s.closeQuery,
		"history.list":          func(context.Context, json.RawMessage) (any, error) { return s.store.History() },
		"history.delete":        s.deleteHistory,
		"history.clear":         s.clearHistory,
		"csv.export":            s.exportResultCSV,
		"table.exportInsert":    s.exportInsert,
		"table.exportCsv":       s.exportTableCSV,
	}
}

// Handle 执行一个前端请求。
func (s *Service) Handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	h, ok := s.handlers()[method]
	if !ok {
		return nil, apperr.New("METHOD_NOT_FOUND", "不支持的后端方法：%s", method)
	}
	if len(params) == 0 || string(params) == "null" {
		params = json.RawMessage("{}")
	}
	return h(ctx, params)
}

func decode[T any](params json.RawMessage) (T, error) {
	var value T
	if err := json.Unmarshal(params, &value); err != nil {
		return value, apperr.New("INVALID_ARGUMENT", "请求参数无效：%v", err)
	}
	return value, nil
}

func required(value, name string) error {
	if strings.TrimSpace(value) == "" {
		return apperr.New("INVALID_ARGUMENT", "缺少参数：%s", name)
	}
	return nil
}

// ---- 启动与连接配置 ----

type profileView struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	DatabaseType       string            `json:"databaseType"`
	Host               string            `json:"host"`
	Port               int               `json:"port"`
	Database           string            `json:"database"`
	Username           string            `json:"username"`
	DriverID           string            `json:"driverId"`
	AdvancedProperties map[string]string `json:"advancedProperties"`
	RememberPassword   bool              `json:"rememberPassword"`
	Connected          bool              `json:"connected"`
	HasSavedPassword   bool              `json:"hasSavedPassword"`
}

func (s *Service) view(p store.Profile) profileView {
	s.mu.Lock()
	_, connected := s.workspaces[p.ID]
	s.mu.Unlock()
	_, saved, _ := s.store.Secret(p.ID)
	return profileView{ID: p.ID, Name: p.Name, DatabaseType: "dm", Host: p.Host, Port: p.Port, Username: p.Username,
		DriverID: "builtin:dm", AdvancedProperties: p.AdvancedProperties, RememberPassword: p.RememberPassword,
		Connected: connected, HasSavedPassword: saved}
}

func (s *Service) profileViews() ([]profileView, error) {
	profiles, err := s.store.Profiles()
	if err != nil {
		return nil, err
	}
	views := make([]profileView, len(profiles))
	for i, p := range profiles {
		views[i] = s.view(p)
	}
	return views, nil
}

func (s *Service) bootstrap(context.Context, json.RawMessage) (any, error) {
	views, err := s.profileViews()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	connected := make([]string, 0, len(s.workspaces))
	for id := range s.workspaces {
		connected = append(connected, id)
	}
	s.mu.Unlock()
	return map[string]any{
		"version":             Version,
		"profiles":            views,
		"drivers":             []any{},
		"databaseTypes":       []any{map[string]any{"id": "dm", "displayName": "达梦数据库", "defaultPort": dm.DefaultPort, "driverClass": "builtin"}},
		"connectedProfileIds": connected,
	}, nil
}

func (s *Service) resetLocalData(context.Context, json.RawMessage) (any, error) {
	s.CloseAll()
	if err := s.store.ResetLocalData(); err != nil {
		return nil, err
	}
	return map[string]any{"reset": true}, nil
}

type profileParams struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	DatabaseType       string            `json:"databaseType"`
	Host               string            `json:"host"`
	Port               int               `json:"port"`
	Username           string            `json:"username"`
	Password           string            `json:"password"`
	AdvancedProperties map[string]string `json:"advancedProperties"`
	RememberPassword   *bool             `json:"rememberPassword"`
}

func (p profileParams) profile() (store.Profile, error) {
	if p.DatabaseType != "" && p.DatabaseType != "dm" {
		return store.Profile{}, apperr.New("INVALID_ARGUMENT", "当前版本只支持达梦数据库")
	}
	if err := required(p.Name, "name"); err != nil {
		return store.Profile{}, err
	}
	if err := required(p.Host, "host"); err != nil {
		return store.Profile{}, err
	}
	if err := required(p.Username, "username"); err != nil {
		return store.Profile{}, err
	}
	port := p.Port
	if port == 0 {
		port = dm.DefaultPort
	}
	if port < 1 || port > 65535 {
		return store.Profile{}, apperr.New("INVALID_ARGUMENT", "端口必须在 1 到 65535 之间")
	}
	properties := map[string]string{}
	for key, value := range p.AdvancedProperties {
		if dm.IsSensitiveProperty(key) {
			return store.Profile{}, apperr.New("INVALID_ARGUMENT", "用户名、密码或其他凭据不能写入高级连接参数")
		}
		if strings.TrimSpace(key) != "" {
			properties[strings.TrimSpace(key)] = value
		}
	}
	remember := true
	if p.RememberPassword != nil {
		remember = *p.RememberPassword
	}
	return store.Profile{ID: strings.TrimSpace(p.ID), Name: strings.TrimSpace(p.Name), Host: strings.TrimSpace(p.Host), Port: port,
		Username: strings.TrimSpace(p.Username), AdvancedProperties: properties, RememberPassword: remember}, nil
}

func (s *Service) saveProfile(_ context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[profileParams](raw)
	if err != nil {
		return nil, err
	}
	profile, err := params.profile()
	if err != nil {
		return nil, err
	}
	if profile.ID != "" {
		s.disconnect(profile.ID)
	}
	profile, err = s.store.SaveProfile(profile)
	if err != nil {
		return nil, err
	}
	if !profile.RememberPassword {
		if err := s.store.RemoveSecret(profile.ID); err != nil {
			return nil, err
		}
	} else if params.Password != "" {
		if err := s.store.PutSecret(profile.ID, params.Password); err != nil {
			return nil, err
		}
	}
	return s.view(profile), nil
}

type profileIDParams struct {
	ProfileID string `json:"profileId"`
	Password  string `json:"password"`
}

func (s *Service) requireProfile(id string) (store.Profile, error) {
	if err := required(id, "profileId"); err != nil {
		return store.Profile{}, err
	}
	profile, ok, err := s.store.Profile(id)
	if err != nil {
		return profile, err
	}
	if !ok {
		return profile, apperr.New("PROFILE_NOT_FOUND", "连接配置不存在或已被删除")
	}
	return profile, nil
}

func (s *Service) copyProfile(_ context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[profileIDParams](raw)
	if err != nil {
		return nil, err
	}
	source, err := s.requireProfile(params.ProfileID)
	if err != nil {
		return nil, err
	}
	copied := source
	copied.ID = ""
	copied.Name = source.Name + " 副本"
	copied.AdvancedProperties = map[string]string{}
	for k, v := range source.AdvancedProperties {
		copied.AdvancedProperties[k] = v
	}
	copied, err = s.store.SaveProfile(copied)
	if err != nil {
		return nil, err
	}
	if secret, ok, _ := s.store.Secret(source.ID); ok {
		if err := s.store.PutSecret(copied.ID, secret); err != nil {
			return nil, err
		}
	}
	return s.view(copied), nil
}

func (s *Service) deleteProfile(_ context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[profileIDParams](raw)
	if err != nil {
		return nil, err
	}
	if err := required(params.ProfileID, "profileId"); err != nil {
		return nil, err
	}
	s.disconnect(params.ProfileID)
	if err := s.store.DeleteProfile(params.ProfileID); err != nil {
		return nil, err
	}
	if err := s.store.RemoveSecret(params.ProfileID); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true}, nil
}

func (s *Service) password(profile store.Profile, supplied string) (string, error) {
	if supplied != "" {
		return supplied, nil
	}
	secret, ok, err := s.store.Secret(profile.ID)
	if err != nil {
		return "", err
	}
	if ok {
		return secret, nil
	}
	return "", apperr.WithData("PASSWORD_REQUIRED", "请输入数据库密码", map[string]any{"profileId": profile.ID, "profileName": profile.Name})
}

func config(profile store.Profile, password string) dm.Config {
	return dm.Config{Host: profile.Host, Port: profile.Port, Username: profile.Username, Password: password, AdvancedProperties: profile.AdvancedProperties}
}

func (s *Service) testProfile(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[profileParams](raw)
	if err != nil {
		return nil, err
	}
	profile, err := params.profile()
	if err != nil {
		return nil, err
	}
	password, err := s.password(profile, params.Password)
	if err != nil {
		return nil, err
	}
	db, err := dm.Open(ctx, config(profile, password))
	if err != nil {
		return nil, err
	}
	db.Close()
	return map[string]any{"success": true}, nil
}

// Connect 连接（已连接时直接返回），返回模式列表。MCP 也使用它。
func (s *Service) Connect(ctx context.Context, profileID, suppliedPassword string) (*workspace, error) {
	profile, err := s.requireProfile(profileID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	existing := s.workspaces[profileID]
	s.mu.Unlock()
	if existing != nil {
		return existing, nil
	}
	password, err := s.password(profile, suppliedPassword)
	if err != nil {
		return nil, err
	}
	db, err := dm.Open(ctx, config(profile, password))
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if concurrent := s.workspaces[profileID]; concurrent != nil {
		db.Close()
		return concurrent, nil
	}
	ws := &workspace{profile: profile, db: db}
	s.workspaces[profileID] = ws
	return ws, nil
}

func (s *Service) connect(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[profileIDParams](raw)
	if err != nil {
		return nil, err
	}
	ws, err := s.Connect(ctx, params.ProfileID, params.Password)
	if err != nil {
		return nil, err
	}
	schemas, err := dm.Schemas(ctx, ws.db)
	if err != nil {
		s.disconnect(params.ProfileID)
		return nil, err
	}
	return map[string]any{"profile": s.view(ws.profile), "schemas": schemas}, nil
}

func (s *Service) workspace(profileID string) (*workspace, error) {
	if err := required(profileID, "profileId"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := s.workspaces[profileID]
	if ws == nil {
		return nil, apperr.New("NOT_CONNECTED", "请先连接数据库")
	}
	return ws, nil
}

// disconnect 关闭连接及其全部 SQL 和表格会话。
func (s *Service) disconnect(profileID string) {
	s.mu.Lock()
	ws := s.workspaces[profileID]
	delete(s.workspaces, profileID)
	var sessions []*session
	for id, q := range s.queries {
		if q.profileID == profileID {
			sessions = append(sessions, q.session)
			delete(s.queries, id)
		}
	}
	for id, t := range s.tables {
		if t.profileID == profileID {
			sessions = append(sessions, t.session)
			delete(s.tables, id)
		}
	}
	s.mu.Unlock()
	for _, session := range sessions {
		session.Close()
	}
	if ws != nil {
		ws.db.Close()
	}
}

// CloseAll 断开全部连接，应用退出时调用。
func (s *Service) CloseAll() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.workspaces))
	for id := range s.workspaces {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.disconnect(id)
	}
}

func (s *Service) disconnectMethod(_ context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[profileIDParams](raw)
	if err != nil {
		return nil, err
	}
	s.disconnect(params.ProfileID)
	return map[string]any{"disconnected": true}, nil
}

func (s *Service) schemasMethod(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[profileIDParams](raw)
	if err != nil {
		return nil, err
	}
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return nil, err
	}
	return dm.Schemas(ctx, ws.db)
}

// ---- SQL 历史 ----

func (s *Service) deleteHistory(_ context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[struct {
		HistoryID string `json:"historyId"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := required(params.HistoryID, "historyId"); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true}, s.store.DeleteHistory(params.HistoryID)
}

func (s *Service) clearHistory(context.Context, json.RawMessage) (any, error) {
	return map[string]any{"cleared": true}, s.store.ClearHistory()
}

func newID() string { return uuid.NewString() }
