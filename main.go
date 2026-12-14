package main

import (
	"embed"
	"fmt"
	"os"
	"runtime"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"dmconnect/internal/backend"
	"dmconnect/internal/mcp"
	"dmconnect/internal/store"
	"dmconnect/internal/update"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		if err := mcp.Run(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	st, err := store.Open()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	app := &App{service: backend.New(st, true), updater: update.New(backend.Version)}

	appMenu := menu.NewMenu()
	appMenu.Append(menu.AppMenu())
	appMenu.Append(menu.EditMenu())
	window := appMenu.AddSubmenu("窗口")
	window.AddText("最小化", keys.CmdOrCtrl("m"), func(*menu.CallbackData) { wruntime.WindowMinimise(app.ctx) })
	window.AddText("缩放", nil, func(*menu.CallbackData) { wruntime.WindowToggleMaximise(app.ctx) })

	err = wails.Run(&options.App{
		Title:     "达梦连接工具",
		Width:     1440,
		Height:    900,
		MinWidth:  1100,
		MinHeight: 700,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		Menu:             appMenu,
		BackgroundColour: &options.RGBA{R: 255, G: 255, B: 255, A: 255},
		// macOS 习惯：点红色关闭按钮只隐藏窗口，点 Dock 图标恢复，Cmd+Q 才退出。
		// 其他系统没有 Dock 可以唤回隐藏的窗口，保持关闭即退出。
		HideWindowOnClose: runtime.GOOS == "darwin",
		OnStartup:         app.startup,
		OnShutdown:        app.shutdown,
		Bind:              []any{app},
		Mac: &mac.Options{
			TitleBar:   mac.TitleBarHiddenInset(),
			Appearance: mac.DefaultAppearance,
			About: &mac.AboutInfo{
				Title:   "达梦连接工具",
				Message: "轻量的达梦数据库桌面客户端 " + backend.Version,
			},
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
