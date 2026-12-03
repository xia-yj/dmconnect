import { describe, expect, it } from "vitest";
import { sqlDialectConfig } from "./sqlDialect";

describe("SQL dialect completion configuration", () => {
  it("keeps DM-only functions and labels on DM sessions", () => {
    const config = sqlDialectConfig("dm");
    expect(config.label).toBe("DM SQL");
    expect(config.namespaceLabel).toBe("数据库模式");
    expect(config.functions).toContain("NVL");
    expect(config.functions).toContain("SYSDATE");
    expect(config.functions).not.toContain("IFNULL");
  });

});
