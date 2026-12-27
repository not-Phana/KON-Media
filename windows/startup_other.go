//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
)

var (
	stubStartupMu sync.Mutex
	stubStartup   bool
)

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}

func isStartupEnabled() bool {
	stubStartupMu.Lock()
	defer stubStartupMu.Unlock()
	return stubStartup
}

func setStartupEnabled(enable bool) error {
	stubStartupMu.Lock()
	defer stubStartupMu.Unlock()
	stubStartup = enable
	return nil
}

func openAppWindow(_ string) {}

func revealInExplorer(_ string, _ bool) error {
	return nil
}

func openWithDefaultPlayer(_ string) error {
	return nil
}

func playStreamNative(_, _, _ string) error {
	return nil
}

func pickFolderDialog(_ string) (string, error) {
	return "", errors.New("native folder picker is available on Windows")
}

func defaultPaths() (dataDir string, downloadDir string) {
	cfg, _ := os.UserConfigDir()
	if cfg == "" {
		cfg = os.TempDir()
	}
	dataDir = filepath.Join(cfg, "kon-media")
	home, _ := os.UserHomeDir()
	downloadDir = filepath.Join(home, "Downloads", "KON Media")
	return
}

func ytdlpAssetURL() string {
	return "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp"
}

func ytdlpBinaryName() string {
	return "yt-dlp"
}
