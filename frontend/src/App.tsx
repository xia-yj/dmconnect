import { useEffect, useMemo, useState } from "react";
import {
  CheckCircle2, CircleAlert, CircleHelp, Code2, Database, Download, FileCode2, History, Info, LoaderCircle, LockKeyhole, Save,
  LayoutGrid, PlugZap, Plus, RefreshCw, Settings, Table2, Unplug, View, X
} from "lucide-react";
import { asRpcError, errorMessage, rpc } from "./api";
import { connectionSummary, isJdbcDatabase, isNativeDatabase, supportsTableDesigner } from "./database";
import { ConnectionModal } from "./components/ConnectionModal";
import { ConfirmModal, Modal } from "./components/Modal";
import { HistoryModal } from "./components/HistoryModal";
import { ObjectView } from "./components/ObjectView";
import { Sidebar } from "./components/Sidebar";
import { SqlWorkspace } from "./components/SqlWorkspace";
import { supportedTableTypes, TableDesignerModal } from "./components/TableDesignerModal";
import { WelcomePanel } from "./components/WelcomePanel";
import type {
  BootstrapData, ConnectionProfile, DatabaseObject, DatabaseObjectKind, DatabaseType,
  HistoryEntry, ObjectLoadResult, QueryOpenResult, QueryStatus, TableDefinitionDraft, TableDetails, WorkspaceTab,
  PendingTableChange, PreviewFilter, PagedResultTable, TableSessionStatus, UpdateCheckResult, UpdateRelease
} from "./types";

interface PasswordPrompt {
  profile: ConnectionProfile;
  password: string;
  error: string;
  busy: boolean;
}

interface PendingClose {
  tab: Extract<WorkspaceTab, { type: "sql" | "object" }>;
}

interface TableDesignerState {
  profileId: string;
  databaseType: DatabaseType;
  schema: string;
  object?: DatabaseObject;
  details?: TableDetails;
  focusColumnName?: string;
}

interface TabContextMenuState {
  x: number;
  y: number;
  tab: WorkspaceTab;
}

const welcomeTab: WorkspaceTab = { id: "welcome", type: "welcome", title: "概览" };

type StatusTone = "busy" | "error" | "warning" | "ok";

/** 状态文字没有单独的级别字段，按措辞推断，用来给顶栏状态配图标和颜色。 */
function statusTone(text: string): StatusTone {
  if (/^正在/.test(text)) return "busy";
  if (/失败|错误|无法|不能|不支持|找不到/.test(text)) return "error";
  if (/^请先|为空|未保存/.test(text)) return "warning";
  return "ok";
}

function StatusIcon({ tone }: { tone: StatusTone }) {
  if (tone === "busy") return <LoaderCircle className="spin" size={13} />;
  if (tone === "error") return <CircleAlert size={13} />;
  if (tone === "warning") return <Info size={13} />;
  return <CheckCircle2 size={13} />;
}

interface UpdateState {
  result: UpdateCheckResult | null;
  checking: boolean;
  installing: boolean;
  error: string;
}

function UpdateSection({ version, state, onCheck, onInstall, onOpenPage }: { version: string; state: UpdateState; onCheck: () => void; onInstall: () => void; onOpenPage: () => void }) {
  const result = state.result;
  const latest = result?.latest ?? null;
  const size = latest && latest.size > 0 ? `（${(latest.size / 1048576).toFixed(1)} MB）` : "";
  const summary = state.installing ? "正在下载并安装，完成后会自动重启…"
    : state.checking ? "正在检查更新…"
    : state.error ? state.error
    : !result ? "尚未检查更新"
    : !latest ? "还没有发布任何版本"
    : result.available ? `发现新版本 v${latest.version}${size}${result.manual ? `。${result.manual}` : "，安装后会自动重启，请先保存 SQL、提交事务"}`
    : "已是最新版本";
  return <section className="update-section">
    <span><Download size={18} /></span>
    <div>
      <strong>版本 v{version}</strong>
      <small className={state.error ? "error" : undefined}>{summary}</small>
      {result?.available && latest?.notes && <pre className="update-notes">{latest.notes}</pre>}
    </div>
    {result?.available && !result.manual
      ? <button className="button primary compact" disabled={state.installing} onClick={onInstall}>{state.installing ? <LoaderCircle className="spin" size={13} /> : <Download size={13} />}下载并安装</button>
      : result?.available
        ? <button className="button compact" onClick={onOpenPage}>前往下载</button>
        : <button className="button compact" disabled={state.checking} onClick={onCheck}>{state.checking && <LoaderCircle className="spin" size={13} />}检查更新</button>}
  </section>;
}

function TabIcon({ tab }: { tab: WorkspaceTab }) {
  if (tab.type === "welcome") return <LayoutGrid size={13} className="tab-icon" />;
  if (tab.type === "sql") return <Code2 size={13} className="tab-icon sql" />;
  const kind = tab.result.object.kind;
  const Icon = kind === "TABLE" ? Table2 : kind === "VIEW" ? View : FileCode2;
  return <Icon size={13} className={`tab-icon kind-${kind.toLowerCase()}`} />;
}

