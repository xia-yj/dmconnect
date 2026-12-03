export {};

declare global {
  interface Window {
    dmConnect: {
      request<T>(method: string, params?: unknown): Promise<T>;
      saveCsv(defaultName: string): Promise<string | null>;
      saveSql(): Promise<string | null>;
      saveLocalSql(defaultName: string, content: string): Promise<string | null>;
      platform: string;
    };
  }
}
