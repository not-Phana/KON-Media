//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	runRegistryKey  = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
	runRegistryName = "KON Media"
	createNoWindow  = 0x08000000
)

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	kill := exec.Command("taskkill", "/T", "/F", "/PID", pid)
	hideWindow(kill)
	_ = kill.Run()
	_ = cmd.Process.Kill()
}

func isStartupEnabled() bool {
	cmd := exec.Command("reg", "query", runRegistryKey, "/v", runRegistryName)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(out)), strings.ToLower(runRegistryName))
}

func setStartupEnabled(enable bool) error {
	if !enable {
		cmd := exec.Command("reg", "delete", runRegistryKey, "/v", runRegistryName, "/f")
		hideWindow(cmd)
		_ = cmd.Run()
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	absExe, err := filepath.Abs(exe)
	if err != nil {
		absExe = exe
	}
	value := fmt.Sprintf(`"%s" --background`, absExe)
	cmd := exec.Command("reg", "add", runRegistryKey, "/v", runRegistryName, "/t", "REG_SZ", "/d", value, "/f")
	hideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to enable startup: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func openAppWindow(url string) {
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
	}
	for _, bin := range candidates {
		if bin == "" {
			continue
		}
		if _, err := os.Stat(bin); err == nil {
			cmd := exec.Command(bin, "--app="+url, "--window-size=1280,820")
			hideWindow(cmd)
			if err := cmd.Start(); err == nil {
				return
			}
		}
	}
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	hideWindow(cmd)
	_ = cmd.Start()
}

func revealInExplorer(targetPath string, isFile bool) error {
	var cmd *exec.Cmd
	if isFile {
		cmd = exec.Command("explorer.exe", "/select,", targetPath)
	} else {
		cmd = exec.Command("explorer.exe", targetPath)
	}
	return cmd.Start()
}

func openWithDefaultPlayer(target string) error {
	shell32 := syscall.NewLazyDLL("shell32.dll")
	shellExec := shell32.NewProc("ShellExecuteW")
	verb, err1 := syscall.UTF16PtrFromString("open")
	tgt, err2 := syscall.UTF16PtrFromString(target)
	if err1 != nil {
		return err1
	}
	if err2 != nil {
		return err2
	}
	r, _, _ := shellExec.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(tgt)), 0, 0, 1)
	if r <= 32 {
		return fmt.Errorf("failed to open media (code %d)", r)
	}
	return nil
}

func playStreamNative(streamURL, title, ffmpegDir string) error {
	candidates := []string{}
	if ffmpegDir != "" {
		candidates = append(candidates, filepath.Join(ffmpegDir, "ffplay.exe"))
	}
	if p, err := exec.LookPath("ffplay.exe"); err == nil {
		candidates = append(candidates, p)
	}
	for _, bin := range candidates {
		if _, err := os.Stat(bin); err == nil {
			args := []string{"-autoexit", "-window_title", title, streamURL}
			cmd := exec.Command(bin, args...)
			hideWindow(cmd)
			if err := cmd.Start(); err == nil {
				return nil
			}
		}
	}
	return openWithDefaultPlayer(streamURL)
}

func pickFolderDialog(initial string) (string, error) {
	safeInit := strings.ReplaceAll(initial, "'", "''")
	script := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; $f = New-Object System.Windows.Forms.FolderBrowserDialog; $f.Description = 'Choose KON Media downloads folder'; $f.ShowNewFolderButton = $true; if (Test-Path '%s') { $f.SelectedPath = '%s' }; if ($f.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Write($f.SelectedPath) }`, safeInit, safeInit)
	cmd := exec.Command("powershell", "-NoProfile", "-STA", "-WindowStyle", "Hidden", "-Command", script)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func defaultPaths() (dataDir string, downloadDir string) {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		localAppData, _ = os.UserConfigDir()
	}
	dataDir = filepath.Join(localAppData, "KON-Media")
	home, _ := os.UserHomeDir()
	downloadDir = filepath.Join(home, "Downloads", "KON Media")
	return
}

func ytdlpAssetURL() string {
	return "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp.exe"
}

func ytdlpBinaryName() string {
	return "yt-dlp.exe"
}
