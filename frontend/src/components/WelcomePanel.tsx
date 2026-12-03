import { useEffect, useState } from "react";
import { CheckCircle2, ChevronRight, Clock3, Code2, Database, History, KeyRound, LoaderCircle, LockKeyhole, PlugZap, Plus, ShieldCheck, XCircle } from "lucide-react";
import { errorMessage, rpc } from "../api";
import { connectionSummary, isJdbcDatabase } from "../database";
import type { BootstrapData, ConnectionProfile, HistoryEntry } from "../types";
import { SqlCode } from "./SqlHighlight";

interface WelcomePanelProps {
  data: BootstrapData;
  selectedProfileId: string | null;
  showSqlAction?: boolean;
  onSelectProfile: (profileId: string) => void;
  onConnect: (profile: ConnectionProfile) => void;
  onNewConnection: () => void;
  onNewSql: (profileId?: string) => void;
  onShowHistory: () => void;
  onOpenHistory: (entry: HistoryEntry) => void;
  historyRevision: number;
}

/** 最近的记录显示“今天 / 昨天 + 时间”，更早的显示日期。 */
export function formatWhen(value: string, now = new Date()): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  const time = date.toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  if (date.getTime() >= today) return `今天 ${time}`;
  if (date.getTime() >= today - 86_400_000) return `昨天 ${time}`;
  const day = `${date.getMonth() + 1}月${date.getDate()}日`;
  return `${date.getFullYear() === now.getFullYear() ? day : `${date.getFullYear()}年${day}`} ${time}`;
}

export function WelcomePanel({ data, selectedProfileId, showSqlAction = true, onSelectProfile, onConnect, onNewConnection, onNewSql, onShowHistory, onOpenHistory, historyRevision }: WelcomePanelProps) {
  const connected = data.profiles.filter(profile => profile.connected);
  const hasConnectedJdbc = connected.some(profile => isJdbcDatabase(profile.databaseType));
  const [history, setHistory] = useState<HistoryEntry[]>([]);
  const [historyTotals, setHistoryTotals] = useState({ total: 0, failed: 0 });
  const [historyBusy, setHistoryBusy] = useState(true);
  const [historyError, setHistoryError] = useState("");

  useEffect(() => {
    let active = true;
    async function loadHistory() {
      try {
        const items = await rpc<HistoryEntry[]>("history.list");
        if (!active) return;
        setHistory(items.slice(0, 6));
        setHistoryTotals({ total: items.length, failed: items.filter(item => !item.success).length });
        setHistoryError("");
      } catch (cause) {
        if (active) setHistoryError(errorMessage(cause));
      } finally {
        if (active) setHistoryBusy(false);
      }
    }
    void loadHistory();
    window.addEventListener("focus", loadHistory);
    return () => { active = false; window.removeEventListener("focus", loadHistory); };
  }, [historyRevision]);

  function profileAction(profile: ConnectionProfile) {
    if (!profile.connected) return <button className="button compact primary" onClick={event => { event.stopPropagation(); onConnect(profile); }}><PlugZap size={13} />连接</button>;
    if (isJdbcDatabase(profile.databaseType)) return <button className="button compact" onClick={event => { event.stopPropagation(); onNewSql(profile.id); }}><Code2 size={13} />新建 SQL</button>;
    return <button className="button compact" onClick={event => { event.stopPropagation(); onSelectProfile(profile.id); }}>打开</button>;
  }

  return (
    <section className="overview">
      <div className="overview-inner">
        <header className="overview-hero">
          <span className="app-logo large"><Database size={24} /></span>
          <div className="overview-title">
            <h1>达梦连接工具</h1>
            <p>轻量的达梦数据库桌面客户端 · 版本 {data.version}</p>
          </div>
          <div className="overview-actions">
            {showSqlAction && <button className="button" onClick={() => onNewSql()} disabled={!hasConnectedJdbc}><Code2 size={14} />新建 SQL</button>}
            <button className="button primary" onClick={onNewConnection}><Plus size={14} />新建连接</button>
          </div>
        </header>

        <div className="overview-stats">
          <div className="stat-tile"><span className="stat-icon accent"><Database size={17} /></span><div><strong>{data.profiles.length}</strong><small>已保存的连接</small></div></div>
          <div className="stat-tile"><span className="stat-icon success"><PlugZap size={17} /></span><div><strong>{connected.length}</strong><small>当前在线</small></div></div>
          <div className="stat-tile"><span className="stat-icon violet"><History size={17} /></span><div><strong>{historyBusy ? "—" : historyTotals.total}</strong><small>{historyTotals.failed > 0 ? `SQL 历史 · ${historyTotals.failed} 条失败` : "SQL 历史"}</small></div></div>
          <div className="stat-tile"><span className="stat-icon neutral"><ShieldCheck size={17} /></span><div><strong>本机保存</strong><small>密码存放在系统钥匙串</small></div></div>
        </div>

        <section className="overview-section">
          <header><h2>数据库连接</h2><span className="count-badge">{data.profiles.length}</span></header>
          {data.profiles.length === 0
            ? <div className="overview-empty"><span className="empty-icon"><Database size={22} /></span><strong>还没有数据库连接</strong><span>创建连接后，可以在左侧浏览库表对象</span><button className="button primary compact" onClick={onNewConnection}><Plus size={13} />新建连接</button></div>
            : <div className="connection-cards">
              {data.profiles.map(profile => <article key={profile.id} className={`connection-card${profile.id === selectedProfileId ? " selected" : ""}${profile.connected ? " online" : ""}`} onClick={() => onSelectProfile(profile.id)} onDoubleClick={() => { if (!profile.connected) onConnect(profile); }}>
                <div className="connection-card-head">
                  <span className="connection-avatar"><Database size={16} /></span>
                  <strong title={profile.name}>{profile.name}</strong>
                  <span className={`status-badge${profile.connected ? " online" : ""}`}>{profile.connected ? "已连接" : "未连接"}</span>
                </div>
                <code className="connection-card-address" title={connectionSummary(profile)}>{connectionSummary(profile)}</code>
                <footer className="connection-card-foot">
                  <span className="connection-card-meta">{profile.rememberPassword ? <><KeyRound size={12} />已记住密码</> : <><LockKeyhole size={12} />每次输入密码</>}</span>
                  {profileAction(profile)}
                </footer>
              </article>)}
            </div>}
        </section>

        <section className="overview-section">
          <header><h2>最近执行的 SQL</h2><button className="button text" onClick={onShowHistory}><History size={14} />查看全部</button></header>
          <div className="recent-sql-list">
            {historyBusy && <div className="recent-sql-empty"><LoaderCircle className="spin" size={15} />正在读取 SQL 历史…</div>}
            {!historyBusy && history.map(entry => <button key={entry.id} onClick={() => onOpenHistory(entry)} title="在 SQL 标签中打开">
              <span className={`recent-sql-result${entry.success ? " success" : " failed"}`}>{entry.success ? <CheckCircle2 size={16} /> : <XCircle size={16} />}</span>
              <span className="recent-sql-body">
                <SqlCode sql={entry.sql.replace(/\s+/g, " ").slice(0, 220)} />
                <small><b>{entry.profileName}</b><span>{formatWhen(entry.executedAt)}</span><span><Clock3 size={11} />{entry.durationMillis} ms</span></small>
              </span>
              <ChevronRight size={15} className="recent-sql-open" />
            </button>)}
            {!historyBusy && history.length === 0 && <div className="recent-sql-empty">{historyError || "还没有 SQL 执行历史，执行 SQL 后会显示在这里"}</div>}
          </div>
        </section>
      </div>
    </section>
  );
}
