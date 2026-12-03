// Package store 保存连接配置、SQL 历史和密码。
//
// 连接配置和历史是数据目录里的 JSON 文件；密码交给系统钥匙串
// （macOS Keychain / Windows 凭据管理器），不落盘。
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/zalando/go-keyring"
)

const (
	keyringService = "com.dmconnect.go"
	MaxHistory     = 1000
)

// Profile 是不含密码的连接配置。
type Profile struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	Host               string            `json:"host"`
	Port               int               `json:"port"`
	Username           string            `json:"username"`
	AdvancedProperties map[string]string `json:"advancedProperties"`
	RememberPassword   bool              `json:"rememberPassword"`
}

type HistoryEntry struct {
	ID             string `json:"id"`
	ProfileID      string `json:"profileId"`
	ProfileName    string `json:"profileName"`
	ExecutedAt     string `json:"executedAt"`
	Success        bool   `json:"success"`
	DurationMillis int64  `json:"durationMillis"`
	SQL            string `json:"sql"`
}

type Store struct {
	dir string
	mu  sync.Mutex
}

// DataDir 返回数据目录。DMCONNECT_DATA_DIR 可覆盖，开发调试时务必用它隔离真实数据。
func DataDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("DMCONNECT_DATA_DIR")); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "dmconnect-go"), nil
}

func Open() (*Store, error) {
	dir, err := DataDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败：%w", err)
	}
	s := &Store{dir: dir}
	s.importLegacyProfiles()
	return s, nil
}

func (s *Store) Dir() string { return s.dir }

func (s *Store) path(name string) string { return filepath.Join(s.dir, name) }

// ---- 连接配置 ----

func (s *Store) Profiles() ([]Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadProfiles()
}

func (s *Store) loadProfiles() ([]Profile, error) {
	var profiles []Profile
	if err := readJSON(s.path("profiles.json"), &profiles); err != nil {
		return nil, err
	}
	for i := range profiles {
		if profiles[i].AdvancedProperties == nil {
			profiles[i].AdvancedProperties = map[string]string{}
		}
	}
	return profiles, nil
}

func (s *Store) Profile(id string) (Profile, bool, error) {
	profiles, err := s.Profiles()
	if err != nil {
		return Profile{}, false, err
	}
	for _, p := range profiles {
		if p.ID == id {
			return p, true, nil
		}
	}
	return Profile{}, false, nil
}

// SaveProfile 新建（ID 为空时生成）或覆盖同 ID 的配置，返回保存后的配置。
func (s *Store) SaveProfile(p Profile) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	profiles, err := s.loadProfiles()
	if err != nil {
		return p, err
	}
	if p.ID == "" {
		p.ID = uuid.NewString()
	}
	replaced := false
	for i := range profiles {
		if profiles[i].ID == p.ID {
			profiles[i] = p
			replaced = true
		}
	}
	if !replaced {
		profiles = append(profiles, p)
	}
	return p, writeJSON(s.path("profiles.json"), profiles)
}

func (s *Store) DeleteProfile(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	profiles, err := s.loadProfiles()
	if err != nil {
		return err
	}
	kept := profiles[:0]
	for _, p := range profiles {
		if p.ID != id {
			kept = append(kept, p)
		}
	}
	return writeJSON(s.path("profiles.json"), kept)
}

// importLegacyProfiles 首次启动时从旧版（Electron + Java）应用只读导入达梦连接，不带密码。
func (s *Store) importLegacyProfiles() {
	if _, err := os.Stat(s.path("profiles.json")); err == nil {
		return
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return
	}
	var legacy []struct {
		Profile
		DatabaseType string `json:"databaseType"`
	}
	if err := readJSON(filepath.Join(base, "DM Connect", "profiles.json"), &legacy); err != nil {
		return
	}
	profiles := []Profile{}
	for _, item := range legacy {
		if item.DatabaseType != "" && item.DatabaseType != "dm" {
			continue
		}
		p := item.Profile
		if p.AdvancedProperties == nil {
			p.AdvancedProperties = map[string]string{}
		}
		profiles = append(profiles, p)
	}
	_ = writeJSON(s.path("profiles.json"), profiles)
}

// ---- 密码 ----

func (s *Store) Secret(profileID string) (string, bool, error) {
	value, err := keyring.Get(keyringService, profileID)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("读取系统钥匙串失败：%w", err)
	}
	return value, true, nil
}

func (s *Store) PutSecret(profileID, password string) error {
	if err := keyring.Set(keyringService, profileID, password); err != nil {
		return fmt.Errorf("写入系统钥匙串失败：%w", err)
	}
	return nil
}

func (s *Store) RemoveSecret(profileID string) error {
	err := keyring.Delete(keyringService, profileID)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("删除系统钥匙串条目失败：%w", err)
	}
	return nil
}

// ---- SQL 历史 ----

func (s *Store) History() ([]HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadHistory()
}

func (s *Store) loadHistory() ([]HistoryEntry, error) {
	entries := []HistoryEntry{}
	if err := readJSON(s.path("history.json"), &entries); err != nil {
		return nil, err
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].ExecutedAt > entries[j].ExecutedAt })
	return entries, nil
}

func (s *Store) AddHistory(profileID, profileName string, success bool, duration time.Duration, sql string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.loadHistory()
	if err != nil {
		return err
	}
	entry := HistoryEntry{
		ID: uuid.NewString(), ProfileID: profileID, ProfileName: profileName,
		ExecutedAt: time.Now().UTC().Format(time.RFC3339Nano), Success: success,
		DurationMillis: duration.Milliseconds(), SQL: sql,
	}
	entries = append([]HistoryEntry{entry}, entries...)
	if len(entries) > MaxHistory {
		entries = entries[:MaxHistory]
	}
	return writeJSON(s.path("history.json"), entries)
}

func (s *Store) DeleteHistory(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.loadHistory()
	if err != nil {
		return err
	}
	kept := entries[:0]
	for _, e := range entries {
		if e.ID != id {
			kept = append(kept, e)
		}
	}
	return writeJSON(s.path("history.json"), kept)
}

func (s *Store) ClearHistory() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeJSON(s.path("history.json"), []HistoryEntry{})
}

// ResetLocalData 删除全部已保存密码和 SQL 历史，保留连接配置。
func (s *Store) ResetLocalData() error {
	profiles, err := s.Profiles()
	if err != nil {
		return err
	}
	for _, p := range profiles {
		if err := s.RemoveSecret(p.ID); err != nil {
			return err
		}
	}
	return s.ClearHistory()
}

// ---- 文件读写 ----

func readJSON(path string, target any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("读取 %s 失败：%w", filepath.Base(path), err)
	}
	return nil
}

// writeJSON 先写临时文件再改名，避免写到一半崩溃留下损坏的文件。
func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
