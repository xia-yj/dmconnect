package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"dmconnect/internal/apperr"
	"dmconnect/internal/dm"
)

const previewPageSize = 100

type tableSession struct {
	*session
	object dm.Object
}

type objectParams struct {
	ProfileID string          `json:"profileId"`
	SessionID string          `json:"sessionId"`
	Schema    string          `json:"schema"`
	Name      string          `json:"name"`
	Kind      string          `json:"kind"`
	Remarks   string          `json:"remarks"`
	Page      int             `json:"page"`
	PageSize  int             `json:"pageSize"`
	Filters   []dm.Filter     `json:"filters"`
	Column    string          `json:"column"`
	Value     json.RawMessage `json:"value"`
	KeyValues json.RawMessage `json:"keyValues"`
	RowValues json.RawMessage `json:"rowValues"`
	Changes   []change        `json:"changes"`
	Enabled   bool            `json:"enabled"`
	Path      string          `json:"path"`
	Scope     string          `json:"scope"`
}

type change struct {
	Type      string          `json:"type"`
	Column    string          `json:"column"`
	Value     json.RawMessage `json:"value"`
	Values    json.RawMessage `json:"values"`
	KeyValues json.RawMessage `json:"keyValues"`
}

func (p objectParams) object(defaultKind dm.ObjectKind) (dm.Object, error) {
	if err := required(p.Schema, "schema"); err != nil {
		return dm.Object{}, err
	}
	if err := required(p.Name, "name"); err != nil {
		return dm.Object{}, err
	}
	kind := defaultKind
	if p.Kind != "" {
		parsed, err := dm.ParseKind(p.Kind)
		if err != nil {
			return dm.Object{}, err
		}
		kind = parsed
	}
	return dm.Object{Schema: p.Schema, Name: p.Name, Kind: kind, Remarks: p.Remarks}, nil
}

func (p objectParams) paging() (page, pageSize int) {
	pageSize = p.PageSize
	if pageSize < 1 {
		pageSize = previewPageSize
	}
	if pageSize > 500 {
		pageSize = 500
	}
	page = p.Page
	if page < 1 {
		page = 1
	}
	if page > 1_000_000 {
		page = 1_000_000
	}
	return page, pageSize
}

func validateFilters(filters []dm.Filter) ([]dm.Filter, error) {
	if len(filters) > 10 {
		return nil, apperr.New("INVALID_ARGUMENT", "筛选条件最多 10 个")
	}
	result := make([]dm.Filter, 0, len(filters))
	for _, f := range filters {
		f.Column = strings.TrimSpace(f.Column)
		f.Operator = strings.ToUpper(strings.TrimSpace(f.Operator))
		if f.Operator == "" {
			f.Operator = "="
		}
		if f.Column == "" {
			return nil, apperr.New("INVALID_ARGUMENT", "筛选列名不能为空")
		}
		if len([]rune(f.Column)) > 128 {
			return nil, apperr.New("INVALID_ARGUMENT", "筛选列名过长")
		}
		if f.Operator != "=" && f.Operator != "LIKE" {
			return nil, apperr.New("INVALID_ARGUMENT", "筛选仅支持 = 或 LIKE")
		}
		result = append(result, f)
	}
	return result, nil
}

type pagedResult struct {
	*dm.ResultTable
	TotalRows int64 `json:"totalRows"`
	Page      int   `json:"page"`
	PageSize  int   `json:"pageSize"`
}

// pagedPreview 读取一页数据；页码超出范围时退回最后一页。
func pagedPreview(ctx context.Context, q dm.Querier, object dm.Object, page, pageSize int, filters []dm.Filter) (*pagedResult, error) {
	table, total, err := dm.Preview(ctx, q, object, (page-1)*pageSize, pageSize, filters)
	if err != nil {
		return nil, err
	}
	lastPage := int((total + int64(pageSize) - 1) / int64(pageSize))
	if lastPage < 1 {
		lastPage = 1
	}
	if page > lastPage {
		page = lastPage
		table, total, err = dm.Preview(ctx, q, object, (page-1)*pageSize, pageSize, filters)
		if err != nil {
			return nil, err
		}
	}
	return &pagedResult{ResultTable: table, TotalRows: total, Page: page, PageSize: pageSize}, nil
}

func (s *Service) listObjects(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return nil, err
	}
	if err := required(params.Schema, "schema"); err != nil {
		return nil, err
	}
	kind, err := dm.ParseKind(params.Kind)
	if err != nil {
		return nil, err
	}
	return dm.Objects(ctx, ws.db, params.Schema, kind)
}