export default function App() {
  const [data, setData] = useState<BootstrapData | null>(null);
  const [fatal, setFatal] = useState("");
  const [loading, setLoading] = useState(true);
  const [status, setStatus] = useState("正在启动…");
  const [selectedProfileId, setSelectedProfileId] = useState<string | null>(null);
  const [schemasByProfile, setSchemasByProfile] = useState<Record<string, string[]>>({});
  const [objectsByKey, setObjectsByKey] = useState<Record<string, DatabaseObject[]>>({});
  const [loadingKeys, setLoadingKeys] = useState<Set<string>>(new Set());
  const [tabs, setTabs] = useState<WorkspaceTab[]>([welcomeTab]);
  const [activeTabId, setActiveTabId] = useState("welcome");
  const [tabContextMenu, setTabContextMenu] = useState<TabContextMenuState | null>(null);
  const [editingTabId, setEditingTabId] = useState<string | null>(null);
  const [editingTabTitle, setEditingTabTitle] = useState("");
  const [sqlByTabId, setSqlByTabId] = useState<Record<string, string>>({});
  const [connectionModal, setConnectionModal] = useState<ConnectionProfile | "new" | null>(null);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [historyRevision, setHistoryRevision] = useState(0);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [passwordPrompt, setPasswordPrompt] = useState<PasswordPrompt | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<ConnectionProfile | null>(null);
  const [resetConfirm, setResetConfirm] = useState(false);
  const [pendingClose, setPendingClose] = useState<PendingClose | null>(null);
  const [saveNotice, setSaveNotice] = useState("");
  const [tableDesigner, setTableDesigner] = useState<TableDesignerState | null>(null);
  const [sidebarWidth, setSidebarWidth] = useState(() => {
    const saved = Number(localStorage.getItem("dm-connect.sidebar-width"));
    return Number.isFinite(saved) ? Math.max(280, Math.min(420, saved)) : 300;
  });
  const [resizingSidebar, setResizingSidebar] = useState(false);
  const [updateState, setUpdateState] = useState<UpdateState>({ result: null, checking: false, installing: false, error: "" });

  useEffect(() => {
    localStorage.setItem("dm-connect.sidebar-width", String(sidebarWidth));
  }, [sidebarWidth]);

  useEffect(() => {
    if (!resizingSidebar) return;
    const resize = (event: PointerEvent) => {
      setSidebarWidth(Math.max(280, Math.min(440, window.innerWidth - 380, event.clientX)));
    };
    const stop = () => setResizingSidebar(false);
    window.addEventListener("pointermove", resize);
    window.addEventListener("pointerup", stop);
    return () => {
      window.removeEventListener("pointermove", resize);
      window.removeEventListener("pointerup", stop);
    };
  }, [resizingSidebar]);

  async function loadBootstrap() {
    const bootstrap = await rpc<BootstrapData>("app.bootstrap");
    setData(bootstrap);
    setSelectedProfileId(current => current && bootstrap.profiles.some(profile => profile.id === current)
      ? current : bootstrap.profiles[0]?.id ?? null);
    return bootstrap;
  }

  useEffect(() => {
    loadBootstrap().then(() => { setStatus("工作台已就绪"); void checkUpdate(true); }).catch(cause => setFatal(errorMessage(cause))).finally(() => setLoading(false));
  }, []);

  async function checkUpdate(silent = false) {
    setUpdateState(current => ({ ...current, checking: true, error: "" }));
    try {
      const result = await rpc<UpdateCheckResult>("update.check");
      setUpdateState(current => ({ ...current, result, checking: false }));
      if (silent && result.available && result.latest) setStatus(`发现新版本 v${result.latest.version}，可在设置里更新`);
    } catch (cause) {
      // 启动时的静默检查失败（比如没联网）不打扰用户，只在手动检查时提示。
      setUpdateState(current => ({ ...current, checking: false, error: silent ? "" : errorMessage(cause) }));
    }
  }

  async function installUpdate() {
    setUpdateState(current => ({ ...current, installing: true, error: "" }));
    setStatus("正在下载新版本…");
    try {
      const release = await rpc<UpdateRelease>("update.install");
      setStatus(`v${release.version} 已安装，正在重启…`);
    } catch (cause) {
      const message = errorMessage(cause);
      setUpdateState(current => ({ ...current, installing: false, error: message }));
      setStatus(`更新失败：${message}`);
    }
  }

  const selectedProfile = useMemo(() => data?.profiles.find(profile => profile.id === selectedProfileId) ?? null, [data, selectedProfileId]);
  const hasConnectedJdbcProfile = Boolean(data?.profiles.some(profile => profile.connected && isJdbcDatabase(profile.databaseType)));
  const showSqlEntrypoints = !selectedProfile || isJdbcDatabase(selectedProfile.databaseType);

  function selectProfile(profileId: string) {
    setSelectedProfileId(profileId);
    const profile = data?.profiles.find(item => item.id === profileId);
    if (profile?.connected && isNativeDatabase(profile.databaseType)) setActiveTabId("welcome");
  }

  async function connect(profile: ConnectionProfile, password = "") {
    setSelectedProfileId(profile.id);
    setStatus(`正在连接 ${profile.name}…`);
    try {
      const result = await rpc<{ profile: ConnectionProfile; schemas: string[] }>("connection.connect", { profileId: profile.id, password });
      setSchemasByProfile(value => ({ ...value, [profile.id]: result.schemas }));
      await loadBootstrap();
      if (isNativeDatabase(profile.databaseType)) setActiveTabId("welcome");
      setPasswordPrompt(null);
      setStatus(`已连接 ${profile.name} · ${result.schemas.length} 个模式`);
    } catch (cause) {
      const error = asRpcError(cause);
      if (error.code === "PASSWORD_REQUIRED") {
        setPasswordPrompt({ profile, password: "", error: "", busy: false });
      } else {
        setPasswordPrompt(current => current?.profile.id === profile.id ? { ...current, busy: false, error: error.message } : current);
        setStatus(`连接失败：${error.message}`);
      }
    }
  }

  async function disconnect(profile: ConnectionProfile) {
    await rpc("connection.disconnect", { profileId: profile.id });
    setSchemasByProfile(value => { const next = { ...value }; delete next[profile.id]; return next; });
    setObjectsByKey(value => Object.fromEntries(Object.entries(value).filter(([key]) => !key.startsWith(`${profile.id}:`))));
    setTabs(value => value.filter(tab => tab.type === "welcome" || tab.profileId !== profile.id));
    setActiveTabId("welcome");
    await loadBootstrap();
    setStatus(`已断开 ${profile.name}`);
  }

  async function refreshSchemas(profile: ConnectionProfile) {
    setStatus(`正在刷新 ${profile.name}…`);
    try {
      const schemas = await rpc<string[]>("connection.schemas", { profileId: profile.id });
      setSchemasByProfile(value => ({ ...value, [profile.id]: schemas }));
      setObjectsByKey(value => Object.fromEntries(Object.entries(value).filter(([key]) => !key.startsWith(`${profile.id}:`))));
      setStatus(`对象树已刷新 · ${schemas.length} 个模式`);
    } catch (cause) {
      setStatus(`刷新失败：${errorMessage(cause)}`);
    }
  }

  async function loadObjects(profileId: string, schema: string, kind: DatabaseObjectKind) {
    const key = `${profileId}:${schema}:${kind}`;
    setLoadingKeys(value => new Set(value).add(key));
    try {
      const objects = await rpc<DatabaseObject[]>("objects.list", { profileId, schema, kind });
      setObjectsByKey(value => ({ ...value, [key]: objects }));
    } catch (cause) {
      setStatus(`加载对象失败：${errorMessage(cause)}`);
      setObjectsByKey(value => ({ ...value, [key]: [] }));
    } finally {
      setLoadingKeys(value => { const next = new Set(value); next.delete(key); return next; });
    }
  }

  async function reloadTable(profileId: string, object: DatabaseObject) {
    const result = await rpc<ObjectLoadResult>("object.load", { profileId, ...object });
    const id = `object:${profileId}:${object.schema}:${object.kind}:${object.name}`;
    setTabs(value => value.map(tab => tab.id === id && tab.type === "object" ? { ...tab, result } : tab));
  }

  async function editTable(profileId: string, object: DatabaseObject, focusColumnName?: string) {
    setStatus(`正在读取 ${object.schema}.${object.name} 的表结构…`);
    try {
      const profile = data?.profiles.find(item => item.id === profileId);
      if (!profile) throw new Error("找不到数据库连接配置");
      if (!supportsTableDesigner(profile.databaseType)) throw new Error("当前数据库请通过 SQL 工作台修改表结构");
      const result = await rpc<ObjectLoadResult>("object.load", { profileId, ...object });
      if (!result.details) throw new Error(result.detailsError || "未能读取表结构");
      const unsafe = result.details.columns.find(column => column.safelyEditable === false);
      if (unsafe) throw new Error(`字段“${unsafe.name}”不能安全地使用表设计器编辑：${unsafe.editWarning || "包含图形化 DDL 暂无法完整保留的属性"}，请通过 SQL 工作台处理`);
      const supportedTypes = supportedTableTypes(profile.databaseType);
      const unsupported = result.details.columns.find(column => !supportedTypes.has(column.typeName.toUpperCase()));
      if (unsupported) throw new Error(`字段“${unsupported.name}”使用 ${unsupported.typeName} 类型，当前达梦表设计器尚不支持，请通过 SQL 工作台编辑`);
      setTableDesigner({ profileId, databaseType: profile.databaseType, schema: object.schema, object, details: result.details, focusColumnName });
      setStatus("表结构已加载");
    } catch (cause) {
      setStatus(`读取表结构失败：${errorMessage(cause)}`);
    }
  }

  async function getLongRowStatus(profileId: string, object: DatabaseObject): Promise<boolean> {
    const result = await rpc<{ enabled: boolean }>("table.longRowStatus", { profileId, schema: object.schema, name: object.name });
    return result.enabled;
  }

  async function setLongRow(profileId: string, object: DatabaseObject, enabled: boolean) {
    setStatus(`${enabled ? "正在启用" : "正在关闭"} ${object.schema}.${object.name} 的超长记录…`);
    try {
      await rpc("table.setLongRow", { profileId, schema: object.schema, name: object.name, enabled });
      await reloadTable(profileId, object);
      setStatus(`${object.schema}.${object.name} 已${enabled ? "启用" : "关闭"}超长记录`);
    } catch (cause) {
      setStatus(`${enabled ? "启用" : "关闭"}超长记录失败：${errorMessage(cause)}`);
    }
  }

  async function createTable(profileId: string, definition: TableDefinitionDraft) {
    await rpc("table.create", { profileId, ...definition });
    const object: DatabaseObject = { schema: definition.schema, name: definition.name, kind: "TABLE", remarks: "" };
    await loadObjects(profileId, definition.schema, "TABLE");
    setTableDesigner(null);
    await openObject(profileId, object);
    setStatus(`已创建表 ${definition.schema}.${definition.name}`);
  }

  async function alterTable(profileId: string, object: DatabaseObject, original: TableDefinitionDraft, target: TableDefinitionDraft) {
    await rpc("table.alter", { profileId, original, target });
    await loadObjects(profileId, object.schema, "TABLE");
    await reloadTable(profileId, object);
    setTableDesigner(null);
    setStatus(`已更新表 ${object.schema}.${object.name}`);
  }

  async function openObject(profileId: string, object: DatabaseObject) {
    const id = `object:${profileId}:${object.schema}:${object.kind}:${object.name}`;
    if (tabs.some(tab => tab.id === id)) { setActiveTabId(id); return; }
    setStatus(`正在加载 ${object.schema}.${object.name}…`);
    try {
      const result = await rpc<ObjectLoadResult>("object.load", { profileId, ...object });
      let tableSession: TableSessionStatus | undefined;
      if (object.kind === "TABLE") {
        try {
          tableSession = await rpc<TableSessionStatus>("table.open", { profileId, ...object });
        } catch (cause) {
          setStatus(`表格会话创建失败，当前以只读方式打开：${errorMessage(cause)}`);
        }
      }
      const tab: WorkspaceTab = { id, type: "object", title: object.name, profileId, result, tableSession };
      setTabs(value => [...value, tab]);
      setActiveTabId(id);
      setStatus(`${object.kind === "TABLE" ? "表数据预览" : "对象详情"}已加载`);
    } catch (cause) {
      setStatus(`加载对象失败：${errorMessage(cause)}`);
    }
  }

  async function loadObjectPreview(profileId: string, object: DatabaseObject, page: number, filter: PreviewFilter, tableSession?: TableSessionStatus): Promise<PagedResultTable> {
    const method = tableSession ? "table.preview" : "object.preview";
    return rpc<PagedResultTable>(method, { ...(tableSession ? { sessionId: tableSession.sessionId } : { profileId, ...object }), page, pageSize: 100, ...(filter ? { filters: filter } : {}) });
  }

  async function saveObjectChanges(profileId: string, object: DatabaseObject, changes: PendingTableChange[], tableSession?: TableSessionStatus): Promise<TableSessionStatus | undefined> {
    if (tableSession) {
      const result = await rpc<{ affected: number; status: TableSessionStatus }>("table.saveChanges", { sessionId: tableSession.sessionId, changes });
      setStatus(`已保存 ${result.affected} 项修改`);
      setSaveNotice(`已保存 ${result.affected} 项修改`);
      window.setTimeout(() => setSaveNotice(""), 2400);
      return result.status;
    }
    const updates = changes.filter((change): change is Extract<PendingTableChange, { type: "UPDATE" }> => change.type === "UPDATE");
    for (const change of changes) {
      if (change.type === "DELETE") await deleteObjectRow(profileId, object, change.keyValues);
      else if (change.type === "UPDATE") await rpc("object.updateCell", { profileId, ...object, column: change.column, value: change.value, keyValues: change.keyValues });
    }
    if (updates.length > 0) {
      setStatus(`已保存 ${updates.length} 项修改`);
      setSaveNotice(`已保存 ${updates.length} 项修改`);
      window.setTimeout(() => setSaveNotice(""), 2400);
    }
    return undefined;
  }

  function updateTableSession(tabId: string, status: TableSessionStatus) {
    setTabs(value => value.map(tab => tab.id === tabId && tab.type === "object" ? { ...tab, tableSession: status } : tab));
  }

  function updateTableDirty(tabId: string, hasLocalChanges: boolean) {
    setTabs(value => {
      const current = value.find(tab => tab.id === tabId);
      if (!current || current.type !== "object" || current.hasLocalChanges === hasLocalChanges) return value;
      return value.map(tab => tab.id === tabId && tab.type === "object" ? { ...tab, hasLocalChanges } : tab);
    });
  }

  async function tableSessionAction(tab: Extract<WorkspaceTab, { type: "object" }>, action: "commit" | "rollback" | "autoCommit", value?: boolean): Promise<TableSessionStatus | undefined> {
    if (!tab.tableSession) return undefined;
    const method = action === "commit" ? "table.commit" : action === "rollback" ? "table.rollback" : "table.autoCommit";
    return rpc<TableSessionStatus>(method, { sessionId: tab.tableSession.sessionId, ...(action === "autoCommit" ? { autoCommit: value } : {}) });
  }

  async function deleteObjectRow(profileId: string, object: DatabaseObject, keyValues: Record<string, unknown>) {
    await rpc("object.deleteRow", { profileId, ...object, keyValues });
    setStatus("已删除 1 行数据");
    setSaveNotice("已删除 1 行数据");
    window.setTimeout(() => setSaveNotice(""), 2400);
  }

  async function exportTableInsert(profileId: string, object: DatabaseObject, scope: "CURRENT_PAGE" | "ALL", page: number, filter: { column: string; operator: "=" | "LIKE"; value: string }[] | null) {
    const path = await window.dmConnect.saveSql();
    if (!path) return;
    const result = await rpc<{ rows: number }>("table.exportInsert", { profileId, ...object, path, scope, page, pageSize: 100, ...(filter ? { filters: filter } : {}) });
    setStatus(`已导出 ${result.rows} 条 INSERT 语句`);
  }
  async function exportTableCsv(profileId: string, object: DatabaseObject, scope: "CURRENT_PAGE" | "ALL", page: number, filter: { column: string; operator: "=" | "LIKE"; value: string }[] | null) {
    const path = await window.dmConnect.saveCsv(`${object.name}.csv`);
    if (!path) return;
    const result = await rpc<{ rows: number }>("table.exportCsv", { profileId, ...object, path, scope, page, pageSize: 100, ...(filter ? { filters: filter } : {}) });
    setStatus(`已导出 ${result.rows} 行 CSV`);
  }

  async function newSql(profileId?: string, initialSql = "") {
    const requestedProfile = profileId ? data?.profiles.find(item => item.id === profileId) : undefined;
    const selectedJdbcProfile = !profileId && selectedProfile?.connected && isJdbcDatabase(selectedProfile.databaseType) ? selectedProfile : undefined;
    const profile = requestedProfile ?? selectedJdbcProfile
      ?? data?.profiles.find(item => item.connected && isJdbcDatabase(item.databaseType));
    if (!profile?.connected) { setStatus("请先连接数据库，再打开 SQL 工作台"); return; }
    if (isNativeDatabase(profile.databaseType)) { setStatus(`${profile.name} 使用原生工作台，不支持 SQL 会话`); return; }
    setStatus(`正在为 ${profile.name} 创建独立 SQL 会话…`);
    try {
      const opened = await rpc<QueryOpenResult>("query.open", { profileId: profile.id });
      const id = `sql:${opened.sessionId}`;
      setSqlByTabId(value => ({ ...value, [id]: initialSql }));
      setTabs(value => [...value, { id, type: "sql", title: `SQL · ${profile.name}`, profileId: profile.id, profileName: profile.name, databaseType: profile.databaseType, sessionId: opened.sessionId, initialSql }]);
      setActiveTabId(id);
      setStatus(`SQL 会话已创建 · ${profile.name}`);
    } catch (cause) {
      setStatus(`创建 SQL 会话失败：${errorMessage(cause)}`);
    }
  }

  async function closeTab(tab: WorkspaceTab) {
    if (tab.type === "welcome") return;
    if (tab.type === "object" && tab.hasLocalChanges
      && !window.confirm("当前表格有未保存的新增、修改或删除草稿。确认放弃这些草稿并关闭标签吗？")) return;
    if (tab.type === "sql") {
      try {
        const query = await rpc<QueryStatus>("query.status", { sessionId: tab.sessionId });
        if (query.pendingTransaction) { setPendingClose({ tab }); return; }
        await rpc("query.close", { sessionId: tab.sessionId });
      } catch (cause) {
        if (asRpcError(cause).code !== "SESSION_NOT_FOUND") setStatus(errorMessage(cause));
      }
    }
    if (tab.type === "object" && tab.tableSession) {
      if (tab.tableSession.pendingTransaction) { setPendingClose({ tab }); return; }
      try { await rpc("table.close", { sessionId: tab.tableSession.sessionId }); }
      catch (cause) { if (asRpcError(cause).code !== "SESSION_NOT_FOUND") setStatus(errorMessage(cause)); }
    }
    removeTab(tab.id);
  }

  function removeTab(tabId: string) {
    setTabs(value => value.filter(tab => tab.id !== tabId));
    setSqlByTabId(value => {
      if (!(tabId in value)) return value;
      const next = { ...value };
      delete next[tabId];
      return next;
    });
    if (activeTabId === tabId) setActiveTabId("welcome");
  }

  async function saveSqlTab(tab: Extract<WorkspaceTab, { type: "sql" }>) {
    const content = sqlByTabId[tab.id] ?? tab.initialSql ?? "";
    if (!content.trim()) {
      setStatus("当前 SQL 为空，暂时无法保存");
      return;
    }
    try {
      const path = await window.dmConnect.saveLocalSql(tab.title, content);
      if (path) setStatus(`SQL 已保存：${path}`);
    } catch (cause) {
      setStatus(`保存 SQL 失败：${errorMessage(cause)}`);
    }
  }

  function beginTabRename(tab: WorkspaceTab) {
    if (tab.type === "welcome") return;
    setEditingTabId(tab.id);
    setEditingTabTitle(tab.title);
  }

  function finishTabRename(tabId: string) {
    const title = editingTabTitle.trim();
    if (title) setTabs(value => value.map(tab => tab.id === tabId ? { ...tab, title } : tab));
    setEditingTabId(null);
  }

  function closeTabs(targetTabs: WorkspaceTab[]) {
    setTabContextMenu(null);
    void Promise.all(targetTabs.filter(tab => tab.type !== "welcome").map(tab => closeTab(tab)));
  }

  async function closePending(action: "COMMIT" | "ROLLBACK") {
    if (!pendingClose) return;
    const { tab } = pendingClose;
    setPendingClose(null);
    try {
      if (tab.type === "sql") await rpc("query.close", { sessionId: tab.sessionId, transactionAction: action });
      else if (tab.tableSession) await rpc("table.close", { sessionId: tab.tableSession.sessionId, transactionAction: action });
      removeTab(tab.id);
    } catch (cause) {
      setStatus(`关闭 SQL 标签失败：${errorMessage(cause)}`);
    }
  }

  async function copyProfile(profile: ConnectionProfile) {
    await rpc("profile.copy", { profileId: profile.id });
    await loadBootstrap();
    setStatus(`已复制连接 ${profile.name}`);
  }

  async function deleteProfile() {
    if (!deleteTarget) return;
    const profile = deleteTarget;
    setDeleteTarget(null);
    await rpc("profile.delete", { profileId: profile.id });
    await loadBootstrap();
    setStatus(`已删除连接 ${profile.name}`);
  }

  async function resetLocalData() {
    setResetConfirm(false);
    setSettingsOpen(false);
    await rpc("storage.reset");
    setTabs([welcomeTab]);
    setActiveTabId("welcome");
    setSchemasByProfile({});
    setObjectsByKey({});
    await loadBootstrap();
    setStatus("已清除保存的数据库密码和 SQL 历史");
  }

  async function openHistory(entry: HistoryEntry) {
    setHistoryOpen(false);
    const profile = data?.profiles.find(item => item.id === entry.profileId);
    if (!profile?.connected) { setStatus(`请先连接 ${entry.profileName}，再恢复这条 SQL 历史`); return; }
    await newSql(entry.profileId, entry.sql);
  }

  if (loading) return <div className="boot-screen"><span className="app-logo large"><Database size={24} /></span><strong>达梦连接工具</strong><span className="boot-status"><LoaderCircle className="spin" size={13} />{status}</span></div>;
  if (fatal || !data) return <div className="boot-screen failed"><span className="boot-failed-icon"><CircleHelp size={26} /></span><strong>应用启动失败</strong><span>{fatal || "无法读取后端状态"}</span><button className="button primary" onClick={() => location.reload()}>重新加载</button></div>;
  const tone = statusTone(status);

  return (
    <div className={`app-shell${resizingSidebar ? " sidebar-resizing" : ""}`}>
      <Sidebar
        width={sidebarWidth}
        profiles={data.profiles}
        selectedProfileId={selectedProfileId}
        schemasByProfile={schemasByProfile}
        objectsByKey={objectsByKey}
        loadingKeys={loadingKeys}
        onSelectProfile={selectProfile}
        onNewConnection={() => setConnectionModal("new")}
        onNewSql={profileId => void newSql(profileId)}
        onEditConnection={setConnectionModal}
        onCopyConnection={profile => void copyProfile(profile)}
        onDeleteConnection={setDeleteTarget}
        onConnect={connect}
        onDisconnect={disconnect}
        onRefresh={refreshSchemas}
        onLoadObjects={loadObjects}
        onOpenObject={openObject}
        onNewTable={(profileId, schema) => {
          const profile = data.profiles.find(item => item.id === profileId);
          if (profile && supportsTableDesigner(profile.databaseType)) setTableDesigner({ profileId, databaseType: profile.databaseType, schema });
        }}
        onEditTable={(profileId, object) => void editTable(profileId, object)}
        onGetLongRowStatus={getLongRowStatus}
        onSetLongRow={(profileId, object, enabled) => void setLongRow(profileId, object, enabled)}
      />
      <div className="sidebar-resizer" role="separator" aria-orientation="vertical" aria-label="调整数据库资源栏宽度" onPointerDown={event => { event.preventDefault(); setResizingSidebar(true); }} />
      <main className="workspace-shell">
        <header className="workspace-toolbar">
          <div className="toolbar-context">
            <span className={`connection-dot${selectedProfile?.connected ? " online" : ""}`} />
            <strong>{selectedProfile?.name ?? "达梦连接工具"}</strong>
            <small className={selectedProfile ? "address-chip" : undefined}>{selectedProfile ? connectionSummary(selectedProfile) : "选择或创建数据库连接"}</small>
          </div>
          <span className={`app-status ${tone}`} title={status}><StatusIcon tone={tone} /><span>{status}</span></span>
          <div className="workspace-actions">
            {selectedProfile && !selectedProfile.connected && <button className="button primary compact" onClick={() => connect(selectedProfile)}><PlugZap size={13} />连接</button>}
            {selectedProfile?.connected && <button className="button ghost compact" onClick={() => disconnect(selectedProfile)}><Unplug size={13} />断开</button>}
            {showSqlEntrypoints && <button className={`button compact${selectedProfile?.connected ? " primary" : ""}`} onClick={() => newSql()} disabled={!hasConnectedJdbcProfile}><Code2 size={13} />新建 SQL</button>}
            <span className="toolbar-divider" />
            <button className="icon-button toolbar-icon" onClick={() => selectedProfile?.connected && refreshSchemas(selectedProfile)} disabled={!selectedProfile?.connected} title="刷新对象"><RefreshCw size={14} /></button>
            <button className="icon-button toolbar-icon" onClick={() => setHistoryOpen(true)} title="SQL 历史"><History size={14} /></button>
            <button className="icon-button toolbar-icon" onClick={() => setSettingsOpen(true)} title={updateState.result?.available ? `设置 · 发现新版本 v${updateState.result.latest?.version}` : "设置"}><Settings size={14} />{updateState.result?.available && <i className="update-dot" />}</button>
          </div>
        </header>

        <div className="workspace-tabbar" onMouseDown={() => tabContextMenu && setTabContextMenu(null)}>
          <div className="workspace-tabs">{tabs.map(tab => <button key={tab.id} className={activeTabId === tab.id ? "active" : ""} onClick={() => setActiveTabId(tab.id)} onContextMenu={event => { event.preventDefault(); event.stopPropagation(); setTabContextMenu({ tab, x: event.clientX, y: event.clientY }); }}>
            <TabIcon tab={tab} />
            {editingTabId === tab.id ? <input className="workspace-tab-rename" value={editingTabTitle} autoFocus onChange={event => setEditingTabTitle(event.target.value)} onBlur={() => finishTabRename(tab.id)} onKeyDown={event => { if (event.key === "Enter") finishTabRename(tab.id); if (event.key === "Escape") setEditingTabId(null); }} onClick={event => event.stopPropagation()} /> : <span title={tab.title}>{tab.title}</span>}
            {tab.type !== "welcome" && <i role="button" aria-label={`关闭 ${tab.title}`} onClick={event => { event.stopPropagation(); void closeTab(tab); }}><X size={12} /></i>}
          </button>)}</div>
          {showSqlEntrypoints && <button className="new-tab-button" onClick={() => newSql()} disabled={!hasConnectedJdbcProfile} title="新建 SQL 标签"><Plus size={15} /></button>}
          {tabContextMenu && <div className="tab-context-menu" style={{ left: tabContextMenu.x, top: tabContextMenu.y }} onMouseDown={event => event.stopPropagation()}>
            {tabContextMenu.tab.type === "sql" && <button onClick={() => { const tab = tabContextMenu.tab; setTabContextMenu(null); if (tab.type === "sql") void saveSqlTab(tab); }}><Save size={14} />保存 SQL</button>}
            {tabContextMenu.tab.type !== "welcome" && <button onClick={() => { const tab = tabContextMenu.tab; setTabContextMenu(null); beginTabRename(tab); }}>重命名</button>}
            <button onClick={() => closeTabs([tabContextMenu.tab])} disabled={tabContextMenu.tab.type === "welcome"}>关闭</button>
            <button onClick={() => closeTabs(tabs.filter(tab => tab.id !== tabContextMenu.tab.id && tab.type !== "welcome"))} disabled={tabs.filter(tab => tab.type !== "welcome" && tab.id !== tabContextMenu.tab.id).length === 0}>关闭其他</button>
            <button onClick={() => closeTabs(tabs.slice(tabs.findIndex(tab => tab.id === tabContextMenu.tab.id) + 1))} disabled={tabs.slice(tabs.findIndex(tab => tab.id === tabContextMenu.tab.id) + 1).every(tab => tab.type === "welcome")}>关闭右侧</button>
          </div>}
        </div>

        <div className="workspace-content">
          {tabs.map(tab => <div key={tab.id} className={`workspace-panel${activeTabId === tab.id ? " active" : ""}`}>
            {tab.type === "welcome" && <WelcomePanel data={data} selectedProfileId={selectedProfileId} showSqlAction={showSqlEntrypoints} onSelectProfile={selectProfile} onConnect={profile => void connect(profile)} onNewConnection={() => setConnectionModal("new")} onNewSql={profileId => void newSql(profileId)} onShowHistory={() => setHistoryOpen(true)} onOpenHistory={entry => void openHistory(entry)} historyRevision={historyRevision} />}
            {tab.type === "object" && <ObjectView result={tab.result} tableSession={tab.tableSession} onDirtyChange={dirty => updateTableDirty(tab.id, dirty)} onTableSessionStatus={statusValue => updateTableSession(tab.id, statusValue)} onLoadPreview={(page, filter) => loadObjectPreview(tab.profileId, tab.result.object, page, filter, tab.tableSession)} onSaveChanges={changes => saveObjectChanges(tab.profileId, tab.result.object, changes, tab.tableSession)} onCommitTable={async () => { const next = await tableSessionAction(tab, "commit"); if (next) updateTableSession(tab.id, next); return next; }} onRollbackTable={async () => { const next = await tableSessionAction(tab, "rollback"); if (next) updateTableSession(tab.id, next); return next; }} onAutoCommitTable={async autoCommit => { const next = await tableSessionAction(tab, "autoCommit", autoCommit); if (next) updateTableSession(tab.id, next); return next; }} onDeleteRow={keyValues => deleteObjectRow(tab.profileId, tab.result.object, keyValues)} onEditTable={supportsTableDesigner(data.profiles.find(item => item.id === tab.profileId)?.databaseType ?? "dm") ? columnName => void editTable(tab.profileId, tab.result.object, columnName) : undefined} onExportInsert={(scope, page, filter) => exportTableInsert(tab.profileId, tab.result.object, scope, page, filter)} onExportCsv={(scope, page, filter) => exportTableCsv(tab.profileId, tab.result.object, scope, page, filter)} />}
            {tab.type === "sql" && activeTabId === tab.id && <SqlWorkspace sessionId={tab.sessionId} profileName={tab.profileName} profileId={tab.profileId} databaseType={tab.databaseType} schemas={schemasByProfile[tab.profileId] ?? []} tableSuggestions={Object.entries(objectsByKey).filter(([key]) => key.startsWith(`${tab.profileId}:`) && key.endsWith(":TABLE")).flatMap(([, objects]) => objects)} initialSql={sqlByTabId[tab.id] ?? tab.initialSql} onSqlChange={sql => setSqlByTabId(value => ({ ...value, [tab.id]: sql }))} onHistoryChanged={() => setHistoryRevision(value => value + 1)} />}
          </div>)}
        </div>
      </main>

      {saveNotice && <div className="save-notice" role="status"><CheckCircle2 size={18} /><span>{saveNotice}</span></div>}

      {connectionModal && <ConnectionModal
        key={connectionModal === "new" ? "new" : connectionModal.id}
        profile={connectionModal === "new" ? undefined : connectionModal}
        onClose={() => setConnectionModal(null)}
        onSaved={() => { setConnectionModal(null); void loadBootstrap(); setStatus("连接配置已保存"); }}
      />}
      {tableDesigner && <TableDesignerModal
        databaseType={tableDesigner.databaseType}
        object={tableDesigner.object}
        details={tableDesigner.details}
        schema={tableDesigner.schema}
        focusColumnName={tableDesigner.focusColumnName}
        onClose={() => setTableDesigner(null)}
        onCreate={definition => createTable(tableDesigner.profileId, definition)}
        onAlter={(original, target) => alterTable(tableDesigner.profileId, tableDesigner.object!, original, target)}
      />}
      {historyOpen && <HistoryModal onClose={() => setHistoryOpen(false)} onOpen={entry => void openHistory(entry)} onHistoryChanged={() => setHistoryRevision(value => value + 1)} />}
      {passwordPrompt && <Modal title={`连接到 ${passwordPrompt.profile.name}`} description={connectionSummary(passwordPrompt.profile)} onClose={() => setPasswordPrompt(null)} footer={<><button className="button secondary" onClick={() => setPasswordPrompt(null)}>取消</button><button className="button primary" disabled={passwordPrompt.busy || !passwordPrompt.password} onClick={() => { setPasswordPrompt({ ...passwordPrompt, busy: true, error: "" }); void connect(passwordPrompt.profile, passwordPrompt.password); }}>{passwordPrompt.busy && <LoaderCircle className="spin" size={15} />}连接</button></>}>
        <label className="field-label">数据库密码<input autoFocus className="field-input" type="password" value={passwordPrompt.password} onChange={event => setPasswordPrompt({ ...passwordPrompt, password: event.target.value })} onKeyDown={event => { if (event.key === "Enter" && passwordPrompt.password) { setPasswordPrompt({ ...passwordPrompt, busy: true, error: "" }); void connect(passwordPrompt.profile, passwordPrompt.password); } }} /></label>{passwordPrompt.error && <div className="form-error">{passwordPrompt.error}</div>}
      </Modal>}
      {settingsOpen && <Modal title="达梦连接工具设置" description={`桌面客户端 ${data.version}`} onClose={() => setSettingsOpen(false)} footer={<button className="button primary" onClick={() => setSettingsOpen(false)}>完成</button>}>
        <div className="settings-list"><UpdateSection version={data.version} state={updateState} onCheck={() => void checkUpdate()} onInstall={() => void installUpdate()} onOpenPage={() => void rpc("update.openPage")} /><section><span><LockKeyhole size={18} /></span><div><strong>本地数据</strong><small>连接配置和 SQL 历史保存在本机数据目录，密码保存在系统钥匙串（macOS 钥匙串 / Windows 凭据管理器）</small></div><button className="button danger-text compact" onClick={() => setResetConfirm(true)}>清除</button></section></div>
      </Modal>}
      {deleteTarget && <ConfirmModal title="删除数据库连接" message={`确认删除“${deleteTarget.name}”吗？保存的密码也会一并删除。`} confirmText="删除连接" danger onCancel={() => setDeleteTarget(null)} onConfirm={() => void deleteProfile()} />}
      {resetConfirm && <ConfirmModal title="清除本地数据" message="这会删除所有已保存的数据库密码和 SQL 历史，但保留连接配置。" confirmText="确认清除" danger onCancel={() => setResetConfirm(false)} onConfirm={() => void resetLocalData()} />}
      {pendingClose && <Modal title="存在未提交事务" description={pendingClose.tab.title} onClose={() => setPendingClose(null)} footer={<><button className="button secondary" onClick={() => setPendingClose(null)}>取消</button><button className="button secondary" onClick={() => closePending("ROLLBACK")}>回滚并关闭</button><button className="button primary" onClick={() => closePending("COMMIT")}>提交并关闭</button></>}><p className="confirm-message">此 SQL 标签存在未提交事务，请先选择提交或回滚。</p></Modal>}
    </div>
  );
}
