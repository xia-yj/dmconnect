package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"dmconnect/internal/apperr"
	"dmconnect/internal/backend"
	"dmconnect/internal/update"
)

// App 是绑定给前端的对象，前端通过 window.go.main.App 调用。
type App struct {
	ctx     context.Context
	service *backend.Service
	updater *update.Updater
}

func (a *App) startup(ctx context.Context) { a.ctx = ctx }

func (a *App) shutdown(context.Context) { a.service.CloseAll() }

type EnvelopeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type Envelope struct {
	OK    bool           `json:"ok"`
	Value any            `json:"value,omitempty"`
	Error *EnvelopeError `json:"error,omitempty"`
}

// Request 执行一个后端方法。params 是 JSON 字符串，避免绑定层转换数字精度。
func (a *App) Request(method string, params string) Envelope {
	value, err := a.handle(method, json.RawMessage(params))
	if err != nil {
		e := apperr.As(err)
		return Envelope{Error: &EnvelopeError{Code: e.Code, Message: e.Message, Data: e.Data}}
	}
	return Envelope{OK: true, Value: value}
}

// handle 先处理需要窗口能力的更新方法（安装后要退出进程、要打开浏览器），其余交给后端服务。
func (a *App) handle(method string, params json.RawMessage) (any, error) {
	switch method {
	case "update.check":
		result, err := a.updater.Check(a.ctx)
		if err != nil {
			return nil, apperr.New("UPDATE_CHECK_FAILED", "%s", err.Error())
		}
		return result, nil
	case "update.install":
		release, err := a.updater.Install(a.ctx)
		if err != nil {
			return nil, apperr.New("UPDATE_FAILED", "%s", err.Error())
		}
		// 新版本已经由 open -n 启动；稍等一下让这次结果先回到界面，再退出旧进程。
		go func() {
			time.Sleep(600 * time.Millisecond)
			wruntime.Quit(a.ctx)
		}()
		return release, nil
	case "update.openPage":
		wruntime.BrowserOpenURL(a.ctx, "https://github.com/"+update.Repo+"/releases/latest")
		return map[string]any{}, nil
	}
	return a.service.Handle(a.ctx, method, params)
}

func (a *App) Platform() string { return runtime.GOOS }

// SaveFile 弹出保存对话框，取消时返回空字符串。
func (a *App) SaveFile(title, defaultName, filterName, pattern string) (string, error) {
	options := wruntime.SaveDialogOptions{Title: title, DefaultFilename: defaultName, CanCreateDirectories: true}
	if pattern != "" {
		options.Filters = []wruntime.FileFilter{{DisplayName: filterName, Pattern: pattern}}
	}
	return wruntime.SaveFileDialog(a.ctx, options)
}

var unsafeFileChars = regexp.MustCompile(`[\\/:*?"<>|]`)

// SaveLocalSQL 让用户选择文件夹，把 SQL 存成不重名的 .sql 文件，返回文件路径；取消时返回空字符串。
func (a *App) SaveLocalSQL(defaultName, content string) (string, error) {
	if len(content) > 20<<20 {
		return "", errors.New("SQL 文件不能超过 20 MB")
	}
	dir, err := wruntime.OpenDirectoryDialog(a.ctx, wruntime.OpenDialogOptions{Title: "选择 SQL 保存文件夹", CanCreateDirectories: true})
	if err != nil || dir == "" {
		return "", err
	}
	name := strings.Join(strings.Fields(unsafeFileChars.ReplaceAllString(strings.TrimSpace(defaultName), "_")), " ")
	if runes := []rune(name); len(runes) > 120 {
		name = string(runes[:120])
	}
	if name == "" {
		name = "query"
	}
	if strings.HasSuffix(strings.ToLower(name), ".sql") {
		name = name[:len(name)-4]
	}
	for index := 1; index < 10000; index++ {
		suffix := ""
		if index > 1 {
			suffix = "-" + strconv.Itoa(index)
		}
		path := filepath.Join(dir, name+suffix+".sql")
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := file.WriteString(content); err != nil {
			file.Close()
			return "", err
		}
		return path, file.Close()
	}
	return "", errors.New("无法生成不重复的 SQL 文件名")
}
