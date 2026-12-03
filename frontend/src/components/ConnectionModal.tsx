import { useState } from "react";
import { Database, LoaderCircle, PlugZap, SlidersHorizontal } from "lucide-react";
import { rpc, errorMessage } from "../api";
import { DM_DEFAULT_PORT, connectionUrlPreview } from "../database";
import type { ConnectionProfile, ProfileDraft } from "../types";
import { Modal } from "./Modal";

interface ConnectionModalProps {
  profile?: ConnectionProfile;
  onSaved: () => void;
  onClose: () => void;
}

function initialDraft(profile?: ConnectionProfile): ProfileDraft {
  return {
    id: profile?.id,
    name: profile?.name ?? "",
    databaseType: "dm",
    host: profile?.host ?? "localhost",
    port: profile?.port ?? DM_DEFAULT_PORT,
    database: "",
    username: profile?.username ?? "",
    password: "",
    driverId: "builtin:dm",
    advancedProperties: profile?.advancedProperties ?? {},
    rememberPassword: profile?.rememberPassword ?? true
  };
}

function propertiesText(properties: Record<string, string>): string {
  return Object.entries(properties).map(([key, value]) => `${key}=${value}`).join("\n");
}

export function parseProperties(source: string): Record<string, string> {
  const result: Record<string, string> = {};
  source.split(/\r?\n/).forEach((raw, index) => {
    const line = raw.trim();
    if (!line) return;
    const separator = line.indexOf("=");
    if (separator < 1) throw new Error(`高级参数第 ${index + 1} 行应为 key=value`);
    const key = line.slice(0, separator).trim();
    const value = line.slice(separator + 1).trim();
    if (/(?:password|token|secret|credential|passphrase|private[_-]?key|api[_-]?key)/i.test(key) || /^(user|username|passwd|pwd)$/i.test(key)) throw new Error("用户名、密码或其他凭据不能写入高级参数");
    if (/[&?]/.test(key) || /[&?]/.test(value)) throw new Error(`高级参数第 ${index + 1} 行不能包含 & 或 ?`);
    if (Object.keys(result).some(existing => existing.toLowerCase() === key.toLowerCase())) throw new Error(`高级参数重复：${key}`);
    result[key] = value;
  });
  return result;
}

export function ConnectionModal({ profile, onSaved, onClose }: ConnectionModalProps) {
  const [draft, setDraft] = useState(() => initialDraft(profile));
  const [advanced, setAdvanced] = useState(() => propertiesText(profile?.advancedProperties ?? {}));
  const [status, setStatus] = useState<{ type: "error" | "success" | "info"; text: string } | null>(null);
  const [busy, setBusy] = useState<"save" | "test" | null>(null);
  const title = profile ? "编辑达梦连接" : "新建达梦连接";

  function payload(): ProfileDraft {
    if (!draft.name.trim()) throw new Error("请输入连接名称");
    if (!draft.host.trim()) throw new Error("请输入数据库主机");
    if (!draft.username.trim()) throw new Error("请输入用户名");
    if (draft.username.includes(":")) throw new Error("用户名不能包含冒号");
    return { ...draft, name: draft.name.trim(), host: draft.host.trim(), username: draft.username.trim(), advancedProperties: parseProperties(advanced) };
  }

  async function save(event: { preventDefault(): void }) {
    event.preventDefault();
    setStatus(null);
    setBusy("save");
    try {
      await rpc("profile.save", payload());
      onSaved();
    } catch (cause) {
      setStatus({ type: "error", text: errorMessage(cause) });
    } finally {
      setBusy(null);
    }
  }

  async function test() {
    setStatus(null);
    setBusy("test");
    try {
      await rpc("profile.test", payload());
      setStatus({ type: "success", text: "连接成功。点击“保存连接”保存配置；勾选“记住密码”后，后续连接无需再次输入密码。" });
    } catch (cause) {
      setStatus({ type: "error", text: `连接失败：${errorMessage(cause)}` });
    } finally {
      setBusy(null);
    }
  }

  return (
    <Modal title={title} description="连接信息只保存在本机，密码保存在系统钥匙串里。" onClose={onClose} wide footer={
      <>
        <button className="button secondary" onClick={onClose}>取消</button>
        <button className="button secondary" onClick={test} disabled={Boolean(busy)}>
          {busy === "test" ? <LoaderCircle className="spin" size={16} /> : <PlugZap size={16} />}测试连接
        </button>
        <button className="button primary" onClick={save} disabled={Boolean(busy)}>
          {busy === "save" && <LoaderCircle className="spin" size={16} />}保存连接
        </button>
      </>
    }>
      <form className="connection-form" onSubmit={save}>
        <section className="form-section">
          <div className="section-heading"><span className="section-icon"><Database size={17} /></span><div><h3>基本信息</h3><p>达梦默认端口为 {DM_DEFAULT_PORT} · 连接地址：{connectionUrlPreview(draft.host, draft.port)}</p></div></div>
          <div className="form-grid two-columns">
            <label className="field-label span-two">连接名称<input className="field-input" value={draft.name} onChange={event => setDraft({ ...draft, name: event.target.value })} placeholder="例如：生产环境 / 测试库" /></label>
            <label className="field-label">主机<input className="field-input mono" value={draft.host} onChange={event => setDraft({ ...draft, host: event.target.value })} placeholder="localhost 或 IP 地址" /></label>
            <label className="field-label">端口<input className="field-input mono" type="number" min={1} max={65535} value={draft.port} onChange={event => setDraft({ ...draft, port: Number(event.target.value) })} /></label>
            <label className="field-label">用户名<input className="field-input" value={draft.username} onChange={event => setDraft({ ...draft, username: event.target.value })} autoComplete="username" /></label>
            <label className="field-label">密码<input className="field-input" type="password" value={draft.password} onChange={event => setDraft({ ...draft, password: event.target.value })} placeholder={profile?.hasSavedPassword ? "留空则保留已保存密码" : "数据库密码"} autoComplete="new-password" /></label>
          </div>
          <label className="check-row"><input type="checkbox" checked={draft.rememberPassword} onChange={event => setDraft({ ...draft, rememberPassword: event.target.checked })} /><span><strong>记住密码</strong><small>密码保存在系统钥匙串；关闭后每次连接都需要重新输入</small></span></label>
        </section>

        <section className="form-section">
          <div className="section-heading"><span className="section-icon"><SlidersHorizontal size={16} /></span><div><h3>高级连接参数</h3><p>可选，每行输入一个 key=value，例如 socketTimeout=30</p></div></div>
          <textarea className="field-textarea mono" value={advanced} onChange={event => setAdvanced(event.target.value)} rows={4} placeholder={"connectTimeout=10000\nsocketTimeout=30"} />
        </section>
        {status && <div className={`form-status ${status.type}`} role="status">{status.text}</div>}
      </form>
    </Modal>
  );
}
