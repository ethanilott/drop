package main

import (
	"embed"
	"log"
	"os"
	"runtime"
	"slices"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend
var frontend embed.FS

//go:embed build/tray.png
var trayIcon []byte

//go:embed build/tray-mac.png
var trayIconMac []byte

// Passed when the app starts at login, so it opens in the tray only.
const backgroundArg = "--background"

func main() {
	drop := &App{}
	app := application.New(application.Options{
		Name:     "Drop",
		Services: []application.Service{application.NewService(drop)},
		Assets:   application.AssetOptions{Handler: application.BundledAssetFileServer(frontend)},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:               "com.github.ethanilott.drop",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { drop.openWindow() },
		},
		Windows: application.WindowsOptions{DisableQuitOnLastWindowClosed: true},
		Linux:   application.LinuxOptions{DisableQuitOnLastWindowClosed: true},
	})
	drop.app = app

	menu := app.NewMenu()
	menu.Add("Open").OnClick(func(*application.Context) { drop.openWindow() })
	menu.AddSeparator()
	menu.Add("Send clipboard").OnClick(func(*application.Context) { drop.fromTray(drop.SendClipboard) })
	menu.Add("Get clipboard").OnClick(func(*application.Context) { drop.fromTray(drop.GetClipboard) })
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) { app.Quit() })

	tray := app.SystemTray.New()
	tray.SetTooltip("Drop")
	tray.SetMenu(menu)
	if runtime.GOOS == "darwin" {
		tray.SetTemplateIcon(trayIconMac)
	} else {
		tray.SetIcon(trayIcon)
		tray.OnClick(drop.openWindow)
	}

	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) {
		drop.openWindow()
	})

	if !slices.Contains(os.Args, backgroundArg) {
		drop.openWindow()
	}
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