func (s *Service) loadObject(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return nil, err
	}
	object, err := params.object(dm.KindTable)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"object": object, "details": nil, "detailsError": "", "preview": nil, "previewError": "", "ddl": nil, "ddlError": ""}
	// 表结构、数据预览和 DDL 互不依赖，从连接池各取一条连接并行读取。
	var mu sync.Mutex
	set := func(key string, value any) { mu.Lock(); result[key] = value; mu.Unlock() }
	var wg sync.WaitGroup
	if object.Kind == dm.KindTable {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if details, err := dm.DescribeTable(ctx, ws.db, object); err != nil {
				set("detailsError", "读取表结构失败："+err.Error())
			} else {
				set("details", details)
			}
		}()
		go func() {
			defer wg.Done()
			if preview, err := pagedPreview(ctx, ws.db, object, 1, previewPageSize, nil); err != nil {
				set("previewError", "读取数据预览失败："+err.Error())
			} else {
				set("preview", preview)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if ddl, err := dm.DDL(ctx, ws.db, object); err != nil {
			set("ddlError", "读取 DDL 失败："+err.Error()+"。当前用户可能没有该对象的元数据权限。")
		} else {
			set("ddl", ddl)
		}
	}()
	wg.Wait()
	return result, nil
}

func (s *Service) objectPreview(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return nil, err
	}
	object, err := params.object(dm.KindTable)
	if err != nil {
		return nil, err
	}
	if object.Kind != dm.KindTable {
		return nil, apperr.New("INVALID_OBJECT", "只有数据表支持数据预览")
	}
	filters, err := validateFilters(params.Filters)
	if err != nil {
		return nil, err
	}
	page, pageSize := params.paging()
	return pagedPreview(ctx, ws.db, object, page, pageSize, filters)
}

// ---- 表格会话 ----

func (s *Service) openTable(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return nil, err
	}
	object, err := params.object(dm.KindTable)
	if err != nil {
		return nil, err
	}
	object.Kind = dm.KindTable
	session, err := newSession(ctx, newID(), params.ProfileID, ws.db, "表格会话已经关闭",
		"数据库连接已失效，未提交的修改已被数据库回滚；请关闭此表格标签后重新打开")
	if err != nil {
		return nil, err
	}
	t := &tableSession{session: session, object: object}
	s.mu.Lock()
	s.tables[t.id] = t
	s.mu.Unlock()
	return t.status(), nil
}

