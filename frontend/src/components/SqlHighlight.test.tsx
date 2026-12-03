import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { SqlCode } from "./SqlHighlight";

function tokens(sql: string) {
  const { container } = render(<SqlCode sql={sql} />);
  return [...container.querySelectorAll("span")].map(span => [span.className, span.textContent]);
}

describe("SqlCode", () => {
  it("colours keywords, strings, numbers, functions and comments", () => {
    expect(tokens("select count(*) from T where NAME = 'it''s' and ID > 10 -- 注释")).toEqual([
      ["sql-keyword", "select"],
      ["sql-function", "count"],
      ["sql-keyword", "from"],
      ["sql-keyword", "where"],
      ["sql-string", "'it''s'"],
      ["sql-keyword", "and"],
      ["sql-number", "10"],
      ["sql-comment", "-- 注释"]
    ]);
  });

  it("keeps the original text intact", () => {
    const sql = "CREATE TABLE \"S\".\"T\"(\"ID\" BIGINT NOT NULL, \"NAME\" VARCHAR(32));\n/* 备注 */";
    const { container } = render(<SqlCode sql={sql} />);
    expect(container.textContent).toBe(sql);
    expect(tokens(sql)).toContainEqual(["sql-type", "VARCHAR"]);
    expect(tokens(sql)).not.toContainEqual(["sql-keyword", "ID"]);
  });
});
