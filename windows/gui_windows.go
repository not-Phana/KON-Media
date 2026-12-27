//go:build windows

package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	viewHome     = "home"
	viewQueue    = "queue"
	viewBatch    = "batch"
	viewLibrary  = "library"
	viewSettings = "settings"

	idEditSearch = 101
	idEditQuick  = 102
	idEditBatch  = 103
	idEditLibFlt = 104

	trayMenuOpen      = 2001
	trayMenuPauseAll  = 2002
	trayMenuResumeAll = 2003
	trayMenuFolder    = 2004
	trayMenuStartup   = 2005
	trayMenuQuit      = 2006

	timerRefresh = 1
	trayIconID   = 1
)

type hitItem struct {
	r       rect
	onClick func()
	cursor  bool
}

type batchRow struct {
	entry   BatchEntry
	checked bool
}

type nativeApp struct {
	engine     *MediaEngine
	settings   *SettingsStore
	version    string
	serverAddr string
	startHidden bool
	onQuit     func()

	hwnd       uintptr
	hInstance  uintptr
	hIcon      uintptr
	dpi        int
	winW       int32
	winH       int32
	trayAdded  bool
	trayTipped bool
	tbCreated  uint32

	fontBrand uintptr
	fontTitle uintptr
	fontBody  uintptr
	fontBold  uintptr
	fontSmall uintptr
	fontStat  uintptr
	fontMono  uintptr
	fontMonoS uintptr

	brushEdit   uintptr
	editSearch  uintptr
	editQuick   uintptr
	editBatch   uintptr
	editLibFlt  uintptr
	quickFmtIdx int
	batchFmtIdx int

	konIcon *dibImage
	pkLogo  *dibImage

	mu           sync.Mutex
	view         string
	searchMode   bool
	searchQuery  string
	searchBusy   bool
	searchErr    string
	results      []SearchResult
	batchBusy    bool
	batchRows    []batchRow
	libFilter    string
	libItems     []LibraryItem
	toastText    string
	toastUntil   time.Time
	clipURL      string
	dismissClip  string
	thumbs       map[string]*dibImage
	thumbsFlight map[string]bool
	thumbsFail   map[string]time.Time
	thumbClient  *http.Client

	scrollY   int32
	maxScroll int32
	mouseX    int32
	mouseY    int32
	hits      []hitItem
	quitting  bool
}

var (
	globalApp *nativeApp
	appFormats = defaultFormats()
)

func runNativeApp(engine *MediaEngine, settings *SettingsStore, version, serverAddr string, startHidden, justInstalled bool, onQuit func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	setAppUserModelID()
	hInst, _, _ := procGetModuleHandleW.Call(0)
	hIcon, _, _ := procLoadImageW.Call(hInst, 1, imageIcon, 0, 0, lrDefaultSz|lrShared)
	hCursor, _, _ := procLoadCursorW.Call(0, idcArrow)

	app := &nativeApp{
		engine:       engine,
		settings:     settings,
		version:      version,
		serverAddr:   serverAddr,
		startHidden:  startHidden,
		onQuit:       onQuit,
		hInstance:    hInst,
		hIcon:        hIcon,
		dpi:          96,
		view:         viewHome,
		libFilter:    "all",
		quickFmtIdx:  formatIndex(settings.Get().DefaultQuality),
		batchFmtIdx:  formatIndex(settings.Get().DefaultQuality),
		thumbs:       map[string]*dibImage{},
		thumbsFlight: map[string]bool{},
		thumbClient:  &http.Client{Timeout: 8 * time.Second},
	}
	if data, err := embeddedAssets.ReadFile("assets/kon-icon.png"); err == nil {
		app.konIcon = decodeDIBImage(data, 0x15, 0x14, 0x12)
	}
	if data, err := embeddedAssets.ReadFile("assets/pk-intelligence.png"); err == nil {
		app.pkLogo = decodeDIBImage(data, 0x1B, 0x1A, 0x17)
	}
	globalApp = app
	if msgID, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(utf16Ptr("TaskbarCreated")))); msgID != 0 {
		app.tbCreated = uint32(msgID)
	}

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		Style:         csHRedraw | csVRedraw,
		LpfnWndProc:   syscall.NewCallback(nativeWndProc),
		HInstance:     hInst,
		HIcon:         hIcon,
		HIconSm:       hIcon,
		HCursor:       hCursor,
		HbrBackground: 0,
		LpszClassName: utf16Ptr(mainWindowClass),
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	w, h := int32(1280), int32(820)
	sw, _, _ := procGetSystemMetrics.Call(smCxScreen)
	sh, _, _ := procGetSystemMetrics.Call(smCyScreen)
	if sw > 0 && int32(sw)-60 < w {
		w = int32(sw) - 60
	}
	if sh > 0 && int32(sh)-80 < h {
		h = int32(sh) - 80
	}
	if w < 960 {
		w = 960
	}
	if h < 640 {
		h = 640
	}
	x := (int32(sw) - w) / 2
	y := (int32(sh) - h) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}

	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(utf16Ptr(mainWindowClass))),
		uintptr(unsafe.Pointer(utf16Ptr(mainWindowTitle))),
		wsOverlappedWindow|wsClipChildren,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return
	}
	app.hwnd = hwnd
	app.reloadDPI()
	applyDarkTitleBar(hwnd)
	if hIcon != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hIcon)
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hIcon)
	}

	app.addTrayIcon()
	app.refreshLibraryAsync()
	_, _, _ = procSetTimer.Call(hwnd, timerRefresh, 1000, 0)

	if justInstalled {
		app.showTrayBalloon("KON Media installed on this PC", "Added to Start Menu, Desktop, and Windows Settings → Apps. You can safely delete the file in Downloads.")
		app.toast("Installed on this PC — Start Menu, Desktop & Settings → Apps")
	}

	if !startHidden {
		_, _, _ = procShowWindow.Call(hwnd, swShow)
		_, _, _ = procUpdateWindow.Call(hwnd)
		app.checkClipboard()
	}

	var msg msgStruct
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if msg.Message == 0x0100 { // WM_KEYDOWN
			ctrlDown := isCtrlDown()
			if ctrlDown && (msg.WParam == 'K' || msg.WParam == 'k') {
				app.setView(viewHome)
				_, _, _ = procSetFocus.Call(app.editSearch)
				continue
			}
			if msg.WParam == 0x0D { // VK_RETURN
				if msg.Hwnd == app.editSearch {
					app.triggerSearch(getEditText(app.editSearch))
					continue
				}
				if msg.Hwnd == app.editQuick {
					app.quickDownload()
					continue
				}
			}
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	app.removeTrayIcon()
	app.destroyResources()
	if app.quitting && app.onQuit != nil {
		app.onQuit()
	}
}

func formatIndex(id string) int {
	for i, f := range appFormats {
		if f.ID == id {
			return i
		}
	}
	return 1
}

func isCtrlDown() bool {
	r, _, _ := procGetKeyState.Call(0x11) // VK_CONTROL
	return (uint16(r) & 0x8000) != 0
}

func (a *nativeApp) px(v int32) int32 {
	return int32(float64(v) * float64(a.dpi) / 96.0)
}

func (a *nativeApp) reloadDPI() {
	a.dpi = getWindowDPI(a.hwnd)
	a.freeFonts()
	a.fontBrand = makeFont("Segoe UI", int(a.px(18)), fwSemiBold)
	a.fontTitle = makeFont("Segoe UI", int(a.px(15)), fwSemiBold)
	a.fontBody = makeFont("Segoe UI", int(a.px(13)), fwNormal)
	a.fontBold = makeFont("Segoe UI", int(a.px(13)), fwSemiBold)
	a.fontSmall = makeFont("Segoe UI", int(a.px(11)), fwNormal)
	a.fontStat = makeFont("Segoe UI", int(a.px(24)), fwSemiBold)
	a.fontMono = makeFont("Consolas", int(a.px(12)), fwNormal)
	a.fontMonoS = makeFont("Consolas", int(a.px(11)), fwNormal)

	if a.brushEdit != 0 {
		_, _, _ = procDeleteObject.Call(a.brushEdit)
	}
	a.brushEdit, _, _ = procCreateSolidBrush.Call(colSurface)

	for _, ed := range []uintptr{a.editSearch, a.editQuick, a.editBatch, a.editLibFlt} {
		if ed != 0 {
			_, _, _ = procSendMessageW.Call(ed, wmSetFont, a.fontBody, 1)
		}
	}
	a.layoutControls()
}

func (a *nativeApp) freeFonts() {
	for _, f := range []uintptr{a.fontBrand, a.fontTitle, a.fontBody, a.fontBold, a.fontSmall, a.fontStat, a.fontMono, a.fontMonoS} {
		if f != 0 {
			_, _, _ = procDeleteObject.Call(f)
		}
	}
	a.fontBrand, a.fontTitle, a.fontBody, a.fontBold, a.fontSmall, a.fontStat, a.fontMono, a.fontMonoS = 0, 0, 0, 0, 0, 0, 0, 0
}

func (a *nativeApp) destroyResources() {
	a.freeFonts()
	if a.brushEdit != 0 {
		_, _, _ = procDeleteObject.Call(a.brushEdit)
		a.brushEdit = 0
	}
}

func (a *nativeApp) createControls() {
	editStyle := uintptr(wsChild | wsTabStop | esAutoHScroll)
	a.editSearch, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("EDIT"))), 0, editStyle, 0, 0, 100, 24, a.hwnd, idEditSearch, a.hInstance, 0)
	a.editQuick, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("EDIT"))), 0, editStyle, 0, 0, 100, 24, a.hwnd, idEditQuick, a.hInstance, 0)
	a.editBatch, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("EDIT"))), 0, uintptr(wsChild|wsTabStop|esMultiLine|esAutoVScroll|esWantReturn|wsVScroll), 0, 0, 100, 120, a.hwnd, idEditBatch, a.hInstance, 0)
	a.editLibFlt, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("EDIT"))), 0, editStyle, 0, 0, 100, 24, a.hwnd, idEditLibFlt, a.hInstance, 0)

	setCueBanner(a.editSearch, "Search YouTube or paste a video / playlist URL…")
	setCueBanner(a.editQuick, "Paste video or playlist URL…")
	setCueBanner(a.editLibFlt, "Filter saved files…")
}

func (a *nativeApp) showCtrl(hwnd uintptr, show bool, x, y, w, h int32) {
	if hwnd == 0 {
		return
	}
	if !show {
		_, _, _ = procShowWindow.Call(hwnd, swHide)
		return
	}
	_, _, _ = procSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0x0004|0x0010|0x0040) // NOZORDER|NOACTIVATE|SHOWWINDOW
}

