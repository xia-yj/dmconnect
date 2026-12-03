package dm

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"dmconnect/internal/apperr"
)

// TableColumn 是表设计器里的一列，字段名和前端 TableColumnDraft 一致。
type TableColumn struct {
	OriginalName       *string `json:"originalName"`
	Name               string  `json:"name"`
	Type               string  `json:"type"`
	Length             *int    `json:"length"`
	Scale              *int    `json:"scale"`
	Nullable           bool    `json:"nullable"`
	PrimaryKey         bool    `json:"primaryKey"`
	AutoIncrement      bool    `json:"autoIncrement"`
	DefaultExpression  *string `json:"defaultExpression"`
	OnUpdateExpression *string `json:"onUpdateExpression"`
	Remark             *string `json:"remark"`
}

type TableDefinition struct {
	Schema         string        `json:"schema"`
	Name           string        `json:"name"`
	Columns        []TableColumn `json:"columns"`
	PrimaryKeyName *string       `json:"primaryKeyName"`
}

var (
	designerTypes = set("CHAR", "VARCHAR", "VARCHAR2",
		"TINYINT", "BYTE", "SMALLINT", "INT", "INTEGER", "BIGINT", "NUMERIC", "DECIMAL", "DEC", "NUMBER",
		"REAL", "FLOAT", "DOUBLE", "DOUBLE PRECISION",
		"BIT", "BINARY", "VARBINARY",
		"DATE", "TIME", "TIMESTAMP", "DATETIME", "TIME WITH TIME ZONE", "TIMESTAMP WITH TIME ZONE",
		"INTERVAL YEAR", "INTERVAL MONTH", "INTERVAL YEAR TO MONTH", "INTERVAL DAY", "INTERVAL HOUR", "INTERVAL MINUTE", "INTERVAL SECOND", "INTERVAL DAY TO HOUR", "INTERVAL DAY TO MINUTE", "INTERVAL DAY TO SECOND", "INTERVAL HOUR TO MINUTE", "INTERVAL HOUR TO SECOND", "INTERVAL MINUTE TO SECOND",
		"TEXT", "LONG", "LONGVARCHAR", "IMAGE", "LONGVARBINARY", "BLOB", "CLOB", "BFILE")
	lengthTypes    = set("CHAR", "VARCHAR", "VARCHAR2", "BINARY", "VARBINARY")
	precisionTypes = set("NUMERIC", "DECIMAL", "DEC", "NUMBER")
	timeScaleTypes = set("TIME", "TIMESTAMP", "TIME WITH TIME ZONE", "TIMESTAMP WITH TIME ZONE")
)

func set(values ...string) map[string]bool {
	m := make(map[string]bool, len(values))
	for _, v := range values {
		m[v] = true
	}
	return m
}

