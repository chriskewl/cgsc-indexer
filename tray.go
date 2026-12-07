package main

// The tray icon: shows that cgsc-indexer is running and on which address,
// opens the window again, and quits.

import (
	_ "embed"
	"os"
	"runtime"

	"fyne.io/systray"
)

//go:embed icon.ico
var trayIcon []byte

// runTray blocks until Quit is chosen. Where there is no tray (or when
// CGSCIDX_NOTRAY is set) it simply waits forever.
func runTray(a *App, url string) {
	if runtime.GOOS != "windows" || os.Getenv("CGSCIDX_NOTRAY") != "" {
		select {}
	}
	systray.Run(func() {
		systray.SetIcon(trayIcon)
		systray.SetTitle("cgsc-indexer")
		systray.SetTooltip("cgsc-indexer " + Version + "\n" + url)
		open := systray.AddMenuItem("Open cgsc-indexer", "Open the window in your browser")
		addr := systray.AddMenuItem("Running at "+url, "The address cgsc-indexer is using")
		addr.Disable()
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "Stop cgsc-indexer")
		systray.SetOnTapped(func() { openWindow(url, a.cfgDir) })
		go func() {
			for {
				select {
				case <-open.ClickedCh:
					openWindow(url, a.cfgDir)
				case <-quit.ClickedCh:
					a.shutdown()
					systray.Quit()
					return
				}
			}
		}()
	}, func() {})
}
