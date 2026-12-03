package dm

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	dmdriver "gitee.com/chunanyong/dm"

	"dmconnect/internal/apperr"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func csvEscape(value string) string {
	if strings.ContainsAny(value, ",\"\r\n") {
		return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
	}
	return value
}

func createFile(path string) (*os.File, *bufio.Writer, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, nil, err
	}
	file, err := os.Create(path)
	if err != nil {
		return nil, nil, err
	}
	return file, bufio.NewWriterSize(file, 64<<10), nil
}

// WriteResultCSV 把内存里的查询结果写成带 BOM 的 UTF-8 CSV，方便 Excel 打开。
func WriteResultCSV(table *ResultTable, path string) error {
	file, w, err := createFile(path)
	if err != nil {
		return err
	}
	defer file.Close()
	w.Write(utf8BOM)
	for i, c := range table.Columns {
		if i > 0 {
			w.WriteByte(',')
		}
		w.WriteString(csvEscape(c.Label))
	}
	w.WriteString("\n")
	for _, row := range table.Rows {
		for i, value := range row {
			if i > 0 {
				w.WriteByte(',')
			}
			if value != nil {
				w.WriteString(csvEscape(fmt.Sprint(value)))
			}
		}
		w.WriteString("\n")
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return file.Close()
}

func exportQuery(table Object, columns string, filters []Filter, offset, limit int) (string, []any) {
	where, args := filterClause(filters)
	query := "SELECT " + columns + " FROM " + Qualified(table.Schema, table.Name) + where
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset)
	}
	return query, args
}

// ExportTableCSV 流式导出整表或当前页（limit>0）为 CSV，返回写入行数。
func ExportTableCSV(ctx context.Context, q Querier, table Object, filters []Filter, offset, limit int, path string) (int64, error) {
	query, args := exportQuery(table, "*", filters, offset, limit)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, Friendly(err)
	}
	defer rows.Close()
	columns, err := columnsOf(rows)
	if err != nil {
		return 0, Friendly(err)
	}
	file, w, err := createFile(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	for i, c := range columns {
		if i > 0 {
			w.WriteByte(',')
		}
		w.WriteString(csvEscape(c.meta.Label))
	}
	w.WriteString("\n")
	values, pointers := scanTargets(len(columns))
	var written int64
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return written, Friendly(err)
		}
		for i, c := range columns {
			if i > 0 {
				w.WriteByte(',')
			}
			text, ok, err := TextValue(values[i], c)
			if err != nil {
				return written, err
			}
			if !ok {
				continue
			}
			switch values[i].(type) {
			case []byte, *dmdriver.DmBlob, *dmdriver.DmClob:
				// 大对象和二进制总是加引号，和旧版保持一致。
				w.WriteString(`"` + strings.ReplaceAll(text, `"`, `""`) + `"`)
			default:
				w.WriteString(csvEscape(text))
			}
		}
		w.WriteString("\n")
		written++
	}
	if err := rows.Err(); err != nil {
		return written, Friendly(err)
	}
	if err := w.Flush(); err != nil {
		return written, err
	}
	return written, file.Close()
}

// ExportInserts 流式导出 INSERT 语句；自增列不导出，由数据库重新生成。
func ExportInserts(ctx context.Context, q Querier, table Object, filters []Filter, offset, limit int, path string) (int64, error) {
	all, err := Columns(ctx, q, table.Schema, table.Name)
	if err != nil {
		return 0, err
	}
	var names []string
	for _, c := range all {
		if !c.AutoIncrement {
			names = append(names, c.Name)
		}
	}
	if len(names) == 0 {
		return 0, apperr.New("INVALID_ARGUMENT", "该表仅包含自增字段，无法导出 INSERT 语句")
	}
	query, args := exportQuery(table, joined(names), filters, offset, limit)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, Friendly(err)
	}
	defer rows.Close()
	columns, err := columnsOf(rows)
	if err != nil {
		return 0, Friendly(err)
	}
	file, w, err := createFile(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	prefix := "INSERT INTO " + Qualified(table.Schema, table.Name) + " (" + joined(names) + ") VALUES ("
	values, pointers := scanTargets(len(columns))
	var written int64
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return written, Friendly(err)
		}
		w.WriteString(prefix)
		for i, c := range columns {
			if i > 0 {
				w.WriteString(", ")
			}
			literal, err := sqlLiteral(values[i], c)
			if err != nil {
				return written, err
			}
			w.WriteString(literal)
		}
		w.WriteString(");\n")
		written++
	}
	if err := rows.Err(); err != nil {
		return written, Friendly(err)
	}
	if err := w.Flush(); err != nil {
		return written, err
	}
	return written, file.Close()
}

func sqlLiteral(value any, c column) (string, error) {
	text, ok, err := TextValue(value, c)
	if err != nil || !ok {
		return "NULL", err
	}
	switch value.(type) {
	case []byte, *dmdriver.DmBlob:
		return "X'" + strings.TrimPrefix(text, "0x") + "'", nil
	case bool, int, int8, int16, int32, int64, uint8, uint16, uint32, uint64, float32, float64, dmdriver.DmDecimal, *dmdriver.DmDecimal:
		return text, nil
	}
	return "'" + strings.ReplaceAll(text, "'", "''") + "'", nil
}

func scanTargets(n int) ([]any, []any) {
	values := make([]any, n)
	pointers := make([]any, n)
	for i := range values {
		pointers[i] = &values[i]
	}
	return values, pointers
}
