package dm

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"dmconnect/internal/apperr"
)

// 主键、外键和索引直接查系统表（SYSCONS、SYSINDEXES），不用 ALL_* 视图：
// 视图要做权限过滤，单表查外键要 3 秒左右，系统表只要几十毫秒。

// tableID 返回表在 SYSOBJECTS 里的 ID。
func tableID(ctx context.Context, q Querier, schema, table string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT o.ID FROM SYSOBJECTS o
		JOIN SYSOBJECTS s ON s.ID = o.SCHID AND s.TYPE$ = 'SCH'
		WHERE s.NAME = ? AND o.NAME = ? AND o.TYPE$ = 'SCHOBJ'`, schema, table).Scan(&id)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return 0, apperr.New("OBJECT_NOT_FOUND", "找不到表 %s.%s", schema, table)
		}
		return 0, Friendly(err)
	}
	return id, nil
}

// decodeKeys 解析 SYSINDEXES.KEYINFO：每个键 3 字节，前 2 字节是小端列号，第 3 字节是排序方向。
func decodeKeys(info []byte, count int) []int {
	var columns []int
	for i := 0; i+2 < len(info)+0 && len(columns) < count; i += 3 {
		columns = append(columns, int(info[i])|int(info[i+1])<<8)
	}
	return columns
}

func asBytes(value any) []byte {
	switch v := value.(type) {
	case []byte:
		return v
	case string:
		return []byte(v)
	}
	return nil
}

type indexRow struct {
	id      int64
	name    string
	unique  bool
	keys    []int
	tableID int64
	table   string
	schema  string
}

// indexes 读取表自身的索引，以及外键引用的索引（在被引用的表上）。
func indexes(ctx context.Context, q Querier, id int64) (map[int64]indexRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT i.ID, o.NAME, i.ISUNIQUE, i.KEYNUM, i.KEYINFO, o.PID, t.NAME, s.NAME
		FROM SYSINDEXES i
		JOIN SYSOBJECTS o ON o.ID = i.ID
		JOIN SYSOBJECTS t ON t.ID = o.PID
		JOIN SYSOBJECTS s ON s.ID = t.SCHID
		WHERE o.SUBTYPE$ = 'INDEX'
		  AND (o.PID = ? OR i.ID IN (SELECT FINDEXID FROM SYSCONS WHERE TABLEID = ? AND TYPE$ = 'F'))`, id, id)
	if err != nil {
		return nil, Friendly(err)
	}
	defer rows.Close()
	result := map[int64]indexRow{}
	for rows.Next() {
		var row indexRow
		var unique string
		var keyCount int
		var info any
		if err := rows.Scan(&row.id, &row.name, &unique, &keyCount, &info, &row.tableID, &row.table, &row.schema); err != nil {
			return nil, Friendly(err)
		}
		row.unique = strings.EqualFold(unique, "Y")
		row.keys = decodeKeys(asBytes(info), keyCount)
		result[row.id] = row
	}
	return result, Friendly(rows.Err())
}

// columnNames 读取若干表的列号到列名的映射。
func columnNames(ctx context.Context, q Querier, tableIDs []int64) (map[int64]map[int]string, error) {
	result := map[int64]map[int]string{}
	if len(tableIDs) == 0 {
		return result, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(tableIDs)), ", ")
	args := make([]any, len(tableIDs))
	for i, id := range tableIDs {
		args[i] = id
	}
	rows, err := q.QueryContext(ctx, "SELECT ID, COLID, NAME FROM SYSCOLUMNS WHERE ID IN ("+placeholders+")", args...)
	if err != nil {
		return nil, Friendly(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var colID int
		var name string
		if err := rows.Scan(&id, &colID, &name); err != nil {
			return nil, Friendly(err)
		}
		if result[id] == nil {
			result[id] = map[int]string{}
		}
		result[id][colID] = name
	}
	return result, Friendly(rows.Err())
}

