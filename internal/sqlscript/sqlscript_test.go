package sqlscript

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestSplitKeepsStringsAndComments(t *testing.T) {
	sql := "-- 第一条\nselect 'a;''b' as value;\n/* ; */ update TEST set NAME = 'x;y' where ID = 1;\n"
	got := Split(sql)
	if len(got) != 2 || !strings.Contains(got[0], "select 'a;''b'") || !strings.Contains(got[1], "update TEST") {
		t.Fatalf("unexpected split: %q", got)
	}
}

func TestSplitProceduralBlockUntilSlash(t *testing.T) {
	sql := "CREATE OR REPLACE PROCEDURE P_TEST AS\nBEGIN\n  INSERT INTO T VALUES (1);\n  COMMIT;\nEND;\n/\nSELECT * FROM T;\n"
	got := Split(sql)
	if len(got) != 2 {
		t.Fatalf("want 2 statements, got %q", got)
	}
	if !strings.Contains(got[0], "INSERT INTO") || !strings.Contains(got[0], "END;") || strings.Contains(got[0], "\n/") {
		t.Fatalf("procedure split wrong: %q", got[0])
	}
	if got[1] != "SELECT * FROM T" {
		t.Fatalf("second statement: %q", got[1])
	}
}

func TestCurrentStatementUsesUTF16Offsets(t *testing.T) {
	sql := "select '😀中文';\nselect 2;"
	caret := len(utf16.Encode([]rune(sql[:strings.Index(sql, "2")])))
	got, ok := CurrentStatement(sql, caret)
	if !ok || got.SQL != "select 2" {
		t.Fatalf("got %q", got.SQL)
	}
	first, _ := CurrentStatement(sql, 3)
	if first.SQL != "select '😀中文'" {
		t.Fatalf("got %q", first.SQL)
	}
}

func TestDangerous(t *testing.T) {
	got := FindDangerous([]string{"-- DBA operation\nDROP TABLE T", "/* cleanup */ truncate table T2", "select 'drop table safe' from dual"})
	if !reflect.DeepEqual(got, []string{"-- DBA operation\nDROP TABLE T", "/* cleanup */ truncate table T2"}) {
		t.Fatalf("got %q", got)
	}
	cases := map[string]bool{
		"delete from T":                                                                true,
		"UPDATE users SET active = 0":                                                  true,
		"DELETE FROM users WHERE id = 1":                                               false,
		"UPDATE users SET name = 'where' WHERE id = 1":                                 false,
		"UPDATE users SET where_flag = 1":                                              true,
		"DELETE FROM users WHERE id IN (SELECT id FROM t WHERE active = 1)":            false,
		"ALTER TABLE users ADD COLUMN x INT":                                           true,
		"GRANT SELECT ON t TO app":                                                     true,
		"CREATE USER app IDENTIFIED BY secret":                                         true,
		"CREATE TABLE users(id INT)":                                                   false,
		"CREATE OR REPLACE VIEW v AS SELECT 1":                                         false,
		"MERGE INTO t USING s ON (t.id = s.id) WHEN MATCHED THEN UPDATE SET t.n = s.n": true,
	}
	for sql, want := range cases {
		if IsDangerous(sql) != want {
			t.Errorf("IsDangerous(%q) = %v", sql, !want)
		}
	}
}

func TestReadOnly(t *testing.T) {
	allowed := []string{
		"select * from t where name = 'update' order by id desc",
		"-- 注释\nWITH a AS (SELECT 1) SELECT * FROM a",
		"explain select delete_flag, \"insert\" from t",
		"SELECT REPLACE(name, 'a', 'b') FROM t",
	}
	for _, sql := range allowed {
		if !IsReadOnly(sql) {
			t.Errorf("should be read-only: %q", sql)
		}
	}
	rejected := []string{
		"INSERT INTO t VALUES (1)",
		"WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d",
		"SELECT * INTO backup FROM t",
		"SELECT * FROM t FOR UPDATE",
		"EXPLAIN ANALYZE DELETE FROM t",
		"",
	}
	for _, sql := range rejected {
		if IsReadOnly(sql) {
			t.Errorf("should be rejected: %q", sql)
		}
	}
}