func (s *Service) table(id string) (*tableSession, error) {
	if err := required(id, "sessionId"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tables[id]
	if t == nil {
		return nil, apperr.New("SESSION_NOT_FOUND", "表格会话已经关闭")
	}
	return t, nil
}

func (s *Service) tableStatus(_ context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[sessionParams](raw)
	if err != nil {
		return nil, err
	}
	t, err := s.table(params.SessionID)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status(), nil
}

func (s *Service) tablePreview(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	t, err := s.table(params.SessionID)
	if err != nil {
		return nil, err
	}
	filters, err := validateFilters(params.Filters)
	if err != nil {
		return nil, err
	}
	page, pageSize := params.paging()
	t.mu.Lock()
	defer t.mu.Unlock()
	// 在会话自己的连接上读，手动事务里未提交的修改也能看到。
	executor, err := t.readExecutor(ctx)
	if err != nil {
		return nil, err
	}
	result, err := pagedPreview(ctx, executor, t.object, page, pageSize, filters)
	if err != nil {
		return nil, t.connError(err)
	}
	return result, nil
}

// readExecutor 返回读取用的执行对象：有进行中的事务时用事务，否则直接用连接，不开启新事务。
func (t *tableSession) readExecutor(ctx context.Context) (dm.Querier, error) {
	if err := t.ensureConn(ctx); err != nil {
		return nil, err
	}
	if t.tx != nil {
		return t.tx, nil
	}
	return t.conn, nil
}

func (s *Service) saveTableChanges(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	t, err := s.table(params.SessionID)
	if err != nil {
		return nil, err
	}
	if len(params.Changes) == 0 {
		return nil, apperr.New("INVALID_REQUEST", "没有要保存的修改")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.ensureConn(ctx); err != nil {
		return nil, err
	}
	affected := 0
	if t.autoCommit {
		// 自动提交模式下整批修改放在一个事务里，任何一项失败都全部撤销。
		tx, err := t.conn.BeginTx(ctx, nil)
		if err != nil {
			return nil, t.connError(err)
		}
		affected, err = applyChanges(ctx, tx, t.object, params.Changes)
		if err != nil {
			_ = tx.Rollback()
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, t.connError(err)
		}
	} else {
		executor, err := t.executor(ctx)
		if err != nil {
			return nil, err
		}
		const savepoint = "DM_CONNECT_TABLE_SAVE"
		if _, err := executor.ExecContext(ctx, "SAVEPOINT "+savepoint); err != nil {
			return nil, t.connError(err)
		}
		affected, err = applyChanges(ctx, executor, t.object, params.Changes)
		if err != nil {
			_, _ = executor.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+savepoint)
			return nil, err
		}
	}
	return map[string]any{"affected": affected, "status": t.status()}, nil
}

func applyChanges(ctx context.Context, q dm.Querier, object dm.Object, changes []change) (int, error) {
	columns, err := dm.Columns(ctx, q, object.Schema, object.Name)
	if err != nil {
		return 0, err
	}
	_, primaryKey, err := dm.PrimaryKey(ctx, q, object.Schema, object.Name)
	if err != nil {
		return 0, err
	}
	affected := 0
	for _, c := range changes {
		var n int
		switch strings.ToUpper(c.Type) {
		case "INSERT":
			n, err = insertRow(ctx, q, object, columns, c.Values)
		case "UPDATE":
			n, err = updateCell(ctx, q, object, columns, primaryKey, c.Column, c.Value, c.KeyValues)
		case "DELETE":
			n, err = deleteRow(ctx, q, object, columns, primaryKey, c.KeyValues)
		default:
			err = apperr.New("INVALID_ARGUMENT", "未知的数据变更类型：%s", c.Type)
		}
		if err != nil {
			return affected, err
		}
		affected += n
	}
	return affected, nil
}

func (s *Service) tableAutoCommit(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[sessionParams](raw)
	if err != nil {
		return nil, err
	}
	t, err := s.table(params.SessionID)
	if err != nil {
		return nil, err
	}
	if err := t.SetAutoCommit(ctx, params.AutoCommit == nil || *params.AutoCommit); err != nil {
		return nil, err
	}
	return t.status(), nil
}

func (s *Service) tableFinish(ctx context.Context, raw json.RawMessage, commit bool) (any, error) {
	params, err := decode[sessionParams](raw)
	if err != nil {
		return nil, err
	}
	t, err := s.table(params.SessionID)
	if err != nil {
		return nil, err
	}
	if err := t.Finish(ctx, commit); err != nil {
		return nil, err
	}
	return t.status(), nil
}

func (s *Service) closeTable(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[sessionParams](raw)
	if err != nil {
		return nil, err
	}
	t, err := s.table(params.SessionID)
	if err != nil {
		return nil, err
	}
	if err := finishPending(ctx, t.session, params.TransactionAction, "此表格标签存在未提交事务"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	delete(s.tables, t.id)
	s.mu.Unlock()
	t.Close()
	return map[string]any{"closed": true}, nil
}

// ---- 不经表格会话的单项修改（只读打开或 SQL 结果里删除行时使用） ----

func (s *Service) inTransaction(ctx context.Context, params objectParams, work func(dm.Querier, dm.Object, []dm.ColumnInfo, []string) (int, error)) (int, error) {
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return 0, err
	}
	object, err := params.object(dm.KindTable)
	if err != nil {
		return 0, err
	}
	if object.Kind != dm.KindTable {
		return 0, apperr.New("INVALID_OBJECT", "只有数据表支持直接编辑")
	}
	tx, err := ws.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, dm.Friendly(err)
	}
	columns, err := dm.Columns(ctx, tx, object.Schema, object.Name)
	if err != nil {
		tx.Rollback()
		return 0, err
	}
	_, primaryKey, err := dm.PrimaryKey(ctx, tx, object.Schema, object.Name)
	if err != nil {
		tx.Rollback()
		return 0, err
	}
	n, err := work(tx, object, columns, primaryKey)
	if err != nil {
		tx.Rollback()
		return 0, err
	}
	return n, dm.Friendly(tx.Commit())
}

