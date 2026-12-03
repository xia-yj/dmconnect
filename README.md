# 达梦连接工具

轻量的达梦数据库桌面客户端，用 Wails（Go + 系统 WebView）构建，取代原来的 Electron + Java 版本。只支持达梦数据库。

- 安装包约 15 MB，空闲内存约 90 MB；MCP 进程约 12 MB。
- 达梦驱动使用官方 Go 驱动（`gitee.com/chunanyong/dm`，与达梦安装目录 `drivers/go` 同步），无需安装客户端。
- 连接配置和 SQL 历史保存在 `~/Library/Application Support/dmconnect-go`（Windows 为 `%AppData%\dmconnect-go`），密码保存在系统钥匙串。
- 首次启动时会从旧版应用（`DM Connect` 数据目录）只读导入达梦连接配置，密码需要重新输入一次。

## 安装与更新

从 [Releases](https://github.com/xia-yj/dmconnect/releases/latest) 下载 `dmconnect-<版本>-macos.zip`，解压后把「达梦连接工具.app」拖进「应用程序」文件夹。安装包是通用包，Intel 和 Apple 芯片的 Mac 都能用。

应用没有苹果开发者签名，第一次打开会被系统拦下：到「系统设置 → 隐私与安全性」点「仍要打开」，或者执行

```bash
xattr -dr com.apple.quarantine "/Applications/达梦连接工具.app"
```

之后的版本不用再手动下载：启动时会自动检查，也可以在「设置 → 检查更新」里一键安装，装好后自动重启。

## 目录

```
main.go, app.go        Wails 入口和绑定给前端的方法；dmconnect mcp 启动 MCP 服务
internal/backend       前端调用的全部方法（沿用旧版 Java 后端的方法名和返回结构）
internal/dm            达梦连接、元数据、DDL、取值转换、导出、表设计器 DDL
internal/sqlscript     SQL 脚本拆分、危险语句与只读语句识别
internal/store         连接配置、SQL 历史、系统钥匙串
internal/mcp           stdio MCP 服务
internal/update        应用内更新：读 GitHub 最新 Release，下载校验后整包替换并重启
scripts/release.sh     发布新版本
frontend               React 界面，SQL 编辑器为 CodeMirror 6
```

## 开发

需要 Go 1.26、Node.js 22 和 Wails CLI（`go install github.com/wailsapp/wails/v2/cmd/wails@latest`）。

```bash
export PATH=/opt/homebrew/opt/node@22/bin:$PATH
(cd frontend && npm install && npm run build)
wails build -s -trimpath -ldflags "-s -w"     # 产物：build/bin/达梦连接工具.app
go test ./... && (cd frontend && npm test)
```

调试时用 `DMCONNECT_DATA_DIR=<临时目录>` 隔离数据目录，避免改动真实配置。

## 发布新版本

```bash
scripts/release.sh 0.1.1 "更新说明"
```

脚本会写入版本号、跑测试、打通用包、提交并打标签、推送，最后创建 GitHub Release。应用检查更新读的就是最新 Release，附件名必须是 `dmconnect-<版本>-macos.zip`；GitHub 会自动给附件算 sha256，应用下载后按它校验，再整包替换并重启。需要已登录的 `gh` CLI。

## MCP

```bash
claude mcp add --scope user dm-connect -- "/Applications/达梦连接工具.app/Contents/MacOS/dmconnect" mcp
```

- 默认只读：只允许查询语句，并在事务里执行后回滚。
- `--allow-write`（或 `DMCONNECT_MCP_ALLOW_WRITE=true`）允许写入，但 DROP、TRUNCATE、ALTER、GRANT、REVOKE 和不带 WHERE 的 DELETE/UPDATE 仍会被拒绝。
- `--full-access`（或 `DMCONNECT_MCP_FULL_ACCESS=true`）放行全部语句。
- 只能使用在桌面端勾选了“记住密码”的连接。
