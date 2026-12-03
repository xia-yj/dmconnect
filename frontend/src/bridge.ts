// 把 Wails 绑定的 Go 方法包装成 window.dmConnect，界面代码沿用 Electron 版的调用方式。

interface BackendEnvelope<T> {
  ok: boolean;
  value?: T;
  error?: { code: string; message: string; data?: unknown };
}

interface GoApp {
  Request(method: string, params: string): Promise<BackendEnvelope<unknown>>;
  SaveFile(title: string, defaultName: string, filterName: string, pattern: string): Promise<string>;
  SaveLocalSQL(defaultName: string, content: string): Promise<string>;
  Platform(): Promise<string>;
}

declare global {
  interface Window {
    go?: { main?: { App?: GoApp } };
  }
}

function app(): GoApp {
  const bound = window.go?.main?.App;
  if (!bound) throw new Error("后端尚未就绪");
  return bound;
}

async function request<T>(method: string, params: unknown = {}): Promise<T> {
  const response = await app().Request(method, JSON.stringify(params ?? {})) as BackendEnvelope<T>;
  if (response.ok) return response.value as T;
  throw Object.assign(new Error(response.error?.message ?? "后端请求失败"), {
    code: response.error?.code ?? "BACKEND_ERROR",
    data: response.error?.data
  });
}

async function saveFile(title: string, defaultName: string, filterName: string, pattern: string): Promise<string | null> {
  return (await app().SaveFile(title, defaultName, filterName, pattern)) || null;
}

window.dmConnect = {
  request,
  saveCsv: defaultName => saveFile("导出 CSV", defaultName || "query-result.csv", "CSV 文件", "*.csv"),
  saveSql: () => saveFile("导出 INSERT 语句", "table-inserts.sql", "SQL 文件", "*.sql"),
  saveLocalSql: async (defaultName, content) => (await app().SaveLocalSQL(defaultName, content)) || null,
  platform: navigator.platform.toLowerCase().includes("mac") ? "darwin" : navigator.platform.toLowerCase().includes("win") ? "win32" : "linux"
};

export {};