func (a *nativeApp) layoutControls() {
	if a.hwnd == 0 {
		return
	}
	var rc rect
	_, _, _ = procGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	a.winW = rc.Right - rc.Left
	a.winH = rc.Bottom - rc.Top

	sb := a.px(228)
	pad := a.px(24)
	cw := a.winW - sb - pad*2
	if cw < a.px(320) {
		cw = a.px(320)
	}

	// Search bar in top header (only Home)
	a.showCtrl(a.editSearch, a.view == viewHome, sb+pad+a.px(12), a.px(21), minI32(cw-a.px(250), a.px(640)), a.px(20))

	// Quick URL edit on Home Dashboard
	showQuick := a.view == viewHome && !a.searchMode
	_, _, _, ffReady, _, _, _ := a.engine.EngineState()
	topY := a.px(62) + a.px(18)
	if !ffReady {
		topY += a.px(56)
	}
	if a.clipURL != "" && a.clipURL != a.dismissClip {
		topY += a.px(56)
	}
	leftW := int32(float64(cw-a.px(16)) * 0.60)
	quickY := topY + a.px(94) + a.px(44) - a.scrollY
	if showQuick && quickY >= a.px(62) && quickY < a.winH {
		a.showCtrl(a.editQuick, true, sb+pad+a.px(28), quickY+a.px(8), maxI32(a.px(100), leftW-a.px(326)), a.px(20))
	} else {
		a.showCtrl(a.editQuick, false, 0, 0, 0, 0)
	}

	// Batch multiline edit
	if a.view == viewBatch {
		by := a.px(62) + a.px(18) + a.px(40) - a.scrollY
		if by >= a.px(62) {
			a.showCtrl(a.editBatch, true, sb+pad+a.px(20), by, cw-a.px(40), a.px(136))
		} else {
			a.showCtrl(a.editBatch, false, 0, 0, 0, 0)
		}
	} else {
		a.showCtrl(a.editBatch, false, 0, 0, 0, 0)
	}

	// Library filter edit
	if a.view == viewLibrary {
		a.showCtrl(a.editLibFlt, true, sb+pad+cw-a.px(300), a.px(62)+a.px(18)+a.px(6), a.px(194), a.px(20))
	} else {
		a.showCtrl(a.editLibFlt, false, 0, 0, 0, 0)
	}
}

func minI32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func maxI32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

func (a *nativeApp) setView(v string) {
	a.mu.Lock()
	a.view = v
	a.scrollY = 0
	a.mu.Unlock()
	if v == viewLibrary {
		a.refreshLibraryAsync()
	}
	a.layoutControls()
	a.invalidate()
}

func (a *nativeApp) invalidate() {
	if a.hwnd != 0 {
		_, _, _ = procInvalidateRect.Call(a.hwnd, 0, 0)
	}
}

func (a *nativeApp) toast(msg string) {
	a.mu.Lock()
	a.toastText = msg
	a.toastUntil = time.Now().Add(3 * time.Second)
	a.mu.Unlock()
	_, _, _ = procPostMessageW.Call(a.hwnd, wmAppToast, 0, 0)
}

func (a *nativeApp) addTrayIcon() {
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = a.hwnd
	nid.UID = trayIconID
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmAppTray
	nid.HIcon = a.hIcon
	copyUTF16(nid.SzTip[:], "KON Media · Running")
	r, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	a.trayAdded = r != 0
}

func (a *nativeApp) updateTrayTip() {
	if !a.trayAdded {
		return
	}
	jobs := a.engine.ListJobs()
	var active int
	var speed int64
	for _, j := range jobs {
		if j.Status == StatusDownloading || j.Status == StatusQueued || j.Status == StatusMerging {
			active++
			speed += j.SpeedBPS
		}
	}
	tip := "KON Media · Server running"
	if active > 0 {
		if speed > 0 {
			tip = fmt.Sprintf("KON Media · %d active (%s/s)", active, formatBytes(speed))
		} else {
			tip = fmt.Sprintf("KON Media · %d active", active)
		}
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = a.hwnd
	nid.UID = trayIconID
	nid.UFlags = nifTip
	copyUTF16(nid.SzTip[:], tip)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (a *nativeApp) showTrayBalloon(title, body string) {
	if !a.trayAdded {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = a.hwnd
	nid.UID = trayIconID
	nid.UFlags = nifInfo
	nid.DwInfoFlags = niifInfo | niifNoSound
	copyUTF16(nid.SzInfoTitle[:], title)
	copyUTF16(nid.SzInfo[:], body)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (a *nativeApp) removeTrayIcon() {
	if !a.trayAdded {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = a.hwnd
	nid.UID = trayIconID
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	a.trayAdded = false
}

func (a *nativeApp) restoreFromTray() {
	_, _, _ = procShowWindow.Call(a.hwnd, swRestore)
	_, _, _ = procSetForegroundWin.Call(a.hwnd)
	a.checkClipboard()
	a.layoutControls()
	a.invalidate()
}

func (a *nativeApp) hideToTray() {
	_, _, _ = procShowWindow.Call(a.hwnd, swHide)
	if !a.trayTipped {
		a.trayTipped = true
		a.showTrayBalloon("KON Media is still running", "Your server and downloads stay active in the system tray. Right-click the icon to Quit.")
	}
}

func (a *nativeApp) showTrayMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	startupFlag := uintptr(mfString)
	if isStartupEnabled() {
		startupFlag |= mfChecked
	}
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuOpen, uintptr(unsafe.Pointer(utf16Ptr("Open KON Media"))))
	_, _, _ = procSetMenuDefaultItem.Call(menu, trayMenuOpen, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuPauseAll, uintptr(unsafe.Pointer(utf16Ptr("Pause all downloads"))))
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuResumeAll, uintptr(unsafe.Pointer(utf16Ptr("Resume all downloads"))))
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuFolder, uintptr(unsafe.Pointer(utf16Ptr("Open Downloads folder"))))
	_, _, _ = procAppendMenuW.Call(menu, startupFlag, trayMenuStartup, uintptr(unsafe.Pointer(utf16Ptr("Start with Windows"))))
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuQuit, uintptr(unsafe.Pointer(utf16Ptr("Quit KON Media"))))

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWin.Call(a.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightBtn|tpmBottomAln|tpmReturnCmd, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	switch cmd {
	case trayMenuOpen:
		a.restoreFromTray()
	case trayMenuPauseAll:
		_ = a.engine.Action("", "pause_all")
		a.toast("Paused all downloads")
		a.invalidate()
	case trayMenuResumeAll:
		_ = a.engine.Action("", "resume_all")
		a.toast("Resumed all downloads")
		a.invalidate()
	case trayMenuFolder:
		_ = revealInExplorer(a.engine.GetDownloadDir(), false)
	case trayMenuStartup:
		next := !isStartupEnabled()
		if err := setStartupEnabled(next); err != nil {
			a.toast(err.Error())
		} else if next {
			a.toast("Enabled Start with Windows")
		} else {
			a.toast("Disabled Start with Windows")
		}
		a.invalidate()
	case trayMenuQuit:
		a.requestQuit()
	}
}

func (a *nativeApp) requestQuit() {
	a.quitting = true
	_, _, _ = procKillTimer.Call(a.hwnd, timerRefresh)
	_, _, _ = procDestroyWindow.Call(a.hwnd)
}

func (a *nativeApp) checkClipboard() {
	txt := strings.TrimSpace(getClipboardText())
	low := strings.ToLower(txt)
	if (strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")) &&
		(strings.Contains(low, "youtube.com") || strings.Contains(low, "youtu.be") ||
			strings.Contains(low, "tiktok.com") || strings.Contains(low, "instagram.com") ||
			strings.Contains(low, "x.com") || strings.Contains(low, "twitter.com") ||
			strings.Contains(low, "vimeo.com") || strings.Contains(low, "soundcloud.com")) &&
		txt != a.dismissClip {
		a.mu.Lock()
		a.clipURL = txt
		a.mu.Unlock()
	}
}

func (a *nativeApp) thumbKey(rawURL, videoID string) string {
	if id := extractYouTubeID(videoID, rawURL); id != "" {
		return "yt:" + id
	}
	return rawURL
}

func (a *nativeApp) getThumb(rawURL, videoID string) *dibImage {
	k := a.thumbKey(rawURL, videoID)
	if k == "" {
		return nil
	}
	a.mu.Lock()
	d := a.thumbs[k]
	a.mu.Unlock()
	return d
}

func (a *nativeApp) fetchThumbAsync(rawURL, videoID string) {
	k := a.thumbKey(rawURL, videoID)
	if k == "" {
		return
	}
	a.mu.Lock()
	if _, ok := a.thumbs[k]; ok || a.thumbsFlight[k] {
		a.mu.Unlock()
		return
	}
	if failedAt, ok := a.thumbsFail[k]; ok && time.Since(failedAt) < 30*time.Second {
		a.mu.Unlock()
		return
	}
	a.thumbsFlight[k] = true
	a.mu.Unlock()

	candidates := thumbCandidates(rawURL, videoID)
	go func() {
		defer func() {
			a.mu.Lock()
			delete(a.thumbsFlight, k)
			a.mu.Unlock()
		}()
		var dib *dibImage
		for _, u := range candidates {
			req, err := http.NewRequest("GET", u, nil)
			if err != nil {
				continue
			}
			req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
			req.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/*,*/*;q=0.8")
			resp, err := a.thumbClient.Do(req)
			if err != nil {
				continue
			}
			if resp.StatusCode != http.StatusOK {
				_ = resp.Body.Close()
				continue
			}
			data, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
			_ = resp.Body.Close()
			if err != nil || len(data) == 0 {
				continue
			}
			if d := decodeDIBImage(data, 0x1B, 0x1A, 0x17); d != nil {
				dib = d
				break
			}
		}
		a.mu.Lock()
		if dib != nil {
			a.thumbs[k] = dib
			delete(a.thumbsFail, k)
		} else {
			a.thumbsFail[k] = time.Now()
		}
		a.mu.Unlock()
		if dib != nil {
			_, _, _ = procPostMessageW.Call(a.hwnd, wmAppThumb, 0, 0)
		}
	}()
}

func (a *nativeApp) triggerSearch(raw string) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return
	}
	low := strings.ToLower(q)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		if strings.Contains(low, "list=") || strings.Contains(low, "/playlist") {
			setEditText(a.editBatch, q)
			a.setView(viewBatch)
			a.expandBatch()
			return
		}
		a.enqueueURL(q, q, "", appFormats[a.quickFmtIdx])
		return
	}

	a.settings.AddRecentSearch(q)
	a.mu.Lock()
	a.view = viewHome
	a.searchMode = true
	a.searchQuery = q
	a.searchBusy = true
	a.searchErr = ""
	a.results = nil
	a.scrollY = 0
	a.mu.Unlock()
	a.layoutControls()
	a.invalidate()

	go func() {
		res, err := a.engine.Search(q, 20)
		a.mu.Lock()
		a.searchBusy = false
		if err != nil {
			a.searchErr = err.Error()
		} else {
			a.results = res
		}
		a.mu.Unlock()
		for _, it := range res {
			a.fetchThumbAsync(it.ThumbnailURL, it.ID)
		}
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppSearchOK, 0, 0)
	}()
}

