// Package update 通过 GitHub Releases 检查和安装新版本。
//
// 最新发布的标签就是版本号（v0.1.2），附件自带的 sha256 用来校验下载内容，
// 不需要另外维护更新清单。安装时把新的 .app 整包换到原位置，再用 open -n 启动新版本，
// 调用方随后退出当前进程即可；整个应用只有一个可执行文件，不需要外部安装脚本。
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Repo 是发布新版本的 GitHub 仓库。
const Repo = "xia-yj/dmconnect"

// AssetSuffix 是当前架构对应的 macOS 安装包文件名后缀。发布脚本按
// dmconnect-<版本>-macos-arm64.zip / -macos-amd64.zip 命名（Apple 芯片 / Intel），
// 这里用 runtime.GOARCH 选出和正在运行的程序同架构的那一个。
const AssetSuffix = "-macos-" + runtime.GOARCH + ".zip"

const maxAssetSize = 300 << 20

// Release 是返回给界面的最新版本信息。
type Release struct {
	Version     string `json:"version"`
	Notes       string `json:"notes"`
	URL         string `json:"url"`
	PublishedAt string `json:"publishedAt"`
	AssetName   string `json:"assetName"`
	Size        int64  `json:"size"`

	downloadURL string
	sha256      string
}

// CheckResult 是检查更新的结果。Manual 非空时只能手动下载，内容是原因。
type CheckResult struct {
	Current   string   `json:"current"`
	Latest    *Release `json:"latest"`
	Available bool     `json:"available"`
	Manual    string   `json:"manual,omitempty"`
}

type Updater struct {
	Current string
	API     string
	Client  *http.Client

	// 测试时替换：当前可执行文件路径、启动新版本的方式。
	executable func() (string, error)
	launch     func(appPath string) error
}

func New(current string) *Updater {
	return &Updater{
		Current:    current,
		API:        "https://api.github.com",
		Client:     &http.Client{Timeout: 10 * time.Minute},
		executable: os.Executable,
		launch:     func(app string) error { return exec.Command("open", "-n", app).Run() },
	}
}

// Check 读取最新发布，判断是否比当前版本新、能否自动安装。还没有任何发布时 Latest 为 nil。
func (u *Updater) Check(ctx context.Context) (*CheckResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	latest, err := u.latest(ctx)
	if err != nil {
		return nil, err
	}
	result := &CheckResult{Current: u.Current, Latest: latest}
	if latest == nil || !Newer(latest.Version, u.Current) {
		return result, nil
	}
	result.Available = true
	if latest.downloadURL == "" || latest.sha256 == "" {
		result.Manual = "这个版本没有适合当前芯片（" + runtime.GOARCH + "）的可自动安装的 macOS 安装包，请到发布页下载"
	} else if _, err := u.installTarget(); err != nil {
		result.Manual = err.Error()
	}
	return result, nil
}

// Install 下载最新版本，校验后替换当前应用并启动新版本。返回后调用方应退出当前进程。
func (u *Updater) Install(ctx context.Context) (*Release, error) {
	result, err := u.Check(ctx)
	if err != nil {
		return nil, err
	}
	if !result.Available {
		return nil, errors.New("当前已是最新版本")
	}
	if result.Manual != "" {
		return nil, errors.New(result.Manual)
	}
	release := result.Latest
	app, err := u.installTarget()
	if err != nil {
		return nil, err
	}
	// 临时目录放在应用旁边，保证和应用在同一个卷上，替换时可以直接改名。
	staging, err := os.MkdirTemp(filepath.Dir(app), ".dmconnect-update-")
	if err != nil {
		return nil, fmt.Errorf("创建临时目录失败：%w", err)
	}
	defer os.RemoveAll(staging)

	archive := filepath.Join(staging, "update.zip")
	if err := u.download(ctx, release, archive); err != nil {
		return nil, err
	}
	extracted := filepath.Join(staging, "new")
	if err := run(ctx, "ditto", "-x", "-k", archive, extracted); err != nil {
		return nil, fmt.Errorf("解压安装包失败：%w", err)
	}
	candidate, err := findApp(extracted)
	if err != nil {
		return nil, err
	}
	if err := run(ctx, "codesign", "--verify", "--deep", "--strict", candidate); err != nil {
		return nil, fmt.Errorf("新版本的签名校验失败，已取消安装：%w", err)
	}
	if current, next := bundleID(app), bundleID(candidate); current != next {
		return nil, fmt.Errorf("安装包的应用标识（%s）和当前应用（%s）不一致，已取消安装", next, current)
	}

	previous := filepath.Join(staging, "previous.app")
	if err := os.Rename(app, previous); err != nil {
		return nil, fmt.Errorf("移开旧版本失败：%w", err)
	}
	if err := os.Rename(candidate, app); err != nil {
		if rollback := os.Rename(previous, app); rollback != nil {
			return nil, fmt.Errorf("放入新版本失败（%v），旧版本也没能恢复，请手动从发布页重新安装：%w", err, rollback)
		}
		return nil, fmt.Errorf("放入新版本失败，已恢复旧版本：%w", err)
	}
	// 旧版本留在临时目录里随后删除；正在运行的进程不受影响。
	if err := u.launch(app); err != nil {
		return release, fmt.Errorf("新版本已经装好，但没能自动启动，请手动打开：%w", err)
	}
	return release, nil
}