func invalid(format string, args ...any) error {
	return apperr.New("INVALID_ARGUMENT", format, args...)
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func key(value string) string        { return strings.ToUpper(value) }
func normalizedType(v string) string { return strings.ToUpper(strings.TrimSpace(v)) }

// CreateTable 生成 CREATE TABLE 语句和随后的字段注释语句。
func CreateTable(d TableDefinition) (string, []string, error) {
	if err := validateDefinition(d, false); err != nil {
		return "", nil, err
	}
	parts := make([]string, 0, len(d.Columns)+1)
	for _, c := range d.Columns {
		parts = append(parts, columnDefinition(c, true))
	}
	if pk := primaryKeys(d.Columns); len(pk) > 0 {
		parts = append(parts, "CONSTRAINT "+Quote(primaryKeyName(d))+" PRIMARY KEY ("+joined(pk)+")")
	}
	var comments []string
	for _, c := range d.Columns {
		if str(c.Remark) != "" {
			comments = append(comments, commentStatement(d, c.Name, str(c.Remark)))
		}
	}
	return "CREATE TABLE " + Qualified(d.Schema, d.Name) + " (" + strings.Join(parts, ", ") + ")", comments, nil
}

// AlterTable 按执行顺序返回 ALTER TABLE 语句。
func AlterTable(original, target TableDefinition) ([]string, error) {
	if err := validateDefinition(original, true); err != nil {
		return nil, err
	}
	if err := validateDefinition(target, false); err != nil {
		return nil, err
	}
	if original.Schema != target.Schema || original.Name != target.Name {
		return nil, invalid("编辑表时不能修改所属模式或表名")
	}
	oldByName := map[string]TableColumn{}
	for _, c := range original.Columns {
		oldByName[key(c.Name)] = c
	}
	targetByOriginal := map[string]TableColumn{}
	for _, c := range target.Columns {
		if str(c.OriginalName) != "" {
			targetByOriginal[key(str(c.OriginalName))] = c
		}
	}
	oldPK, targetPK := primaryKeys(original.Columns), primaryKeys(target.Columns)
	pkChanged := !sameIdentifiers(oldPK, targetPK)
	table := Qualified(target.Schema, target.Name)
	var statements []string
	if pkChanged && len(oldPK) > 0 {
		if str(original.PrimaryKeyName) == "" {
			return nil, invalid("无法识别现有主键约束名称，不能修改主键")
		}
		statements = append(statements, "ALTER TABLE "+table+" DROP CONSTRAINT "+Quote(str(original.PrimaryKeyName))+" CASCADE")
	}
	for _, old := range original.Columns {
		if next, ok := targetByOriginal[key(old.Name)]; ok && old.Name != next.Name {
			statements = append(statements, "ALTER TABLE "+table+" RENAME COLUMN "+Quote(old.Name)+" TO "+Quote(next.Name))
		}
	}
	for _, old := range original.Columns {
		if _, ok := targetByOriginal[key(old.Name)]; !ok {
			statements = append(statements, "ALTER TABLE "+table+" DROP COLUMN "+Quote(old.Name)+" CASCADE")
		}
	}
	for _, next := range target.Columns {
		if str(next.OriginalName) == "" {
			statements = append(statements, "ALTER TABLE "+table+" ADD COLUMN "+columnDefinition(next, true))
			if str(next.Remark) != "" {
				statements = append(statements, commentStatement(target, next.Name, str(next.Remark)))
			}
			continue
		}
		old, ok := oldByName[key(str(next.OriginalName))]
		if !ok {
			return nil, invalid("找不到原字段：%s", str(next.OriginalName))
		}
		if old.AutoIncrement != next.AutoIncrement {
			return nil, invalid("现有字段的自增属性暂不支持图形化修改，请使用 DM SQL 工作台处理")
		}
		if columnChanged(old, next) {
			statements = append(statements, "ALTER TABLE "+table+" MODIFY "+columnDefinition(next, false))
		}
		if oldDefault, newDefault := str(old.DefaultExpression), str(next.DefaultExpression); oldDefault != newDefault {
			if newDefault == "" {
				statements = append(statements, "ALTER TABLE "+table+" ALTER COLUMN "+Quote(next.Name)+" DROP DEFAULT")
			} else {
				statements = append(statements, "ALTER TABLE "+table+" ALTER COLUMN "+Quote(next.Name)+" SET DEFAULT "+newDefault)
			}
		}
		if str(old.Remark) != str(next.Remark) {
			statements = append(statements, commentStatement(target, next.Name, str(next.Remark)))
		}
	}
	if pkChanged && len(targetPK) > 0 {
		statements = append(statements, "ALTER TABLE "+table+" ADD CONSTRAINT "+Quote(primaryKeyName(target))+" PRIMARY KEY ("+joined(targetPK)+")")
	}
	return statements, nil
}

func validateDefinition(d TableDefinition, original bool) error {
	if err := identifier(d.Schema, "模式名"); err != nil {
		return err
	}
	if err := identifier(d.Name, "表名"); err != nil {
		return err
	}
	if len(d.Columns) == 0 {
		return invalid("表至少需要一个字段")
	}
	names := map[string]bool{}
	for _, c := range d.Columns {
		if err := identifier(c.Name, "字段名"); err != nil {
			return err
		}
		if names[key(c.Name)] {
			return invalid("字段名重复：%s", c.Name)
		}
		names[key(c.Name)] = true
		if err := validateColumn(c); err != nil {
			return err
		}
		if original && str(c.OriginalName) == "" {
			return invalid("原表字段缺少原始名称")
		}
	}
	return nil
}

func validateColumn(c TableColumn) error {
	t := normalizedType(c.Type)
	if !designerTypes[t] {
		return invalid("不支持的达梦字段类型：%s", c.Type)
	}
	if lengthTypes[t] && (c.Length == nil || *c.Length < 1 || *c.Length > 32767) {
		return invalid("%s 必须指定 1 到 32767 的长度", t)
	}
	if precisionTypes[t] {
		if c.Length == nil || *c.Length < 1 || *c.Length > 38 {
			return invalid("%s 精度必须为 1 到 38", t)
		}
		if c.Scale != nil && (*c.Scale < 0 || *c.Scale > *c.Length) {
			return invalid("%s 小数位必须在 0 到精度之间", t)
		}
	}
	if timeScaleTypes[t] && (c.Scale == nil || *c.Scale < 0 || *c.Scale > 6) {
		return invalid("%s 小数秒精度必须为 0 到 6", t)
	}
	if c.AutoIncrement && t != "INT" && t != "BIGINT" {
		return invalid("达梦自增字段仅支持 INT 或 BIGINT")
	}
	if str(c.OnUpdateExpression) != "" {
		return invalid("达梦字段不支持 MySQL ON UPDATE 属性")
	}
	expression := str(c.DefaultExpression)
	if len([]rune(expression)) > 1000 || strings.Contains(expression, ";") || strings.Contains(expression, "--") ||
		strings.Contains(expression, "/*") || strings.Contains(expression, "*/") {
		return invalid("默认值表达式无效")
	}
	remark := str(c.Remark)
	if len([]rune(remark)) > 1000 || strings.IndexFunc(remark, unicode.IsControl) >= 0 {
		return invalid("字段备注无效")
	}
	return nil
}

func identifier(value, label string) error {
	if strings.TrimSpace(value) == "" || len([]rune(value)) > 128 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return invalid("%s无效", label)
	}
	return nil
}

