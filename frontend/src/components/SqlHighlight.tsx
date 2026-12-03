import type { ReactNode } from "react";

// 只读场景（概览、历史、DDL、报错语句）用的轻量 SQL 着色，颜色和编辑器共用 --sql-* 变量。
const KEYWORDS = new Set([
  "ADD", "AFTER", "ALL", "ALTER", "AND", "AS", "ASC", "BEFORE", "BEGIN", "BETWEEN", "BY", "CASCADE", "CASE", "CHECK",
  "CLUSTER", "COLUMN", "COMMENT", "COMMIT", "CONSTRAINT", "CREATE", "CROSS", "DECLARE", "DEFAULT", "DELETE", "DESC",
  "DISTINCT", "DROP", "EACH", "ELSE", "END", "EXISTS", "FOR", "FOREIGN", "FROM", "FULL", "FUNCTION", "GRANT", "GROUP",
  "HAVING", "IDENTITY", "IF", "IN", "INDEX", "INNER", "INSERT", "INTERVAL", "INTO", "IS", "JOIN", "KEY", "LEFT", "LIKE",
  "LIMIT", "LOOP", "MATCHED", "MERGE", "MODIFY", "NOT", "NULL", "OF", "OFFSET", "ON", "OR", "ORDER", "OUTER", "PRIMARY",
  "PROCEDURE", "REFERENCES", "RENAME", "REPLACE", "RETURN", "REVOKE", "RIGHT", "ROLLBACK", "ROW", "SELECT", "SEQUENCE",
  "SET", "STORAGE", "TABLE", "THEN", "TO", "TOP", "TRIGGER", "TRUNCATE", "UNION", "UNIQUE", "UPDATE", "USING", "VALUES",
  "VIEW", "WHEN", "WHERE", "WITH"
]);
const TYPES = new Set([
  "BIGINT", "BINARY", "BIT", "BLOB", "BOOLEAN", "BYTE", "CHAR", "CLOB", "DATE", "DATETIME", "DEC", "DECIMAL", "DOUBLE",
  "FLOAT", "IMAGE", "INT", "INTEGER", "NUMBER", "NUMERIC", "REAL", "SMALLINT", "TEXT", "TIME", "TIMESTAMP", "TINYINT",
  "VARBINARY", "VARCHAR", "VARCHAR2"
]);
const TOKEN = /(--[^\n]*|\/\*[\s\S]*?(?:\*\/|$))|('(?:''|[^'])*'?)|("[^"]*"?)|(\b\d+(?:\.\d+)?\b)|([A-Za-z_][A-Za-z0-9_$]*)(?=\s*\()|([A-Za-z_][A-Za-z0-9_$]*)/g;

type TokenKind = "comment" | "string" | "number" | "keyword" | "type" | "function";

function wordKind(word: string, call: boolean): TokenKind | null {
  const upper = word.toUpperCase();
  if (KEYWORDS.has(upper)) return "keyword";
  if (TYPES.has(upper)) return "type";
  return call ? "function" : null;
}

export function highlightSql(sql: string): ReactNode[] {
  const nodes: ReactNode[] = [];
  let last = 0;
  for (const match of sql.matchAll(TOKEN)) {
    const index = match.index ?? 0;
    const [text, comment, string, , number, call, word] = match;
    if (index > last) nodes.push(sql.slice(last, index));
    const kind: TokenKind | null = comment ? "comment" : string ? "string" : number ? "number"
      : call ? wordKind(call, true) : word ? wordKind(word, false) : null;
    nodes.push(kind ? <span key={index} className={`sql-${kind}`}>{text}</span> : text);
    last = index + text.length;
  }
  if (last < sql.length) nodes.push(sql.slice(last));
  return nodes;
}

export function SqlCode({ sql, className }: { sql: string; className?: string }) {
  return <code className={className}>{highlightSql(sql)}</code>;
}
