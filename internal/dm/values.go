package dm

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	dmdriver "gitee.com/chunanyong/dm"
)

const (
	MaxTextChars          = 1 << 20
	maxBinaryPreviewBytes = 256
	maxSafeInteger        = 1<<53 - 1
)

type ColumnMetadata struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	TypeName string `json:"typeName"`
	JdbcType int    `json:"jdbcType"`
	Nullable bool   `json:"nullable"`
}

type ResultTable struct {
	Columns   []ColumnMetadata `json:"columns"`
	Rows      [][]any          `json:"rows"`
	Truncated bool             `json:"truncated"`
}

// column 记录转换取值时需要的列信息。
type column struct {
	meta  ColumnMetadata
	base  string // 去掉括号参数后的大写类型名
	scale int
}

func columnsOf(rows *sql.Rows) ([]column, error) {
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	result := make([]column, len(types))
	for i, t := range types {
		typeName := strings.ToUpper(strings.TrimSpace(t.DatabaseTypeName()))
		base := typeName
		if p := strings.IndexByte(base, '('); p >= 0 {
			base = strings.TrimSpace(base[:p])
		}
		nullable, ok := t.Nullable()
		if !ok {
			nullable = true
		}
		_, scale, _ := t.DecimalSize()
		result[i] = column{
			meta:  ColumnMetadata{Name: t.Name(), Label: t.Name(), TypeName: typeName, JdbcType: jdbcType(base), Nullable: nullable},
			base:  base,
			scale: int(scale),
		}
	}
	return result, nil
}

// ReadTable 读取结果集，最多 maxRows 行；大文本和二进制按上限截断，适合界面展示。
func ReadTable(rows *sql.Rows, maxRows int) (*ResultTable, error) {
	columns, err := columnsOf(rows)
	if err != nil {
		return nil, err
	}
	table := &ResultTable{Columns: make([]ColumnMetadata, len(columns)), Rows: [][]any{}}
	for i, c := range columns {
		table.Columns[i] = c.meta
	}
	values := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}
	for rows.Next() {
		if len(table.Rows) >= maxRows {
			table.Truncated = true
			break
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, Friendly(err)
		}
		row := make([]any, len(columns))
		for i, c := range columns {
			row[i], err = displayValue(values[i], c)
			if err != nil {
				return nil, err
			}
		}
		table.Rows = append(table.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, Friendly(err)
	}
	return table, nil
}

// displayValue 转成可 JSON 序列化、不丢精度的值。
func displayValue(value any, c column) (any, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case bool:
		return v, nil
	case string:
		return limitText(v, "文本"), nil
	case []byte:
		return binaryPreview(v), nil
	case time.Time:
		return FormatTemporal(v, c.base, c.scale), nil
	case *dmdriver.DmClob:
		return readClob(v, MaxTextChars)
	case *dmdriver.DmBlob:
		data, more, err := readBlob(v, maxBinaryPreviewBytes)
		if err != nil {
			return nil, err
		}
		text := "0x" + hex.EncodeToString(data)
		if more {
			text += "…<二进制已截断>"
		}
		return text, nil
	case float32:
		return floatValue(float64(v), 32), nil
	case float64:
		return floatValue(v, 64), nil
	case int64:
		if v > maxSafeInteger || v < -maxSafeInteger {
			return strconv.FormatInt(v, 10), nil
		}
		return v, nil
	case int, int8, int16, int32, uint8, uint16, uint32:
		return v, nil
	case uint64:
		if v > maxSafeInteger {
			return strconv.FormatUint(v, 10), nil
		}
		return v, nil
	case fmt.Stringer:
		return limitText(v.String(), "文本"), nil
	}
	rv := reflect.ValueOf(value)
	if rv.Kind() == reflect.Pointer && rv.IsNil() {
		return nil, nil
	}
	return limitText(fmt.Sprint(value), "文本"), nil
}

// TextValue 把值转成完整文本（不截断），供导出使用。null 返回 ok=false。
func TextValue(value any, c column) (text string, ok bool, err error) {
	switch v := value.(type) {
	case nil:
		return "", false, nil
	case *dmdriver.DmClob:
		s, err := readClob(v, math.MaxInt32)
		if err != nil || s == nil {
			return "", s != nil, err
		}
		return s.(string), true, nil
	case *dmdriver.DmBlob:
		data, _, err := readBlob(v, math.MaxInt32)
		return "0x" + hex.EncodeToString(data), true, err
	case []byte:
		return "0x" + hex.EncodeToString(v), true, nil
	case time.Time:
		return FormatTemporal(v, c.base, c.scale), true, nil
	case bool:
		if v {
			return "1", true, nil
		}
		return "0", true, nil
	case float32:
		return strconv.FormatFloat(float64(v), 'g', -1, 32), true, nil
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64), true, nil
	case string:
		return v, true, nil
	case fmt.Stringer:
		return v.String(), true, nil
	}
	return fmt.Sprint(value), true, nil
}

// FormatTemporal 按列类型格式化日期时间，和数据库里看到的写法一致。
func FormatTemporal(t time.Time, base string, scale int) string {
	switch {
	case base == "DATE":
		return t.Format("2006-01-02")
	case strings.HasPrefix(base, "TIME") && !strings.HasPrefix(base, "TIMESTAMP"):
		text := t.Format("15:04:05") + fraction(t, scale)
		if strings.Contains(base, "ZONE") {
			text += " " + t.Format("-07:00")
		}
		return text
	default:
		text := t.Format("2006-01-02 15:04:05") + fraction(t, scale)
		if strings.Contains(base, "ZONE") {
			text += " " + t.Format("-07:00")
		}
		return text
	}
}