func (u *Updater) latest(ctx context.Context) (*Release, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.API+"/repos/"+Repo+"/releases/latest", nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "dmconnect/"+u.Current)
	response, err := u.Client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("连接 GitHub 失败：%w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("读取最新版本失败（HTTP %d）", response.StatusCode)
	}
	var payload struct {
		TagName     string `json:"tag_name"`
		Body        string `json:"body"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
		Assets      []struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
			URL    string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("解析最新版本信息失败：%w", err)
	}
	version := strings.TrimPrefix(strings.TrimSpace(payload.TagName), "v")
	if _, ok := parseVersion(version); !ok {
		return nil, fmt.Errorf("最新发布的标签不是有效的版本号：%s", payload.TagName)
	}
	release := &Release{Version: version, Notes: strings.TrimSpace(payload.Body), URL: payload.HTMLURL, PublishedAt: payload.PublishedAt}
	for _, asset := range payload.Assets {
		if !strings.HasSuffix(asset.Name, AssetSuffix) {
			continue
		}
		release.AssetName, release.Size, release.downloadURL = asset.Name, asset.Size, asset.URL
		if digest, ok := strings.CutPrefix(asset.Digest, "sha256:"); ok && len(digest) == sha256.Size*2 {
			release.sha256 = strings.ToLower(digest)
		}
		break
	}
	return release, nil
}

func (u *Updater) download(ctx context.Context, release *Release, path string) error {
	if release.Size <= 0 || release.Size > maxAssetSize {
		return fmt.Errorf("安装包大小异常（%d 字节），已取消安装", release.Size)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, release.downloadURL, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", "dmconnect/"+u.Current)
	response, err := u.Client.Do(request)
	if err != nil {
		return fmt.Errorf("下载安装包失败：%w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("下载安装包失败（HTTP %d）", response.StatusCode)
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, release.Size+1))
	if closeErr := file.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		return fmt.Errorf("下载安装包失败：%w", copyErr)
	}
	if written != release.Size {
		return fmt.Errorf("安装包下载不完整（%d / %d 字节），请重试", written, release.Size)
	}
	if hex.EncodeToString(hash.Sum(nil)) != release.sha256 {
		return errors.New("安装包的 sha256 校验不通过，已取消安装")
	}
	return nil
}

// installTarget 返回正在运行的 .app 路径；不能自动安装时返回给用户看的原因。
func (u *Updater) installTarget() (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("当前系统暂不支持自动安装，请到发布页下载")
	}
	executable, err := u.executable()
	if err != nil {
		return "", fmt.Errorf("找不到当前应用的位置：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	index := strings.LastIndex(executable, ".app/Contents/MacOS/")
	if index < 0 {
		return "", errors.New("当前不是从 .app 安装包启动的，无法自动安装")
	}
	app := executable[:index+len(".app")]
	if strings.Contains(app, "/AppTranslocation/") {
		return "", errors.New("应用还在「下载」等临时位置运行，请先把它拖进「应用程序」文件夹，再检查更新")
	}
	probe, err := os.CreateTemp(filepath.Dir(app), ".dmconnect-write-check-")
	if err != nil {
		return "", fmt.Errorf("没有权限写入 %s，无法自动安装，请到发布页下载", filepath.Dir(app))
	}
	probe.Close()
	os.Remove(probe.Name())
	return app, nil
}

func findApp(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("读取解压后的安装包失败：%w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasSuffix(entry.Name(), ".app") {
			return filepath.Join(dir, entry.Name()), nil
		}
	}
	return "", errors.New("安装包里没有找到 .app，已取消安装")
}

func bundleID(app string) string {
	output, err := exec.Command("plutil", "-extract", "CFBundleIdentifier", "raw", "-o", "-", filepath.Join(app, "Contents", "Info.plist")).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

func run(ctx context.Context, name string, args ...string) error {
	output, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		if text := strings.TrimSpace(string(output)); text != "" {
			return fmt.Errorf("%w：%s", err, text)
		}
		return err
	}
	return nil
}

func parseVersion(text string) ([3]int, bool) {
	var parts [3]int
	fields := strings.Split(strings.TrimPrefix(strings.TrimSpace(text), "v"), ".")
	if len(fields) != len(parts) {
		return parts, false
	}
	for index, field := range fields {
		value, err := strconv.Atoi(field)
		if err != nil || value < 0 {
			return parts, false
		}
		parts[index] = value
	}
	return parts, true
}

// Newer 判断 candidate 是否比 current 新；任一版本号无法解析时视为不新。
func Newer(candidate, current string) bool {
	next, ok := parseVersion(candidate)
	now, okNow := parseVersion(current)
	if !ok || !okNow {
		return false
	}
	for index := range next {
		if next[index] != now[index] {
			return next[index] > now[index]
		}
	}
	return false
}
