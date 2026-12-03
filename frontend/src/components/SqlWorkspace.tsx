import { useEffect, useRef, useState } from "react";
import { snippetCompletion, type Completion, type CompletionContext, type CompletionResult } from "@codemirror/autocomplete";
import {
  AlertTriangle, Ban, CheckCheck, ChevronDown, CircleStop,
  LoaderCircle, Play, PlayCircle, RotateCcw, Rows3, Save, TerminalSquare
} from "lucide-react";
import { asRpcError, errorMessage, rpc } from "../api";
import { sqlDialectConfig } from "../sqlDialect";
import type { DatabaseObject, DatabaseType, ExecutionResult, ObjectLoadResult, QueryStatus, StatementOutcome } from "../types";
import { DataGrid } from "./DataGrid";
import { ConfirmModal } from "./Modal";
import { SqlEditor, type SqlEditorHandle } from "./SqlEditor";
import { SqlCode } from "./SqlHighlight";

interface SqlWorkspaceProps {
  sessionId: string;
  profileName: string;
  profileId: string;
  databaseType: DatabaseType;
  schemas: string[];
  tableSuggestions: DatabaseObject[];
  initialSql?: string;
  onSqlChange?: (sql: string) => void;
  onHistoryChanged?: () => void;
}

type ExecuteMode = "SELECTION" | "CURRENT_STATEMENT" | "SCRIPT";
type ColumnSuggestion = { schema: string; table: string; name: string; typeName: string; remarks: string | null };