func (s *Service) updateObjectCell(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	n, err := s.inTransaction(ctx, params, func(q dm.Querier, object dm.Object, columns []dm.ColumnInfo, pk []string) (int, error) {
		return updateCell(ctx, q, object, columns, pk, params.Column, params.Value, params.KeyValues)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"updated": n}, nil
}

func (s *Service) updateObjectCells(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	if len(params.Changes) == 0 {
		return nil, apperr.New("INVALID_REQUEST", "没有要保存的修改")
	}
	n, err := s.inTransaction(ctx, params, func(q dm.Querier, object dm.Object, columns []dm.ColumnInfo, pk []string) (int, error) {
		total := 0
		for _, c := range params.Changes {
			n, err := updateCell(ctx, q, object, columns, pk, c.Column, c.Value, c.KeyValues)
			if err != nil {
				return 0, err
			}
			total += n
		}
		return total, nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"updated": n}, nil
}

func (s *Service) deleteObjectRow(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	keys := params.KeyValues
	if !isJSONObject(keys) && isJSONObject(params.RowValues) {
		keys = params.RowValues
	}
	n, err := s.inTransaction(ctx, params, func(q dm.Querier, object dm.Object, columns []dm.ColumnInfo, pk []string) (int, error) {
		return deleteRow(ctx, q, object, columns, pk, keys)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"deleted": n}, nil
}

// ---- 行定位与改写 ----

// orderedObject 按 JSON 里的顺序解析对象。
type field struct {
	name  string
	value json.RawMessage
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return strings.HasPrefix(trimmed, "{")
}

func parseObject(raw json.RawMessage) ([]field, error) {
	if !isJSONObject(raw) {
		return nil, apperr.New("INVALID_REQUEST", "缺少用于定位记录的主键值")
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if _, err := decoder.Token(); err != nil {
		return nil, apperr.New("INVALID_REQUEST", "数据格式无效")
	}
	var fields []field
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, apperr.New("INVALID_REQUEST", "数据格式无效")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, apperr.New("INVALID_REQUEST", "数据格式无效")
		}
		fields = append(fields, field{name: token.(string), value: value})
	}
	return fields, nil
}

// bindValue 把 JSON 值转成绑定参数。数字以文本绑定，由数据库按列类型转换，避免精度损失。
func bindValue(raw json.RawMessage) any {
	trimmed := strings.TrimSpace(string(raw))
	switch {
	case trimmed == "" || trimmed == "null":
		return nil
	case trimmed == "true":
		return true
	case trimmed == "false":
		return false
	case strings.HasPrefix(trimmed, `"`):
		var text string
		_ = json.Unmarshal(raw, &text)
		return text
	}
	return trimmed
}

func isNull(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed == "" || trimmed == "null"
}

func findColumn(columns []dm.ColumnInfo, name string) *dm.ColumnInfo {
	for i := range columns {
		if strings.EqualFold(columns[i].Name, name) {
			return &columns[i]
		}
	}
	return nil
}

type locator struct {
	columns    []string
	values     []json.RawMessage
	primaryKey bool
}

func rowLocator(columns []dm.ColumnInfo, primaryKey []string, keyValues json.RawMessage) (*locator, error) {
	fields, err := parseObject(keyValues)
	if err != nil {
		return nil, err
	}
	if len(primaryKey) > 0 {
		loc := &locator{primaryKey: true}
		for _, key := range primaryKey {
			var value json.RawMessage
			for _, f := range fields {
				if f.name == key {
					value = f.value
					break
				}
			}
			if value == nil {
				for _, f := range fields {
					if strings.EqualFold(f.name, key) {
						value = f.value
						break
					}
				}
			}
			if isNull(value) {
				return nil, apperr.New("INVALID_REQUEST", "缺少主键列“%s”的值", key)
			}
			loc.columns = append(loc.columns, key)
			loc.values = append(loc.values, value)
		}
		return loc, nil
	}
	loc := &locator{}
	for _, f := range fields {
		column := findColumn(columns, f.name)
		if column == nil {
			return nil, apperr.New("INVALID_COLUMN", "找不到用于定位记录的列：%s", f.name)
		}
		if dm.IsLargeOrBinary(column.TypeName) {
			return nil, apperr.New("INVALID_REQUEST", "大对象、二进制或复杂类型的列不能用于定位记录：%s", column.Name)
		}
		loc.columns = append(loc.columns, column.Name)
		loc.values = append(loc.values, f.value)
	}
	if len(loc.columns) == 0 {
		return nil, apperr.New("INVALID_REQUEST", "该表没有主键，缺少用于定位记录的列值")
	}
	return loc, nil
}

func (l *locator) where() (string, []any) {
	parts := make([]string, len(l.columns))
	var args []any
	for i, column := range l.columns {
		if isNull(l.values[i]) {
			parts[i] = dm.Quote(column) + " IS NULL"
		} else {
			parts[i] = dm.Quote(column) + " = ?"
			args = append(args, bindValue(l.values[i]))
		}
	}
	return strings.Join(parts, " AND "), args
}

func rowCountConflict(action string, affected int64, l *locator) error {
	if affected > 1 && !l.primaryKey {
		return apperr.New(strings.ToUpper(map[string]string{"删除": "DELETE", "更新": "UPDATE"}[action])+"_CONFLICT",
			"该表没有主键，有 %d 行数据完全相同，无法只%s其中一行，已取消本次保存", affected, action)
	}
	code := map[string]string{"删除": "DELETE_CONFLICT", "更新": "UPDATE_CONFLICT"}[action]
	return apperr.New(code, "未能精确%s一条记录，数据可能已被其他操作修改", action)
}

func updateCell(ctx context.Context, q dm.Querier, object dm.Object, columns []dm.ColumnInfo, primaryKey []string,
	requested string, value, keyValues json.RawMessage) (int, error) {
	column := findColumn(columns, requested)
	if column == nil {
		return 0, apperr.New("INVALID_COLUMN", "找不到要更新的列：%s", requested)
	}
	if column.AutoIncrement {
		return 0, apperr.New("READ_ONLY_COLUMN", "自增列或生成列不能直接编辑")
	}
	if dm.IsLargeOrBinary(column.TypeName) {
		return 0, apperr.New("READ_ONLY_COLUMN", "大对象、二进制或复杂类型不能在数据预览中直接编辑，请使用 SQL 工作台")
	}
	loc, err := rowLocator(columns, primaryKey, keyValues)
	if err != nil {
		return 0, err
	}
	if loc.primaryKey {
		for _, key := range loc.columns {
			if strings.EqualFold(key, requested) {
				return 0, apperr.New("READ_ONLY_COLUMN", "主键列不能在数据预览中直接编辑")
			}
		}
	}
	where, args := loc.where()
	statement := "UPDATE " + dm.Qualified(object.Schema, object.Name) + " SET " + dm.Quote(column.Name) + " = ? WHERE " + where
	result, err := q.ExecContext(ctx, statement, append([]any{bindValue(value)}, args...)...)
	if err != nil {
		return 0, dm.Friendly(err)
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return 0, rowCountConflict("更新", n, loc)
	}
	return 1, nil
}

func deleteRow(ctx context.Context, q dm.Querier, object dm.Object, columns []dm.ColumnInfo, primaryKey []string, keyValues json.RawMessage) (int, error) {
	loc, err := rowLocator(columns, primaryKey, keyValues)
	if err != nil {
		return 0, err
	}
	where, args := loc.where()
	result, err := q.ExecContext(ctx, "DELETE FROM "+dm.Qualified(object.Schema, object.Name)+" WHERE "+where, args...)
	if err != nil {
		return 0, dm.Friendly(err)
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return 0, rowCountConflict("删除", n, loc)
	}
	return 1, nil
}

func insertRow(ctx context.Context, q dm.Querier, object dm.Object, columns []dm.ColumnInfo, values json.RawMessage) (int, error) {
	if !isJSONObject(values) {
		return 0, apperr.New("INVALID_REQUEST", "新增行数据无效")
	}
	fields, err := parseObject(values)
	if err != nil {
		return 0, err
	}
	provided := map[string]bool{}
	var names []string
	var args []any
	for _, f := range fields {
		column := findColumn(columns, f.name)
		if column == nil {
			return 0, apperr.New("INVALID_COLUMN", "找不到要插入的列：%s", f.name)
		}
		if column.AutoIncrement {
			return 0, apperr.New("READ_ONLY_COLUMN", "自增列或生成列不能手工插入：%s", f.name)
		}
		provided[strings.ToUpper(column.Name)] = true
		names = append(names, dm.Quote(column.Name))
		args = append(args, bindValue(f.value))
	}
	for _, column := range columns {
		if column.AutoIncrement || provided[strings.ToUpper(column.Name)] {
			continue
		}
		if !column.Nullable && column.DefaultValue == nil {
			return 0, apperr.New("REQUIRED_COLUMN", "非空列必须填写：%s", column.Name)
		}
	}
	source := dm.Qualified(object.Schema, object.Name)
	statement := "INSERT INTO " + source + " DEFAULT VALUES"
	if len(names) > 0 {
		statement = fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", source, strings.Join(names, ", "),
			strings.TrimSuffix(strings.Repeat("?, ", len(names)), ", "))
	}
	result, err := q.ExecContext(ctx, statement, args...)
	if err != nil {
		return 0, dm.Friendly(err)
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return 0, apperr.New("INSERT_CONFLICT", "未能插入一条记录")
	}
	return 1, nil
}

// ---- 表设计器与超长记录 ----

func (s *Service) createTable(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		ProfileID string `json:"profileId"`
		dm.TableDefinition
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, apperr.New("INVALID_ARGUMENT", "表定义无效")
	}
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return nil, err
	}
	statement, comments, err := dm.CreateTable(params.TableDefinition)
	if err != nil {
		return nil, err
	}
	for _, sql := range append([]string{statement}, comments...) {
		if _, err := ws.db.ExecContext(ctx, sql); err != nil {
			return nil, dm.Friendly(err)
		}
	}
	return map[string]any{"created": true, "sql": statement}, nil
}

