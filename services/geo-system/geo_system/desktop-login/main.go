package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	app, err := NewApp()
	if err != nil {
		log.Fatal(err)
	}
	if err := wails.Run(desktopApplicationOptions(app)); err != nil {
		log.Fatal(err)
	}
}

func desktopApplicationOptions(app *App) *options.App {
	return &options.App{
		Title:       "媒体矩阵",
		Width:       1320,
		Height:      820,
		MinWidth:    960,
		MinHeight:   640,
		AssetServer: &assetserver.Options{Assets: assets},
		OnStartup:   app.Startup,
		OnDomReady:  app.DomReady,
		OnShutdown:  app.Shutdown,
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: desktopSingleInstanceID,
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				ctx := app.context()
				wailsruntime.WindowUnminimise(ctx)
				wailsruntime.WindowShow(ctx)
			},
		},
		Bind:             []interface{}{app},
		DisableResize:    false,
		Fullscreen:       false,
		Frameless:        false,
		BackgroundColour: &options.RGBA{R: 245, G: 247, B: 250, A: 1},
	}
}