export function SqlWorkspace({ sessionId, profileName, profileId, databaseType, schemas, tableSuggestions, initialSql = "", onSqlChange, onHistoryChanged }: SqlWorkspaceProps) {
  const dialect = sqlDialectConfig(databaseType);
  const workspaceRef = useRef<HTMLElement | null>(null);
  const editorRef = useRef<SqlEditorHandle | null>(null);
  const suggestionsRef = useRef({ schemas, tables: tableSuggestions, columns: [] as ColumnSuggestion[] });
  const executeCurrentRef = useRef<() => void>(() => {});
  const requestedSchemasRef = useRef(new Set<string>());
  const requestedTableDetailsRef = useRef(new Set<string>());
  const suppressInitialSuggestRef = useRef(initialSql.trim().length > 0);
  const [contextTables, setContextTables] = useState<DatabaseObject[]>([]);
  const [sql, setSql] = useState(initialSql);
  const [execution, setExecution] = useState<ExecutionResult | null>(null);
  const [activeOutcome, setActiveOutcome] = useState(0);
  const [busy, setBusy] = useState(false);
  const [autoCommit, setAutoCommitState] = useState(true);
  const [pendingTransaction, setPendingTransaction] = useState(false);
  const [maxRows, setMaxRows] = useState(() => {
    const saved = Number(localStorage.getItem("dm-connect.sql-max-rows"));
    return saved === 1000 || saved === 5000 ? saved : 100;
  });
  const [editorHeight, setEditorHeight] = useState(() => Number(localStorage.getItem("dm-connect.sql-editor-height")) || 390);
  const [resizingResults, setResizingResults] = useState(false);
  const [message, setMessage] = useState("SQL 会话已就绪");
  const [dangerous, setDangerous] = useState<{ statements: string[]; mode: ExecuteMode } | null>(null);
  const [confirmAutoCommit, setConfirmAutoCommit] = useState(false);

  useEffect(() => {
    const tables = [...tableSuggestions, ...contextTables].filter((table, index, items) =>
      items.findIndex(item => item.schema === table.schema && item.name === table.name) === index);
    suggestionsRef.current = { schemas, tables, columns: suggestionsRef.current.columns };
  }, [schemas, tableSuggestions, contextTables]);
  useEffect(() => {
    const match = sql.match(/([A-Za-z_][A-Za-z0-9_$]*)\.[A-Za-z0-9_$]*$/);
    if (!match) return;
    const schema = schemas.find(item => item.toLowerCase() === match[1].toLowerCase());
    if (!schema || requestedSchemasRef.current.has(schema.toLowerCase())) return;
    requestedSchemasRef.current.add(schema.toLowerCase());
    void rpc<DatabaseObject[]>("objects.list", { profileId, schema, kind: "TABLE" }).then(tables => {
      suggestionsRef.current = {
        schemas,
        tables: [...suggestionsRef.current.tables, ...tables].filter((table, index, items) =>
          items.findIndex(item => item.schema === table.schema && item.name === table.name) === index),
        columns: suggestionsRef.current.columns
      };
      setContextTables(current => [...current, ...tables]);
      // 历史 SQL 的初次加载只补齐候选缓存，不能主动弹出联想框；
      // 后续用户编辑或输入模式名时仍会照常触发联想。
      if (!suppressInitialSuggestRef.current) {
        editorRef.current?.triggerSuggest();
      }
    }).catch(() => requestedSchemasRef.current.delete(schema.toLowerCase()));
  }, [sql, schemas, profileId]);
  useEffect(() => {
    const match = sql.match(/\bFROM\s+([A-Za-z_][A-Za-z0-9_$]*)\.([A-Za-z_][A-Za-z0-9_$]*)\b/i);
    if (!match) return;
    const schema = schemas.find(item => item.toLowerCase() === match[1].toLowerCase()) ?? match[1];
    const table = match[2];
    const key = `${schema.toLowerCase()}.${table.toLowerCase()}`;
    if (requestedTableDetailsRef.current.has(key)) return;
    requestedTableDetailsRef.current.add(key);
    void rpc<ObjectLoadResult>("object.load", { profileId, schema, name: table, kind: "TABLE", remarks: "" }).then(result => {
      if (!result.details) return;
      const current = suggestionsRef.current;
      suggestionsRef.current = {
        ...current,
        columns: [...current.columns.filter(column => `${column.schema.toLowerCase()}.${column.table.toLowerCase()}` !== key),
          ...result.details.columns.map(column => ({ schema, table, name: column.name, typeName: column.typeName, remarks: column.remarks }))]
      };
      if (!suppressInitialSuggestRef.current) editorRef.current?.triggerSuggest();
    }).catch(() => requestedTableDetailsRef.current.delete(key));
  }, [sql, schemas, profileId]);
  useEffect(() => {
    localStorage.setItem("dm-connect.sql-editor-height", String(editorHeight));
  }, [editorHeight]);
  useEffect(() => {
    localStorage.setItem("dm-connect.sql-max-rows", String(maxRows));
  }, [maxRows]);
  useEffect(() => {
    if (!resizingResults) return;
    const resize = (event: PointerEvent) => {
      const workspace = workspaceRef.current;
      if (!workspace) return;
      const top = workspace.getBoundingClientRect().top;
      // 允许结果面板收起编辑器到 0px；结果区随即占满工作台（保留 SQL 工具栏）。
      const available = workspace.clientHeight - 34 - 22 - 5 - 32;
      setEditorHeight(Math.max(0, Math.min(available, event.clientY - top - 34)));
    };
    const stop = () => setResizingResults(false);
    window.addEventListener("pointermove", resize);
    window.addEventListener("pointerup", stop);
    return () => { window.removeEventListener("pointermove", resize); window.removeEventListener("pointerup", stop); };
  }, [resizingResults]);

  function complete(context: CompletionContext): CompletionResult | null {
    const word = context.matchBefore(/[A-Za-z0-9_$]*/);
    if (!word) return null;
    const line = context.state.doc.lineAt(context.pos);
    const linePrefix = line.text.slice(0, context.pos - line.from);
    const schemaMatch = linePrefix.match(/([A-Za-z_][A-Za-z0-9_$]*)\.[A-Za-z0-9_$]*$/);
    if (!context.explicit && word.from === word.to && !schemaMatch) return null;
    const dynamic = suggestionsRef.current;
    const scopedTables = schemaMatch
      ? dynamic.tables.filter(table => table.schema.toLowerCase() === schemaMatch[1].toLowerCase())
      : dynamic.tables;
    const sourceMatch = context.state.doc.toString().match(/\bFROM\s+([A-Za-z_][A-Za-z0-9_$]*)\.([A-Za-z_][A-Za-z0-9_$]*)\b/i);
    const cachedColumns = sourceMatch
      ? dynamic.columns.filter(column => column.schema.toLowerCase() === sourceMatch[1].toLowerCase() && column.table.toLowerCase() === sourceMatch[2].toLowerCase())
      : dynamic.columns;
    const options: Completion[] = schemaMatch
      ? scopedTables.map(table => ({ label: table.name, detail: `${table.schema} · 表`, type: "class", boost: 2 }))
      : [
          ...cachedColumns.map(column => ({ label: column.name, detail: `${column.schema}.${column.table} · ${column.typeName}${column.remarks ? ` · ${column.remarks}` : ""}`, type: "property", boost: 3 })),
          ...dialect.snippets.map(snippet => snippetCompletion(snippet.insertText, { label: snippet.label, detail: snippet.detail, type: "text", boost: 2 })),
          ...dialect.keywords.map(label => ({ label, type: "keyword" })),
          ...dialect.functions.map(label => snippetCompletion(`${label}(\${})`, { label, type: "function" })),
          ...dynamic.schemas.map(schema => ({ label: schema, detail: dialect.namespaceLabel, type: "namespace" })),
          ...scopedTables.flatMap(table => [
            { label: table.name, detail: `${table.schema} · 表`, type: "class" },
            { label: `${table.schema}.${table.name}`, detail: "完整表名", type: "class" }
          ])
        ];
    return { from: word.from, options, validFor: /^[A-Za-z0-9_$]*$/ };
  }

  function executionPayload(mode: ExecuteMode, allowDangerous: boolean) {
    const instance = editorRef.current;
    return {
      sessionId,
      sql,
      mode,
      selection: instance?.selection() ?? "",
      caretOffset: instance?.caretOffset() ?? 0,
      maxRows,
      allowDangerous
    };
  }

  function simpleTable(sqlText: string): DatabaseObject | null {
    const match = sqlText.trim().match(/^SELECT\s+\*\s+FROM\s+([A-Za-z_][A-Za-z0-9_$]*)\.([A-Za-z_][A-Za-z0-9_$]*)(?:\s+WHERE\b[\s\S]*)?;?$/i);
    return match ? { schema: match[1], name: match[2], kind: "TABLE", remarks: "" } : null;
  }

  async function execute(mode: ExecuteMode, allowDangerous = false) {
    if (mode === "SELECTION" && !editorRef.current?.selection().trim()) {
      setMessage("请先选中要执行的 SQL");
      return;
    }
    const source = simpleTable(sql);
    setBusy(true);
    setMessage("正在执行 SQL…");
    try {
      const result = await rpc<ExecutionResult>("query.execute", executionPayload(mode, allowDangerous));
      onHistoryChanged?.();
      setExecution(result);
      setActiveOutcome(result.success ? 0 : -1);
      setAutoCommitState(result.autoCommit);
      setPendingTransaction(result.pendingTransaction);
      setMessage(result.success
        ? `执行完成 · ${result.executedStatements} 条语句 · ${result.durationMillis} ms${result.historyWarning ? ` · 历史未保存：${result.historyWarning}` : ""}`
        : `${executionErrorTitle(result)} · ${result.errorMessage}`);
    } catch (cause) {
      const error = asRpcError(cause);
      if (error.code === "DANGEROUS_SQL") {
        setDangerous({ statements: Array.isArray(error.data) ? error.data as string[] : [], mode });
        setMessage("已暂停危险 SQL，等待确认");
      } else if (error.code === "NO_SQL") {
        // 没有语句送到数据库，保留当前结果，只在状态栏提示。
        setMessage(errorMessage(cause));
      } else {
        const text = errorMessage(cause);
        // Replace any stale result so a failed request never leaves the previous success on screen.
        setExecution({
          outcomes: [], success: false, errorMessage: text, sqlState: "", vendorCode: 0, durationMillis: 0,
          executedStatements: 0, requestError: true, historyWarning: "", autoCommit, pendingTransaction
        });
        setActiveOutcome(-1);
        setMessage(`执行失败 · ${text}`);
      }
    } finally {
      setBusy(false);
    }
  }

  executeCurrentRef.current = () => void execute("CURRENT_STATEMENT");

  async function cancel() {
    try {
      setMessage("正在取消查询…");
      await rpc("query.cancel", { sessionId });
    } catch (cause) {
      setMessage(`取消失败：${errorMessage(cause)}`);
    }
  }

  async function applyAutoCommit(value: boolean) {
    try {
      const status = await rpc<QueryStatus>("query.autoCommit", { sessionId, autoCommit: value });
      setAutoCommitState(status.autoCommit);
      setPendingTransaction(status.pendingTransaction);
      setMessage(status.autoCommit ? "已启用自动提交" : "已切换到手动事务");
    } catch (cause) {
      setMessage(`切换自动提交失败：${errorMessage(cause)}`);
    }
  }

  function toggleAutoCommit(value: boolean) {
    if (value && pendingTransaction) setConfirmAutoCommit(true);
    else void applyAutoCommit(value);
  }

  async function transaction(commit: boolean) {
    try {
      const status = await rpc<QueryStatus>(commit ? "query.commit" : "query.rollback", { sessionId });
      setPendingTransaction(status.pendingTransaction);
      setMessage(commit ? "事务已提交" : "事务已回滚");
    } catch (cause) {
      setMessage(`事务操作失败：${errorMessage(cause)}`);
    }
  }

  async function exportResult(outcome: StatementOutcome) {
    if (!outcome.resultId) return;
    const path = await window.dmConnect.saveCsv("query-result.csv");
    if (!path) return;
    try {
      await rpc("csv.export", { sessionId, resultId: outcome.resultId, path });
      setMessage(`已导出 CSV：${path}`);
    } catch (cause) {
      setMessage(`导出失败：${errorMessage(cause)}`);
    }
  }

  async function deleteQueryResultRow(object: DatabaseObject, table: ExecutionResult["outcomes"][number]["table"], rowIndex: number) {
    if (!table || !window.confirm("确认删除选中的数据行？此操作不可撤销。")) return;
    const row = table.rows[rowIndex];
    const rowValues = Object.fromEntries(table.columns.map((column, index) => [column.name, row[index]]));
    try {
      await rpc("object.deleteRow", { profileId, ...object, rowValues });
      setMessage("已删除 1 行数据");
      setExecution(current => current && ({ ...current, outcomes: current.outcomes.map((outcome, index) => index === activeOutcome && outcome.table
        ? { ...outcome, table: { ...outcome.table, rows: outcome.table.rows.filter((_, index) => index !== rowIndex) } } : outcome) }));
    } catch (cause) {
      const message = errorMessage(cause);
      setMessage(`删除失败：${message}`);
      window.alert(`删除失败：${message}`);
    }
  }

  async function exportTableInsert(object: DatabaseObject, scope: "CURRENT_PAGE" | "ALL", page: number, filter: { column: string; operator: "=" | "LIKE"; value: string }[] | null) {
    const path = await window.dmConnect.saveSql();
    if (!path) return;
    const result = await rpc<{ rows: number }>("table.exportInsert", { profileId, ...object, path, scope, page, pageSize: 100, ...(filter ? { filters: filter } : {}) });
    setMessage(`已导出 ${result.rows} 条 INSERT 语句`);
  }
  async function exportTableCsv(object: DatabaseObject, scope: "CURRENT_PAGE" | "ALL", page: number, filter: { column: string; operator: "=" | "LIKE"; value: string }[] | null) {
    const path = await window.dmConnect.saveCsv(`${object.name}.csv`);
    if (!path) return;
    const result = await rpc<{ rows: number }>("table.exportCsv", { profileId, ...object, path, scope, page, pageSize: 100, ...(filter ? { filters: filter } : {}) });
    setMessage(`已导出 ${result.rows} 行 CSV`);
  }

  const selected = execution?.outcomes[activeOutcome] ?? null;

  return (
    <section ref={workspaceRef} className={`sql-workspace${resizingResults ? " sql-resizing" : ""}`} style={{ "--sql-editor-height": `${editorHeight}px` } as React.CSSProperties}>
      <header className="sql-toolbar">
        <div className="toolbar-cluster run-actions">
          <button className="button run" onClick={() => execute("CURRENT_STATEMENT")} disabled={busy} title="执行光标所在语句（⌘↵ / Ctrl+Enter）"><Play size={12} fill="currentColor" />执行<kbd aria-hidden="true">{window.dmConnect?.platform === "darwin" ? "⌘↵" : "Ctrl ↵"}</kbd></button>
          <button className="button toolbar-button" onClick={() => execute("SELECTION")} disabled={busy}><PlayCircle size={14} />执行选中</button>
          <button className="button toolbar-button" onClick={() => execute("SCRIPT")} disabled={busy}><TerminalSquare size={14} />执行脚本</button>
          {busy && <button className="button stop" onClick={cancel}><CircleStop size={14} />取消</button>}
        </div>
        <div className="toolbar-spacer" />
        <div className="toolbar-cluster transaction-actions">
          <label className="switch-label"><input type="checkbox" checked={autoCommit} onChange={event => toggleAutoCommit(event.target.checked)} /><span className="switch" /><em>自动提交</em></label>
          {!autoCommit && pendingTransaction && <span className="tx-pending" title="当前会话有尚未提交的修改">未提交</span>}
          <button className="button toolbar-button" disabled={autoCommit || !pendingTransaction} onClick={() => transaction(true)}><CheckCheck size={14} />提交</button>
          <button className="button toolbar-button" disabled={autoCommit || !pendingTransaction} onClick={() => transaction(false)}><RotateCcw size={14} />回滚</button>
        </div>
        <label className="row-limit">
          <span>结果上限</span>
          <select value={maxRows} onChange={event => setMaxRows(Number(event.target.value))} aria-label="查询结果行数上限">
            <option value={100}>100 行</option>
            <option value={1000}>1000 行</option>
            <option value={5000}>5000 行</option>
          </select>
          <ChevronDown size={12} />
        </label>
        <span className="sql-connection" title={`${profileName} · ${dialect.label}`}><i />{profileName}</span>
      </header>

      <div className="sql-editor-pane">
        <SqlEditor
          ref={editorRef}
          value={sql}
          autoFocus={!suppressInitialSuggestRef.current}
          onChange={nextSql => {
            suppressInitialSuggestRef.current = false;
            setSql(nextSql);
            onSqlChange?.(nextSql);
          }}
          onExecute={() => executeCurrentRef.current()}
          complete={complete}
        />
      </div>

      <div className="sql-results-resizer" role="separator" aria-orientation="horizontal" aria-label="调整 SQL 编辑和结果区域高度" onPointerDown={event => { event.preventDefault(); setResizingResults(true); }} />

      <div className="sql-results-pane">
        <div className="result-tabbar">
          <div className="result-tabs-list">
            {!execution && <button className="active"><Rows3 size={14} />执行结果</button>}
            {execution?.outcomes.map((outcome, index) => <button key={`${outcome.statementIndex}-${outcome.resultIndex}`} className={activeOutcome === index ? "active" : ""} onClick={() => setActiveOutcome(index)}>
              {outcome.table ? <Rows3 size={12} /> : <Save size={12} />}{outcome.table ? `结果 ${index + 1}` : `更新 ${outcome.statementIndex}`}{outcome.table && <em>{outcome.table.rows.length}{outcome.table.truncated ? "+" : ""}</em>}
            </button>)}
            {execution && !execution.success && <button className={!selected ? "active error" : "error"} title={executionErrorTitle(execution)} onClick={() => setActiveOutcome(-1)}><AlertTriangle size={14} />错误</button>}
          </div>
          <span className={`result-message ${busy ? "busy" : execution?.success === false ? "error" : "ok"}`} title={message}>{busy ? <LoaderCircle className="spin" size={13} /> : execution?.success === false ? <Ban size={13} /> : <CheckCheck size={13} />}<span>{message}</span></span>
        </div>
        <div className="result-content">
          {!execution && <div className="result-placeholder"><span><TerminalSquare size={28} /></span><strong>准备执行 SQL</strong><p>使用“执行当前”运行光标所在语句，或选择一段 SQL 后执行。</p></div>}
          {execution && activeOutcome === -1 && <QueryErrorPanel execution={execution} />}
          {selected?.table && <DataGrid table={selected.table} onDeleteRow={simpleTable(sql) ? rowIndex => void deleteQueryResultRow(simpleTable(sql)!, selected.table, rowIndex) : undefined} />}
          {selected && !selected.table && <div className="update-result"><CheckCheck size={28} /><strong>语句执行成功</strong><span>影响 {selected.updateCount ?? 0} 行</span></div>}
          {execution && execution.outcomes.length === 0 && execution.success && <div className="update-result"><CheckCheck size={28} /><strong>执行完成</strong><span>数据库未返回结果集或更新计数</span></div>}
        </div>
      </div>

      {dangerous && <ConfirmModal
        title="确认执行危险 SQL"
        danger
        confirmText="仍然执行"
        onCancel={() => setDangerous(null)}
        onConfirm={() => { const current = dangerous; setDangerous(null); void execute(current.mode, true); }}
        message={<><p>检测到可能造成数据丢失或权限变更的语句（如 DROP、TRUNCATE、无 WHERE 的 DELETE/UPDATE、ALTER、GRANT）。执行后可能无法恢复：</p><div className="dangerous-list">{dangerous.statements.slice(0, 5).map((statement, index) => <code key={index}>{statement.replace(/\s+/g, " ").slice(0, 180)}</code>)}</div></>}
      />}
      {confirmAutoCommit && <ConfirmModal title="启用自动提交" message="启用自动提交会提交当前事务。确认继续吗？" confirmText="提交并启用" onCancel={() => setConfirmAutoCommit(false)} onConfirm={() => { setConfirmAutoCommit(false); void applyAutoCommit(true); }} />}
    </section>
  );
}