func (a *nativeApp) quickDownload() {
	url := strings.TrimSpace(getEditText(a.editQuick))
	if url == "" {
		a.toast("Paste a video or playlist URL first")
		return
	}
	low := strings.ToLower(url)
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
		a.toast("URL must start with http:// or https://")
		return
	}
	if strings.Contains(low, "list=") || strings.Contains(low, "/playlist") {
		setEditText(a.editBatch, url)
		a.setView(viewBatch)
		a.expandBatch()
		return
	}
	setEditText(a.editQuick, "")
	a.enqueueURL(url, url, "", appFormats[a.quickFmtIdx])
}

func (a *nativeApp) enqueueURL(rawURL, title, thumb string, fmtOpt FormatOption) {
	st := a.settings.Get()
	_, err := a.engine.Enqueue(rawURL, title, thumb, fmtOpt, st.EmbedThumb, st.EmbedSubs)
	if err != nil {
		a.toast(err.Error())
		return
	}
	a.toast("Added to download queue")
	a.setView(viewQueue)
}

func (a *nativeApp) watchOnline(rawURL, title string, isAudio bool) {
	a.toast("Resolving stream…")
	go func() {
		sURL, resolvedTitle, err := a.engine.ResolveStream(rawURL, isAudio)
		if err != nil {
			a.toast(err.Error())
			return
		}
		if resolvedTitle == "" {
			resolvedTitle = title
		}
		if err := playStreamNative(sURL, resolvedTitle, a.engine.ffmpegDir()); err != nil {
			a.toast(err.Error())
		}
	}()
}

func (a *nativeApp) expandBatch() {
	txt := strings.TrimSpace(getEditText(a.editBatch))
	if txt == "" {
		a.toast("Paste links or a playlist URL first")
		return
	}
	a.mu.Lock()
	a.batchBusy = true
	a.mu.Unlock()
	a.invalidate()
	go func() {
		entries, err := a.engine.ExpandBatch(txt)
		a.mu.Lock()
		a.batchBusy = false
		if err != nil {
			a.mu.Unlock()
			a.toast(err.Error())
			_, _, _ = procPostMessageW.Call(a.hwnd, wmAppBatchOK, 0, 0)
			return
		}
		rows := make([]batchRow, 0, len(entries))
		for _, e := range entries {
			rows = append(rows, batchRow{entry: e, checked: true})
		}
		a.batchRows = rows
		a.mu.Unlock()
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppBatchOK, 0, 0)
	}()
}

func (a *nativeApp) refreshLibraryAsync() {
	flt := a.libFilter
	go func() {
		items, _ := a.engine.ListLibrary(flt)
		a.mu.Lock()
		a.libItems = items
		a.mu.Unlock()
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppLibOK, 0, 0)
	}()
}

func (a *nativeApp) installFFmpegAsync() {
	a.toast("Downloading FFmpeg in background…")
	go func() {
		if err := a.engine.InstallFFmpeg(); err != nil {
			a.toast(err.Error())
		} else {
			a.toast("FFmpeg installed — 1080p/4K & MP3 ready!")
		}
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppRefresh, 0, 0)
	}()
}

func (a *nativeApp) updateYtdlpAsync() {
	a.toast("Updating yt-dlp…")
	go func() {
		msg, err := a.engine.UpdateEngine()
		if err != nil {
			a.toast(err.Error())
		} else {
			a.toast(msg)
		}
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppRefresh, 0, 0)
	}()
}

func (a *nativeApp) browseFolderAsync() {
	cur := a.settings.Get().DownloadDir
	go func() {
		picked, err := pickFolderDialog(cur)
		if err != nil || strings.TrimSpace(picked) == "" {
			return
		}
		st, err := a.settings.ApplyPatch(SettingsPatch{DownloadDir: picked})
		if err != nil {
			a.toast(err.Error())
			return
		}
		a.engine.SetDownloadDir(st.DownloadDir)
		a.toast("Downloads folder updated")
		a.refreshLibraryAsync()
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppRefresh, 0, 0)
	}()
}

func nativeWndProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	a := globalApp
	if a == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wp, lp)
		return r
	}
	if a.tbCreated != 0 && msg == a.tbCreated {
		a.addTrayIcon()
		return 0
	}

	switch msg {
	case wmCreate:
		a.hwnd = hwnd
		a.createControls()
		return 0
	case wmEraseBkgnd:
		return 1
	case wmSize:
		a.layoutControls()
		a.invalidate()
		return 0
	case wmGetMinMaxInfo:
		mmi := (*minMaxInfo)(unsafe.Pointer(lp))
		mmi.PtMinTrackSize.X = a.px(960)
		mmi.PtMinTrackSize.Y = a.px(640)
		return 0
	case wmDpiChanged:
		a.reloadDPI()
		a.invalidate()
		return 0
	case wmCtlColorEdit, wmCtlColorStatic:
		_, _, _ = procSetTextColor.Call(wp, colText)
		_, _, _ = procSetBkColor.Call(wp, colSurface)
		return a.brushEdit
	case wmCommand:
		id := uint32(wp & 0xFFFF)
		code := uint32((wp >> 16) & 0xFFFF)
		if id == idEditLibFlt && code == 0x0300 { // EN_CHANGE
			a.invalidate()
		}
		return 0
	case wmTimer:
		if wp == timerRefresh {
			a.updateTrayTip()
			a.invalidate()
		}
		return 0
	case wmAppRefresh, wmAppSearchOK, wmAppBatchOK, wmAppLibOK, wmAppToast, wmAppThumb:
		a.updateTrayTip()
		a.layoutControls()
		a.invalidate()
		return 0
	case wmAppRestore:
		a.restoreFromTray()
		return 0
	case wmAppQuit:
		a.requestQuit()
		return 0
	case wmAppTray:
		switch uint32(lp & 0xFFFF) {
		case wmLButtonUp, wmLButtonDblClk:
			a.restoreFromTray()
		case wmRButtonUp:
			a.showTrayMenu()
		}
		return 0
	case wmMouseMove:
		a.mouseX = int32(int16(uint16(lp & 0xFFFF)))
		a.mouseY = int32(int16(uint16((lp >> 16) & 0xFFFF)))
		cursorID := uintptr(idcArrow)
		for _, h := range a.hits {
			if ptInRect(a.mouseX, a.mouseY, h.r) && h.cursor {
				cursorID = idcHand
				break
			}
		}
		cur, _, _ := procLoadCursorW.Call(0, cursorID)
		_, _, _ = procSetCursor.Call(cur)
		return 0
	case wmLButtonDown:
		x := int32(int16(uint16(lp & 0xFFFF)))
		y := int32(int16(uint16((lp >> 16) & 0xFFFF)))
		for i := len(a.hits) - 1; i >= 0; i-- {
			if ptInRect(x, y, a.hits[i].r) {
				if a.hits[i].onClick != nil {
					a.hits[i].onClick()
				}
				return 0
			}
		}
		return 0
	case wmMouseWheel:
		delta := int32(int16(uint16(wp >> 16)))
		if a.maxScroll > 0 {
			a.scrollY -= (delta / 120) * a.px(64)
			if a.scrollY < 0 {
				a.scrollY = 0
			}
			if a.scrollY > a.maxScroll {
				a.scrollY = a.maxScroll
			}
			a.layoutControls()
			a.invalidate()
		}
		return 0
	case wmClose:
		if !a.quitting {
			a.hideToTray()
			return 0
		}
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	case wmPaint:
		a.paint()
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wp, lp)
	return r
}

func ptInRect(x, y int32, r rect) bool {
	return x >= r.Left && x <= r.Right && y >= r.Top && y <= r.Bottom
}

func (a *nativeApp) addHit(r rect, fn func()) {
	a.hits = append(a.hits, hitItem{r: r, onClick: fn, cursor: true})
}

func (a *nativeApp) drawBtn(hdc uintptr, r rect, label string, style string, onClick func()) {
	fill := uintptr(colAlt)
	bdr := uintptr(colBorder)
	txt := uintptr(colText)
	switch style {
	case "primary":
		fill, bdr, txt = colText, colText, colBG
	case "outline":
		fill, bdr, txt = colBG, colBorder, colText
	case "accent":
		fill, bdr, txt = colAccSoft, colAccBdr, colText
	case "danger":
		fill, bdr, txt = colSurface, colBorder, colDanger
	case "active":
		fill, bdr, txt = colAlt, colBorderH, colText
	case "chip-active":
		fill, bdr, txt = colText, colText, colBG
	case "chip":
		fill, bdr, txt = colAlt, colBorder, colMuted
	}
	drawRoundBox(hdc, r, a.px(8), fill, bdr)
	drawTextRect(hdc, a.fontBold, label, r, txt, dtCenter|dtVCenter|dtSingleLine)
	if onClick != nil {
		a.addHit(r, onClick)
	}
}

