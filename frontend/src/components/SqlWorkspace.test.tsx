import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ExecutionResult } from "../types";
import type { SqlEditorHandle } from "./SqlEditor";
import { SqlWorkspace } from "./SqlWorkspace";

// jsdom 里不好构造 CodeMirror 选区，用一个能指定选中文本的替身代替编辑器。
const editor = vi.hoisted(() => ({ selection: "" }));
vi.mock("./SqlEditor", async () => {
  const { createElement, forwardRef, useImperativeHandle } = await import("react");
  return {
    SqlEditor: forwardRef<SqlEditorHandle, object>(function SqlEditorStub(_props, ref) {
      useImperativeHandle(ref, () => ({ selection: () => editor.selection, caretOffset: () => 0, triggerSuggest() {}, focus() {} }));
      return createElement("div");
    })
  };
});

const updated: ExecutionResult = {
  outcomes: [{ statementIndex: 1, resultIndex: 0, resultId: null, table: null, updateCount: 3 }],
  success: true, errorMessage: "", sqlState: "", vendorCode: 0, durationMillis: 4, executedStatements: 1,
  totalStatements: 1, failedStatementIndex: 0, failedStatement: "", historyWarning: "", autoCommit: true, pendingTransaction: false
};

const rpcError = (code: string, message: string) => Object.assign(new Error(message), { code });

describe("SqlWorkspace", () => {
  const request = vi.fn();

  beforeEach(() => {
    editor.selection = "";
    request.mockReset();
    Object.assign(window, { dmConnect: { request, saveCsv: vi.fn(), saveSql: vi.fn() } });
  });

  function renderWorkspace() {
    render(<SqlWorkspace sessionId="s1" profileName="测试库" profileId="p1" databaseType="dm" schemas={[]} tableSuggestions={[]} />);
  }

  it("keeps the current result when there is no SQL to run", async () => {
    request.mockResolvedValueOnce(updated).mockRejectedValueOnce(rpcError("NO_SQL", "没有可执行的 SQL"));
    renderWorkspace();
    fireEvent.click(screen.getByRole("button", { name: "执行脚本" }));
    expect(await screen.findByText("影响 3 行")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "执行脚本" }));
    expect(await screen.findByText("没有可执行的 SQL")).toBeInTheDocument();
    expect(screen.getByText("影响 3 行")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "错误" })).not.toBeInTheDocument();
  });

  it("asks for a selection instead of sending an empty one", () => {
    renderWorkspace();
    fireEvent.click(screen.getByRole("button", { name: "执行选中" }));
    expect(screen.getByText("请先选中要执行的 SQL")).toBeInTheDocument();
    expect(request).not.toHaveBeenCalled();
  });

  it("runs the selected SQL", async () => {
    editor.selection = "SELECT 1 FROM DUAL";
    request.mockResolvedValueOnce(updated);
    renderWorkspace();
    fireEvent.click(screen.getByRole("button", { name: "执行选中" }));
    expect(await screen.findByText("影响 3 行")).toBeInTheDocument();
    expect(request).toHaveBeenCalledWith("query.execute", expect.objectContaining({ mode: "SELECTION", selection: "SELECT 1 FROM DUAL" }));
  });

  it("still replaces the current result when the request itself fails", async () => {
    request.mockResolvedValueOnce(updated).mockRejectedValueOnce(rpcError("BACKEND_ERROR", "连接已断开"));
    renderWorkspace();
    fireEvent.click(screen.getByRole("button", { name: "执行脚本" }));
    await screen.findByText("影响 3 行");

    fireEvent.click(screen.getByRole("button", { name: "执行脚本" }));
    expect(await screen.findByText("执行请求失败")).toBeInTheDocument();
    expect(screen.queryByText("影响 3 行")).not.toBeInTheDocument();
  });
});
