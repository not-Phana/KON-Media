//go:build windows

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

const (
	uninstallRegistryKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\KON Media`
	installFolderName    = "KON Media"
	installExeName       = "KON-Media.exe"
	shortcutFileName     = "KON Media.lnk"

	mbOK          = 0x00000000
	mbYesNo       = 0x00000004
	mbIconError   = 0x00000010
	mbIconQ       = 0x00000020
	mbIconInfo    = 0x00000040
	mbDefButton2  = 0x00000100
	idYes         = 6
)

func installDirPath() string {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		home, _ := os.UserHomeDir()
		local = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(local, "Programs", installFolderName)
}

func installExePath() string {
	return filepath.Join(installDirPath(), installExeName)
}

func currentExePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		return exe
	}
	return abs
}

func normPath(p string) string {
	return strings.ToLower(filepath.Clean(strings.TrimSpace(p)))
}

func isRunningFromInstallDir() bool {
	cur := currentExePath()
	tgt := installExePath()
	return cur != "" && normPath(cur) == normPath(tgt)
}

func startMenuShortcutPath() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		home, _ := os.UserHomeDir()
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", shortcutFileName)
}

func desktopShortcutPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Desktop", shortcutFileName)
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func msgBox(title, body string, flags uint32) int {
	proc := modUser32.NewProc("MessageBoxW")
	r, _, _ := proc.Call(0, uintptr(unsafe.Pointer(utf16Ptr(body))), uintptr(unsafe.Pointer(utf16Ptr(title))), uintptr(flags))
	return int(r)
}

func createShortcut(lnkPath, targetExe, workDir, desc string) error {
	_ = os.MkdirAll(filepath.Dir(lnkPath), 0o755)
	script := fmt.Sprintf(
		`$ws = New-Object -ComObject WScript.Shell; $s = $ws.CreateShortcut(%s); $s.TargetPath = %s; $s.WorkingDirectory = %s; $s.IconLocation = %s; $s.Description = %s; $s.Save()`,
		psQuote(lnkPath),
		psQuote(targetExe),
		psQuote(workDir),
		psQuote(targetExe+",0"),
		psQuote(desc),
	)
	cmd := exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-Command", script)
	hideWindow(cmd)
	return cmd.Run()
}

func regAddString(key, name, val string) error {
	cmd := exec.Command("reg", "add", key, "/v", name, "/t", "REG_SZ", "/d", val, "/f")
	hideWindow(cmd)
	return cmd.Run()
}

func regAddDWORD(key, name string, val int) error {
	cmd := exec.Command("reg", "add", key, "/v", name, "/t", "REG_DWORD", "/d", strconv.Itoa(val), "/f")
	hideWindow(cmd)
	return cmd.Run()
}

func regDeleteKey(key string) {
	cmd := exec.Command("reg", "delete", key, "/f")
	hideWindow(cmd)
	_ = cmd.Run()
}

func registerInstalledApp(exePath, version string, enableStartup bool) {
	dir := filepath.Dir(exePath)
	sizeKB := 7800
	if fi, err := os.Stat(exePath); err == nil && fi.Size() > 0 {
		sizeKB = int(fi.Size() / 1024)
	}
	_ = regAddString(uninstallRegistryKey, "DisplayName", "KON Media")
	_ = regAddString(uninstallRegistryKey, "DisplayVersion", version)
	_ = regAddString(uninstallRegistryKey, "Publisher", "PK Intelligence")
	_ = regAddString(uninstallRegistryKey, "DisplayIcon", exePath+",0")
	_ = regAddString(uninstallRegistryKey, "InstallLocation", dir)
	_ = regAddString(uninstallRegistryKey, "UninstallString", fmt.Sprintf(`"%s" --uninstall`, exePath))
	_ = regAddString(uninstallRegistryKey, "QuietUninstallString", fmt.Sprintf(`"%s" --uninstall --quiet`, exePath))
	_ = regAddDWORD(uninstallRegistryKey, "EstimatedSize", sizeKB)
	_ = regAddDWORD(uninstallRegistryKey, "NoModify", 1)
	_ = regAddDWORD(uninstallRegistryKey, "NoRepair", 1)
	_ = createShortcut(startMenuShortcutPath(), exePath, dir, "KON Media by PK Intelligence")
	_ = createShortcut(desktopShortcutPath(), exePath, dir, "KON Media by PK Intelligence")
	if enableStartup {
		_ = setStartupEnabledPath(exePath, true)
	}
}

func setStartupEnabledPath(exePath string, enable bool) error {
	if !enable {
		cmd := exec.Command("reg", "delete", runRegistryKey, "/v", runRegistryName, "/f")
		hideWindow(cmd)
		_ = cmd.Run()
		return nil
	}
	value := fmt.Sprintf(`"%s" --background`, exePath)
	cmd := exec.Command("reg", "add", runRegistryKey, "/v", runRegistryName, "/t", "REG_SZ", "/d", value, "/f")
	hideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to enable startup: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func stopInstalledProcess(targetExe string, port int) {
	requestRemoteQuit(port)
	script := fmt.Sprintf(
		`Get-Process -ErrorAction SilentlyContinue | Where-Object { $_.Id -ne %d -and ($_.Path -eq %s -or $_.ProcessName -eq 'KON-Media' -or $_.ProcessName -like 'KON-Media (*') } | Stop-Process -Force -ErrorAction SilentlyContinue`,
		os.Getpid(),
		psQuote(targetExe),
	)
	cmd := exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-Command", script)
	hideWindow(cmd)
	_ = cmd.Run()
}

func copyFileAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(dst)
		if err2 := os.Rename(tmp, dst); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}

// ensureInstalled permanently installs KON-Media.exe into %LOCALAPPDATA%\Programs\KON Media
// when launched from outside (e.g. Downloads). Returns true if it handed off to the installed copy.
func ensureInstalled(version string, port int, background bool) bool {
	if isRunningFromInstallDir() {
		// Keep Installed Apps metadata synced without overriding user's Startup preference.
		go registerInstalledApp(currentExePath(), version, false)
		return false
	}

	src := currentExePath()
	dstDir := installDirPath()
	dst := installExePath()
	if src == "" {
		return false
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		msgBox("KON Media", fmt.Sprintf("Could not create install folder:\n%s\n\n%v", dstDir, err), mbOK|mbIconError)
		return false
	}

	_, statErr := os.Stat(dst)
	isFreshInstall := os.IsNotExist(statErr)

	// Stop any older installed instance before replacing the binary.
	stopInstalledProcess(dst, port)

	var copyErr error
	for i := 0; i < 12; i++ {
		copyErr = copyFileAtomic(src, dst)
		if copyErr == nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if copyErr != nil {
		msgBox("KON Media", fmt.Sprintf("Could not install KON Media to:\n%s\n\n%v", dst, copyErr), mbOK|mbIconError)
		return false
	}

	registerInstalledApp(dst, version, isFreshInstall || isStartupEnabled())

	args := []string{"--just-installed"}
	if background {
		args = append(args, "--background")
	}
	cmd := exec.Command(dst, args...)
	cmd.Dir = dstDir
	if err := cmd.Start(); err != nil {
		msgBox("KON Media", fmt.Sprintf("Installed KON Media, but could not launch it:\n%v", err), mbOK|mbIconError)
		return false
	}
	return true
}

func runUninstall(port int, quiet bool) bool {
	if !quiet {
		ans := msgBox(
			"Uninstall KON Media",
			"Uninstall KON Media from this computer?\n\nYour downloaded videos and music will NOT be deleted.",
			mbYesNo|mbIconQ|mbDefButton2,
		)
		if ans != idYes {
			return false
		}
	}

	dstDir := installDirPath()
	dst := installExePath()

	_ = setStartupEnabledPath(dst, false)
	regDeleteKey(uninstallRegistryKey)
	_ = os.Remove(startMenuShortcutPath())
	_ = os.Remove(desktopShortcutPath())

	if !quiet {
		msgBox("KON Media", "KON Media has been uninstalled.\nYour downloaded videos and music were kept.", mbOK|mbIconInfo)
	}

	// Delete the installed program folder after this process and any tray copy exit.
	delCmd := exec.Command("cmd.exe", "/c", fmt.Sprintf(`ping 127.0.0.1 -n 4 >nul & rmdir /s /q "%s"`, dstDir))
	hideWindow(delCmd)
	_ = delCmd.Start()

	stopInstalledProcess(dst, port)
	return true
}