func (a *nativeApp) paint() {
	var ps paintStruct
	hdcWin, _, _ := procBeginPaint.Call(a.hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(a.hwnd, uintptr(unsafe.Pointer(&ps)))

	var rc rect
	_, _, _ = procGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	w, h := rc.Right-rc.Left, rc.Bottom-rc.Top
	if w <= 0 || h <= 0 {
		return
	}
	a.winW, a.winH = w, h

	// Double-buffer for flicker-free native GDI rendering
	memDC, _, _ := procCreateCompatibleDC.Call(hdcWin)
	memBmp, _, _ := procCreateCompatibleBitmap.Call(hdcWin, uintptr(w), uintptr(h))
	oldBmp, _, _ := procSelectObject.Call(memDC, memBmp)
	defer func() {
		_, _, _ = procSelectObject.Call(memDC, oldBmp)
		_, _, _ = procDeleteObject.Call(memBmp)
		_, _, _ = procDeleteDC.Call(memDC)
	}()

	a.hits = a.hits[:0]
	fillSolidRect(memDC, rect{0, 0, w, h}, colBG)

	sb := a.px(228)
	topH := a.px(62)

	// Render scrollable content first, then overdraw fixed sidebar/header cleanly
	contentR := rect{sb, topH, w, h}
	fillSolidRect(memDC, contentR, colBG)
	pad := a.px(24)
	cx := sb + pad
	cw := w - sb - pad*2
	if cw < a.px(320) {
		cw = a.px(320)
	}

	var totalH int32
	switch a.view {
	case viewHome:
		totalH = a.paintHome(memDC, cx, topH+a.px(18)-a.scrollY, cw)
	case viewQueue:
		totalH = a.paintQueue(memDC, cx, topH+a.px(18)-a.scrollY, cw)
	case viewBatch:
		totalH = a.paintBatch(memDC, cx, topH+a.px(18)-a.scrollY, cw)
	case viewLibrary:
		totalH = a.paintLibrary(memDC, cx, topH+a.px(18)-a.scrollY, cw)
	case viewSettings:
		totalH = a.paintSettings(memDC, cx, topH+a.px(18)-a.scrollY, cw)
	}
	viewH := h - topH - a.px(28)
	if totalH > viewH {
		a.maxScroll = totalH - viewH
	} else {
		a.maxScroll = 0
		a.scrollY = 0
	}

	// Fixed Topbar
	fillSolidRect(memDC, rect{sb, 0, w, topH}, colBG)
	fillSolidRect(memDC, rect{sb, topH - 1, w, topH}, colBorder)
	a.paintTopbar(memDC, sb, topH, w)

	// Fixed Sidebar
	fillSolidRect(memDC, rect{0, 0, sb, h}, colBar)
	fillSolidRect(memDC, rect{sb - 1, 0, sb, h}, colBorder)
	a.paintSidebar(memDC, sb, h)

	// Toast notification (bottom-right)
	a.mu.Lock()
	toast := a.toastText
	showToast := toast != "" && time.Now().Before(a.toastUntil)
	a.mu.Unlock()
	if showToast {
		tw := a.px(340)
		tr := rect{w - tw - a.px(20), h - a.px(52), w - a.px(20), h - a.px(16)}
		drawRoundBox(memDC, tr, a.px(8), colSurface, colBorderH)
		drawTextRect(memDC, a.fontBody, toast, rect{tr.Left + a.px(12), tr.Top, tr.Right - a.px(12), tr.Bottom}, colText, dtVCenter|dtSingleLine|dtEndEllip)
	}

	_, _, _ = procBitBlt.Call(hdcWin, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srccopy)
}

func (a *nativeApp) paintSidebar(hdc uintptr, sb, h int32) {
	pad := a.px(14)
	// Brand
	iconSz := a.px(30)
	if a.konIcon != nil {
		drawDIB(hdc, a.konIcon, rect{pad + a.px(2), a.px(18), pad + a.px(2) + iconSz, a.px(18) + iconSz})
	}
	drawTextRect(hdc, a.fontBrand, "KON Media", rect{pad + iconSz + a.px(12), a.px(15), sb - a.px(10), a.px(38)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontSmall, "Native · v"+a.version, rect{pad + iconSz + a.px(12), a.px(37), sb - a.px(10), a.px(53)}, colSubtle, dtLeft|dtSingleLine)

	jobs := a.engine.ListJobs()
	var activeCnt, pausedCnt int
	for _, j := range jobs {
		if j.Status == StatusDownloading || j.Status == StatusQueued || j.Status == StatusMerging {
			activeCnt++
		} else if j.Status == StatusPaused {
			pausedCnt++
		}
	}

	items := []struct {
		id, label string
		badge     string
		live      bool
	}{
		{viewHome, "Home & Search", "", false},
		{viewQueue, "Queue", badgeText(activeCnt, pausedCnt), activeCnt > 0},
		{viewBatch, "Batch / Playlist", "", false},
		{viewLibrary, "Library", "", false},
		{viewSettings, "Settings", "", false},
	}

	y := a.px(74)
	for _, it := range items {
		r := rect{pad, y, sb - pad, y + a.px(38)}
		active := a.view == it.id
		if active {
			drawRoundBox(hdc, r, a.px(8), colAlt, colAlt)
			fillSolidRect(hdc, rect{r.Left, r.Top + a.px(8), r.Left + a.px(3), r.Bottom - a.px(8)}, colAccent)
		}
		col := uintptr(colMuted)
		if active {
			col = colText
		}
		drawTextRect(hdc, a.fontBold, it.label, rect{r.Left + a.px(14), r.Top, r.Right - a.px(36), r.Bottom}, col, dtVCenter|dtSingleLine)
		if it.badge != "" {
			br := rect{r.Right - a.px(36), r.Top + a.px(9), r.Right - a.px(8), r.Bottom - a.px(9)}
			fillC, bdrC := uintptr(colSurface), uintptr(colBorder)
			if it.live {
				fillC, bdrC = colAccSoft, colAccBdr
			}
			drawRoundBox(hdc, br, a.px(4), fillC, bdrC)
			drawTextRect(hdc, a.fontMonoS, it.badge, br, colText, dtCenter|dtVCenter|dtSingleLine)
		}
		id := it.id
		a.addHit(r, func() { a.setView(id) })
		y += a.px(42)
	}

	// Footer engine status + tray notice + Downloads / Quit
	footTop := h - a.px(116)
	fillSolidRect(hdc, rect{pad, footTop, sb - pad, footTop + 1}, colBorder)

	ver, status, ready, ffReady, ffStatus, ffPct, ffBusy := a.engine.EngineState()
	ytCol := uintptr(colWarning)
	ytTxt := "yt-dlp: " + status
	if ready {
		ytCol = colSuccess
		if ver == "" {
			ver = "ready"
		}
		ytTxt = "yt-dlp " + ver
	}
	ffCol := uintptr(colWarning)
	ffTxt := "FFmpeg: " + ffStatus
	if ffReady {
		ffCol = colSuccess
		ffTxt = "FFmpeg ready"
	} else if ffBusy {
		ffTxt = fmt.Sprintf("FFmpeg %d%%", ffPct)
	}

	drawCircle(hdc, pad+a.px(8), footTop+a.px(18), a.px(4), ytCol)
	drawTextRect(hdc, a.fontMonoS, ytTxt, rect{pad + a.px(18), footTop + a.px(10), sb - pad, footTop + a.px(26)}, colMuted, dtVCenter|dtSingleLine|dtEndEllip)

	drawCircle(hdc, pad+a.px(8), footTop+a.px(36), a.px(4), ffCol)
	drawTextRect(hdc, a.fontMonoS, ffTxt, rect{pad + a.px(18), footTop + a.px(28), sb - pad, footTop + a.px(44)}, colMuted, dtVCenter|dtSingleLine|dtEndEllip)

	drawCircle(hdc, pad+a.px(8), footTop+a.px(54), a.px(4), colSuccess)
	drawTextRect(hdc, a.fontMonoS, "Tray server active", rect{pad + a.px(18), footTop + a.px(46), sb - pad, footTop + a.px(62)}, colSubtle, dtVCenter|dtSingleLine|dtEndEllip)

	btnY := footTop + a.px(72)
	btnH := a.px(30)
	quitW := a.px(58)
	a.drawBtn(hdc, rect{pad, btnY, sb - pad - quitW - a.px(6), btnY + btnH}, "Downloads", "outline", func() {
		_ = revealInExplorer(a.engine.GetDownloadDir(), false)
	})
	a.drawBtn(hdc, rect{sb - pad - quitW, btnY, sb - pad, btnY + btnH}, "Quit", "danger", func() {
		a.requestQuit()
	})
}

func badgeText(active, paused int) string {
	if active > 0 {
		return fmt.Sprintf("%d", active)
	}
	if paused > 0 {
		return fmt.Sprintf("%d", paused)
	}
	return ""
}

func (a *nativeApp) paintTopbar(hdc uintptr, sb, topH, w int32) {
	pad := a.px(24)
	cw := w - sb - pad*2
	if a.view == viewHome {
		sw := minI32(cw-a.px(250), a.px(640))
		sr := rect{sb + pad, a.px(13), sb + pad + sw + a.px(24), a.px(49)}
		drawRoundBox(hdc, sr, a.px(8), colSurface, colBorder)
		a.drawBtn(hdc, rect{sr.Right + a.px(8), a.px(13), sr.Right + a.px(88), a.px(49)}, "Search", "primary", func() {
			a.triggerSearch(getEditText(a.editSearch))
		})
	} else {
		titles := map[string]string{
			viewQueue:    "Download Queue",
			viewBatch:    "Batch & Playlist",
			viewLibrary:  "Library",
			viewSettings: "Settings",
		}
		drawTextRect(hdc, a.fontTitle, titles[a.view], rect{sb + pad, 0, sb + pad + a.px(320), topH}, colText, dtVCenter|dtSingleLine)
	}
	a.drawBtn(hdc, rect{w - pad - a.px(108), a.px(14), w - pad, a.px(48)}, "Open folder", "outline", func() {
		_ = revealInExplorer(a.engine.GetDownloadDir(), false)
	})
}

func (a *nativeApp) paintHome(hdc uintptr, x, y, w int32) int32 {
	startY := y
	ver, status, ready, ffReady, ffStatus, ffPct, ffBusy := a.engine.EngineState()
	a.mu.Lock()
	searchMode := a.searchMode
	searchQuery := a.searchQuery
	searchBusy := a.searchBusy
	searchErr := a.searchErr
	results := append([]SearchResult(nil), a.results...)
	clip := a.clipURL
	dismiss := a.dismissClip
	a.mu.Unlock()

	if searchMode {
		drawTextRect(hdc, a.fontMono, fmt.Sprintf("Results for \"%s\" (%d)", searchQuery, len(results)), rect{x, y, x + w - a.px(140), y + a.px(30)}, colMuted, dtVCenter|dtSingleLine|dtEndEllip)
		a.drawBtn(hdc, rect{x + w - a.px(124), y, x + w, y + a.px(30)}, "Back to Home", "outline", func() {
			a.mu.Lock()
			a.searchMode = false
			a.scrollY = 0
			a.mu.Unlock()
			a.layoutControls()
			a.invalidate()
		})
		y += a.px(42)
		if searchBusy {
			drawTextRect(hdc, a.fontBody, "Searching YouTube…", rect{x, y, x + w, y + a.px(40)}, colMuted, dtVCenter|dtSingleLine)
			return (y + a.px(60)) - startY
		}
		if searchErr != "" {
			drawTextRect(hdc, a.fontBody, searchErr, rect{x, y, x + w, y + a.px(40)}, colDanger, dtVCenter|dtSingleLine)
			return (y + a.px(60)) - startY
		}
		cols := int32(3)
		if w < a.px(760) {
			cols = 2
		}
		gap := a.px(14)
		cardW := (w - gap*(cols-1)) / cols
		thumbH := int32(float64(cardW) * 9.0 / 16.0)
		cardH := thumbH + a.px(92)
		for i, it := range results {
			col := int32(i) % cols
			row := int32(i) / cols
			cx := x + col*(cardW+gap)
			cy := y + row*(cardH+gap)
			if cy+cardH >= a.px(40) && cy <= a.winH {
				a.mu.Lock()
				dib := a.thumbs[it.ThumbnailURL]
				a.mu.Unlock()
				tr := rect{cx, cy, cx + cardW, cy + thumbH}
				drawRoundBox(hdc, tr, a.px(8), colSurface, colBorder)
				if dib != nil {
					drawDIB(hdc, dib, tr)
				}
				if it.DurationSec > 0 {
					dur := formatDur(it.DurationSec)
					dr := rect{tr.Right - a.px(56), tr.Bottom - a.px(24), tr.Right - a.px(6), tr.Bottom - a.px(6)}
					fillSolidRect(hdc, dr, colBlack)
					drawTextRect(hdc, a.fontMonoS, dur, dr, colText, dtCenter|dtVCenter|dtSingleLine)
				}
				item := it
				a.addHit(tr, func() { a.enqueueURL(item.URL, item.Title, item.ThumbnailURL, appFormats[a.quickFmtIdx]) })
				drawTextRect(hdc, a.fontBold, it.Title, rect{cx, cy + thumbH + a.px(6), cx + cardW, cy + thumbH + a.px(44)}, colText, dtLeft|dtWordBreak|dtEndEllip)
				drawTextRect(hdc, a.fontSmall, it.Uploader, rect{cx, cy + thumbH + a.px(48), cx + cardW - a.px(140), cy + thumbH + a.px(74)}, colMuted, dtVCenter|dtSingleLine|dtEndEllip)
				a.drawBtn(hdc, rect{cx + cardW - a.px(136), cy + thumbH + a.px(48), cx + cardW - a.px(76), cy + thumbH + a.px(78)}, "Watch", "outline", func() {
					a.watchOnline(item.URL, item.Title, false)
				})
				a.drawBtn(hdc, rect{cx + cardW - a.px(70), cy + thumbH + a.px(48), cx + cardW, cy + thumbH + a.px(78)}, "Get", "primary", func() {
					a.enqueueURL(item.URL, item.Title, item.ThumbnailURL, appFormats[a.quickFmtIdx])
				})
				fillSolidRect(hdc, rect{cx, cy + cardH - 1, cx + cardW, cy + cardH}, colBorder)
			}
		}
		rows := (int32(len(results)) + cols - 1) / cols
		return (y + rows*(cardH+gap)) - startY
	}

	// Clipboard banner
	if clip != "" && clip != dismiss {
		br := rect{x, y, x + w, y + a.px(44)}
		drawRoundBox(hdc, br, a.px(8), colSurface, colAccBdr)
		drawTextRect(hdc, a.fontMonoS, "Copied link: "+clip, rect{br.Left + a.px(14), br.Top, br.Right - a.px(228), br.Bottom}, colMuted, dtVCenter|dtSingleLine|dtEndEllip)
		a.drawBtn(hdc, rect{br.Right - a.px(216), br.Top + a.px(7), br.Right - a.px(154), br.Bottom - a.px(7)}, "MP3", "outline", func() {
			a.dismissClip = clip
			a.enqueueURL(clip, clip, "", formatByID("audio_mp3"))
		})
		a.drawBtn(hdc, rect{br.Right - a.px(146), br.Top + a.px(7), br.Right - a.px(48), br.Bottom - a.px(7)}, "Download", "primary", func() {
			a.dismissClip = clip
			a.enqueueURL(clip, clip, "", appFormats[a.quickFmtIdx])
		})
		a.drawBtn(hdc, rect{br.Right - a.px(40), br.Top + a.px(7), br.Right - a.px(8), br.Bottom - a.px(7)}, "×", "outline", func() {
			a.mu.Lock()
			a.dismissClip = a.clipURL
			a.mu.Unlock()
			a.layoutControls()
			a.invalidate()
		})
		y += a.px(56)
	}

	// FFmpeg setup banner
	if !ffReady {
		br := rect{x, y, x + w, y + a.px(44)}
		drawRoundBox(hdc, br, a.px(8), colWarnBg, colWarning)
		drawTextRect(hdc, a.fontBody, "FFmpeg isn't installed yet. Install once to unlock 1080p/4K merging, MP3 320k, thumbnails, and subtitles.", rect{br.Left + a.px(14), br.Top, br.Right - a.px(140), br.Bottom}, colText, dtVCenter|dtSingleLine|dtEndEllip)
		lbl := "Install FFmpeg"
		if ffBusy {
			lbl = fmt.Sprintf("Installing %d%%", ffPct)
		}
		a.drawBtn(hdc, rect{br.Right - a.px(128), br.Top + a.px(7), br.Right - a.px(10), br.Bottom - a.px(7)}, lbl, "accent", func() {
			if !ffBusy {
				a.installFFmpegAsync()
			}
		})
		y += a.px(56)
	}

	// 4 Stat cards
	jobs := a.engine.ListJobs()
	var activeCnt, pausedCnt int
	var totalSpd int64
	for _, j := range jobs {
		if j.Status == StatusDownloading || j.Status == StatusQueued || j.Status == StatusMerging {
			activeCnt++
			totalSpd += j.SpeedBPS
		} else if j.Status == StatusPaused {
			pausedCnt++
		}
	}
	stats := a.engine.GetLibraryStats()
	gap := a.px(12)
	sw := (w - gap*3) / 4
	sh := a.px(80)
	cards := []struct{ lbl, val, sub string }{
		{"Active queue", fmt.Sprintf("%d", activeCnt), queueSub(activeCnt, pausedCnt, totalSpd)},
		{"Saved media", fmt.Sprintf("%d", stats.TotalFiles), fmt.Sprintf("%d video · %d audio", stats.VideoCount, stats.AudioCount)},
		{"Storage used", formatBytes(stats.TotalBytes), shortFolder(a.engine.GetDownloadDir())},
		{"Media engine", engineHead(ready, ver, status), ffSub(ffReady, ffBusy, ffPct, ffStatus)},
	}
	for i, c := range cards {
		cr := rect{x + int32(i)*(sw+gap), y, x + int32(i)*(sw+gap) + sw, y + sh}
		drawRoundBox(hdc, cr, a.px(10), colSurface, colBorder)
		drawTextRect(hdc, a.fontSmall, c.lbl, rect{cr.Left + a.px(14), cr.Top + a.px(10), cr.Right - a.px(14), cr.Top + a.px(26)}, colMuted, dtLeft|dtSingleLine)
		fnt := a.fontStat
		if i == 3 {
			fnt = a.fontTitle
		}
		drawTextRect(hdc, fnt, c.val, rect{cr.Left + a.px(14), cr.Top + a.px(26), cr.Right - a.px(14), cr.Top + a.px(56)}, colText, dtVCenter|dtSingleLine|dtEndEllip)
		drawTextRect(hdc, a.fontMonoS, c.sub, rect{cr.Left + a.px(14), cr.Top + a.px(56), cr.Right - a.px(14), cr.Bottom - a.px(6)}, colSubtle, dtLeft|dtSingleLine|dtEndEllip)
	}
	y += sh + a.px(14)

	// Main 2-column grid
	leftW := int32(float64(w-a.px(16)) * 0.60)
	rightX := x + leftW + a.px(16)
	rightW := w - leftW - a.px(16)

	// Quick link download panel
	qp := rect{x, y, x + leftW, y + a.px(104)}
	drawRoundBox(hdc, qp, a.px(10), colSurface, colBorder)
	drawTextRect(hdc, a.fontBold, "Quick link download", rect{qp.Left + a.px(16), qp.Top + a.px(12), qp.Right - a.px(16), qp.Top + a.px(34)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontSmall, "YouTube, TikTok, X, Instagram & 1,000+ sites", rect{qp.Left + a.px(16), qp.Top + a.px(14), qp.Right - a.px(16), qp.Top + a.px(34)}, colSubtle, dtRight|dtSingleLine)

	er := rect{qp.Left + a.px(16), qp.Top + a.px(44), qp.Right - a.px(286), qp.Top + a.px(80)}
	drawRoundBox(hdc, er, a.px(8), colSurface, colBorder)
	fmtOpt := appFormats[a.quickFmtIdx]
	a.drawBtn(hdc, rect{er.Right + a.px(8), er.Top, er.Right + a.px(106), er.Bottom}, fmtOpt.Label, "outline", func() {
		a.quickFmtIdx = (a.quickFmtIdx + 1) % len(appFormats)
		a.invalidate()
	})
	a.drawBtn(hdc, rect{er.Right + a.px(114), er.Top, er.Right + a.px(178), er.Bottom}, "Watch", "outline", func() {
		u := strings.TrimSpace(getEditText(a.editQuick))
		if u == "" {
			a.toast("Paste a video URL first")
			return
		}
		a.watchOnline(u, u, appFormats[a.quickFmtIdx].IsAudio)
	})
	a.drawBtn(hdc, rect{er.Right + a.px(186), er.Top, qp.Right - a.px(16), er.Bottom}, "Download", "primary", func() {
		a.quickDownload()
	})

	// Quick explore panel
	ep := rect{x, qp.Bottom + a.px(14), x + leftW, qp.Bottom + a.px(124)}
	drawRoundBox(hdc, ep, a.px(10), colSurface, colBorder)
	drawTextRect(hdc, a.fontBold, "Quick explore", rect{ep.Left + a.px(16), ep.Top + a.px(12), ep.Right - a.px(16), ep.Top + a.px(34)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontSmall, "Click to search YouTube", rect{ep.Left + a.px(16), ep.Top + a.px(14), ep.Right - a.px(16), ep.Top + a.px(34)}, colSubtle, dtRight|dtSingleLine)
	cats := []struct{ lbl, q string }{
		{"Music & Lofi", "lofi hip hop mix"},
		{"4K Nature", "4k nature documentary"},
		{"Anime", "anime opening hd"},
		{"Tech", "tech review 2026"},
		{"Podcasts", "podcast full episode"},
		{"Gaming", "gaming highlights"},
	}
	cxChip := ep.Left + a.px(16)
	cyChip := ep.Top + a.px(44)
	for _, c := range cats {
		cwChip := a.px(int32(len(c.lbl)*8 + 26))
		if cxChip+cwChip > ep.Right-a.px(12) {
			cxChip = ep.Left + a.px(16)
			cyChip += a.px(38)
		}
		q := c.q
		a.drawBtn(hdc, rect{cxChip, cyChip, cxChip + cwChip, cyChip + a.px(30)}, c.lbl, "chip", func() {
			setEditText(a.editSearch, q)
			a.triggerSearch(q)
		})
		cxChip += cwChip + a.px(8)
	}

	// Recent downloads panel (right column)
	rp := rect{rightX, y, rightX + rightW, ep.Bottom}
	drawRoundBox(hdc, rp, a.px(10), colSurface, colBorder)
	drawTextRect(hdc, a.fontBold, "Recent downloads", rect{rp.Left + a.px(16), rp.Top + a.px(12), rp.Right - a.px(80), rp.Top + a.px(34)}, colText, dtLeft|dtSingleLine)
	vr := rect{rp.Right - a.px(74), rp.Top + a.px(10), rp.Right - a.px(12), rp.Top + a.px(34)}
	drawTextRect(hdc, a.fontSmall, "View all", vr, colMuted, dtRight|dtVCenter|dtSingleLine)
	a.addHit(vr, func() { a.setView(viewLibrary) })
	if len(stats.Recent) == 0 {
		drawTextRect(hdc, a.fontBody, "No saved files yet", rect{rp.Left + a.px(16), rp.Top + a.px(40), rp.Right - a.px(16), rp.Bottom - a.px(16)}, colSubtle, dtCenter|dtVCenter|dtSingleLine)
	} else {
		ry := rp.Top + a.px(42)
		for _, it := range stats.Recent {
			if ry+a.px(34) > rp.Bottom-a.px(8) {
				break
			}
			rowR := rect{rp.Left + a.px(12), ry, rp.Right - a.px(12), ry + a.px(32)}
			drawTextRect(hdc, a.fontBody, it.Name, rect{rowR.Left + a.px(4), rowR.Top, rowR.Right - a.px(70), rowR.Bottom}, colText, dtVCenter|dtSingleLine|dtEndEllip)
			drawTextRect(hdc, a.fontMonoS, formatBytes(it.SizeBytes), rect{rowR.Right - a.px(66), rowR.Top, rowR.Right, rowR.Bottom}, colSubtle, dtRight|dtVCenter|dtSingleLine)
			full := filepath.Join(a.engine.GetDownloadDir(), it.Name)
			a.addHit(rowR, func() { _ = openWithDefaultPlayer(full) })
			fillSolidRect(hdc, rect{rowR.Left, rowR.Bottom, rowR.Right, rowR.Bottom + 1}, colBorder)
			ry += a.px(35)
		}
	}

	// Bottom 3 workflow cards
	by := ep.Bottom + a.px(14)
	bw := (w - a.px(24)) / 3
	bh := a.px(88)
	actions := []struct {
		title, desc, target string
	}{
		{"Batch & Playlist", "Paste a YouTube playlist or up to 100 links and queue them all at once.", viewBatch},
		{"Queue Controls", "Pause/resume anytime, run up to 4 parallel downloads, and track live speed.", viewQueue},
		{"Tray & Server", fmt.Sprintf("Always runs %s in the tray when you close the window.", a.serverAddr), viewSettings},
	}
	for i, ac := range actions {
		ar := rect{x + int32(i)*(bw+a.px(12)), by, x + int32(i)*(bw+a.px(12)) + bw, by + bh}
		drawRoundBox(hdc, ar, a.px(10), colSurface, colBorder)
		drawTextRect(hdc, a.fontBold, ac.title, rect{ar.Left + a.px(16), ar.Top + a.px(14), ar.Right - a.px(16), ar.Top + a.px(36)}, colText, dtLeft|dtSingleLine)
		drawTextRect(hdc, a.fontSmall, ac.desc, rect{ar.Left + a.px(16), ar.Top + a.px(40), ar.Right - a.px(16), ar.Bottom - a.px(10)}, colMuted, dtLeft|dtWordBreak)
		t := ac.target
		a.addHit(ar, func() { a.setView(t) })
	}

	return (by + bh + a.px(20)) - startY
}

func (a *nativeApp) paintQueue(hdc uintptr, x, y, w int32) int32 {
	startY := y
	jobs := a.engine.ListJobs()
	var active int
	var spd int64
	for _, j := range jobs {
		if j.Status == StatusDownloading || j.Status == StatusQueued || j.Status == StatusMerging {
			active++
			spd += j.SpeedBPS
		}
	}
	sum := fmt.Sprintf("%d in queue", len(jobs))
	if active > 0 {
		sum = fmt.Sprintf("%d active · %d total", active, len(jobs))
	}
	drawTextRect(hdc, a.fontMono, sum, rect{x, y, x + a.px(220), y + a.px(34)}, colMuted, dtVCenter|dtSingleLine)
	if spd > 0 {
		drawTextRect(hdc, a.fontMono, formatBytes(spd)+"/s", rect{x + a.px(220), y, x + a.px(360), y + a.px(34)}, colSuccess, dtVCenter|dtSingleLine)
	}
	a.drawBtn(hdc, rect{x + w - a.px(316), y, x + w - a.px(224), y + a.px(32)}, "Pause all", "outline", func() {
		_ = a.engine.Action("", "pause_all")
		a.invalidate()
	})
	a.drawBtn(hdc, rect{x + w - a.px(216), y, x + w - a.px(116), y + a.px(32)}, "Resume all", "outline", func() {
		_ = a.engine.Action("", "resume_all")
		a.invalidate()
	})
	a.drawBtn(hdc, rect{x + w - a.px(108), y, x + w, y + a.px(32)}, "Clear done", "outline", func() {
		_ = a.engine.Action("", "clear")
		a.invalidate()
	})
	y += a.px(44)
	fillSolidRect(hdc, rect{x, y, x + w, y + 1}, colBorder)
	y += a.px(10)

	if len(jobs) == 0 {
		drawTextRect(hdc, a.fontBody, "Download queue is empty — search a video or use Batch / Playlist.", rect{x, y, x + w, y + a.px(120)}, colSubtle, dtCenter|dtVCenter|dtSingleLine)
		return (y + a.px(120)) - startY
	}

	for _, j := range jobs {
		rowH := a.px(92)
		if y+rowH >= a.px(40) && y <= a.winH {
			ytID := extractYouTubeID("", j.URL)
			dib := a.getThumb(j.ThumbnailURL, ytID)
			if dib == nil && (j.ThumbnailURL != "" || ytID != "") {
				a.fetchThumbAsync(j.ThumbnailURL, ytID)
			}
			tw, th := a.px(88), a.px(50)
			tr := rect{x, y + a.px(8), x + tw, y + a.px(8) + th}
			drawRoundBox(hdc, tr, a.px(6), colSurface, colBorder)
			if dib != nil {
				drawDIB(hdc, dib, rect{tr.Left + 1, tr.Top + 1, tr.Right - 1, tr.Bottom - 1})
			} else {
				drawTextRect(hdc, a.fontSmall, "▶", tr, colSubtle, dtCenter|dtVCenter|dtSingleLine)
			}
			tx := tr.Right + a.px(14)
			drawTextRect(hdc, a.fontBold, j.Title, rect{tx, y + a.px(8), x + w - a.px(250), y + a.px(30)}, colText, dtVCenter|dtSingleLine|dtEndEllip)
			stCol := uintptr(colText)
			switch j.Status {
			case StatusPaused:
				stCol = colWarning
			case StatusCompleted:
				stCol = colSuccess
			case StatusFailed:
				stCol = colDanger
			}
			meta := fmt.Sprintf("%s  ·  %s  ·  %.0f%%", strings.ToUpper(j.Format.Ext), capWord(string(j.Status)), j.Progress)
			drawTextRect(hdc, a.fontMonoS, meta, rect{tx, y + a.px(30), x + w - a.px(250), y + a.px(48)}, stCol, dtVCenter|dtSingleLine)

			// Buttons on right
			bx := x + w
			jobID := j.ID
			outName := j.OutputName
			if j.Status == StatusDownloading || j.Status == StatusQueued {
				a.drawBtn(hdc, rect{bx - a.px(74), y + a.px(14), bx, y + a.px(44)}, "Pause", "outline", func() {
					_ = a.engine.Action(jobID, "pause")
					a.invalidate()
				})
				bx -= a.px(82)
			} else if j.Status == StatusPaused {
				a.drawBtn(hdc, rect{bx - a.px(80), y + a.px(14), bx, y + a.px(44)}, "Resume", "primary", func() {
					_ = a.engine.Action(jobID, "resume")
					a.invalidate()
				})
				bx -= a.px(88)
			}
			if j.Status == StatusDownloading || j.Status == StatusQueued || j.Status == StatusPaused || j.Status == StatusMerging {
				a.drawBtn(hdc, rect{bx - a.px(74), y + a.px(14), bx, y + a.px(44)}, "Cancel", "outline", func() {
					_ = a.engine.Action(jobID, "cancel")
					a.invalidate()
				})
			} else if j.Status == StatusFailed || j.Status == StatusCancelled {
				a.drawBtn(hdc, rect{bx - a.px(74), y + a.px(14), bx, y + a.px(44)}, "Dismiss", "outline", func() {
					_ = a.engine.Action(jobID, "dismiss")
					a.invalidate()
				})
				bx -= a.px(82)
				a.drawBtn(hdc, rect{bx - a.px(68), y + a.px(14), bx, y + a.px(44)}, "Retry", "primary", func() {
					_ = a.engine.Action(jobID, "retry")
					a.invalidate()
				})
			} else if j.Status == StatusCompleted && outName != "" {
				a.drawBtn(hdc, rect{bx - a.px(76), y + a.px(14), bx, y + a.px(44)}, "Dismiss", "outline", func() {
					_ = a.engine.Action(jobID, "dismiss")
					a.invalidate()
				})
				bx -= a.px(84)
				a.drawBtn(hdc, rect{bx - a.px(70), y + a.px(14), bx, y + a.px(44)}, "Folder", "outline", func() {
					_ = revealInExplorer(filepath.Join(a.engine.GetDownloadDir(), outName), true)
				})
				bx -= a.px(78)
				a.drawBtn(hdc, rect{bx - a.px(64), y + a.px(14), bx, y + a.px(44)}, "Play", "primary", func() {
					_ = openWithDefaultPlayer(filepath.Join(a.engine.GetDownloadDir(), outName))
				})
			}

			// Progress bar
			pct := j.Progress
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			pbr := rect{x, y + a.px(64), x + w, y + a.px(69)}
			fillSolidRect(hdc, pbr, colBorder)
			fillW := int32(float64(w) * pct / 100.0)
			if fillW > 0 {
				fillSolidRect(hdc, rect{pbr.Left, pbr.Top, pbr.Left + fillW, pbr.Bottom}, stCol)
			}
			foot := j.SpeedText
			if j.EtaText != "" {
				foot += "  ·  " + j.EtaText + " left"
			}
			if j.Status == StatusFailed && j.Error != "" {
				foot = j.Error
			} else if j.Status == StatusCompleted {
				foot = j.OutputName
			}
			drawTextRect(hdc, a.fontMonoS, foot, rect{x, y + a.px(72), x + w, y + a.px(88)}, colMuted, dtVCenter|dtSingleLine|dtEndEllip)
			fillSolidRect(hdc, rect{x, y + rowH - 1, x + w, y + rowH}, colBorder)
		}
		y += rowH
	}
	return y - startY
}

func (a *nativeApp) paintBatch(hdc uintptr, x, y, w int32) int32 {
	startY := y
	pr := rect{x, y, x + w, y + a.px(236)}
	drawRoundBox(hdc, pr, a.px(10), colSurface, colBorder)
	drawTextRect(hdc, a.fontBold, "Paste a playlist URL or multiple links (one per line)", rect{pr.Left + a.px(16), pr.Top + a.px(12), pr.Right - a.px(120), pr.Top + a.px(34)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontMonoS, "Up to 100 items", rect{pr.Right - a.px(116), pr.Top + a.px(14), pr.Right - a.px(16), pr.Top + a.px(34)}, colSubtle, dtRight|dtSingleLine)

	er := rect{pr.Left + a.px(14), pr.Top + a.px(38), pr.Right - a.px(14), pr.Top + a.px(180)}
	drawRoundBox(hdc, er, a.px(8), colSurface, colBorder)

	a.mu.Lock()
	busy := a.batchBusy
	rows := append([]batchRow(nil), a.batchRows...)
	a.mu.Unlock()

	btnY := pr.Top + a.px(192)
	loadLbl := "Load links"
	if busy {
		loadLbl = "Loading…"
	}
	a.drawBtn(hdc, rect{pr.Left + a.px(16), btnY, pr.Left + a.px(126), btnY + a.px(32)}, loadLbl, "primary", func() {
		if !busy {
			a.expandBatch()
		}
	})
	bf := appFormats[a.batchFmtIdx]
	a.drawBtn(hdc, rect{pr.Left + a.px(136), btnY, pr.Left + a.px(252), btnY + a.px(32)}, bf.Label, "outline", func() {
		a.batchFmtIdx = (a.batchFmtIdx + 1) % len(appFormats)
		a.invalidate()
	})
	if len(rows) > 0 {
		sel := 0
		for _, r := range rows {
			if r.checked {
				sel++
			}
		}
		a.drawBtn(hdc, rect{pr.Left + a.px(262), btnY, pr.Left + a.px(356), btnY + a.px(32)}, "Toggle all", "outline", func() {
			a.mu.Lock()
			all := true
			for _, r := range a.batchRows {
				if !r.checked {
					all = false
					break
				}
			}
			for i := range a.batchRows {
				a.batchRows[i].checked = !all
			}
			a.mu.Unlock()
			a.invalidate()
		})
		a.drawBtn(hdc, rect{pr.Right - a.px(196), btnY, pr.Right - a.px(16), btnY + a.px(32)}, fmt.Sprintf("Download %d selected", sel), "accent", func() {
			st := a.settings.Get()
			f := appFormats[a.batchFmtIdx]
			a.mu.Lock()
			picked := append([]batchRow(nil), a.batchRows...)
			a.mu.Unlock()
			added := 0
			for _, br := range picked {
				if !br.checked {
					continue
				}
				if _, err := a.engine.Enqueue(br.entry.URL, br.entry.Title, br.entry.Thumbnail, f, st.EmbedThumb, st.EmbedSubs); err == nil {
					added++
				}
			}
			a.toast(fmt.Sprintf("Queued %d downloads", added))
			a.setView(viewQueue)
		})
	}

	y = pr.Bottom + a.px(16)
	for i, br := range rows {
		rr := rect{x, y, x + w, y + a.px(38)}
		box := rect{rr.Left + a.px(6), rr.Top + a.px(11), rr.Left + a.px(22), rr.Top + a.px(27)}
		fillC := uintptr(colSurface)
		if br.checked {
			fillC = colAccent
		}
		drawRoundBox(hdc, box, a.px(3), fillC, colBorderH)
		idx := i
		a.addHit(rr, func() {
			a.mu.Lock()
			if idx < len(a.batchRows) {
				a.batchRows[idx].checked = !a.batchRows[idx].checked
			}
			a.mu.Unlock()
			a.invalidate()
		})
		lbl := br.entry.Title
		if lbl == "" {
			lbl = br.entry.URL
		}
		drawTextRect(hdc, a.fontBody, lbl, rect{box.Right + a.px(12), rr.Top, rr.Right - a.px(70), rr.Bottom}, colText, dtVCenter|dtSingleLine|dtEndEllip)
		drawTextRect(hdc, a.fontMonoS, formatDur(br.entry.DurationSec), rect{rr.Right - a.px(66), rr.Top, rr.Right, rr.Bottom}, colSubtle, dtRight|dtVCenter|dtSingleLine)
		fillSolidRect(hdc, rect{rr.Left, rr.Bottom - 1, rr.Right, rr.Bottom}, colBorder)
		y += a.px(38)
	}
	return y - startY
}

func (a *nativeApp) paintLibrary(hdc uintptr, x, y, w int32) int32 {
	startY := y
	chips := []struct{ id, lbl string }{
		{"all", "All"},
		{"video", "Video"},
		{"audio", "Audio"},
	}
	cx := x
	for _, c := range chips {
		st := "chip"
		if a.libFilter == c.id {
			st = "chip-active"
		}
		cw := a.px(68)
		id := c.id
		a.drawBtn(hdc, rect{cx, y, cx + cw, y + a.px(32)}, c.lbl, st, func() {
			a.libFilter = id
			a.refreshLibraryAsync()
			a.invalidate()
		})
		cx += cw + a.px(8)
	}
	fr := rect{x + w - a.px(310), y, x + w - a.px(96), y + a.px(32)}
	drawRoundBox(hdc, fr, a.px(8), colSurface, colBorder)
	a.drawBtn(hdc, rect{x + w - a.px(86), y, x + w, y + a.px(32)}, "Refresh", "outline", func() {
		a.refreshLibraryAsync()
	})
	y += a.px(46)
	fillSolidRect(hdc, rect{x, y, x + w, y + 1}, colBorder)
	y += a.px(6)

	flt := strings.ToLower(strings.TrimSpace(getEditText(a.editLibFlt)))
	a.mu.Lock()
	all := append([]LibraryItem(nil), a.libItems...)
	a.mu.Unlock()
	var items []LibraryItem
	for _, it := range all {
		if flt == "" || strings.Contains(strings.ToLower(it.Name), flt) {
			items = append(items, it)
		}
	}
	if len(items) == 0 {
		drawTextRect(hdc, a.fontBody, "No saved media yet.", rect{x, y, x + w, y + a.px(120)}, colSubtle, dtCenter|dtVCenter|dtSingleLine)
		return (y + a.px(120)) - startY
	}
	for _, it := range items {
		rh := a.px(56)
		if y+rh >= a.px(40) && y <= a.winH {
			tag := "♪"
			if it.IsVideo {
				tag = "▶"
			}
			tile := rect{x, y + a.px(8), x + a.px(40), y + a.px(48)}
			drawRoundBox(hdc, tile, a.px(8), colSurface, colBorder)
			drawTextRect(hdc, a.fontBold, tag, tile, colMuted, dtCenter|dtVCenter|dtSingleLine)
			full := filepath.Join(a.engine.GetDownloadDir(), it.Name)
			a.addHit(tile, func() { _ = openWithDefaultPlayer(full) })
			drawTextRect(hdc, a.fontBold, it.Name, rect{x + a.px(54), y + a.px(8), x + w - a.px(250), y + a.px(30)}, colText, dtVCenter|dtSingleLine|dtEndEllip)
			drawTextRect(hdc, a.fontMonoS, fmt.Sprintf("%s  ·  %s", it.Ext, formatBytes(it.SizeBytes)), rect{x + a.px(54), y + a.px(30), x + w - a.px(250), y + a.px(48)}, colSubtle, dtVCenter|dtSingleLine)
			name := it.Name
			a.drawBtn(hdc, rect{x + w - a.px(238), y + a.px(13), x + w - a.px(174), y + a.px(43)}, "Play", "primary", func() {
				_ = openWithDefaultPlayer(full)
			})
			a.drawBtn(hdc, rect{x + w - a.px(166), y + a.px(13), x + w - a.px(94), y + a.px(43)}, "Folder", "outline", func() {
				_ = revealInExplorer(full, true)
			})
			a.drawBtn(hdc, rect{x + w - a.px(86), y + a.px(13), x + w, y + a.px(43)}, "Delete", "danger", func() {
				if err := os.Remove(full); err != nil {
					a.toast(err.Error())
				} else {
					a.toast("Deleted " + name)
				}
				a.refreshLibraryAsync()
			})
			fillSolidRect(hdc, rect{x, y + rh - 1, x + w, y + rh}, colBorder)
		}
		y += rh
	}
	return y - startY
}

func (a *nativeApp) paintSettings(hdc uintptr, x, y, w int32) int32 {
	startY := y
	st := a.settings.Get()
	leftW := int32(float64(w-a.px(16)) * 0.56)
	rightX := x + leftW + a.px(16)
	rightW := w - leftW - a.px(16)

	// Left panel: Downloads & quality
	lp := rect{x, y, x + leftW, y + a.px(404)}
	drawRoundBox(hdc, lp, a.px(10), colSurface, colBorder)
	drawTextRect(hdc, a.fontBold, "Downloads & quality", rect{lp.Left + a.px(18), lp.Top + a.px(14), lp.Right - a.px(18), lp.Top + a.px(36)}, colText, dtLeft|dtSingleLine)
	ry := lp.Top + a.px(46)
	drawTextRect(hdc, a.fontBody, "Default quality", rect{lp.Left + a.px(18), ry, lp.Right - a.px(18), ry + a.px(22)}, colText, dtLeft|dtSingleLine)
	ry += a.px(28)
	qx := lp.Left + a.px(18)
	for i, f := range appFormats {
		sty := "chip"
		if st.DefaultQuality == f.ID {
			sty = "chip-active"
		}
		cw := a.px(int32(len(f.ID)*7 + 34))
		if f.ID == "best" {
			cw = a.px(74)
		}
		lbl := strings.ToUpper(f.ID)
		switch f.ID {
		case "best":
			lbl = "4K/Best"
		case "audio_mp3":
			lbl = "MP3"
			cw = a.px(56)
		case "audio_m4a":
			lbl = "M4A"
			cw = a.px(56)
		}
		if qx+cw > lp.Right-a.px(16) {
			break
		}
		fid := f.ID
		idx := i
		a.drawBtn(hdc, rect{qx, ry, qx + cw, ry + a.px(30)}, lbl, sty, func() {
			_, _ = a.settings.ApplyPatch(SettingsPatch{DefaultQuality: fid})
			a.quickFmtIdx = idx
			a.batchFmtIdx = idx
			a.toast("Default quality updated")
			a.invalidate()
		})
		qx += cw + a.px(8)
	}
	ry += a.px(46)
	fillSolidRect(hdc, rect{lp.Left + a.px(18), ry, lp.Right - a.px(18), ry + 1}, colBorder)
	ry += a.px(14)

	// Folder row
	drawTextRect(hdc, a.fontBody, "Downloads folder", rect{lp.Left + a.px(18), ry, lp.Right - a.px(170), ry + a.px(20)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontMonoS, st.DownloadDir, rect{lp.Left + a.px(18), ry + a.px(22), lp.Right - a.px(170), ry + a.px(42)}, colSubtle, dtLeft|dtSingleLine|dtEndEllip)
	a.drawBtn(hdc, rect{lp.Right - a.px(162), ry + a.px(8), lp.Right - a.px(84), ry + a.px(38)}, "Browse…", "outline", func() {
		a.browseFolderAsync()
	})
	a.drawBtn(hdc, rect{lp.Right - a.px(76), ry + a.px(8), lp.Right - a.px(18), ry + a.px(38)}, "Open", "outline", func() {
		_ = revealInExplorer(a.engine.GetDownloadDir(), false)
	})
	ry += a.px(56)
	fillSolidRect(hdc, rect{lp.Left + a.px(18), ry, lp.Right - a.px(18), ry + 1}, colBorder)
	ry += a.px(14)

	// Concurrency row (1-4)
	drawTextRect(hdc, a.fontBody, "Simultaneous downloads", rect{lp.Left + a.px(18), ry, lp.Right - a.px(180), ry + a.px(28)}, colText, dtVCenter|dtSingleLine)
	for n := 1; n <= 4; n++ {
		sty := "chip"
		if st.MaxConcurrent == n {
			sty = "chip-active"
		}
		nv := n
		bx := lp.Right - a.px(18) - int32(4-n+1)*a.px(38) + a.px(6)
		a.drawBtn(hdc, rect{bx, ry, bx + a.px(32), ry + a.px(30)}, fmt.Sprintf("%d", n), sty, func() {
			next := nv
			_, _ = a.settings.ApplyPatch(SettingsPatch{MaxConcurrent: &next})
			a.engine.SetMaxWorkers(next)
			a.toast(fmt.Sprintf("Concurrency set to %d", next))
			a.invalidate()
		})
	}
	ry += a.px(46)
	fillSolidRect(hdc, rect{lp.Left + a.px(18), ry, lp.Right - a.px(18), ry + 1}, colBorder)
	ry += a.px(14)

	// Embed thumbnail toggle
	ry = a.paintToggleRow(hdc, lp.Left+a.px(18), lp.Right-a.px(18), ry, "Embed cover thumbnail", "Requires FFmpeg", st.EmbedThumb, func() {
		next := !st.EmbedThumb
		_, _ = a.settings.ApplyPatch(SettingsPatch{EmbedThumb: &next})
		a.invalidate()
	})
	ry = a.paintToggleRow(hdc, lp.Left+a.px(18), lp.Right-a.px(18), ry, "Embed English subtitles", "Requires FFmpeg", st.EmbedSubs, func() {
		next := !st.EmbedSubs
		_, _ = a.settings.ApplyPatch(SettingsPatch{EmbedSubs: &next})
		a.invalidate()
	})

	// Right column: System & engines + PK Intelligence About
	rp := rect{rightX, y, rightX + rightW, y + a.px(344)}
	drawRoundBox(hdc, rp, a.px(10), colSurface, colBorder)
	drawTextRect(hdc, a.fontBold, "System, server & engines", rect{rp.Left + a.px(18), rp.Top + a.px(14), rp.Right - a.px(18), rp.Top + a.px(36)}, colText, dtLeft|dtSingleLine)
	sy := rp.Top + a.px(46)

	sy = a.paintToggleRow(hdc, rp.Left+a.px(18), rp.Right-a.px(18), sy, "Start with Windows", "Runs quietly in system tray", st.AutoStartup, func() {
		next := !st.AutoStartup
		if _, err := a.settings.ApplyPatch(SettingsPatch{AutoStartup: &next}); err != nil {
			a.toast(err.Error())
		} else if next {
			a.toast("Added to Windows startup")
		} else {
			a.toast("Removed from Windows startup")
		}
		a.invalidate()
	})

	ver, status, ready, ffReady, ffStatus, ffPct, ffBusy := a.engine.EngineState()
	drawTextRect(hdc, a.fontBody, "yt-dlp engine", rect{rp.Left + a.px(18), sy, rp.Right - a.px(110), sy + a.px(20)}, colText, dtLeft|dtSingleLine)
	ytSub := status
	if ready {
		ytSub = "Ready · " + ver
	}
	drawTextRect(hdc, a.fontMonoS, ytSub, rect{rp.Left + a.px(18), sy + a.px(20), rp.Right - a.px(110), sy + a.px(38)}, colSubtle, dtLeft|dtSingleLine)
	a.drawBtn(hdc, rect{rp.Right - a.px(98), sy + a.px(4), rp.Right - a.px(18), sy + a.px(34)}, "Update", "primary", func() {
		a.updateYtdlpAsync()
	})
	sy += a.px(50)
	fillSolidRect(hdc, rect{rp.Left + a.px(18), sy, rp.Right - a.px(18), sy + 1}, colBorder)
	sy += a.px(12)

	drawTextRect(hdc, a.fontBody, "FFmpeg (1080p / 4K / MP3)", rect{rp.Left + a.px(18), sy, rp.Right - a.px(110), sy + a.px(20)}, colText, dtLeft|dtSingleLine)
	ffLbl := "Install"
	ffTxt := ffStatus
	if ffReady {
		ffLbl = "Reinstall"
		ffTxt = "Installed & ready"
	} else if ffBusy {
		ffLbl = fmt.Sprintf("%d%%", ffPct)
		ffTxt = fmt.Sprintf("Downloading %d%%…", ffPct)
	}
	drawTextRect(hdc, a.fontMonoS, ffTxt, rect{rp.Left + a.px(18), sy + a.px(20), rp.Right - a.px(110), sy + a.px(38)}, colSubtle, dtLeft|dtSingleLine)
	a.drawBtn(hdc, rect{rp.Right - a.px(98), sy + a.px(4), rp.Right - a.px(18), sy + a.px(34)}, ffLbl, "accent", func() {
		if !ffBusy {
			a.installFFmpegAsync()
		}
	})
	sy += a.px(50)
	fillSolidRect(hdc, rect{rp.Left + a.px(18), sy, rp.Right - a.px(18), sy + 1}, colBorder)
	sy += a.px(12)

	drawTextRect(hdc, a.fontBody, "Built-in local server", rect{rp.Left + a.px(18), sy, rp.Right - a.px(18), sy + a.px(20)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontMonoS, "Running at "+a.serverAddr+" (stays live in tray)", rect{rp.Left + a.px(18), sy + a.px(20), rp.Right - a.px(18), sy + a.px(38)}, colSuccess, dtLeft|dtSingleLine|dtEndEllip)
	sy += a.px(48)
	fillSolidRect(hdc, rect{rp.Left + a.px(18), sy, rp.Right - a.px(18), sy + 1}, colBorder)
	sy += a.px(12)

	instDir := installDirPath()
	drawTextRect(hdc, a.fontBody, "Installed on this PC", rect{rp.Left + a.px(18), sy, rp.Right - a.px(110), sy + a.px(20)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontMonoS, instDir, rect{rp.Left + a.px(18), sy + a.px(20), rp.Right - a.px(110), sy + a.px(38)}, colSubtle, dtLeft|dtSingleLine|dtEndEllip)
	a.drawBtn(hdc, rect{rp.Right - a.px(98), sy + a.px(4), rp.Right - a.px(18), sy + a.px(34)}, "Uninstall", "danger", func() {
		go func() {
			if runUninstall(8899, false) {
				_, _, _ = procPostMessageW.Call(a.hwnd, wmAppQuit, 0, 0)
			}
		}()
	})

	// PK Intelligence About card
	ap := rect{rightX, rp.Bottom + a.px(14), rightX + rightW, rp.Bottom + a.px(96)}
	drawRoundBox(hdc, ap, a.px(10), colSurface, colBorder)
	if a.pkLogo != nil {
		lsz := a.px(48)
		drawDIB(hdc, a.pkLogo, rect{ap.Left + a.px(16), ap.Top + a.px(17), ap.Left + a.px(16) + lsz, ap.Top + a.px(17) + lsz})
	}
	drawTextRect(hdc, a.fontSmall, "Made by", rect{ap.Left + a.px(78), ap.Top + a.px(16), ap.Right - a.px(16), ap.Top + a.px(30)}, colSubtle, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontTitle, "PK Intelligence", rect{ap.Left + a.px(78), ap.Top + a.px(30), ap.Right - a.px(16), ap.Top + a.px(52)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontMonoS, "KON Media Native Win32 v"+a.version, rect{ap.Left + a.px(78), ap.Top + a.px(52), ap.Right - a.px(16), ap.Top + a.px(70)}, colMuted, dtLeft|dtSingleLine)

	return (maxI32(lp.Bottom, ap.Bottom) + a.px(24)) - startY
}

func (a *nativeApp) paintToggleRow(hdc uintptr, left, right, y int32, label, desc string, on bool, onClick func()) int32 {
	drawTextRect(hdc, a.fontBody, label, rect{left, y, right - a.px(60), y + a.px(20)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontSmall, desc, rect{left, y + a.px(20), right - a.px(60), y + a.px(38)}, colSubtle, dtLeft|dtSingleLine)
	tr := rect{right - a.px(44), y + a.px(7), right, y + a.px(29)}
	bg, bdr, knob := uintptr(colAlt), uintptr(colBorder), uintptr(colMuted)
	kx := tr.Left + a.px(11)
	if on {
		bg, bdr, knob = colText, colText, colBG
		kx = tr.Right - a.px(11)
	}
	drawRoundBox(hdc, tr, a.px(22), bg, bdr)
	drawCircle(hdc, kx, (tr.Top+tr.Bottom)/2, a.px(7), knob)
	a.addHit(rect{tr.Left - a.px(6), tr.Top - a.px(6), tr.Right + a.px(6), tr.Bottom + a.px(6)}, onClick)
	ny := y + a.px(48)
	fillSolidRect(hdc, rect{left, ny, right, ny + 1}, colBorder)
	return ny + a.px(12)
}

func queueSub(active, paused int, spd int64) string {
	if active > 0 && spd > 0 {
		return formatBytes(spd) + "/s"
	}
	if paused > 0 {
		return fmt.Sprintf("%d paused", paused)
	}
	return "Idle"
}

func engineHead(ready bool, ver, status string) string {
	if ready {
		if ver != "" {
			return ver
		}
		return "Ready"
	}
	return status
}

func ffSub(ready, busy bool, pct int, status string) string {
	if ready {
		return "FFmpeg: Ready"
	}
	if busy {
		return fmt.Sprintf("FFmpeg: %d%%", pct)
	}
	return "FFmpeg: " + status
}

func shortFolder(p string) string {
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '\\' || r == '/' })
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "\\" + parts[len(parts)-1]
	}
	return p
}

func formatDur(sec int64) string {
	if sec <= 0 {
		return ""
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

func capWord(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
