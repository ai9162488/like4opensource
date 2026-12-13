package main

import (
	"embed"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"like4likes-tool/internal/demo"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	var app *App
	var err error
	if demo.Enabled() {
		app, err = newDemoApp()
	} else {
		app, err = NewApp()
	}
	if err != nil {
		println("Error: cannot open the data folder:", err.Error())
		os.Exit(1)
	}

	err = wails.Run(&options.App{
		Title:     "Like4LikesTool",
		Width:     1200,
		Height:    720,
		MinWidth:  1100,
		MinHeight: 680,
		Frameless: true,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 10, G: 11, B: 30, A: 255},
		OnStartup:        app.startup,
		OnBeforeClose:    app.beforeClose,
		OnShutdown:       app.shutdown,
		Bind: []interface{}{
			app,
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
		},
	})

	if err != nil {
		println("Error:", err.Error())
	}
}
