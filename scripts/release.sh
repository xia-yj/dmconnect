#!/usr/bin/env bash
# 发布新版本：scripts/release.sh <版本号> [更新说明]
#   例：scripts/release.sh 0.1.1 "修复筛选框在窄窗口下换行的问题"
# 依次完成：写入版本号 → 跑测试 → 打通用包（Intel 和 Apple 芯片都能用）→ 压缩 → 提交并打标签 → 推送 → 创建 GitHub Release。
# 应用里的「检查更新」读的就是这个仓库的最新 Release，附件名必须是 dmconnect-<版本号>-macos.zip；
# GitHub 会自动给附件算 sha256，应用下载后按它校验。不写更新说明时，用上个版本以来的提交标题。
set -euo pipefail

VERSION="${1:-}"
NOTES="${2:-}"
if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "用法：scripts/release.sh <版本号，如 0.1.1> [更新说明]" >&2
  exit 1
fi

cd "$(dirname "$0")/.."
REPO="xia-yj/dmconnect"
APP="build/bin/达梦连接工具.app"
ZIP="dist/dmconnect-$VERSION-macos.zip"

export PATH="/opt/homebrew/opt/node@22/bin:$HOME/go/bin:$PATH"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"

if [[ -n "$(git status --porcelain)" ]]; then
  echo "工作区还有未提交的改动，请先提交再发布" >&2
  exit 1
fi
if git rev-parse -q --verify "refs/tags/v$VERSION" >/dev/null; then
  echo "标签 v$VERSION 已经存在" >&2
  exit 1
fi

echo "==> 写入版本号 $VERSION"
sed -i '' -E "s/(\"productVersion\": )\"[^\"]*\"/\1\"$VERSION\"/" wails.json
sed -i '' -E "s/^const Version = \"[^\"]*\"/const Version = \"$VERSION\"/" internal/backend/service.go

echo "==> 运行测试"
go test ./...
(cd frontend && npm run build && npx vitest run)

echo "==> 打包"
wails build -s -m -clean -trimpath -ldflags "-s -w" -platform darwin/universal
codesign --verify --deep --strict "$APP"
mkdir -p dist
rm -f "$ZIP"
ditto -c -k --keepParent "$APP" "$ZIP"

echo "==> 提交、打标签并推送"
if ! git diff --quiet; then
  git commit -am "chore: release v$VERSION"
fi
git tag -a "v$VERSION" -m "v$VERSION"
git push origin HEAD "v$VERSION"

if [[ -z "$NOTES" ]]; then
  PREVIOUS="$(git describe --tags --abbrev=0 "v$VERSION^" 2>/dev/null || true)"
  NOTES="$(git log --pretty='- %s' "${PREVIOUS:+$PREVIOUS..}v$VERSION" | grep -v '^- chore: release' || true)"
fi

echo "==> 创建 GitHub Release"
gh release create "v$VERSION" "$ZIP" --repo "$REPO" --title "v$VERSION" --notes "${NOTES:-v$VERSION}"
echo "完成：https://github.com/$REPO/releases/tag/v$VERSION"
