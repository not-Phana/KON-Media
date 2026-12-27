//go:build !windows

package main

func installDirPath() string {
	return ""
}

func isRunningFromInstallDir() bool {
	return true
}

func ensureInstalled(_ string, _ int, _ bool) bool {
	return false
}

func runUninstall(_ int, _ bool) bool {
	return false
}
