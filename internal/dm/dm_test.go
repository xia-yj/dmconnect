package dm

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

func col(original *string, name, typ string, length, scale *int, nullable, pk bool, def *string) TableColumn {
	return TableColumn{OriginalName: original, Name: name, Type: typ, Length: length, Scale: scale, Nullable: nullable, PrimaryKey: pk, DefaultExpression: def}
}

func TestCreateTable(t *testing.T) {
	id := TableColumn{Name: "ID", Type: "BIGINT", PrimaryKey: true, AutoIncrement: true, Remark: ptr("主键")}
	sql, comments, err := CreateTable(TableDefinition{Schema: "SMP", Name: "ORDERS", Columns: []TableColumn{
		id,
		col(nil, "NAME", "VARCHAR", ptr(100), nil, true, false, ptr("'new'")),
		col(nil, "CREATED_AT", "TIMESTAMP", ptr(36), ptr(0), true, false, nil),
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`CREATE TABLE "SMP"."ORDERS" (`, `"ID" BIGINT AUTO_INCREMENT NOT NULL`, `"NAME" VARCHAR(100) DEFAULT 'new'`, `"CREATED_AT" TIMESTAMP(0)`, `PRIMARY KEY ("ID")`} {
		if !strings.Contains(sql, want) {
			t.Errorf("missing %q in %s", want, sql)
		}
	}
	if !reflect.DeepEqual(comments, []string{`COMMENT ON COLUMN "SMP"."ORDERS"."ID" IS '主键'`}) {
		t.Errorf("comments: %q", comments)
	}
}

func TestAlterTableOrder(t *testing.T) {
	original := TableDefinition{Schema: "SMP", Name: "T", PrimaryKeyName: ptr("PK_T"), Columns: []TableColumn{
		col(ptr("ID"), "ID", "INT", nil, nil, false, true, nil),
		col(ptr("TITLE"), "TITLE", "VARCHAR", ptr(20), nil, true, false, nil),
	}}
	target := TableDefinition{Schema: "SMP", Name: "T", PrimaryKeyName: ptr("PK_T"), Columns: []TableColumn{
		col(ptr("ID"), "ID", "BIGINT", nil, nil, false, true, nil),
		col(ptr("TITLE"), "NAME", "VARCHAR", ptr(80), nil, false, false, ptr("'x'")),
		col(nil, "CREATED_AT", "TIMESTAMP", ptr(36), ptr(0), true, false, nil),
	}}
	got, err := AlterTable(original, target)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`ALTER TABLE "SMP"."T" RENAME COLUMN "TITLE" TO "NAME"`,
		`ALTER TABLE "SMP"."T" MODIFY "ID" BIGINT NOT NULL`,
		`ALTER TABLE "SMP"."T" MODIFY "NAME" VARCHAR(80) NOT NULL`,
		`ALTER TABLE "SMP"."T" ALTER COLUMN "NAME" SET DEFAULT 'x'`,
		`ALTER TABLE "SMP"."T" ADD COLUMN "CREATED_AT" TIMESTAMP(0)`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestRejectsUnsafeDefinitions(t *testing.T) {
	if _, _, err := CreateTable(TableDefinition{Schema: "S", Name: "T", Columns: []TableColumn{col(nil, "A", "VARCHAR", ptr(10), nil, true, false, ptr("0; DROP TABLE T"))}}); err == nil {
		t.Error("unsafe default accepted")
	}
	if _, _, err := CreateTable(TableDefinition{Schema: "S", Name: "T", Columns: []TableColumn{col(nil, "A", "NOT_A_DM_TYPE", nil, nil, true, false, nil)}}); err == nil {
		t.Error("unknown type accepted")
	}
}

func TestAllTypeFamilies(t *testing.T) {
	sql, _, err := CreateTable(TableDefinition{Schema: "S", Name: "ALL_TYPES", Columns: []TableColumn{
		col(nil, "NAME", "CHAR", ptr(32), nil, true, false, nil),
		col(nil, "AMOUNT", "NUMBER", ptr(18), ptr(2), true, false, nil),
		col(nil, "PAYLOAD", "VARBINARY", ptr(256), nil, true, false, nil),
		col(nil, "EVENT_TIME", "TIMESTAMP WITH TIME ZONE", nil, ptr(6), true, false, nil),
		col(nil, "DURATION", "INTERVAL DAY TO SECOND", nil, nil, true, false, nil),
		col(nil, "CONTENT", "TEXT", nil, nil, true, false, nil),
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"NAME" CHAR(32)`, `"AMOUNT" NUMBER(18,2)`, `"PAYLOAD" VARBINARY(256)`, `"EVENT_TIME" TIMESTAMP(6) WITH TIME ZONE`, `"DURATION" INTERVAL DAY TO SECOND`, `"CONTENT" TEXT`} {
		if !strings.Contains(sql, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestPrimaryKeyNameMatchesJava(t *testing.T) {
	// Java: Integer.toUnsignedString("S.T".hashCode(), 36).toUpperCase() == "1QPL"
	if got := primaryKeyName(TableDefinition{Schema: "S", Name: "T"}); got != "PK_T_1QPL" {
		t.Errorf("got %s", got)
	}
}

func TestFormatTemporal(t *testing.T) {
	value := time.Date(2024, 2, 29, 12, 34, 56, 123456000, time.FixedZone("", 8*3600))
	cases := map[string]string{
		"DATE":                     "2024-02-29",
		"TIME":                     "12:34:56.123456",
		"TIMESTAMP":                "2024-02-29 12:34:56.123456",
		"TIMESTAMP WITH TIME ZONE": "2024-02-29 12:34:56.123456 +08:00",
	}
	for base, want := range cases {
		if got := FormatTemporal(value, base, 6); got != want {
			t.Errorf("%s: got %s want %s", base, got, want)
		}
	}
	if got := FormatTemporal(time.Date(2024, 1, 1, 0, 0, 1, 0, time.UTC), "DATETIME", 0); got != "2024-01-01 00:00:01" {
		t.Errorf("got %s", got)
	}
}

func TestDSNKeepsCredentialsRawAndDropsSensitiveProperties(t *testing.T) {
	got, err := dsn(Config{Host: "10.0.0.1", Port: 5236, Username: "SYSDBA", Password: "p@ss/w:d?x&y", AdvancedProperties: map[string]string{"socketTimeout": "30000", "password": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "dm://SYSDBA:p@ss/w:d?x&y@10.0.0.1:5236?connectTimeout=10000&socketTimeout=30000" {
		t.Errorf("unexpected dsn: %s", got)
	}
	if _, err := dsn(Config{Host: "h", Port: 1, Username: "u", AdvancedProperties: map[string]string{"a": "b&c"}}); err == nil {
		t.Error("value with & accepted")
	}
}

func TestDecodeIndexKeys(t *testing.T) {
	// 0x0e0041030041：第 14 列升序、第 3 列升序（取自 ARGUS.ACT_RU_VARIABLE 的唯一索引）
	if got := decodeKeys([]byte{0x0e, 0x00, 0x41, 0x03, 0x00, 0x41}, 2); !reflect.DeepEqual(got, []int{14, 3}) {
		t.Errorf("got %v", got)
	}
	if got := decodeKeys(nil, 0); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}
