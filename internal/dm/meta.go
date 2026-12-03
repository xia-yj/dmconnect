package dm

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"dmconnect/internal/apperr"
)

type ObjectKind string

const (
	KindTable     ObjectKind = "TABLE"
	KindView      ObjectKind = "VIEW"
	KindSequence  ObjectKind = "SEQUENCE"
	KindProcedure ObjectKind = "PROCEDURE"
	KindFunction  ObjectKind = "FUNCTION"
	KindTrigger   ObjectKind = "TRIGGER"
)

func ParseKind(value string) (ObjectKind, error) {
	switch kind := ObjectKind(strings.ToUpper(strings.TrimSpace(value))); kind {
	case KindTable, KindView, KindSequence, KindProcedure, KindFunction, KindTrigger:
		return kind, nil
	}
	return "", apperr.New("INVALID_ARGUMENT", "未知的对象类型：%s", value)
}

type Object struct {
	Schema  string     `json:"schema"`
	Name    string     `json:"name"`
	Kind    ObjectKind `json:"kind"`
	Remarks string     `json:"remarks"`
}

type ColumnInfo struct {
	Ordinal            int     `json:"ordinal"`
	Name               string  `json:"name"`
	TypeName           string  `json:"typeName"`
	Size               int     `json:"size"`
	Scale              int     `json:"scale"`
	Nullable           bool    `json:"nullable"`
	DefaultValue       *string `json:"defaultValue"`
	AutoIncrement      bool    `json:"autoIncrement"`
	OnUpdateExpression *string `json:"onUpdateExpression"`
	Remarks            *string `json:"remarks"`
	SafelyEditable     bool    `json:"safelyEditable"`
	EditWarning        string  `json:"editWarning"`
}

type ConstraintInfo struct {
	Name              string   `json:"name"`
	Type              string   `json:"type"`
	Columns           []string `json:"columns"`
	ReferencedSchema  *string  `json:"referencedSchema"`
	ReferencedTable   *string  `json:"referencedTable"`
	ReferencedColumns []string `json:"referencedColumns"`
}

type IndexInfo struct {
	Name    string   `json:"name"`
	Unique  bool     `json:"unique"`
	Columns []string `json:"columns"`
}

type TableDetails struct {
	Table       Object           `json:"table"`
	Columns     []ColumnInfo     `json:"columns"`
	Constraints []ConstraintInfo `json:"constraints"`
	Indexes     []IndexInfo      `json:"indexes"`
}

