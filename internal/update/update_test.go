package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		candidate, current string
		want               bool
	}{
		{"0.1.1", "0.1.0", true},
		{"v0.2.0", "0.1.9", true},
		{"0.10.0", "0.9.9", true},
		{"1.0.0", "0.99.99", true},
		{"0.1.0", "0.1.0", false},
		{"0.0.9", "0.1.0", false},
		{"0.2", "0.1.0", false},
		{"latest", "0.1.0", false},
	}
	for _, item := range cases {
		if got := Newer(item.candidate, item.current); got != item.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", item.candidate, item.current, got, item.want)
		}
	}
}

// fakeRelease 模拟 GitHub 的“最新发布”接口和附件下载。
func fakeRelease(t *testing.T, tag string, asset []byte, digest string) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/"+Repo+"/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		if tag == "" {
			http.NotFound(w, r)
			return
		}
		assets := []map[string]any{}
		if asset != nil {
			assets = append(assets, map[string]any{
				"name": "dmconnect-" + strings.TrimPrefix(tag, "v") + AssetSuffix, "size": len(asset), "digest": digest,
				"browser_download_url": server.URL + "/download/app.zip",
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "body": "更新说明", "html_url": server.URL + "/release", "assets": assets})
	})
	mux.HandleFunc("/download/app.zip", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(asset) })
	server = httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func newTestUpdater(server *httptest.Server, current, executable string, launched *string) *Updater {
	u := New(current)
	u.API = server.URL
	u.Client = server.Client()
	u.executable = func() (string, error) { return executable, nil }
	u.launch = func(app string) error { *launched = app; return nil }
	return u
}

func TestCheckWithoutAnyRelease(t *testing.T) {
	server := fakeRelease(t, "", nil, "")
	var launched string
	result, err := newTestUpdater(server, "0.1.0", "/Applications/A.app/Contents/MacOS/a", &launched).Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Latest != nil || result.Available {
		t.Fatalf("expected no release, got %+v", result)
	}
}

func TestCheckSameVersionIsNotAnUpdate(t *testing.T) {
	server := fakeRelease(t, "v0.1.0", []byte("zip"), "sha256:"+strings.Repeat("0", 64))
	var launched string
	result, err := newTestUpdater(server, "0.1.0", "/Applications/A.app/Contents/MacOS/a", &launched).Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Available || result.Latest == nil || result.Latest.Version != "0.1.0" {
		t.Fatalf("unexpected result %+v", result)
	}
}

// 发布里只有另一种芯片的安装包时，不能把它装到当前芯片上，只提示手动下载。
func TestCheckIgnoresOtherArchitectureAsset(t *testing.T) {
	other := "arm64"
	if runtime.GOARCH == "arm64" {
		other = "amd64"
	}
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	mux.HandleFunc("/repos/"+Repo+"/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v0.2.0", "assets": []map[string]any{{
			"name": "dmconnect-0.2.0-macos-" + other + ".zip", "size": 3, "digest": "sha256:" + strings.Repeat("0", 64),
			"browser_download_url": server.URL + "/download/app.zip",
		}}})
	})
	var launched string
	result, err := newTestUpdater(server, "0.1.0", "/Applications/A.app/Contents/MacOS/a", &launched).Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Available || result.Manual == "" || result.Latest.AssetName != "" {
		t.Fatalf("expected a manual-update reason without an asset, got %+v", result)
	}
}

func TestCheckExplainsWhyAutoInstallIsImpossible(t *testing.T) {
	server := fakeRelease(t, "v0.2.0", []byte("zip"), "sha256:"+strings.Repeat("0", 64))
	var launched string
	// 不在 .app 里运行（例如开发时直接跑二进制）
	result, err := newTestUpdater(server, "0.1.0", "/usr/local/bin/dmconnect", &launched).Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Available || result.Manual == "" {
		t.Fatalf("expected a manual-update reason, got %+v", result)
	}
}