function executionErrorTitle(execution: ExecutionResult): string {
  if (execution.requestError) return "执行请求失败";
  const failed = execution.failedStatementIndex ?? 0;
  const total = execution.totalStatements ?? 0;
  return failed > 0 && total > 1 ? `第 ${failed} / ${total} 条语句执行失败` : "SQL 执行失败";
}

function QueryErrorPanel({ execution }: { execution: ExecutionResult }) {
  const failed = execution.failedStatementIndex ?? 0;
  const total = execution.totalStatements ?? 0;
  const notes: string[] = [];
  if (failed > 1) notes.push(`前 ${failed - 1} 条语句已执行${execution.autoCommit ? "并已自动提交" : "，处于未提交事务中，可提交或回滚"}`);
  if (failed > 0 && total > failed) notes.push(`后面 ${total - failed} 条语句未执行`);
  const hasCode = Boolean(execution.sqlState) || execution.vendorCode !== 0;
  return <div className="query-error" role="alert">
    <div className="query-error-banner"><AlertTriangle size={18} /><strong>{executionErrorTitle(execution)}</strong></div>
    <pre className="query-error-message">{execution.errorMessage || "SQL 执行失败"}</pre>
    {notes.length > 0 && <p className="query-error-note">{notes.join("；")}。</p>}
    {execution.failedStatement && <div className="query-error-sql"><span>失败语句</span><pre><SqlCode sql={execution.failedStatement} /></pre></div>}
    {hasCode && <p className="query-error-meta">SQLState：{execution.sqlState || "—"}　错误码：{execution.vendorCode}</p>}
  </div>;
}
