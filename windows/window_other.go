//go:build !windows

package main

func setAppUserModelID() {}

func focusExistingWindow() bool {
	return false
}

func runNativeApp(_ *MediaEngine, _ *SettingsStore, _, _ string, _, _ bool, _ func()) {}