// makeApp 生成一个能通过 codesign 校验的最小 .app，marker 写进资源文件用来区分版本。
func makeApp(t *testing.T, dir, bundleID, marker string) string {
	t.Helper()
	app := filepath.Join(dir, "Demo.app")
	for _, sub := range []string{"Contents/MacOS", "Contents/Resources"} {
		if err := os.MkdirAll(filepath.Join(app, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>%s</string>
<key>CFBundleExecutable</key><string>demo</string>
<key>CFBundlePackageType</key><string>APPL</string>
</dict></plist>`, bundleID)
	binary, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"Contents/Info.plist": []byte(plist), "Contents/MacOS/demo": binary, "Contents/Resources/version.txt": []byte(marker)}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(app, name), content, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if output, err := exec.Command("codesign", "--force", "-s", "-", app).CombinedOutput(); err != nil {
		t.Fatalf("codesign: %v %s", err, output)
	}
	return app
}

func zipApp(t *testing.T, app string) ([]byte, string) {
	t.Helper()
	archive := filepath.Join(t.TempDir(), "app.zip")
	if output, err := exec.Command("ditto", "-c", "-k", "--keepParent", app, archive).CombinedOutput(); err != nil {
		t.Fatalf("ditto: %v %s", err, output)
	}
	content, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	return content, "sha256:" + hex.EncodeToString(sum[:])
}

func requireMacTools(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("自动安装只支持 macOS")
	}
	for _, tool := range []string{"ditto", "codesign", "plutil"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("缺少 %s", tool)
		}
	}
}

func installFixture(t *testing.T, newBundleID string, corruptDigest bool) (current, launched string, err error) {
	t.Helper()
	requireMacTools(t)
	apps := t.TempDir()
	current = makeApp(t, apps, "com.example.demo", "0.1.0")
	asset, digest := zipApp(t, makeApp(t, t.TempDir(), newBundleID, "0.2.0"))
	if corruptDigest {
		digest = "sha256:" + strings.Repeat("ab", 32)
	}
	server := fakeRelease(t, "v0.2.0", asset, digest)
	_, err = newTestUpdater(server, "0.1.0", filepath.Join(current, "Contents/MacOS/demo"), &launched).Install(context.Background())
	return current, launched, err
}

func marker(t *testing.T, app string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(app, "Contents/Resources/version.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestInstallReplacesTheRunningApp(t *testing.T) {
	current, launched, err := installFixture(t, "com.example.demo", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := marker(t, current); got != "0.2.0" {
		t.Fatalf("app was not replaced, version marker = %q", got)
	}
	// 更新时按解析过符号链接的真实路径替换和启动（临时目录 /var 其实是 /private/var）。
	if want, _ := filepath.EvalSymlinks(current); launched != want {
		t.Fatalf("launched %q, want %q", launched, want)
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(current), ".dmconnect-*"))
	if len(leftovers) > 0 {
		t.Fatalf("temporary files left behind: %v", leftovers)
	}
}

func TestInstallRejectsAWrongChecksum(t *testing.T) {
	current, launched, err := installFixture(t, "com.example.demo", true)
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("expected a checksum error, got %v", err)
	}
	if marker(t, current) != "0.1.0" || launched != "" {
		t.Fatal("the current app must stay untouched when the download is rejected")
	}
}

// 发布后的端到端检查：DMCONNECT_RELEASE_TEST=<刚打好的 .app 路径> go test ./internal/update -run TestPublishedRelease
// 把那个 .app 复制一份当作“旧版本”，从 GitHub 下载最新 Release 并替换它（不会真的启动）。
func TestPublishedReleaseInstalls(t *testing.T) {
	built := os.Getenv("DMCONNECT_RELEASE_TEST")
	if built == "" {
		t.Skip("设置 DMCONNECT_RELEASE_TEST=<.app 路径> 时才访问 GitHub")
	}
	requireMacTools(t)
	apps := t.TempDir()
	current := filepath.Join(apps, filepath.Base(built))
	if output, err := exec.Command("ditto", built, current).CombinedOutput(); err != nil {
		t.Fatalf("copy app: %v %s", err, output)
	}
	var launched string
	u := New("0.0.1")
	u.executable = func() (string, error) { return filepath.Join(current, "Contents/MacOS/dmconnect"), nil }
	u.launch = func(app string) error { launched = app; return nil }
	release, err := u.Install(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := filepath.EvalSymlinks(current); launched != want {
		t.Fatalf("launched %q, want %q", launched, want)
	}
	t.Logf("installed v%s (%s, %d bytes)", release.Version, release.AssetName, release.Size)
}

func TestInstallRejectsAnotherApp(t *testing.T) {
	current, launched, err := installFixture(t, "com.example.other", false)
	if err == nil || !strings.Contains(err.Error(), "应用标识") {
		t.Fatalf("expected a bundle id error, got %v", err)
	}
	if marker(t, current) != "0.1.0" || launched != "" {
		t.Fatal("the current app must stay untouched when the bundle id differs")
	}
}