func columnDefinition(c TableColumn, includeDefault bool) string {
	t := normalizedType(c.Type)
	var b strings.Builder
	b.WriteString(Quote(c.Name))
	switch {
	case t == "TIME WITH TIME ZONE":
		b.WriteString(" TIME(" + strconv.Itoa(*c.Scale) + ") WITH TIME ZONE")
	case t == "TIMESTAMP WITH TIME ZONE":
		b.WriteString(" TIMESTAMP(" + strconv.Itoa(*c.Scale) + ") WITH TIME ZONE")
	default:
		b.WriteString(" " + t)
		switch {
		case lengthTypes[t]:
			b.WriteString("(" + strconv.Itoa(*c.Length) + ")")
		case precisionTypes[t]:
			b.WriteString("(" + strconv.Itoa(*c.Length))
			if c.Scale != nil {
				b.WriteString("," + strconv.Itoa(*c.Scale))
			}
			b.WriteString(")")
		case timeScaleTypes[t]:
			b.WriteString("(" + strconv.Itoa(*c.Scale) + ")")
		}
	}
	if c.AutoIncrement {
		b.WriteString(" AUTO_INCREMENT")
	}
	if includeDefault && str(c.DefaultExpression) != "" {
		b.WriteString(" DEFAULT " + str(c.DefaultExpression))
	}
	if !c.Nullable || c.PrimaryKey {
		b.WriteString(" NOT NULL")
	}
	return b.String()
}

func columnChanged(old, next TableColumn) bool {
	return normalizedType(old.Type) != normalizedType(next.Type) || !sameInt(old.Length, next.Length) ||
		!sameInt(old.Scale, next.Scale) || old.Nullable != next.Nullable
}

func sameInt(a, b *int) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }

func primaryKeys(columns []TableColumn) []string {
	var names []string
	for _, c := range columns {
		if c.PrimaryKey {
			names = append(names, c.Name)
		}
	}
	return names
}

func sameIdentifiers(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if key(a[i]) != key(b[i]) {
			return false
		}
	}
	return true
}

func joined(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = Quote(n)
	}
	return strings.Join(quoted, ", ")
}

func commentStatement(d TableDefinition, column, remark string) string {
	return "COMMENT ON COLUMN " + Qualified(d.Schema, d.Name) + "." + Quote(column) + " IS '" + strings.ReplaceAll(remark, "'", "''") + "'"
}

// primaryKeyName 生成和旧版一致的主键名：PK_<表名>_<Java hashCode 的 36 进制>。
func primaryKeyName(d TableDefinition) string {
	if str(d.PrimaryKeyName) != "" {
		return str(d.PrimaryKeyName)
	}
	simple := strings.ToUpper(strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			return r
		}
		return '_'
	}, d.Name))
	if strings.TrimSpace(simple) == "" {
		simple = "TABLE"
	}
	suffix := strings.ToUpper(strconv.FormatUint(uint64(javaHash(d.Schema+"."+d.Name)), 36))
	name := "PK_" + simple + "_" + suffix
	if len(name) > 128 {
		name = name[:128]
	}
	return name
}

func javaHash(s string) uint32 {
	var h int32
	for _, unit := range utf16.Encode([]rune(s)) {
		h = 31*h + int32(unit)
	}
	return uint32(h)
}
