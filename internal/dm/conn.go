// Package dm 封装达梦数据库访问：连接、元数据、DDL 和取值转换。
package dm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	dmdriver "gitee.com/chunanyong/dm"

	"dmconnect/internal/apperr"
)

const DefaultPort = 5236

// Config 是建立连接所需的信息。
type Config struct {
	Host               string
	Port               int
	Username           string
	Password           string
	AdvancedProperties map[string]string
}

// 由连接本身管理、不允许写进高级参数的键。
var reservedProperties = map[string]bool{"user": true, "password": true}

// IsSensitiveProperty 判断高级参数是否像凭据，凭据只能填在密码框里。
func IsSensitiveProperty(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	compact := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, normalized)
	return normalized == "user" || normalized == "username" || strings.Contains(normalized, "password") ||
		normalized == "passwd" || normalized == "pwd" || strings.Contains(normalized, "token") ||
		strings.Contains(normalized, "secret") || strings.Contains(normalized, "credential") ||
		strings.Contains(normalized, "passphrase") || strings.Contains(compact, "privatekey") || strings.Contains(compact, "apikey")
}

func dsn(cfg Config) (string, error) {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return "", apperr.New("INVALID_ARGUMENT", "主机不能为空")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return "", apperr.New("INVALID_ARGUMENT", "端口必须在 1 到 65535 之间")
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	if strings.Contains(cfg.Username, ":") {
		return "", apperr.New("INVALID_ARGUMENT", "用户名不能包含冒号")
	}
	// 驱动解析连接串时不做 URL 解码：按最后一个 ? 切出参数，按 & 和 = 拆分，
	// 再按最后一个 @ 切出用户名和密码。因此凭据原样拼接（密码里有 @ ? / 也没问题），
	// 参数里则不能出现 & 和 ?。
	properties := map[string]string{"connectTimeout": "10000"}
	keys := make([]string, 0, len(cfg.AdvancedProperties))
	for key := range cfg.AdvancedProperties {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		trimmed := strings.TrimSpace(key)
		value := strings.TrimSpace(cfg.AdvancedProperties[key])
		if trimmed == "" || reservedProperties[strings.ToLower(trimmed)] || IsSensitiveProperty(trimmed) {
			continue
		}
		if strings.ContainsAny(trimmed, "&?=") || strings.ContainsAny(value, "&?") {
			return "", apperr.New("INVALID_ARGUMENT", "高级参数“%s”不能包含 & 或 ? 字符", trimmed)
		}
		for existing := range properties {
			if strings.EqualFold(existing, trimmed) {
				delete(properties, existing)
			}
		}
		properties[trimmed] = value
	}
	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	sort.Strings(names)
	pairs := make([]string, len(names))
	for i, name := range names {
		pairs[i] = name + "=" + properties[name]
	}
	return fmt.Sprintf("dm://%s:%s@%s:%d?%s", cfg.Username, cfg.Password, host, cfg.Port, strings.Join(pairs, "&")), nil
}

// Open 建立连接池并验证能连通。
func Open(ctx context.Context, cfg Config) (*sql.DB, error) {
	source, err := dsn(cfg)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("dm", source)
	if err != nil {
		return nil, err
	}
	db.SetMaxIdleConns(2)
	db.SetConnMaxIdleTime(10 * time.Minute)
	pingCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		db.Close()
		return nil, Friendly(err)
	}
	return db, nil
}

// Friendly 把驱动错误整理成适合展示的文字。
func Friendly(err error) error {
	if err == nil {
		return nil
	}
	var dmErr *dmdriver.DmError
	if errors.As(err, &dmErr) {
		return &DBError{Code: int(dmErr.ErrCode), Message: strings.TrimSpace(dmErr.Error())}
	}
	return err
}

// DBError 是数据库返回的错误，带达梦错误码。
type DBError struct {
	Code    int
	Message string
}

func (e *DBError) Error() string { return e.Message }

// VendorCode 返回达梦错误码，非数据库错误返回 0。
func VendorCode(err error) int {
	var dbErr *DBError
	if errors.As(Friendly(err), &dbErr) {
		return dbErr.Code
	}
	return 0
}

// Quote 给标识符加双引号。
func Quote(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

func Qualified(schema, name string) string {
	if schema == "" {
		return Quote(name)
	}
	return Quote(schema) + "." + Quote(name)
}

// Literal 生成字符串字面量，控制字符替换为空格。
func Literal(value string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, value)
	return "'" + strings.ReplaceAll(cleaned, "'", "''") + "'"
}

// Querier 是 *sql.DB、*sql.Conn、*sql.Tx 的共同接口。
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}
