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

//go:embed build/tray-black.png
var trayIconBlack []byte

//go:embed build/tray-white.png
var trayIconWhite []byte

const (
	// Passed when the app starts at login, so it opens in the tray only.
	backgroundArg = "--background"
	// Passed by the installer to close a running copy before replacing it.
	quitArg = "--quit"
)

func main() {
	drop := &App{}
	app := application.New(application.Options{
		Name:     "Drop",
		Services: []application.Service{application.NewService(drop)},
		Assets:   application.AssetOptions{Handler: application.BundledAssetFileServer(frontend)},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.github.ethanilott.drop",
			OnSecondInstanceLaunch: func(second application.SecondInstanceData) {
				if slices.Contains(second.Args, quitArg) {
					drop.app.Quit()
					return
				}
				drop.openWindow()
			},
		},
		Windows: application.WindowsOptions{DisableQuitOnLastWindowClosed: true},
		Linux:   application.LinuxOptions{DisableQuitOnLastWindowClosed: true},
	})
	// A second copy exits inside New, so reaching this means nothing was running.
	if slices.Contains(os.Args, quitArg) {
		return
	}
	drop.app = app

	menu := app.NewMenu()
	menu.Add("Open").OnClick(func(*application.Context) { drop.openWindow() })
	menu.AddSeparator()
	menu.Add("Send clipboard").OnClick(func(*application.Context) { drop.fromTray(drop.SendClipboard, "Clipboard sent", "to") })
	menu.Add("Get clipboard").OnClick(func(*application.Context) { drop.fromTray(drop.GetClipboard, "Clipboard copied", "from") })
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) { app.Quit() })

	tray := app.SystemTray.New()
	tray.SetTooltip("Drop")
	tray.SetMenu(menu)
	switch runtime.GOOS {
	case "darwin":
		tray.SetTemplateIcon(trayIconBlack)
	case "windows":
		tray.SetIcon(trayIconBlack)
		tray.SetDarkModeIcon(trayIconWhite)
		tray.OnClick(drop.openWindow)
	default:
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