func names(keys []int, columns map[int]string) []string {
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		name, ok := columns[key]
		if !ok {
			name = fmt.Sprintf("#%d", key)
		}
		result = append(result, name)
	}
	return result
}

type constraintRow struct {
	name     string
	kind     string
	index    int64
	refIndex int64
}

func constraints(ctx context.Context, q Querier, id int64, types string) ([]constraintRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT o.NAME, c.TYPE$, c.INDEXID, NVL(c.FINDEXID, 0) FROM SYSCONS c
		JOIN SYSOBJECTS o ON o.ID = c.ID
		WHERE c.TABLEID = ? AND c.TYPE$ IN (`+types+`)
		ORDER BY o.NAME`, id)
	if err != nil {
		return nil, Friendly(err)
	}
	defer rows.Close()
	var result []constraintRow
	for rows.Next() {
		var row constraintRow
		if err := rows.Scan(&row.name, &row.kind, &row.index, &row.refIndex); err != nil {
			return nil, Friendly(err)
		}
		result = append(result, row)
	}
	return result, Friendly(rows.Err())
}

// PrimaryKey 返回主键约束名和按顺序排列的列；没有主键时 name 为空。
func PrimaryKey(ctx context.Context, q Querier, schema, table string) (string, []string, error) {
	id, err := tableID(ctx, q, schema, table)
	if err != nil {
		return "", nil, err
	}
	cons, err := constraints(ctx, q, id, "'P'")
	if err != nil || len(cons) == 0 {
		return "", nil, err
	}
	idx, err := indexes(ctx, q, id)
	if err != nil {
		return "", nil, err
	}
	cols, err := columnNames(ctx, q, []int64{id})
	if err != nil {
		return "", nil, err
	}
	return cons[0].name, names(idx[cons[0].index].keys, cols[id]), nil
}

// DescribeTable 读取列、主键、外键和索引。
func DescribeTable(ctx context.Context, q Querier, table Object) (*TableDetails, error) {
	columns, err := Columns(ctx, q, table.Schema, table.Name)
	if err != nil {
		return nil, err
	}
	details := &TableDetails{Table: table, Columns: columns, Constraints: []ConstraintInfo{}, Indexes: []IndexInfo{}}
	id, err := tableID(ctx, q, table.Schema, table.Name)
	if err != nil {
		return nil, err
	}
	cons, err := constraints(ctx, q, id, "'P', 'F'")
	if err != nil {
		return nil, err
	}
	idx, err := indexes(ctx, q, id)
	if err != nil {
		return nil, err
	}
	tables := []int64{id}
	seen := map[int64]bool{id: true}
	for _, row := range idx {
		if !seen[row.tableID] {
			seen[row.tableID] = true
			tables = append(tables, row.tableID)
		}
	}
	cols, err := columnNames(ctx, q, tables)
	if err != nil {
		return nil, err
	}
	for _, c := range cons {
		own := idx[c.index]
		if c.kind == "P" {
			details.Constraints = append([]ConstraintInfo{{Name: c.name, Type: "PRIMARY KEY", Columns: names(own.keys, cols[id]), ReferencedColumns: []string{}}}, details.Constraints...)
			continue
		}
		ref, ok := idx[c.refIndex]
		if !ok {
			continue
		}
		schema, name := ref.schema, ref.table
		details.Constraints = append(details.Constraints, ConstraintInfo{Name: c.name, Type: "FOREIGN KEY",
			Columns: names(own.keys, cols[id]), ReferencedSchema: &schema, ReferencedTable: &name,
			ReferencedColumns: names(ref.keys, cols[ref.tableID])})
	}
	for _, row := range idx {
		if row.tableID != id || len(row.keys) == 0 {
			continue
		}
		details.Indexes = append(details.Indexes, IndexInfo{Name: row.name, Unique: row.unique, Columns: names(row.keys, cols[id])})
	}
	sort.Slice(details.Indexes, func(i, j int) bool { return details.Indexes[i].Name < details.Indexes[j].Name })
	return details, nil
}
