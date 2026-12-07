package main

// The tray icon: shows that cgsc-indexer is running and on which address,
// opens the window again, and quits.

import (
	_ "embed"
	"os"
	"runtime"
	"sync/atomic"

	"fyne.io/systray"
)

//go:embed icon.ico
var trayIcon []byte

// runTray blocks until Quit is chosen. Where there is no tray (or when
// CGSCIDX_NOTRAY is set) it simply waits forever.
// trayRunning is true while the tray icon is up; quitting then goes through
// systray.Quit, which removes the icon (an os.Exit would leave a ghost icon
// in the notification area until the mouse passes over it).
var trayRunning atomic.Bool

// hasTray says whether this computer gets a tray icon.
func hasTray() bool {
	return runtime.GOOS == "windows" && os.Getenv("CGSCIDX_NOTRAY") == ""
}

func runTray(a *App, url string) {
	if !hasTray() {
		<-a.quitCh
		return
	}
	go func() { <-a.quitCh; systray.Quit() }() // a quit that came before the icon was up
	systray.Run(func() {
		trayRunning.Store(true)
		systray.SetIcon(trayIcon)
		systray.SetTitle(AppName)
		systray.SetTooltip(AppName + " " + Version + "\n" + url)
		open := systray.AddMenuItem("Open "+AppName, "Open the window")
		addr := systray.AddMenuItem("Running at "+url, "The address cgsc-indexer is using")
		addr.Disable()
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "Stop "+AppName)
		systray.SetOnTapped(func() { openWindow(url, a.cfgDir) })
		go func() {
			for {
				select {
				case <-open.ClickedCh:
					openWindow(url, a.cfgDir)
				case <-quit.ClickedCh:
					a.quitApp()
					return
				}
			}
		}()
	}, func() { trayRunning.Store(false) })
}
