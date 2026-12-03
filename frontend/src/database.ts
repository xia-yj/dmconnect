import type { DatabaseType } from "./types";

export const DM_DEFAULT_PORT = 5236;

// 只支持达梦；下面几个函数保留原有签名，界面里的判断逻辑不用改。
export function isNativeDatabase(_databaseType: DatabaseType): boolean {
  return false;
}

export function isJdbcDatabase(_databaseType: DatabaseType): boolean {
  return true;
}

export function supportsTableDesigner(_databaseType: DatabaseType): boolean {
  return true;
}

export function connectionSummary(profile: { host: string; port: number; username: string }): string {
  const identity = profile.username ? `${profile.username}@` : "";
  return `${identity}${profile.host}:${profile.port}`;
}

export function databaseTypeLabel(_databaseType: DatabaseType): string {
  return "DM";
}

export function connectionUrlPreview(host: string, port: number): string {
  const targetHost = host.trim() || "localhost";
  const urlHost = targetHost.includes(":") && !(targetHost.startsWith("[") && targetHost.endsWith("]")) ? `[${targetHost}]` : targetHost;
  return `dm://${urlHost}:${port || DM_DEFAULT_PORT}`;
}
