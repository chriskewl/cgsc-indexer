//go:build !windows

package main

// focusWindow can't reach other programs' windows here: always open a new one.
func focusWindow() bool { return false }
