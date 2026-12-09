package main

import (
	"context"
	"embed"
	"os"
	goruntime "runtime"

	_ "EasyDownload/internal/platformfix"
	"EasyDownload/internal/updater"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed all:frontend/dist
var frontendAssets embed.FS

func main() {
	if handled, exitCode := updater.HandleHelperCLI(os.Args); handled {
		os.Exit(exitCode)
	}

	// Create an instance of the app structure
	app := NewApp()

	// Create application with options
	err := wails.Run(&options.App{
		Title:         "EasyDownload",
		Width:         1200,
		Height:        800,
		MinWidth:      900,
		MinHeight:     600,
		DisableResize: false,
		// Windows uses a frameless window with custom integrated caption controls;
		// macOS keeps native window chrome with TitleBarHiddenInset so traffic lights
		// sit cleanly inside the unified top navigation bar.
		Frameless: goruntime.GOOS == "windows",
		AssetServer: &assetserver.Options{
			Assets: frontendAssets,
		},
		BackgroundColour: &options.RGBA{R: 10, G: 11, B: 14, A: 1},
		OnStartup:        app.startup,
		OnShutdown:       app.shutdown,
		OnBeforeClose: func(ctx context.Context) (prevent bool) {
			// Allow programmatic quits (tray/menu/confirmed exit) without re-triggering the close dialog
			if app.IsQuitRequested() {
				return false
			}

			settings := app.currentSettings()

			// If user chose "don't ask again" with a specific action, perform it directly
			if settings.DontAskOnClose && settings.CloseAction != "" {
				if settings.CloseAction == "minimize" {
					app.applyMinimizeToTray(ctx)
					return true // Prevent close
				}
				// action == "exit", allow close
				return false
			}

			// Otherwise, show the close confirmation dialog in the frontend
			runtime.EventsEmit(ctx, "app:beforeClose")
			return true // Prevent close, let frontend handle it
		},
		Bind: []any{
			app,
		},
		Mac: &mac.Options{
			TitleBar:             mac.TitleBarHiddenInset(),
			Appearance:           mac.DefaultAppearance,
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
		},
		Windows: &windows.Options{
			WebviewIsTransparent:              false,
			WindowIsTranslucent:               false,
			DisableWindowIcon:                 false,
			DisableFramelessWindowDecorations: false,
			Theme:                             windows.SystemDefault,
		},
	})

	if err != nil {
		println("Error:", err.Error())
	}
}
