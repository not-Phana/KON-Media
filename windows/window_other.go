//go:build !windows

package main

func setAppUserModelID() {}

func focusExistingWindow() bool {
	return false
}

func closeNativeWindow() {}

func runNativeWindow(_, _ string, _ func()) bool {
	return false
}