func fraction(t time.Time, scale int) string {
	if scale <= 0 {
		if t.Nanosecond() == 0 {
			return ""
		}
		scale = 6
	}
	if scale > 9 {
		scale = 9
	}
	digits := fmt.Sprintf("%09d", t.Nanosecond())
	return "." + digits[:scale]
}

func floatValue(v float64, bits int) any {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return strconv.FormatFloat(v, 'g', -1, bits)
	}
	return json.Number(strconv.FormatFloat(v, 'g', -1, bits))
}

func limitText(text string, label string) string {
	if len(text) <= MaxTextChars || utf8.RuneCountInString(text) <= MaxTextChars {
		return text
	}
	runes := []rune(text)
	return string(runes[:MaxTextChars]) + "\n…<" + label + "已截断>"
}

func binaryPreview(data []byte) string {
	if len(data) <= maxBinaryPreviewBytes {
		return "0x" + hex.EncodeToString(data)
	}
	return "0x" + hex.EncodeToString(data[:maxBinaryPreviewBytes]) + "…<二进制已截断>"
}

// readClob 读取至多 limit 个字符；超出时追加截断标记。
func readClob(clob *dmdriver.DmClob, limit int) (any, error) {
	if clob == nil {
		return nil, nil
	}
	length, err := clob.GetLength()
	if err != nil {
		return nil, Friendly(err)
	}
	if length <= 0 {
		return "", nil
	}
	want := length
	if want > int64(limit) {
		want = int64(limit)
	}
	var builder strings.Builder
	read := int64(0)
	for read < want {
		chunk := want - read
		if chunk > 65536 {
			chunk = 65536
		}
		part, err := clob.ReadString(int(read)+1, int(chunk))
		if err == io.EOF || (err == nil && part == "") {
			break
		}
		if err != nil {
			return nil, Friendly(err)
		}
		builder.WriteString(part)
		read += int64(utf8.RuneCountInString(part))
	}
	text := builder.String()
	if length > int64(limit) {
		text += "\n…<CLOB 已截断>"
	}
	return text, nil
}

func readBlob(blob *dmdriver.DmBlob, limit int) ([]byte, bool, error) {
	if blob == nil {
		return nil, false, nil
	}
	length, err := blob.GetLength()
	if err != nil {
		return nil, false, Friendly(err)
	}
	want := length
	if want > int64(limit) {
		want = int64(limit)
	}
	data := make([]byte, 0, want)
	buffer := make([]byte, 65536)
	for int64(len(data)) < want {
		chunk := want - int64(len(data))
		if chunk > int64(len(buffer)) {
			chunk = int64(len(buffer))
		}
		n, err := blob.ReadAt(len(data)+1, buffer[:chunk])
		if n > 0 {
			data = append(data, buffer[:n]...)
		}
		if err == io.EOF || n == 0 {
			break
		}
		if err != nil {
			return nil, false, Friendly(err)
		}
	}
	return data, length > int64(limit), nil
}

// jdbcType 只给出大致的 JDBC 类型码，前端用它区分能否直接编辑。
func jdbcType(base string) int {
	switch base {
	case "BIT", "BOOLEAN":
		return -7
	case "TINYINT", "BYTE":
		return -6
	case "SMALLINT":
		return 5
	case "INT", "INTEGER", "PLS_INTEGER":
		return 4
	case "BIGINT":
		return -5
	case "REAL":
		return 7
	case "FLOAT", "DOUBLE", "DOUBLE PRECISION":
		return 8
	case "DEC", "DECIMAL", "NUMERIC", "NUMBER":
		return 3
	case "CHAR", "CHARACTER":
		return 1
	case "VARCHAR", "VARCHAR2":
		return 12
	case "TEXT", "LONG", "LONGVARCHAR":
		return -1
	case "CLOB":
		return 2005
	case "BINARY":
		return -2
	case "VARBINARY":
		return -3
	case "IMAGE", "LONGVARBINARY":
		return -4
	case "BLOB":
		return 2004
	case "DATE":
		return 91
	case "TIME":
		return 92
	case "TIMESTAMP", "DATETIME":
		return 93
	}
	if strings.HasPrefix(base, "TIME WITH") {
		return 2013
	}
	if strings.HasPrefix(base, "TIMESTAMP WITH") || strings.HasPrefix(base, "DATETIME WITH") {
		return 2014
	}
	return 1111
}

// IsLargeOrBinary 判断类型是否为大对象或二进制，这类列不能直接编辑，也不能用来定位行。
func IsLargeOrBinary(typeName string) bool {
	base := strings.ToUpper(strings.TrimSpace(typeName))
	if p := strings.IndexByte(base, '('); p >= 0 {
		base = strings.TrimSpace(base[:p])
	}
	switch base {
	case "BINARY", "VARBINARY", "IMAGE", "LONGVARBINARY", "BLOB", "CLOB", "TEXT", "LONG", "LONGVARCHAR", "BFILE":
		return true
	}
	return false
}