func (s *Service) alterTable(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		ProfileID string             `json:"profileId"`
		Original  dm.TableDefinition `json:"original"`
		Target    dm.TableDefinition `json:"target"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, apperr.New("INVALID_ARGUMENT", "表定义无效")
	}
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return nil, err
	}
	statements, err := dm.AlterTable(params.Original, params.Target)
	if err != nil {
		return nil, err
	}
	conn, err := ws.db.Conn(ctx)
	if err != nil {
		return nil, dm.Friendly(err)
	}
	defer conn.Close()
	for _, sql := range statements {
		if _, err := conn.ExecContext(ctx, sql); err != nil {
			return nil, dm.Friendly(err)
		}
	}
	if statements == nil {
		statements = []string{}
	}
	return map[string]any{"altered": true, "statements": statements}, nil
}

func (s *Service) longRowStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return nil, err
	}
	object, err := params.object(dm.KindTable)
	if err != nil {
		return nil, err
	}
	object.Kind = dm.KindTable
	ddl, err := dm.RawDDL(ctx, ws.db, object)
	if err != nil {
		return nil, err
	}
	return map[string]any{"enabled": dm.HasLongRow(ddl), "supported": true}, nil
}

func (s *Service) setLongRow(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return nil, err
	}
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return nil, err
	}
	object, err := params.object(dm.KindTable)
	if err != nil {
		return nil, err
	}
	action := " DISABLE USING LONG ROW"
	if params.Enabled {
		action = " ENABLE USING LONG ROW"
	}
	if _, err := ws.db.ExecContext(ctx, "ALTER TABLE "+dm.Qualified(object.Schema, object.Name)+action); err != nil {
		return nil, dm.Friendly(err)
	}
	return map[string]any{"enabled": params.Enabled}, nil
}

// ---- 导出 ----

func (p objectParams) exportRange() (offset, limit int, err error) {
	scope := p.Scope
	if scope == "" {
		scope = "CURRENT_PAGE"
	}
	if scope != "CURRENT_PAGE" && scope != "ALL" {
		return 0, 0, apperr.New("INVALID_ARGUMENT", "未知导出范围")
	}
	if scope == "ALL" {
		return 0, 0, nil
	}
	page, pageSize := p.paging()
	return (page - 1) * pageSize, pageSize, nil
}

func (s *Service) exportTable(ctx context.Context, raw json.RawMessage, write func(context.Context, dm.Querier, dm.Object, []dm.Filter, int, int, string) (int64, error)) (string, int64, error) {
	params, err := decode[objectParams](raw)
	if err != nil {
		return "", 0, err
	}
	ws, err := s.workspace(params.ProfileID)
	if err != nil {
		return "", 0, err
	}
	object, err := params.object(dm.KindTable)
	if err != nil {
		return "", 0, err
	}
	if err := required(params.Path, "path"); err != nil {
		return "", 0, err
	}
	filters, err := validateFilters(params.Filters)
	if err != nil {
		return "", 0, err
	}
	offset, limit, err := params.exportRange()
	if err != nil {
		return "", 0, err
	}
	rows, err := write(ctx, ws.db, object, filters, offset, limit, params.Path)
	return params.Path, rows, err
}

func (s *Service) exportInsert(ctx context.Context, raw json.RawMessage) (any, error) {
	path, rows, err := s.exportTable(ctx, raw, dm.ExportInserts)
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": path, "rows": rows}, nil
}

func (s *Service) exportTableCSV(ctx context.Context, raw json.RawMessage) (any, error) {
	_, rows, err := s.exportTable(ctx, raw, dm.ExportTableCSV)
	if err != nil {
		return nil, err
	}
	return map[string]any{"rows": rows}, nil
}