// Filter 是数据预览的一个筛选条件，条件之间为 AND。
type Filter struct {
	Column   string `json:"column"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
}

// Schemas 列出全部模式，按名称排序（不区分大小写）。
func Schemas(ctx context.Context, q Querier) ([]string, error) {
	names, err := strings1(ctx, q, `SELECT NAME FROM SYSOBJECTS WHERE TYPE$ = 'SCH'`)
	if err != nil || len(names) == 0 {
		var current string
		if fallback := q.QueryRowContext(ctx, `SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM DUAL`).Scan(&current); fallback == nil && current != "" {
			return []string{current}, nil
		}
		return nil, Friendly(err)
	}
	sort.SliceStable(names, func(i, j int) bool {
		a, b := strings.ToUpper(names[i]), strings.ToUpper(names[j])
		if a == b {
			return names[i] < names[j]
		}
		return a < b
	})
	return names, nil
}

// Objects 列出模式下某类对象。
func Objects(ctx context.Context, q Querier, schema string, kind ObjectKind) ([]Object, error) {
	var query string
	switch kind {
	case KindTable:
		query = `SELECT t.TABLE_NAME, NVL(c.COMMENTS, '') FROM ALL_TABLES t
			LEFT JOIN ALL_TAB_COMMENTS c ON c.OWNER = t.OWNER AND c.TABLE_NAME = t.TABLE_NAME AND c.TABLE_TYPE = 'TABLE'
			WHERE t.OWNER = ?`
	case KindView:
		query = `SELECT v.VIEW_NAME, NVL(c.COMMENTS, '') FROM ALL_VIEWS v
			LEFT JOIN ALL_TAB_COMMENTS c ON c.OWNER = v.OWNER AND c.TABLE_NAME = v.VIEW_NAME AND c.TABLE_TYPE = 'VIEW'
			WHERE v.OWNER = ?`
	default:
		query = `SELECT OBJECT_NAME, '' FROM ALL_OBJECTS WHERE OWNER = ? AND OBJECT_TYPE = '` + string(kind) + `'`
	}
	rows, err := q.QueryContext(ctx, query, schema)
	if err != nil {
		return nil, Friendly(err)
	}
	defer rows.Close()
	objects := []Object{}
	for rows.Next() {
		var o Object
		if err := rows.Scan(&o.Name, &o.Remarks); err != nil {
			return nil, Friendly(err)
		}
		o.Schema, o.Kind = schema, kind
		objects = append(objects, o)
	}
	if err := rows.Err(); err != nil {
		return nil, Friendly(err)
	}
	sort.SliceStable(objects, func(i, j int) bool {
		return strings.ToUpper(objects[i].Name) < strings.ToUpper(objects[j].Name)
	})
	return objects, nil
}

const columnsSQL = `SELECT c.COLID, c.NAME, c.TYPE$, c.LENGTH$, c.SCALE, c.NULLABLE$, c.DEFVAL, c.INFO2, m.COMMENT$
	FROM SYSCOLUMNS c
	JOIN SYSOBJECTS o ON o.ID = c.ID
	JOIN SYSOBJECTS s ON s.ID = o.SCHID AND s.TYPE$ = 'SCH'
	LEFT JOIN SYSCOLUMNCOMMENTS m ON m.SCHNAME = s.NAME AND m.TVNAME = o.NAME AND m.COLNAME = c.NAME
	WHERE s.NAME = ? AND o.NAME = ? AND o.TYPE$ = 'SCHOBJ'
	ORDER BY c.COLID`

var integerPrecision = map[string]int{"TINYINT": 3, "BYTE": 3, "SMALLINT": 5, "INT": 10, "INTEGER": 10, "BIGINT": 19, "BIT": 1}

// Columns 读取表或视图的列定义。
func Columns(ctx context.Context, q Querier, schema, table string) ([]ColumnInfo, error) {
	rows, err := q.QueryContext(ctx, columnsSQL, schema, table)
	if err != nil {
		return nil, Friendly(err)
	}
	defer rows.Close()
	columns := []ColumnInfo{}
	for rows.Next() {
		var (
			colID, length, scale, info2 int64
			name, typeName, nullable    string
			defaultValue, comment       sql.NullString
		)
		if err := rows.Scan(&colID, &name, &typeName, &length, &scale, &nullable, &defaultValue, &info2, &comment); err != nil {
			return nil, Friendly(err)
		}
		typeName = strings.ToUpper(strings.TrimSpace(typeName))
		info := ColumnInfo{
			Ordinal:        int(colID) + 1,
			Name:           name,
			TypeName:       typeName,
			Size:           int(length),
			Nullable:       strings.EqualFold(nullable, "Y"),
			AutoIncrement:  info2&1 == 1,
			SafelyEditable: true,
		}
		switch {
		case isOneOf(typeName, "DEC", "DECIMAL", "NUMERIC", "NUMBER"):
			info.Scale = int(scale)
		case strings.HasPrefix(typeName, "TIME") || strings.HasPrefix(typeName, "DATETIME"):
			// 日期时间类型的 SCALE 是小数秒位数，可能带时区等标志位。
			info.Scale = int(scale & 0xff)
			if info.Scale > 9 {
				info.Scale = 6
			}
		case integerPrecision[typeName] > 0:
			info.Size = integerPrecision[typeName]
		}
		if defaultValue.Valid && strings.TrimSpace(defaultValue.String) != "" {
			value := defaultValue.String
			info.DefaultValue = &value
		}
		if comment.Valid && comment.String != "" {
			value := comment.String
			info.Remarks = &value
		}
		columns = append(columns, info)
	}
	if err := rows.Err(); err != nil {
		return nil, Friendly(err)
	}
	return columns, nil
}

func isOneOf(value string, options ...string) bool {
	for _, option := range options {
		if value == option {
			return true
		}
	}
	return false
}

func filterClause(filters []Filter) (string, []any) {
	if len(filters) == 0 {
		return "", nil
	}
	parts := make([]string, len(filters))
	args := make([]any, len(filters))
	for i, f := range filters {
		parts[i] = Quote(f.Column) + " " + f.Operator + " ?"
		args[i] = f.Value
	}
	return " WHERE " + strings.Join(parts, " AND "), args
}

// Preview 分页读取表数据，返回当前页和满足筛选条件的总行数。
func Preview(ctx context.Context, q Querier, table Object, offset, limit int, filters []Filter) (*ResultTable, int64, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, apperr.New("INVALID_ARGUMENT", "分页参数无效")
	}
	source := Qualified(table.Schema, table.Name)
	where, args := filterClause(filters)
	var total int64
	if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+source+where, args...).Scan(&total); err != nil {
		return nil, 0, Friendly(err)
	}
	rows, err := q.QueryContext(ctx, fmt.Sprintf("SELECT * FROM %s%s LIMIT %d OFFSET %d", source, where, limit, offset), args...)
	if err != nil {
		return nil, 0, Friendly(err)
	}
	defer rows.Close()
	result, err := ReadTable(rows, limit)
	return result, total, err
}

var (
	longRowPattern       = regexp.MustCompile(`(?i)\bUSING\s+LONG\s+ROW\b`)
	enableLongRowPattern = regexp.MustCompile(`(?i)\bENABLE\s+USING\s+LONG\s+ROW\b`)
)

// RawDDL 调用 DBMS_METADATA.GET_DDL。
func RawDDL(ctx context.Context, q Querier, object Object) (string, error) {
	rows, err := q.QueryContext(ctx, `SELECT DBMS_METADATA.GET_DDL(?, ?, ?) FROM DUAL`, string(object.Kind), object.Name, object.Schema)
	if err != nil {
		return "", Friendly(err)
	}
	defer rows.Close()
	table, err := ReadTable(rows, 1)
	if err != nil {
		return "", err
	}
	if len(table.Rows) == 0 || table.Rows[0][0] == nil {
		return "", apperr.New("DDL_NOT_FOUND", "数据库未返回对象 DDL")
	}
	return fmt.Sprint(table.Rows[0][0]), nil
}

// DDL 返回对象 DDL；表会补上注释和超长记录设置。
func DDL(ctx context.Context, q Querier, object Object) (string, error) {
	ddl, err := RawDDL(ctx, q, object)
	if err != nil || object.Kind != KindTable {
		return ddl, err
	}
	longRow := HasLongRow(ddl)
	if !strings.Contains(strings.ToUpper(ddl), "COMMENT ON") {
		ddl = appendComments(ctx, q, object, ddl)
	}
	if longRow && !enableLongRowPattern.MatchString(ddl) {
		base := strings.TrimRight(ddl, " \t\r\n")
		separator := ";\n\n"
		if strings.HasSuffix(base, ";") {
			separator = "\n\n"
		}
		ddl = base + separator + "ALTER TABLE " + Qualified(object.Schema, object.Name) + " ENABLE USING LONG ROW;"
	}
	return ddl, nil
}

func HasLongRow(ddl string) bool { return longRowPattern.MatchString(ddl) }

func appendComments(ctx context.Context, q Querier, object Object, ddl string) string {
	var comments []string
	var tableComment sql.NullString
	_ = q.QueryRowContext(ctx, `SELECT COMMENT$ FROM SYSTABLECOMMENTS WHERE SCHNAME = ? AND TVNAME = ?`, object.Schema, object.Name).Scan(&tableComment)
	if strings.TrimSpace(tableComment.String) != "" {
		comments = append(comments, "COMMENT ON TABLE "+Qualified(object.Schema, object.Name)+" IS "+Literal(tableComment.String))
	}
	if columns, err := Columns(ctx, q, object.Schema, object.Name); err == nil {
		for _, c := range columns {
			if c.Remarks != nil && strings.TrimSpace(*c.Remarks) != "" {
				comments = append(comments, "COMMENT ON COLUMN "+Qualified(object.Schema, object.Name)+"."+Quote(c.Name)+" IS "+Literal(*c.Remarks))
			}
		}
	}
	if len(comments) == 0 {
		return ddl
	}
	separator := "\n\n"
	if strings.HasSuffix(ddl, "\n") {
		separator = "\n"
	}
	return ddl + separator + strings.Join(comments, ";\n") + ";"
}

func strings1(ctx context.Context, q Querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}
