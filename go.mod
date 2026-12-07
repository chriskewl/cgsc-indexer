module cgsc-indexer

go 1.24.7

require (
	fyne.io/systray v1.11.0
	github.com/godbus/dbus/v5 v5.1.0
	golang.org/x/sys v0.15.0
)

replace fyne.io/systray => ./third_party/systray

replace golang.org/x/sys => ./third_party/xsys

replace github.com/godbus/dbus/v5 => ./third_party/godbus
