//go:build windows

package main

import (
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/jchv/go-webview2"
)

const (
	dwmUseImmersiveDarkMode = 20
	dwmBorderColor          = 34
	dwmCaptionColor         = 35
	dwmTextColor            = 36

	// COLORREF is 0x00BBGGRR
	captionColorBGR = 0x00101111 // #111110
	textColorBGR    = 0x00EAF1F4 // #F4F1EA
	borderColorBGR  = 0x00282D30 // #302D28

	smCxScreen = 0
	smCyScreen = 1
	swRestore  = 9

	appUserModelID = "PKIntelligence.KONMedia"
	mainWindowName = "KON Media"
)

var (
	modDwmAPI   = syscall.NewLazyDLL("dwmapi.dll")
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")
	procDwmSet  = modDwmAPI.NewProc("DwmSetWindowAttribute")
	procGetMet  = modUser32.NewProc("GetSystemMetrics")
	procFindWin = modUser32.NewProc("FindWindowW")
	procShowWin = modUser32.NewProc("ShowWindow")
	procSetFg   = modUser32.NewProc("SetForegroundWindow")
	procSetAUM  = modShell32.NewProc("SetCurrentProcessExplicitAppUserModelID")

	activeWVMu sync.Mutex
	activeWV   webview2.WebView
)

func setAppUserModelID() {
	id, err := syscall.UTF16PtrFromString(appUserModelID)
	if err == nil {
		_, _, _ = procSetAUM.Call(uintptr(unsafe.Pointer(id)))
	}
}

func applyDarkTitleBar(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	dark := uint32(1)
	caption := uint32(captionColorBGR)
	text := uint32(textColorBGR)
	border := uint32(borderColorBGR)
	_, _, _ = procDwmSet.Call(hwnd, dwmUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
	_, _, _ = procDwmSet.Call(hwnd, dwmCaptionColor, uintptr(unsafe.Pointer(&caption)), unsafe.Sizeof(caption))
	_, _, _ = procDwmSet.Call(hwnd, dwmTextColor, uintptr(unsafe.Pointer(&text)), unsafe.Sizeof(text))
	_, _, _ = procDwmSet.Call(hwnd, dwmBorderColor, uintptr(unsafe.Pointer(&border)), unsafe.Sizeof(border))
}

func focusExistingWindow() bool {
	classPtr, err1 := syscall.UTF16PtrFromString("webview")
	titlePtr, err2 := syscall.UTF16PtrFromString(mainWindowName)
	if err1 != nil || err2 != nil {
		return false
	}
	hwnd, _, _ := procFindWin.Call(uintptr(unsafe.Pointer(classPtr)), uintptr(unsafe.Pointer(titlePtr)))
	if hwnd == 0 {
		return false
	}
	_, _, _ = procShowWin.Call(hwnd, swRestore)
	_, _, _ = procSetFg.Call(hwnd)
	return true
}

func closeNativeWindow() {
	activeWVMu.Lock()
	w := activeWV
	activeWVMu.Unlock()
	if w != nil {
		w.Terminate()
	}
}

func initialWindowSize() (uint, uint) {
	w, h := uint(1280), uint(820)
	sw, _, _ := procGetMet.Call(smCxScreen)
	sh, _, _ := procGetMet.Call(smCyScreen)
	if sw > 0 && uint(sw)-60 < w {
		w = uint(sw) - 60
	}
	if sh > 0 && uint(sh)-80 < h {
		h = uint(sh) - 80
	}
	if w < 920 {
		w = 920
	}
	if h < 620 {
		h = 620
	}
	return w, h
}

func runNativeWindow(appURL, dataDir string, onClosed func()) bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	setAppUserModelID()
	w, h := initialWindowSize()

	wv := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  filepath.Join(dataDir, "WebView2"),
		WindowOptions: webview2.WindowOptions{
			Title:  mainWindowName,
			Width:  w,
			Height: h,
			IconId: 1,
			Center: true,
		},
	})
	if wv == nil {
		return false
	}

	activeWVMu.Lock()
	activeWV = wv
	activeWVMu.Unlock()
	defer func() {
		activeWVMu.Lock()
		activeWV = nil
		activeWVMu.Unlock()
	}()

	wv.SetSize(920, 620, webview2.HintMin)
	applyDarkTitleBar(uintptr(wv.Window()))
	wv.Navigate(appURL)
	wv.Run()
	wv.Destroy()

	if onClosed != nil {
		onClosed()
	}
	return true
}
