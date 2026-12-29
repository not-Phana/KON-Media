//go:build windows

package main

import (
	"fmt"
	"io"
	"math"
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
	trayMenuUpdate    = 2007
	trayMenuQuit      = 2006

	timerRefresh = 1
	timerAnim    = 2
	trayIconID   = 1
)

type hitItem struct {
	r       rect
	tip     string
	onClick func()
	cursor  bool
}

type batchRow struct {
	entry   BatchEntry
	checked bool
}

type ctrlState struct {
	init bool
	show bool
	x, y int32
	w, h int32
}

type nativeApp struct {
	engine      *MediaEngine
	settings    *SettingsStore
	updater     *AppUpdater
	version     string
	serverAddr  string
	startHidden bool
	onQuit      func()

	hwnd       uintptr
	hInstance  uintptr
	hIcon      uintptr
	dpi        int
	winW       int32
	winH       int32
	trayAdded  bool
	trayTipped bool
	tbCreated  uint32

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
	ctrlCache   map[uintptr]ctrlState
	quickFmtIdx int
	batchFmtIdx int

	konIcon *dibImage
	pkLogo  *dibImage

	mu              sync.Mutex
	view            string
	searchMode      bool
	searchQuery     string
	searchBusy      bool
	searchErr       string
	results         []SearchResult
	batchBusy       bool
	batchRows       []batchRow
	libFilter       string
	libItems        []LibraryItem
	libStats        LibraryStats
	toastText       string
	toastUntil      time.Time
	clipURL         string
	dismissClip     string
	pendingBatchURL string
	thumbs          map[string]*dibImage
	thumbsFlight    map[string]bool
	thumbsFail      map[string]time.Time
	thumbClient     *http.Client

	scrollY      int32
	maxScroll    int32
	mouseX       int32
	mouseY       int32
	mouseInside  bool
	mouseTracked bool
	cursorID     uintptr
	hoverTip     string
	tipText      string
	tipX         int32
	tipY         int32
	tipFade      float64
	animActive   bool
	animLast     time.Time
	refreshTick  int
	navPos       float64
	navHover     [5]float64
	botHover     [2]float64
	viewEnter    float64
	pulsePhase   float64
	jobPctAnim   map[string]float64
	hitClip      rect
	hits         []hitItem
	quitting     bool
}

var (
	globalApp  *nativeApp
	appFormats = defaultFormats()
	navOrder   = []string{viewHome, viewQueue, viewBatch, viewLibrary, viewSettings}
)

func navIndex(view string) int {
	for i, id := range navOrder {
		if id == view {
			return i
		}
	}
	return 0
}

func easeOutCubic(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	u := 1 - t
	return 1 - u*u*u
}

func runNativeApp(engine *MediaEngine, settings *SettingsStore, updater *AppUpdater, version, serverAddr string, startHidden, justInstalled bool, onQuit func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	setAppUserModelID()
	hInst, _, _ := procGetModuleHandleW.Call(0)
	hIcon, _, _ := procLoadImageW.Call(hInst, 1, imageIcon, 0, 0, lrDefaultSz|lrShared)
	hCursor, _, _ := procLoadCursorW.Call(0, idcArrow)

	app := &nativeApp{
		engine:       engine,
		settings:     settings,
		updater:      updater,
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
		ctrlCache:    map[uintptr]ctrlState{},
		thumbs:       map[string]*dibImage{},
		thumbsFlight: map[string]bool{},
		thumbsFail:   map[string]time.Time{},
		thumbClient:  &http.Client{Timeout: 8 * time.Second},
		jobPctAnim:   map[string]float64{},
		cursorID:     idcArrow,
		viewEnter:    1.0,
		mouseX:       -1,
		mouseY:       -1,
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

	w, h := int32(1320), int32(840)
	sw, _, _ := procGetSystemMetrics.Call(smCxScreen)
	sh, _, _ := procGetSystemMetrics.Call(smCyScreen)
	if sw > 0 && int32(sw)-60 < w {
		w = int32(sw) - 60
	}
	if sh > 0 && int32(sh)-80 < h {
		h = int32(sh) - 80
	}
	if w < 900 {
		w = 900
	}
	if h < 600 {
		h = 600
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
	// Force Windows to re-run WM_NCCALCSIZE so the default text title bar disappears cleanly.
	_, _, _ = procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, 0x0001|0x0002|0x0004|0x0020) // NOSIZE|NOMOVE|NOZORDER|FRAMECHANGED
	if hIcon != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hIcon)
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hIcon)
	}

	app.addTrayIcon()
	app.refreshLibraryAsync()
	_, _, _ = procSetTimer.Call(hwnd, timerRefresh, 1000, 0)

	if justInstalled {
		app.showTrayBalloon("KON Media installed on this PC", "Added to Start Menu, Desktop, and Settings → Apps.")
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
			if isCtrlDown() && (msg.WParam == 'K' || msg.WParam == 'k') {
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
			if msg.WParam == 0x1B && msg.Hwnd == app.editSearch { // VK_ESCAPE
				if app.searchMode || app.searchBusy || getEditText(app.editSearch) != "" {
					app.clearSearchMode()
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

func shortFmtLabel(id string) string {
	switch id {
	case "best":
		return "4K"
	case "1080":
		return "1080p"
	case "720":
		return "720p"
	case "480":
		return "480p"
	case "audio_mp3":
		return "MP3"
	case "audio_m4a":
		return "M4A"
	default:
		return id
	}
}

func isCtrlDown() bool {
	r, _, _ := procGetKeyState.Call(0x11)
	return (uint16(r) & 0x8000) != 0
}

func (a *nativeApp) px(v int32) int32 {
	if v >= 0 {
		return int32(float64(v)*float64(a.dpi)/96.0 + 0.5)
	}
	return int32(float64(v)*float64(a.dpi)/96.0 - 0.5)
}

func (a *nativeApp) stroke() int32 {
	s := int32(float64(1.6) * float64(a.dpi) / 96.0)
	if s < 1 {
		s = 1
	}
	return s
}

func (a *nativeApp) reloadDPI() {
	a.dpi = getWindowDPI(a.hwnd)
	a.freeFonts()
	a.fontTitle = makeFont("Segoe UI", int(a.px(15)), fwSemiBold)
	a.fontBody = makeFont("Segoe UI", int(a.px(13)), fwNormal)
	a.fontBold = makeFont("Segoe UI", int(a.px(13)), fwSemiBold)
	a.fontSmall = makeFont("Segoe UI", int(a.px(11)), fwNormal)
	a.fontStat = makeFont("Segoe UI", int(a.px(18)), fwSemiBold)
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
	for _, f := range []uintptr{a.fontTitle, a.fontBody, a.fontBold, a.fontSmall, a.fontStat, a.fontMono, a.fontMonoS} {
		if f != 0 {
			_, _, _ = procDeleteObject.Call(f)
		}
	}
	a.fontTitle, a.fontBody, a.fontBold, a.fontSmall, a.fontStat, a.fontMono, a.fontMonoS = 0, 0, 0, 0, 0, 0, 0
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

	setCueBanner(a.editSearch, "Search or paste YouTube / Spotify URL…")
	setCueBanner(a.editQuick, "YouTube or Spotify URL…")
	setCueBanner(a.editLibFlt, "Filter…")
}

func (a *nativeApp) showCtrl(hwnd uintptr, show bool, x, y, w, h int32) {
	if hwnd == 0 {
		return
	}
	if a.ctrlCache != nil {
		if prev, ok := a.ctrlCache[hwnd]; ok && prev.init && prev.show == show && (!show || (prev.x == x && prev.y == y && prev.w == w && prev.h == h)) {
			return
		}
		a.ctrlCache[hwnd] = ctrlState{init: true, show: show, x: x, y: y, w: w, h: h}
	}
	if !show {
		_, _, _ = procShowWindow.Call(hwnd, swHide)
		return
	}
	_, _, _ = procSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0x0004|0x0010|0x0040) // SWP_NOZORDER|SWP_NOACTIVATE|SWP_SHOWWINDOW
}

func (a *nativeApp) sidebarW() int32   { return a.px(74) }
func (a *nativeApp) headerH() int32    { return a.px(54) }
func (a *nativeApp) homeTopPad() int32 { return a.px(20) }
func (a *nativeApp) viewTopPad() int32 { return a.px(22) }

func (a *nativeApp) viewOffsetY() int32 {
	if a.viewEnter >= 0.999 {
		return 0
	}
	return int32((1.0 - easeOutCubic(a.viewEnter)) * float64(a.px(8)))
}

func (a *nativeApp) sidebarNavRect(i int, sb int32) rect {
	bsz := a.px(42)
	gap := a.px(14)
	bx := (sb - bsz) / 2
	y := a.headerH() + a.px(24) + int32(i)*(bsz+gap)
	return rect{bx, y, bx + bsz, y + bsz}
}

func (a *nativeApp) sidebarBotRect(idx int, sb, h int32) rect {
	bsz := a.px(42)
	bx := (sb - bsz) / 2
	if idx == 0 {
		return rect{bx, h - a.px(108), bx + bsz, h - a.px(66)}
	}
	return rect{bx, h - a.px(56), bx + bsz, h - a.px(14)}
}

func (a *nativeApp) contentBounds(w int32) (sb, pad, cx, cw int32) {
	sb = a.sidebarW()
	pad = a.px(24)
	cx = sb + pad
	cw = w - sb - pad*2
	if cw < a.px(160) {
		cw = a.px(160)
	}
	return sb, pad, cx, cw
}

func (a *nativeApp) searchBarWidth(w int32) int32 {
	sb, pad, _, _ := a.contentBounds(w)
	// Reserve space for: search+paste buttons (px(92)) + speed pill (px(96)) + folder/divider/window controls (px(196)).
	rightReserve := a.px(92 + 96 + 196)
	sw := w - sb - pad - rightReserve
	if sw > a.px(580) {
		sw = a.px(580)
	}
	if sw < a.px(120) {
		return 0
	}
	return sw
}

func (a *nativeApp) homeQuickBarTop(startY int32) int32 {
	y := startY
	a.mu.Lock()
	clip, dismiss := a.clipURL, a.dismissClip
	a.mu.Unlock()
	if clip != "" && clip != dismiss {
		y += a.px(44)
	}
	_, _, _, ffReady, _, _, _ := a.engine.EngineState()
	if !ffReady {
		y += a.px(44)
	}
	// Compact 4-tile status strip (px(48)) + gap (px(12))
	y += a.px(48) + a.px(12)
	return y
}

func (a *nativeApp) layoutControls() {
	if a.hwnd == 0 {
		return
	}
	var rc rect
	_, _, _ = procGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	a.winW = rc.Right - rc.Left
	a.winH = rc.Bottom - rc.Top

	sb, pad, cx, cw := a.contentBounds(a.winW)
	topH := a.headerH()

	// Top search bar (always visible on Home; fixed in topbar)
	searchW := a.searchBarWidth(a.winW)
	if a.view == viewHome && searchW > 0 {
		srTop := a.px(9)
		srH := topH - srTop*2
		editH := a.px(20)
		editY := srTop + (srH-editH)/2
		a.showCtrl(a.editSearch, true, sb+pad+a.px(12), editY, searchW-a.px(24), editH)
	} else {
		a.showCtrl(a.editSearch, false, 0, 0, 0, 0)
	}

	// Quick URL input bar inside Home (never shifted by viewEnter yOff -> zero HWND tearing)
	if a.view == viewHome {
		qy := a.homeQuickBarTop(topH + a.homeTopPad() - a.scrollY)
		qw := cw - a.px(196)
		editH := a.px(20)
		if qy >= topH && qy+a.px(38) <= a.winH+a.px(4) && qw > a.px(100) {
			a.showCtrl(a.editQuick, true, cx+a.px(34), qy+(a.px(38)-editH)/2, qw-a.px(44), editH)
		} else {
			a.showCtrl(a.editQuick, false, 0, 0, 0, 0)
		}
	} else {
		a.showCtrl(a.editQuick, false, 0, 0, 0, 0)
	}

	// Batch multiline edit (fixed inside er border -> zero HWND tearing)
	if a.view == viewBatch {
		by := topH + a.viewTopPad() + a.px(14) - a.scrollY
		if by >= topH && by < a.winH {
			a.showCtrl(a.editBatch, true, cx+a.px(18), by, cw-a.px(36), a.px(148))
		} else {
			a.showCtrl(a.editBatch, false, 0, 0, 0, 0)
		}
	} else {
		a.showCtrl(a.editBatch, false, 0, 0, 0, 0)
	}

	// Library filter edit (fixed inside fr at x+w-262..x+w-46 -> zero HWND tearing)
	if a.view == viewLibrary {
		fy := topH + a.viewTopPad()
		editH := a.px(20)
		a.showCtrl(a.editLibFlt, true, cx+cw-a.px(252), fy+(a.px(32)-editH)/2, a.px(196), editH)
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

func (a *nativeApp) ensureAnim() {
	if a.hwnd == 0 {
		return
	}
	if !a.animActive {
		a.animActive = true
		a.animLast = time.Now()
		_, _, _ = procSetTimer.Call(a.hwnd, timerAnim, 16, 0)
	}
}

func (a *nativeApp) displayPct(jobID string, target float64) float64 {
	if target < 0 {
		target = 0
	}
	if target > 100 {
		target = 100
	}
	if a.jobPctAnim == nil {
		return target
	}
	v, ok := a.jobPctAnim[jobID]
	if !ok {
		a.jobPctAnim[jobID] = target
		return target
	}
	return v
}

func (a *nativeApp) stepAnim() {
	now := time.Now()
	dt := now.Sub(a.animLast).Seconds()
	a.animLast = now
	if dt < 0.001 {
		dt = 0.001
	}
	if dt > 0.05 {
		dt = 0.05
	}

	busy := false
	step := func(cur, target, speed float64) float64 {
		k := 1.0 - math.Exp(-speed*dt)
		next := cur + (target-cur)*k
		if math.Abs(target-next) < 0.003 {
			return target
		}
		busy = true
		return next
	}

	// 1. Sliding active sidebar indicator & pill (snappy, liquid glide)
	targetNav := float64(navIndex(a.view))
	a.navPos = step(a.navPos, targetNav, 18.0)

	// 2. Smooth hover fade on sidebar nav icons
	sb := a.sidebarW()
	for i := range a.navHover {
		want := 0.0
		if a.view != navOrder[i] && a.mouseInside && ptInRect(a.mouseX, a.mouseY, a.sidebarNavRect(i, sb)) {
			want = 1.0
		}
		a.navHover[i] = step(a.navHover[i], want, 16.0)
	}

	// 3. Smooth hover fade on bottom sidebar buttons (Downloads / Quit)
	for i := range a.botHover {
		want := 0.0
		if a.mouseInside && ptInRect(a.mouseX, a.mouseY, a.sidebarBotRect(i, sb, a.winH)) {
			want = 1.0
		}
		a.botHover[i] = step(a.botHover[i], want, 16.0)
	}

	// 4. View entrance glide (GDI content only; native EDIT controls stay rock-solid)
	a.viewEnter = step(a.viewEnter, 1.0, 15.0)

	// 5. Tooltip smooth fade & subtle rise (anchored in place so it never ghost-chases)
	wantTip := 0.0
	if a.hoverTip != "" {
		wantTip = 1.0
	}
	a.tipFade = step(a.tipFade, wantTip, 18.0)
	if a.tipFade <= 0.003 && a.hoverTip == "" {
		a.tipText = ""
	}

	// 6. Smooth progress bar interpolation & active download pulse
	jobs := a.engine.ListJobs()
	hasActive := false
	liveIDs := make(map[string]bool, len(jobs))
	for _, j := range jobs {
		liveIDs[j.ID] = true
		if j.Status == StatusDownloading || j.Status == StatusMerging {
			hasActive = true
		}
		target := j.Progress
		if target < 0 {
			target = 0
		}
		if target > 100 {
			target = 100
		}
		cur, ok := a.jobPctAnim[j.ID]
		if !ok {
			a.jobPctAnim[j.ID] = target
		} else if math.Abs(target-cur) > 0.05 {
			k := 1.0 - math.Exp(-8.0*dt)
			a.jobPctAnim[j.ID] = cur + (target-cur)*k
			busy = true
		} else {
			a.jobPctAnim[j.ID] = target
		}
	}
	for id := range a.jobPctAnim {
		if !liveIDs[id] {
			delete(a.jobPctAnim, id)
		}
	}
	if hasActive {
		a.pulsePhase += dt * 3.6
		if a.pulsePhase > math.Pi*2 {
			a.pulsePhase -= math.Pi * 2
		}
		busy = true
	} else if a.pulsePhase != 0 {
		a.pulsePhase = 0
	}

	a.invalidate()

	if !busy {
		a.animActive = false
		_, _, _ = procKillTimer.Call(a.hwnd, timerAnim)
	}
}

func (a *nativeApp) setView(v string) {
	a.mu.Lock()
	changed := a.view != v
	a.view = v
	a.scrollY = 0
	a.mu.Unlock()
	if changed {
		a.viewEnter = 0.0
		a.hoverTip = ""
		a.tipText = ""
		a.tipFade = 0.0
	}
	if v == viewLibrary || v == viewHome {
		a.refreshLibraryAsync()
	}
	a.layoutControls()
	a.ensureAnim()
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
	a.toastUntil = time.Now().Add(2600 * time.Millisecond)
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
	copyUTF16(nid.SzTip[:], "KON Media")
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
	tip := "KON Media · Ready"
	if active > 0 {
		if speed > 0 {
			tip = fmt.Sprintf("KON Media · %d (%s/s)", active, formatBytes(speed))
		} else {
			tip = fmt.Sprintf("KON Media · %d", active)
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
		a.showTrayBalloon("KON Media is still running", "Server and downloads stay active in the tray.")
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
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuPauseAll, uintptr(unsafe.Pointer(utf16Ptr("Pause all"))))
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuResumeAll, uintptr(unsafe.Pointer(utf16Ptr("Resume all"))))
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuFolder, uintptr(unsafe.Pointer(utf16Ptr("Downloads"))))
	_, _, _ = procAppendMenuW.Call(menu, startupFlag, trayMenuStartup, uintptr(unsafe.Pointer(utf16Ptr("Start with Windows"))))
	updLabel := "Check for updates"
	if a.updater != nil {
		ust := a.updater.State()
		if ust.Available && ust.LatestVersion != "" {
			updLabel = "Update to v" + ust.LatestVersion
		}
	}
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuUpdate, uintptr(unsafe.Pointer(utf16Ptr(updLabel))))
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuQuit, uintptr(unsafe.Pointer(utf16Ptr("Quit"))))

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWin.Call(a.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightBtn|tpmBottomAln|tpmReturnCmd, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	switch cmd {
	case trayMenuOpen:
		a.restoreFromTray()
	case trayMenuPauseAll:
		_ = a.engine.Action("", "pause_all")
		a.invalidate()
	case trayMenuResumeAll:
		_ = a.engine.Action("", "resume_all")
		a.invalidate()
	case trayMenuFolder:
		_ = revealInExplorer(a.engine.GetDownloadDir(), false)
	case trayMenuStartup:
		next := !a.settings.RefreshStartup()
		if _, err := a.settings.ApplyPatch(SettingsPatch{AutoStartup: &next}); err != nil {
			a.toast(err.Error())
		}
		a.invalidate()
	case trayMenuUpdate:
		a.restoreFromTray()
		if a.updater != nil && a.updater.State().Available {
			a.setView(viewSettings)
			a.installAppUpdateAsync()
		} else {
			a.checkAppUpdateAsync(true)
		}
	case trayMenuQuit:
		a.requestQuit()
	}
}

func (a *nativeApp) checkAppUpdateAsync(notifyUser bool) {
	if a.updater == nil {
		return
	}
	if notifyUser {
		a.toast("Checking for updates…")
	}
	go func() {
		st, err := a.updater.Check()
		if err != nil {
			if notifyUser {
				a.toast(err.Error())
			}
			return
		}
		if st.Available {
			msg := fmt.Sprintf("Update v%s ready", st.LatestVersion)
			a.toast(msg)
			a.showTrayBalloon("KON Media update available", fmt.Sprintf("v%s is ready. Open Settings or right-click the tray icon to update.", st.LatestVersion))
		} else if notifyUser {
			a.toast("Up to date")
		}
	}()
}

func (a *nativeApp) installAppUpdateAsync() {
	if a.updater == nil {
		return
	}
	a.toast("Downloading update…")
	go func() {
		path, err := a.updater.DownloadUpdate()
		if err != nil {
			a.toast(err.Error())
			return
		}
		a.toast("Restarting to apply update…")
		if err := launchUpdateInstaller(path); err != nil {
			a.toast(err.Error())
			return
		}
		time.Sleep(150 * time.Millisecond)
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppQuit, 0, 0)
	}()
}

func (a *nativeApp) requestQuit() {
	a.quitting = true
	_, _, _ = procKillTimer.Call(a.hwnd, timerRefresh)
	_, _, _ = procDestroyWindow.Call(a.hwnd)
}

func (a *nativeApp) toggleMaximize() {
	if isMaximized(a.hwnd) {
		_, _, _ = procPostMessageW.Call(a.hwnd, wmSysCommand, scRestore, 0)
	} else {
		_, _, _ = procPostMessageW.Call(a.hwnd, wmSysCommand, scMaximize, 0)
	}
}

func (a *nativeApp) checkClipboard() {
	raw := strings.TrimSpace(getClipboardText())
	txt := normalizeSpotifyInput(raw)
	low := strings.ToLower(txt)
	if (strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")) &&
		(strings.Contains(low, "youtube.com") || strings.Contains(low, "youtu.be") ||
			strings.Contains(low, "open.spotify.com") || strings.Contains(low, "spotify.link") ||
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

func (a *nativeApp) runSearch(query string) {
	q := strings.TrimSpace(query)
	if q == "" {
		return
	}
	a.mu.Lock()
	a.searchMode = true
	a.searchQuery = q
	a.searchBusy = true
	a.searchErr = ""
	a.results = nil
	a.scrollY = 0
	a.mu.Unlock()
	a.invalidate()

	go func() {
		res, err := a.engine.Search(q, 24)
		a.mu.Lock()
		// Ignore stale result if user triggered another search or cleared search mode
		if a.searchMode && a.searchQuery == q {
			a.searchBusy = false
			if err != nil {
				a.searchErr = err.Error()
			} else {
				a.results = res
			}
		}
		a.mu.Unlock()
		for _, it := range res {
			a.fetchThumbAsync(it.ThumbnailURL, it.ID)
		}
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppSearchOK, 0, 0)
	}()
}

func (a *nativeApp) clearSearchMode() {
	setEditText(a.editSearch, "")
	a.mu.Lock()
	a.searchMode = false
	a.searchQuery = ""
	a.searchBusy = false
	a.searchErr = ""
	a.results = nil
	a.scrollY = 0
	a.mu.Unlock()
	a.layoutControls()
	a.invalidate()
}

func (a *nativeApp) routeSpotifyLink(rawURL string) {
	url := normalizeSpotifyInput(rawURL)
	if isSpotifyCollectionURL(url) {
		setEditText(a.editBatch, url)
		a.batchFmtIdx = formatIndex("audio_mp3")
		a.setView(viewBatch)
		a.expandBatch()
		return
	}
	if isSpotifyTrackURL(url) {
		a.enqueueURL(url, url, "", formatByID("audio_mp3"))
		return
	}
	// Resolve spotify.link or short share URL off the UI thread
	a.toast("Resolving Spotify link…")
	go func() {
		ref, err := a.engine.resolveSpotifyRef(url)
		if err != nil || ref == nil {
			a.toast("Could not read Spotify link")
			return
		}
		if ref.Type == "album" || ref.Type == "playlist" {
			a.mu.Lock()
			a.pendingBatchURL = ref.CanonicalURL
			a.mu.Unlock()
			_, _, _ = procPostMessageW.Call(a.hwnd, wmAppRefresh, 0, 0)
			return
		}
		a.enqueueURL(ref.CanonicalURL, ref.CanonicalURL, "", formatByID("audio_mp3"))
	}()
}

func (a *nativeApp) triggerSearch(raw string) {
	q := normalizeSpotifyInput(strings.TrimSpace(raw))
	if q == "" {
		return
	}
	low := strings.ToLower(q)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		if isSpotifyURL(q) {
			a.routeSpotifyLink(q)
			return
		}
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
	a.mu.Unlock()
	a.layoutControls()
	a.runSearch(q)
}

func (a *nativeApp) quickDownload() {
	url := strings.TrimSpace(getEditText(a.editQuick))
	if url == "" {
		url = strings.TrimSpace(getClipboardText())
	}
	url = normalizeSpotifyInput(url)
	if url == "" {
		a.toast("Paste URL")
		return
	}
	low := strings.ToLower(url)
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
		a.toast("Invalid URL")
		return
	}
	if isSpotifyURL(url) {
		setEditText(a.editQuick, "")
		a.routeSpotifyLink(url)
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
	a.toast("Queued")
	a.invalidate()
}

func (a *nativeApp) watchOnline(rawURL, title string, isAudio bool) {
	norm := normalizeSpotifyInput(rawURL)
	if isSpotifyURL(norm) {
		isAudio = true
	}
	a.toast("Opening stream…")
	go func() {
		resolvedTitle, sURL, err := a.engine.ResolveStream(norm, isAudio)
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
		a.toast("Paste links")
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
	a.mu.Lock()
	flt := a.libFilter
	a.mu.Unlock()
	go func() {
		items, _ := a.engine.ListLibrary(flt)
		stats := a.engine.GetLibraryStats()
		a.mu.Lock()
		a.libItems = items
		a.libStats = stats
		a.mu.Unlock()
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppLibOK, 0, 0)
	}()
}

func (a *nativeApp) installFFmpegAsync() {
	a.toast("Installing FFmpeg…")
	go func() {
		if err := a.engine.InstallFFmpeg(); err != nil {
			a.toast(err.Error())
		} else {
			a.toast("FFmpeg ready")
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

	case wmNCCalcSize:
		// Returning 0 removes the default OS text title bar cleanly.
		// When maximized, clamp the client rect to the monitor work area (no taskbar bleed).
		if wp != 0 && isMaximized(hwnd) {
			r := (*rect)(unsafe.Pointer(lp))
			hMon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToNearest)
			if hMon != 0 {
				var mi monitorInfo
				mi.CbSize = uint32(unsafe.Sizeof(mi))
				if ok, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
					*r = mi.RcWork
				}
			}
		}
		return 0

	case wmNCHitTest:
		sx := int32(int16(uint16(lp & 0xFFFF)))
		sy := int32(int16(uint16((lp >> 16) & 0xFFFF)))
		var wr rect
		_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
		x := sx - wr.Left
		y := sy - wr.Top
		w := wr.Right - wr.Left
		h := wr.Bottom - wr.Top

		// 8-edge resize grip when not maximized
		if !isMaximized(hwnd) {
			b := a.px(6)
			onL := x < b
			onR := x >= w-b
			onT := y < b
			onB := y >= h-b
			switch {
			case onT && onL:
				return htTopLeft
			case onT && onR:
				return htTopRight
			case onB && onL:
				return htBottomLeft
			case onB && onR:
				return htBottomRight
			case onL:
				return htLeft
			case onR:
				return htRight
			case onT:
				return htTop
			case onB:
				return htBottom
			}
		}

		// Draggable empty space inside the top header or top sidebar logo strip
		if y >= 0 && y < a.headerH() {
			for _, hit := range a.hits {
				if ptInRect(x, y, hit.r) {
					return htClient
				}
			}
			return htCaption
		}
		return htClient

	case wmLButtonDblClk:
		y := int32(int16(uint16((lp >> 16) & 0xFFFF)))
		if y < a.headerH() {
			a.toggleMaximize()
			return 0
		}

	case wmEraseBkgnd:
		return 1

	case wmSize:
		a.layoutControls()
		a.invalidate()
		return 0

	case wmGetMinMaxInfo:
		mmi := (*minMaxInfo)(unsafe.Pointer(lp))
		mmi.PtMinTrackSize.X = a.px(840)
		mmi.PtMinTrackSize.Y = a.px(560)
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
		if id == idEditLibFlt && code == 0x0300 {
			a.invalidate()
		}
		return 0

	case wmTimer:
		if wp == timerAnim {
			a.stepAnim()
			return 0
		}
		if wp == timerRefresh {
			a.updateTrayTip()
			a.refreshTick++
			hasActive := false
			for _, j := range a.engine.ListJobs() {
				if j.Status == StatusDownloading || j.Status == StatusMerging {
					hasActive = true
					break
				}
			}
			if hasActive {
				a.ensureAnim()
			}
			if a.refreshTick%3 == 0 || hasActive {
				a.refreshLibraryAsync()
			}
			a.invalidate()
		}
		return 0

	case wmAppRefresh, wmAppSearchOK, wmAppBatchOK, wmAppLibOK, wmAppToast, wmAppThumb:
		a.mu.Lock()
		pending := a.pendingBatchURL
		a.pendingBatchURL = ""
		a.mu.Unlock()
		if pending != "" {
			setEditText(a.editBatch, pending)
			a.batchFmtIdx = formatIndex("audio_mp3")
			a.setView(viewBatch)
			a.expandBatch()
		}
		a.updateTrayTip()
		a.layoutControls()
		a.ensureAnim()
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

	case wmSetCursor:
		if uint32(lp&0xFFFF) == htClient {
			cid := a.cursorID
			if cid == 0 {
				cid = idcArrow
			}
			cur, _, _ := procLoadCursorW.Call(0, cid)
			_, _, _ = procSetCursor.Call(cur)
			return 1
		}

	case wmMouseMove:
		a.mouseX = int32(int16(uint16(lp & 0xFFFF)))
		a.mouseY = int32(int16(uint16((lp >> 16) & 0xFFFF)))
		a.mouseInside = true
		if !a.mouseTracked {
			trackMouseLeave(hwnd)
			a.mouseTracked = true
		}
		cursorID := uintptr(idcArrow)
		newTip := ""
		for i := len(a.hits) - 1; i >= 0; i-- {
			h := a.hits[i]
			if ptInRect(a.mouseX, a.mouseY, h.r) {
				if h.cursor {
					cursorID = idcHand
				}
				newTip = h.tip
				break
			}
		}
		a.cursorID = cursorID
		cur, _, _ := procLoadCursorW.Call(0, cursorID)
		_, _, _ = procSetCursor.Call(cur)
		prevTip := a.hoverTip
		if newTip != a.hoverTip {
			a.hoverTip = newTip
			if newTip != "" {
				a.tipText = newTip
				a.tipX = a.mouseX
				a.tipY = a.mouseY
			}
		} else if newTip != "" {
			a.tipX = a.mouseX
			a.tipY = a.mouseY
		}
		sb := a.sidebarW()
		inRail := a.mouseX >= 0 && a.mouseX <= sb
		if newTip != prevTip || inRail || a.animActive {
			a.ensureAnim()
			a.invalidate()
		}
		return 0

	case wmMouseLeave:
		a.mouseInside = false
		a.mouseTracked = false
		a.mouseX = -1
		a.mouseY = -1
		a.cursorID = idcArrow
		a.hoverTip = ""
		a.ensureAnim()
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
			a.scrollY -= (delta / 120) * a.px(84)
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

func (a *nativeApp) addHit(r rect, tip string, fn func()) {
	if a.hitClip.Right > a.hitClip.Left && a.hitClip.Bottom > a.hitClip.Top {
		if r.Left < a.hitClip.Left {
			r.Left = a.hitClip.Left
		}
		if r.Top < a.hitClip.Top {
			r.Top = a.hitClip.Top
		}
		if r.Right > a.hitClip.Right {
			r.Right = a.hitClip.Right
		}
		if r.Bottom > a.hitClip.Bottom {
			r.Bottom = a.hitClip.Bottom
		}
		if r.Right <= r.Left || r.Bottom <= r.Top {
			return
		}
	}
	a.hits = append(a.hits, hitItem{r: r, tip: tip, onClick: fn, cursor: true})
}

func (a *nativeApp) drawIconBtn(hdc uintptr, r rect, icon, style, tip string, onClick func()) {
	hovered := ptInRect(a.mouseX, a.mouseY, r)
	fill := uintptr(colAlt)
	bdr := uintptr(colBorder)
	ic := uintptr(colText)
	switch style {
	case "primary":
		fill, bdr, ic = colText, colText, colBG
	case "outline":
		fill, bdr, ic = colSurface, colBorder, colMuted
		if hovered {
			fill, bdr, ic = colAlt, colBorderH, colText
		}
	case "ghost":
		fill, bdr, ic = colBar, colBar, colMuted
		if hovered {
			fill, bdr, ic = colAlt, colAlt, colText
		}
	case "ghost-header":
		fill, bdr, ic = colBG, colBG, colMuted
		if hovered {
			fill, bdr, ic = colAlt, colAlt, colText
		}
	case "close":
		fill, bdr, ic = colBG, colBG, colMuted
		if hovered {
			fill, bdr, ic = colAccent, colAccent, colText
		}
	case "accent":
		fill, bdr, ic = colAccSoft, colAccBdr, colText
		if hovered {
			fill, bdr = colAccent, colAccent
		}
	case "danger":
		fill, bdr, ic = colSurface, colBorder, colDanger
		if hovered {
			fill, bdr = colAccSoft, colAccBdr
		}
	case "active":
		fill, bdr, ic = colAlt, colBorderH, colText
	}
	rad := a.px(8)
	if style == "ghost-header" || style == "close" {
		rad = a.px(6)
	}
	drawRoundBox(hdc, r, rad, fill, bdr)
	inset := a.px(6)
	if r.Right-r.Left <= a.px(32) {
		inset = a.px(7)
	}
	drawIcon(hdc, icon, rect{r.Left + inset, r.Top + inset, r.Right - inset, r.Bottom - inset}, ic, a.stroke())
	if onClick != nil {
		a.addHit(r, tip, onClick)
	}
}

func (a *nativeApp) drawBtn(hdc uintptr, r rect, label string, style string, onClick func()) {
	hovered := ptInRect(a.mouseX, a.mouseY, r)
	fill, bdr, txt := uintptr(colAlt), uintptr(colBorder), uintptr(colText)
	switch style {
	case "primary":
		fill, bdr, txt = colText, colText, colBG
	case "outline":
		fill, bdr, txt = colBG, colBorder, colText
		if hovered {
			fill, bdr = colAlt, colBorderH
		}
	case "accent":
		fill, bdr, txt = colAccSoft, colAccBdr, colText
	case "danger":
		fill, bdr, txt = colSurface, colBorder, colDanger
	case "chip-active":
		fill, bdr, txt = colText, colText, colBG
	case "chip":
		fill, bdr, txt = colSurface, colBorder, colMuted
		if hovered {
			fill, bdr, txt = colAlt, colBorderH, colText
		}
	}
	drawRoundBox(hdc, r, a.px(8), fill, bdr)
	drawTextRect(hdc, a.fontBold, label, r, txt, dtCenter|dtVCenter|dtSingleLine)
	if onClick != nil {
		a.addHit(r, "", onClick)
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

	sb, _, cx, cw := a.contentBounds(w)
	topH := a.headerH()
	yOff := a.viewOffsetY()

	// Clip scrollable content hitboxes strictly to the content viewport so scrolled items
	// never steal hover tooltips or clicks over the top header or sidebar rail.
	a.hitClip = rect{sb, topH, w, h}
	var totalH int32
	switch a.view {
	case viewHome:
		totalH = a.paintHome(memDC, cx, topH+a.homeTopPad()-a.scrollY, yOff, cw)
	case viewQueue:
		totalH = a.paintQueue(memDC, cx, topH+a.viewTopPad()+yOff-a.scrollY, cw)
	case viewBatch:
		totalH = a.paintBatch(memDC, cx, topH+a.viewTopPad()-a.scrollY, yOff, cw)
	case viewLibrary:
		totalH = a.paintLibrary(memDC, cx, topH+a.viewTopPad()-a.scrollY, yOff, cw)
	case viewSettings:
		totalH = a.paintSettings(memDC, cx, topH+a.viewTopPad()+yOff-a.scrollY, cw)
	}
	viewH := h - topH - a.px(22)
	if totalH > viewH {
		a.maxScroll = totalH - viewH
		if a.scrollY > a.maxScroll {
			a.scrollY = a.maxScroll
		}
	} else {
		a.maxScroll = 0
		a.scrollY = 0
	}

	// Chrome hitboxes are unclipped within the client window.
	a.hitClip = rect{0, 0, w, h}

	// Fixed dark borderless top header (no OS title text!)
	fillSolidRect(memDC, rect{sb, 0, w, topH}, colBG)
	fillSolidRect(memDC, rect{sb, topH - 1, w, topH}, colBorder)
	a.paintTopbar(memDC, sb, topH, w)

	// Fixed sleek 74px icon-only rail with generous breathing room & smooth animations
	fillSolidRect(memDC, rect{0, 0, sb, h}, colBar)
	fillSolidRect(memDC, rect{sb - 1, 0, sb, h}, colBorder)
	a.paintSidebar(memDC, sb, h)

	// Subtle outer 1px hairline border when windowed
	if !isMaximized(a.hwnd) {
		withPen(memDC, 1, colBorder, func() {
			_, _, _ = procRectangle.Call(memDC, 0, 0, uintptr(w), uintptr(h))
		})
	}

	// Toast notification (bottom-right)
	a.mu.Lock()
	toast := a.toastText
	showToast := toast != "" && time.Now().Before(a.toastUntil)
	a.mu.Unlock()
	if showToast {
		tw := a.px(260)
		tr := rect{w - tw - a.px(16), h - a.px(48), w - a.px(16), h - a.px(14)}
		drawRoundBox(memDC, tr, a.px(8), colSurface, colBorderH)
		drawTextRect(memDC, a.fontSmall, toast, rect{tr.Left + a.px(12), tr.Top, tr.Right - a.px(12), tr.Bottom}, colText, dtCenter|dtVCenter|dtSingleLine|dtEndEllip)
	}

	// Smoothly fading & gently rising tooltip pill anchored in place (clears sidebar divider cleanly)
	if a.tipText != "" && a.tipFade > 0.04 {
		alpha := easeOutCubic(a.tipFade)
		tw := a.px(int32(len(a.tipText)*7 + 18))
		rise := int32((1.0 - alpha) * float64(a.px(4)))
		var tx, ty int32
		if a.tipX < sb {
			tx = sb + a.px(10)
			ty = a.tipY - a.px(12) + rise
		} else {
			tx = a.tipX + a.px(14)
			ty = a.tipY + a.px(16) + rise
		}
		if tx+tw > w-a.px(8) {
			tx = w - tw - a.px(8)
		}
		if ty < a.px(8) {
			ty = a.px(8)
		}
		if ty+a.px(26) > h-a.px(8) {
			ty = a.tipY - a.px(30) - rise
		}
		tr := rect{tx, ty, tx + tw, ty + a.px(24)}
		bg := lerpColor(colBG, colSurface, alpha)
		bdr := lerpColor(colBG, colBorderH, alpha)
		txt := lerpColor(colBG, colText, alpha)
		drawRoundBox(memDC, tr, a.px(6), bg, bdr)
		drawTextRect(memDC, a.fontSmall, a.tipText, tr, txt, dtCenter|dtVCenter|dtSingleLine)
	}

	_, _, _ = procBitBlt.Call(hdcWin, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srccopy)
}

func (a *nativeApp) paintSidebar(hdc uintptr, sb, h int32) {
	// Top KON Media mark icon only (centered with generous horizontal breathing room)
	iconSz := a.px(34)
	ix := (sb - iconSz) / 2
	iy := (a.headerH() - iconSz) / 2
	if a.konIcon != nil {
		drawDIB(hdc, a.konIcon, rect{ix, iy, ix + iconSz, iy + iconSz})
	}
	a.addHit(rect{0, 0, sb, a.headerH()}, "KON Media", func() {
		a.clearSearchMode()
		a.setView(viewHome)
	})
	fillSolidRect(hdc, rect{a.px(16), a.headerH() - 1, sb - a.px(16), a.headerH()}, colBorder)

	jobs := a.engine.ListJobs()
	var activeCnt, pausedCnt int
	for _, j := range jobs {
		if j.Status == StatusDownloading || j.Status == StatusQueued || j.Status == StatusMerging {
			activeCnt++
		} else if j.Status == StatusPaused {
			pausedCnt++
		}
	}

	navItems := []struct {
		id, icon, tip string
		badge         string
		live          bool
	}{
		{viewHome, "home", "Home", "", false},
		{viewQueue, "download", "Queue", badgeText(activeCnt, pausedCnt), activeCnt > 0},
		{viewBatch, "batch", "Batch / Playlist", "", false},
		{viewLibrary, "library", "Library", "", false},
		{viewSettings, "settings", "Settings", "", false},
	}

	// Pass 1: Non-active hover wash pills (drawn underneath the gliding active pill)
	for i, it := range navItems {
		r := a.sidebarNavRect(i, sb)
		if a.view != it.id && a.navHover[i] > 0.02 {
			hFill := lerpColor(colBar, colSurface, a.navHover[i])
			drawRoundSolid(hdc, r, a.px(11), hFill)
		}
	}

	// Pass 2: Gliding active pill background & rounded inset vermilion indicator bar
	bsz := a.px(42)
	gap := a.px(14)
	bx := (sb - bsz) / 2
	yStart := a.headerH() + a.px(24)
	stepY := float64(bsz + gap)
	pillY := yStart + int32(a.navPos*stepY+0.5)
	pillRect := rect{bx, pillY, bx + bsz, pillY + bsz}
	drawRoundBox(hdc, pillRect, a.px(11), colAlt, colBorder)

	indInset := a.px(9)
	indL := a.px(5)
	indW := maxI32(3, a.px(3))
	drawRoundSolid(hdc, rect{indL, pillRect.Top + indInset, indL + indW, pillRect.Bottom - indInset}, indW, colAccent)

	// Pass 3: Icons, badges, and hitboxes always cleanly on top
	for i, it := range navItems {
		r := a.sidebarNavRect(i, sb)
		active := a.view == it.id
		hv := a.navHover[i]
		ic := lerpColor(colMuted, colText, hv)
		if active {
			ic = colText
		}
		lift := int32(0)
		if !active && hv > 0.55 {
			lift = a.px(1)
		}
		drawIcon(hdc, it.icon, rect{r.Left + a.px(10), r.Top + a.px(10) - lift, r.Right - a.px(10), r.Bottom - a.px(10) - lift}, ic, a.stroke())
		if it.badge != "" {
			bc := uintptr(colBorderH)
			if it.live {
				pulse := 0.5 + 0.5*math.Sin(a.pulsePhase)
				bc = lerpColor(colAccBdr, colAccent, 0.72+0.28*pulse)
			}
			br := rect{r.Right - a.px(16), r.Top - a.px(3), r.Right + a.px(3), r.Top + a.px(14)}
			drawRoundBox(hdc, br, a.px(8), bc, colBar)
			drawTextRect(hdc, a.fontMonoS, it.badge, br, colText, dtCenter|dtVCenter|dtSingleLine)
		}
		id := it.id
		a.addHit(r, it.tip, func() {
			if id == viewHome && a.view == viewHome {
				a.mu.Lock()
				inSearch := a.searchMode || a.searchBusy
				a.mu.Unlock()
				if inSearch {
					a.clearSearchMode()
					return
				}
			}
			a.setView(id)
		})
	}

	// Bottom: breathing status LED dots + generously spaced Downloads & Quit buttons
	_, _, ready, ffReady, _, _, _ := a.engine.EngineState()
	ytCol := uintptr(colWarning)
	if ready {
		ytCol = colSuccess
	}
	ffCol := uintptr(colWarning)
	if ffReady {
		ffCol = colSuccess
	}
	srvCol := uintptr(colSuccess)
	if activeCnt > 0 {
		pulse := 0.5 + 0.5*math.Sin(a.pulsePhase)
		srvCol = lerpColor(colBar, colSuccess, 0.45+0.55*pulse)
	}
	ledY := h - a.px(126)
	drawCircle(hdc, sb/2-a.px(12), ledY, a.px(3), ytCol)
	drawCircle(hdc, sb/2, ledY, a.px(3), ffCol)
	drawCircle(hdc, sb/2+a.px(12), ledY, a.px(3), srvCol)
	a.addHit(rect{a.px(12), ledY - a.px(10), sb - a.px(12), ledY + a.px(10)}, "yt-dlp · FFmpeg · Server", func() { a.setView(viewSettings) })

	// Animated Downloads button
	rDL := a.sidebarBotRect(0, sb, h)
	if a.botHover[0] > 0.02 {
		drawRoundSolid(hdc, rDL, a.px(10), lerpColor(colBar, colAlt, a.botHover[0]))
	}
	drawIcon(hdc, "folder", rect{rDL.Left + a.px(10), rDL.Top + a.px(10), rDL.Right - a.px(10), rDL.Bottom - a.px(10)}, lerpColor(colMuted, colText, a.botHover[0]), a.stroke())
	a.addHit(rDL, "Downloads", func() {
		_ = revealInExplorer(a.engine.GetDownloadDir(), false)
	})

	// Animated Quit button (subtle vermilion warmth on hover)
	rQuit := a.sidebarBotRect(1, sb, h)
	if a.botHover[1] > 0.02 {
		drawRoundSolid(hdc, rQuit, a.px(10), lerpColor(colBar, colAccSoft, a.botHover[1]))
	}
	drawIcon(hdc, "power", rect{rQuit.Left + a.px(10), rQuit.Top + a.px(10), rQuit.Right - a.px(10), rQuit.Bottom - a.px(10)}, lerpColor(colMuted, colAccent, a.botHover[1]), a.stroke())
	a.addHit(rQuit, "Quit", func() {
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
	pad := a.px(18)
	// Window controls right cluster: custom crisp vector —, □/❐, × (zero title text!)
	btnW := a.px(42)
	btnH := topH - a.px(12)
	by := a.px(6)
	rx := w - a.px(6)
	a.drawIconBtn(hdc, rect{rx - btnW, by, rx, by + btnH}, "close", "close", "Hide to tray", func() {
		a.hideToTray()
	})
	rx -= btnW + a.px(2)
	maxIc := "max"
	maxTip := "Maximize"
	if isMaximized(a.hwnd) {
		maxIc = "restore"
		maxTip = "Restore"
	}
	a.drawIconBtn(hdc, rect{rx - btnW, by, rx, by + btnH}, maxIc, "ghost-header", maxTip, func() {
		a.toggleMaximize()
	})
	rx -= btnW + a.px(2)
	a.drawIconBtn(hdc, rect{rx - btnW, by, rx, by + btnH}, "min", "ghost-header", "Minimize", func() {
		_, _, _ = procPostMessageW.Call(a.hwnd, wmSysCommand, scMinimize, 0)
	})
	rx -= btnW + a.px(8)
	fillSolidRect(hdc, rect{rx, a.px(16), rx + 1, topH - a.px(16)}, colBorder)
	rx -= a.px(8)

	// Folder icon
	a.drawIconBtn(hdc, rect{rx - a.px(36), a.px(9), rx, topH - a.px(9)}, "folder", "ghost-header", "Open folder", func() {
		_ = revealInExplorer(a.engine.GetDownloadDir(), false)
	})
	rx -= a.px(42)

	// Home search bar (no text button — crisp lens + paste icons!)
	searchRight := sb + pad
	if a.view == viewHome {
		searchW := a.searchBarWidth(w)
		if searchW > 0 {
			sr := rect{sb + pad, a.px(9), sb + pad + searchW, topH - a.px(9)}
			drawRoundBox(hdc, sr, a.px(8), colSurface, colBorder)
			a.drawIconBtn(hdc, rect{sr.Right + a.px(6), sr.Top, sr.Right + a.px(42), sr.Bottom}, "search", "primary", "Search", func() {
				a.triggerSearch(getEditText(a.editSearch))
			})
			a.drawIconBtn(hdc, rect{sr.Right + a.px(48), sr.Top, sr.Right + a.px(84), sr.Bottom}, "paste", "outline", "Paste URL", func() {
				txt := strings.TrimSpace(getClipboardText())
				if txt != "" {
					setEditText(a.editSearch, txt)
					a.triggerSearch(txt)
				} else {
					a.toast("Clipboard empty")
				}
			})
			searchRight = sr.Right + a.px(92)
		}
	} else {
		ic := map[string]string{viewQueue: "download", viewBatch: "batch", viewLibrary: "library", viewSettings: "settings"}[a.view]
		drawIcon(hdc, ic, rect{sb + pad, a.px(16), sb + pad + a.px(22), a.px(38)}, colText, a.stroke())
		searchRight = sb + pad + a.px(30)
	}

	// Live speed pill when actively downloading (only when it has clear room)
	jobs := a.engine.ListJobs()
	var spd int64
	for _, j := range jobs {
		if j.Status == StatusDownloading {
			spd += j.SpeedBPS
		}
	}
	if spd > 0 {
		spTxt := formatBytes(spd) + "/s"
		sw := a.px(86)
		if rx-sw > searchRight {
			sr := rect{rx - sw, a.px(14), rx, topH - a.px(14)}
			drawRoundBox(hdc, sr, a.px(6), colSurface, colBorder)
			drawTextRect(hdc, a.fontMonoS, spTxt, sr, colSuccess, dtCenter|dtVCenter|dtSingleLine)
		}
	}
}

func (a *nativeApp) paintHome(hdc uintptr, x, y, yOff, w int32) int32 {
	startY := y
	ver, status, ready, ffReady, _, ffPct, ffBusy := a.engine.EngineState()
	a.mu.Lock()
	searchMode := a.searchMode
	searchQuery := a.searchQuery
	searchBusy := a.searchBusy
	searchErr := a.searchErr
	results := append([]SearchResult(nil), a.results...)
	stats := a.libStats
	clip := a.clipURL
	dismiss := a.dismissClip
	a.mu.Unlock()

	// Clipboard banner (compact, icon-driven)
	if clip != "" && clip != dismiss {
		br := rect{x, y, x + w, y + a.px(36)}
		drawRoundBox(hdc, br, a.px(8), colSurface, colAccBdr)
		drawIcon(hdc, "link", rect{br.Left + a.px(10), br.Top + a.px(8), br.Left + a.px(30), br.Bottom - a.px(8)}, colAccent, a.stroke())
		drawTextRect(hdc, a.fontMonoS, clip, rect{br.Left + a.px(36), br.Top, br.Right - a.px(130), br.Bottom}, colMuted, dtVCenter|dtSingleLine|dtEndEllip)
		a.drawIconBtn(hdc, rect{br.Right - a.px(116), br.Top + a.px(4), br.Right - a.px(84), br.Bottom - a.px(4)}, "music", "outline", "MP3", func() {
			a.mu.Lock()
			a.dismissClip = clip
			a.mu.Unlock()
			a.layoutControls()
			if isSpotifyURL(clip) {
				a.routeSpotifyLink(clip)
				return
			}
			a.enqueueURL(clip, clip, "", formatByID("audio_mp3"))
		})
		a.drawIconBtn(hdc, rect{br.Right - a.px(78), br.Top + a.px(4), br.Right - a.px(44), br.Bottom - a.px(4)}, "download", "primary", "Download", func() {
			a.mu.Lock()
			a.dismissClip = clip
			a.mu.Unlock()
			a.layoutControls()
			if isSpotifyURL(clip) {
				a.routeSpotifyLink(clip)
				return
			}
			a.enqueueURL(clip, clip, "", appFormats[a.quickFmtIdx])
		})
		a.drawIconBtn(hdc, rect{br.Right - a.px(38), br.Top + a.px(4), br.Right - a.px(6), br.Bottom - a.px(4)}, "close", "outline", "Dismiss", func() {
			a.mu.Lock()
			a.dismissClip = a.clipURL
			a.mu.Unlock()
			a.layoutControls()
			a.invalidate()
		})
		y += a.px(44)
	}

	// Compact FFmpeg bar only when missing
	if !ffReady {
		br := rect{x, y, x + w, y + a.px(36)}
		drawRoundBox(hdc, br, a.px(8), colWarnBg, colWarning)
		drawIcon(hdc, "cpu", rect{br.Left + a.px(10), br.Top + a.px(8), br.Left + a.px(30), br.Bottom - a.px(8)}, colWarning, a.stroke())
		txt := "FFmpeg"
		if ffBusy {
			txt = fmt.Sprintf("FFmpeg %d%%", ffPct)
		}
		drawTextRect(hdc, a.fontMonoS, txt, rect{br.Left + a.px(36), br.Top, br.Right - a.px(56), br.Bottom}, colText, dtVCenter|dtSingleLine)
		a.drawIconBtn(hdc, rect{br.Right - a.px(44), br.Top + a.px(4), br.Right - a.px(6), br.Bottom - a.px(4)}, "download", "accent", "Install FFmpeg", func() {
			if !ffBusy {
				a.installFFmpegAsync()
			}
		})
		y += a.px(44)
	}

	// 1. Compact 4-tile status strip
	jobs := a.engine.ListJobs()
	var activeCnt int
	var spd int64
	activeJobs := make([]DownloadJob, 0, 4)
	for _, j := range jobs {
		switch j.Status {
		case StatusDownloading, StatusQueued, StatusMerging:
			activeCnt++
			spd += j.SpeedBPS
			activeJobs = append(activeJobs, j)
		case StatusPaused:
			activeJobs = append(activeJobs, j)
		}
	}
	gap := a.px(10)
	sw := (w - gap*3) / 4
	sh := a.px(48)
	tiles := []struct {
		icon, val string
		col       uintptr
		target    string
	}{
		{"download", fmt.Sprintf("%d", activeCnt), colText, viewQueue},
		{"library", fmt.Sprintf("%d", stats.TotalFiles), colText, viewLibrary},
		{"disk", formatBytes(stats.TotalBytes), colText, viewLibrary},
		{"cpu", engineHead(ready, ver, status), colText, viewSettings},
	}
	if activeCnt > 0 && spd > 0 {
		tiles[0].val = fmt.Sprintf("%d · %s/s", activeCnt, formatBytes(spd))
		tiles[0].col = colSuccess
	}
	for i, t := range tiles {
		left := x + int32(i)*(sw+gap)
		right := left + sw
		if i == len(tiles)-1 {
			right = x + w
		}
		tr := rect{left, y, right, y + sh}
		drawRoundBox(hdc, tr, a.px(8), colSurface, colBorder)
		drawIcon(hdc, t.icon, rect{tr.Left + a.px(12), tr.Top + a.px(14), tr.Left + a.px(32), tr.Bottom - a.px(14)}, colMuted, a.stroke())
		drawTextRect(hdc, a.fontStat, t.val, rect{tr.Left + a.px(40), tr.Top, tr.Right - a.px(12), tr.Bottom}, t.col, dtVCenter|dtSingleLine|dtEndEllip)
		tgt := t.target
		a.addHit(tr, "", func() { a.setView(tgt) })
	}
	y += sh + a.px(12)

	// 2. Compact Quick Grab bar (URL + format + Watch icon + Download icon)
	qw := w - a.px(196)
	qr := rect{x, y, x + qw, y + a.px(38)}
	drawRoundBox(hdc, qr, a.px(8), colSurface, colBorder)
	drawIcon(hdc, "link", rect{qr.Left + a.px(10), qr.Top + a.px(10), qr.Left + a.px(28), qr.Bottom - a.px(10)}, colMuted, a.stroke())

	fmtLbl := shortFmtLabel(appFormats[a.quickFmtIdx].ID)
	a.drawBtn(hdc, rect{qr.Right + a.px(8), y, qr.Right + a.px(84), y + a.px(38)}, fmtLbl, "outline", func() {
		a.quickFmtIdx = (a.quickFmtIdx + 1) % len(appFormats)
		a.invalidate()
	})
	a.drawIconBtn(hdc, rect{qr.Right + a.px(92), y, qr.Right + a.px(138), y + a.px(38)}, "play", "outline", "Watch", func() {
		u := strings.TrimSpace(getEditText(a.editQuick))
		if u == "" {
			u = strings.TrimSpace(getClipboardText())
		}
		if u == "" {
			a.toast("Paste URL")
			return
		}
		a.watchOnline(u, u, appFormats[a.quickFmtIdx].IsAudio)
	})
	a.drawIconBtn(hdc, rect{qr.Right + a.px(146), y, x + w, y + a.px(38)}, "download", "primary", "Download", func() {
		a.quickDownload()
	})
	y += a.px(52)

	// User-initiated search results view
	if searchMode || searchBusy {
		return a.paintSearchResults(hdc, x, y, w, startY, searchQuery, searchBusy, searchErr, results)
	}

	// Calm Home dashboard: user's own Active Queue, Recent Downloads, Recent Searches, or clean empty hero
	recentSearches := a.settings.Get().RecentSearches
	if len(activeJobs) == 0 && len(stats.Recent) == 0 && len(recentSearches) == 0 {
		heroH := a.px(240)
		if avail := a.winH - y - a.px(32); avail > heroH && avail < a.px(360) {
			heroH = avail
		}
		hr := rect{x, y + a.px(8), x + w, y + a.px(8) + heroH}
		drawRoundBox(hdc, hr, a.px(12), colSurface, colBorder)
		midX := (hr.Left + hr.Right) / 2
		midY := (hr.Top + hr.Bottom) / 2

		iconR := a.px(26)
		cyIcon := midY - a.px(58)
		drawCircle(hdc, midX, cyIcon, iconR, colAlt)
		withPen(hdc, 1, colBorderH, func() {
			_, _, _ = procEllipse.Call(hdc, uintptr(midX-iconR), uintptr(cyIcon-iconR), uintptr(midX+iconR), uintptr(cyIcon+iconR))
		})
		drawIcon(hdc, "link", rect{midX - a.px(12), cyIcon - a.px(12), midX + a.px(12), cyIcon + a.px(12)}, colAccent, a.stroke())

		drawTextRect(hdc, a.fontTitle, "Ready when you are", rect{hr.Left + a.px(24), midY - a.px(18), hr.Right - a.px(24), midY + a.px(8)}, colText, dtCenter|dtVCenter|dtSingleLine)
		drawTextRect(hdc, a.fontBody, "Paste a media link above or search YouTube with Ctrl+K", rect{hr.Left + a.px(24), midY + a.px(10), hr.Right - a.px(24), midY + a.px(32)}, colMuted, dtCenter|dtVCenter|dtSingleLine|dtEndEllip)

		bw1, bw2, bw3 := a.px(124), a.px(138), a.px(100)
		bgap := a.px(10)
		totalBW := bw1 + bw2 + bw3 + bgap*2
		bx := midX - totalBW/2
		byBtn := midY + a.px(48)
		a.drawBtn(hdc, rect{bx, byBtn, bx + bw1, byBtn + a.px(34)}, "Paste URL", "primary", func() {
			txt := strings.TrimSpace(getClipboardText())
			if txt == "" {
				a.toast("Clipboard empty")
				_, _, _ = procSetFocus.Call(a.editQuick)
				return
			}
			setEditText(a.editQuick, txt)
			a.quickDownload()
		})
		bx += bw1 + bgap
		a.drawBtn(hdc, rect{bx, byBtn, bx + bw2, byBtn + a.px(34)}, "Batch / Playlist", "outline", func() {
			a.setView(viewBatch)
		})
		bx += bw2 + bgap
		a.drawBtn(hdc, rect{bx, byBtn, bx + bw3, byBtn + a.px(34)}, "Search", "outline", func() {
			_, _, _ = procSetFocus.Call(a.editSearch)
		})
		return (hr.Bottom + a.px(20)) - startY
	}

	// Section A: Active Queue (only when active/paused downloads exist)
	if len(activeJobs) > 0 {
		drawTextRect(hdc, a.fontBold, fmt.Sprintf("Active Queue · %d", len(activeJobs)), rect{x, y, x + w - a.px(96), y + a.px(28)}, colText, dtVCenter|dtSingleLine)
		a.drawBtn(hdc, rect{x + w - a.px(88), y, x + w, y + a.px(28)}, "Open Queue", "outline", func() {
			a.setView(viewQueue)
		})
		y += a.px(36)

		showCount := len(activeJobs)
		if showCount > 4 {
			showCount = 4
		}
		cardH := a.px(66)
		for i := 0; i < showCount; i++ {
			j := activeJobs[i]
			rr := rect{x, y, x + w, y + cardH}
			if rr.Bottom >= a.headerH()-a.px(8) && rr.Top <= a.winH {
				drawRoundBox(hdc, rr, a.px(8), colSurface, colBorder)
				ytID := extractYouTubeID("", j.URL)
				dib := a.getThumb(j.ThumbnailURL, ytID)
				if dib == nil && (j.ThumbnailURL != "" || ytID != "") {
					a.fetchThumbAsync(j.ThumbnailURL, ytID)
				}
				tw, th := a.px(68), a.px(38)
				tr := rect{rr.Left + a.px(10), rr.Top + a.px(10), rr.Left + a.px(10) + tw, rr.Top + a.px(10) + th}
				drawRoundBox(hdc, tr, a.px(6), colAlt, colBorder)
				if dib != nil {
					drawDIB(hdc, dib, rect{tr.Left + 1, tr.Top + 1, tr.Right - 1, tr.Bottom - 1})
				} else {
					drawIcon(hdc, "download", rect{(tr.Left+tr.Right)/2 - a.px(8), (tr.Top+tr.Bottom)/2 - a.px(8), (tr.Left+tr.Right)/2 + a.px(8), (tr.Top+tr.Bottom)/2 + a.px(8)}, colSubtle, a.stroke())
				}

				tx := tr.Right + a.px(12)
				stCol := uintptr(colAccent)
				stLabel := fmt.Sprintf("%s · %.0f%%", strings.ToUpper(j.Format.Ext), j.Progress)
				if j.Status == StatusPaused {
					stCol = colWarning
					stLabel = fmt.Sprintf("%s · Paused · %.0f%%", strings.ToUpper(j.Format.Ext), j.Progress)
				} else if j.Status == StatusMerging {
					stCol = colSuccess
					stLabel = fmt.Sprintf("%s · Merging", strings.ToUpper(j.Format.Ext))
				} else if j.Status == StatusQueued {
					stCol = colMuted
					stLabel = fmt.Sprintf("%s · Queued", strings.ToUpper(j.Format.Ext))
				} else if j.SpeedText != "" {
					stLabel += " · " + j.SpeedText
				}
				if j.EtaText != "" && j.Status == StatusDownloading {
					stLabel += " · " + j.EtaText
				}

				drawTextRect(hdc, a.fontBold, j.Title, rect{tx, rr.Top + a.px(8), rr.Right - a.px(94), rr.Top + a.px(28)}, colText, dtVCenter|dtSingleLine|dtEndEllip)
				drawTextRect(hdc, a.fontMonoS, stLabel, rect{tx, rr.Top + a.px(28), rr.Right - a.px(94), rr.Top + a.px(44)}, stCol, dtVCenter|dtSingleLine|dtEndEllip)

				pct := a.displayPct(j.ID, j.Progress)
				if pct < 0 {
					pct = 0
				}
				if pct > 100 {
					pct = 100
				}
				pbr := rect{rr.Left + a.px(10), rr.Bottom - a.px(10), rr.Right - a.px(10), rr.Bottom - a.px(6)}
				fillSolidRect(hdc, pbr, colBorder)
				if fw := int32(float64(pbr.Right-pbr.Left) * pct / 100.0); fw > 0 {
					fillSolidRect(hdc, rect{pbr.Left, pbr.Top, pbr.Left + fw, pbr.Bottom}, stCol)
				}

				jobID := j.ID
				bx := rr.Right - a.px(10)
				a.drawIconBtn(hdc, rect{bx - a.px(32), rr.Top + a.px(12), bx, rr.Top + a.px(44)}, "close", "outline", "Cancel", func() {
					_ = a.engine.Action(jobID, "cancel")
					a.invalidate()
				})
				bx -= a.px(38)
				if j.Status == StatusPaused {
					a.drawIconBtn(hdc, rect{bx - a.px(32), rr.Top + a.px(12), bx, rr.Top + a.px(44)}, "play", "primary", "Resume", func() {
						_ = a.engine.Action(jobID, "resume")
						a.invalidate()
					})
				} else if j.Status == StatusDownloading || j.Status == StatusQueued {
					a.drawIconBtn(hdc, rect{bx - a.px(32), rr.Top + a.px(12), bx, rr.Top + a.px(44)}, "pause", "outline", "Pause", func() {
						_ = a.engine.Action(jobID, "pause")
						a.invalidate()
					})
				}
			}
			y += cardH + a.px(8)
		}
		y += a.px(10)
	}

	// Section B: Recent Downloads (playable files from engine.GetLibraryStats())
	if len(stats.Recent) > 0 {
		drawTextRect(hdc, a.fontBold, "Recent Downloads", rect{x, y, x + w - a.px(96), y + a.px(28)}, colText, dtVCenter|dtSingleLine)
		a.drawBtn(hdc, rect{x + w - a.px(88), y, x + w, y + a.px(28)}, "Library", "outline", func() {
			a.setView(viewLibrary)
		})
		y += a.px(36)

		rowH := a.px(54)
		for _, it := range stats.Recent {
			rr := rect{x, y, x + w, y + rowH}
			if rr.Bottom >= a.headerH()-a.px(8) && rr.Top <= a.winH {
				drawRoundBox(hdc, rr, a.px(8), colSurface, colBorder)
				ic := "music"
				if it.IsVideo {
					ic = "play"
				}
				tile := rect{rr.Left + a.px(10), rr.Top + a.px(9), rr.Left + a.px(46), rr.Bottom - a.px(9)}
				drawRoundBox(hdc, tile, a.px(6), colAlt, colBorder)
				drawIcon(hdc, ic, rect{tile.Left + a.px(9), tile.Top + a.px(9), tile.Right - a.px(9), tile.Bottom - a.px(9)}, colMuted, a.stroke())

				full := filepath.Join(a.engine.GetDownloadDir(), it.Name)
				drawTextRect(hdc, a.fontBold, it.Name, rect{tile.Right + a.px(12), rr.Top + a.px(8), rr.Right - a.px(94), rr.Top + a.px(28)}, colText, dtVCenter|dtSingleLine|dtEndEllip)
				drawTextRect(hdc, a.fontMonoS, fmt.Sprintf("%s · %s", it.Ext, formatBytes(it.SizeBytes)), rect{tile.Right + a.px(12), rr.Top + a.px(28), rr.Right - a.px(94), rr.Top + a.px(46)}, colSubtle, dtVCenter|dtSingleLine)
				a.addHit(rect{rr.Left, rr.Top, rr.Right - a.px(92), rr.Bottom}, "", func() {
					_ = openWithDefaultPlayer(full)
				})
				a.drawIconBtn(hdc, rect{rr.Right - a.px(82), rr.Top + a.px(11), rr.Right - a.px(48), rr.Bottom - a.px(11)}, "play", "primary", "Play", func() {
					_ = openWithDefaultPlayer(full)
				})
				a.drawIconBtn(hdc, rect{rr.Right - a.px(42), rr.Top + a.px(11), rr.Right - a.px(10), rr.Bottom - a.px(11)}, "folder", "outline", "Reveal", func() {
					_ = revealInExplorer(full, true)
				})
			}
			y += rowH + a.px(8)
		}
		y += a.px(10)
	}

	// Section C: Recent Searches (only queries the user ran, clickable to re-run, with Clear button)
	if len(recentSearches) > 0 {
		drawTextRect(hdc, a.fontBold, "Recent Searches", rect{x, y, x + w - a.px(80), y + a.px(28)}, colText, dtVCenter|dtSingleLine)
		a.drawBtn(hdc, rect{x + w - a.px(70), y, x + w, y + a.px(28)}, "Clear", "outline", func() {
			_, _ = a.settings.ApplyPatch(SettingsPatch{ClearRecentSearches: true})
			a.invalidate()
		})
		y += a.px(36)

		chipX := x
		chipH := a.px(32)
		chipGap := a.px(8)
		for _, q := range recentSearches {
			maxChipW := minI32(w, a.px(320))
			cw := a.px(int32(len([]rune(q))*7 + 44))
			if cw > maxChipW {
				cw = maxChipW
			}
			if cw < a.px(72) {
				cw = a.px(72)
			}
			if chipX > x && chipX+cw > x+w {
				chipX = x
				y += chipH + chipGap
			}
			cr := rect{chipX, y, chipX + cw, y + chipH}
			hovered := ptInRect(a.mouseX, a.mouseY, cr)
			fill, bdr, txt := uintptr(colSurface), uintptr(colBorder), uintptr(colMuted)
			if hovered {
				fill, bdr, txt = colAlt, colBorderH, colText
			}
			drawRoundBox(hdc, cr, a.px(16), fill, bdr)
			drawIcon(hdc, "search", rect{cr.Left + a.px(11), cr.Top + a.px(9), cr.Left + a.px(25), cr.Bottom - a.px(9)}, txt, a.stroke())
			drawTextRect(hdc, a.fontSmall, q, rect{cr.Left + a.px(30), cr.Top, cr.Right - a.px(12), cr.Bottom}, txt, dtVCenter|dtSingleLine|dtEndEllip)
			query := q
			a.addHit(cr, "", func() {
				setEditText(a.editSearch, query)
				a.triggerSearch(query)
			})
			chipX += cw + chipGap
		}
		y += chipH + a.px(16)
	}

	return (y + a.px(12)) - startY
}

func (a *nativeApp) paintSearchResults(hdc uintptr, x, y, w, startY int32, searchQuery string, searchBusy bool, searchErr string, results []SearchResult) int32 {
	// Clean Search Results header bar
	a.drawIconBtn(hdc, rect{x, y, x + a.px(36), y + a.px(32)}, "back", "outline", "Back to Home", func() {
		a.clearSearchMode()
	})
	title := searchQuery
	if !searchBusy && searchErr == "" {
		title = fmt.Sprintf("%s  ·  %d", searchQuery, len(results))
	} else if searchBusy {
		title = fmt.Sprintf("Searching \"%s\"…", searchQuery)
	}
	drawTextRect(hdc, a.fontBold, title, rect{x + a.px(46), y, x + w - a.px(88), y + a.px(32)}, colText, dtVCenter|dtSingleLine|dtEndEllip)
	a.drawIconBtn(hdc, rect{x + w - a.px(78), y, x + w - a.px(42), y + a.px(32)}, "refresh", "outline", "Refresh", func() {
		a.runSearch(searchQuery)
	})
	a.drawIconBtn(hdc, rect{x + w - a.px(36), y, x + w, y + a.px(32)}, "close", "outline", "Clear search", func() {
		a.clearSearchMode()
	})
	y += a.px(42)

	cols := a.gridCols(w)
	cgap := a.px(12)
	cardW := (w - cgap*(cols-1)) / cols
	thumbH := int32(float64(cardW) * 9.0 / 16.0)
	if searchBusy {
		cardH := thumbH + a.px(66)
		for i := int32(0); i < cols*2; i++ {
			col := i % cols
			row := i / cols
			cardX := x + col*(cardW+cgap)
			cardRight := cardX + cardW
			if col == cols-1 {
				cardRight = x + w
			}
			cardY := y + row*(cardH+cgap)
			tr := rect{cardX, cardY, cardRight, cardY + thumbH}
			drawRoundBox(hdc, tr, a.px(8), colSurface, colBorder)
			drawIcon(hdc, "play", rect{(tr.Left+tr.Right)/2 - a.px(12), (tr.Top+tr.Bottom)/2 - a.px(12), (tr.Left+tr.Right)/2 + a.px(12), (tr.Top+tr.Bottom)/2 + a.px(12)}, colBorderH, a.stroke())
			fillSolidRect(hdc, rect{cardX, cardY + thumbH + a.px(10), cardX + cardW*3/4, cardY + thumbH + a.px(22)}, colSurface)
			fillSolidRect(hdc, rect{cardX, cardY + thumbH + a.px(30), cardX + cardW/3, cardY + thumbH + a.px(40)}, colAlt)
		}
		return (y + 2*(cardH+cgap)) - startY
	}
	if searchErr != "" {
		er := rect{x, y, x + w, y + a.px(64)}
		drawRoundBox(hdc, er, a.px(8), colSurface, colBorder)
		drawTextRect(hdc, a.fontBody, searchErr, rect{er.Left + a.px(16), er.Top, er.Right - a.px(96), er.Bottom}, colDanger, dtVCenter|dtSingleLine|dtEndEllip)
		a.drawBtn(hdc, rect{er.Right - a.px(84), er.Top + a.px(16), er.Right - a.px(14), er.Bottom - a.px(16)}, "Retry", "outline", func() {
			a.runSearch(searchQuery)
		})
		return (er.Bottom + a.px(20)) - startY
	}
	if len(results) == 0 {
		er := rect{x, y, x + w, y + a.px(120)}
		drawRoundBox(hdc, er, a.px(10), colSurface, colBorder)
		drawTextRect(hdc, a.fontBody, "No results found", rect{er.Left + a.px(16), er.Top + a.px(24), er.Right - a.px(16), er.Top + a.px(52)}, colMuted, dtCenter|dtVCenter|dtSingleLine)
		midX := (er.Left + er.Right) / 2
		a.drawBtn(hdc, rect{midX - a.px(64), er.Top + a.px(64), midX + a.px(64), er.Top + a.px(96)}, "Back to Home", "outline", func() {
			a.clearSearchMode()
		})
		return (er.Bottom + a.px(20)) - startY
	}

	cardH := thumbH + a.px(68)
	for i, it := range results {
		col := int32(i) % cols
		row := int32(i) / cols
		cardX := x + col*(cardW+cgap)
		cardRight := cardX + cardW
		if col == cols-1 {
			cardRight = x + w
		}
		cwCard := cardRight - cardX
		cardY := y + row*(cardH+cgap)
		if cardY+cardH >= a.headerH()-a.px(10) && cardY <= a.winH {
			dib := a.getThumb(it.ThumbnailURL, it.ID)
			if dib == nil {
				a.fetchThumbAsync(it.ThumbnailURL, it.ID)
			}
			tr := rect{cardX, cardY, cardRight, cardY + thumbH}
			drawRoundBox(hdc, tr, a.px(8), colSurface, colBorder)
			if dib != nil {
				drawDIB(hdc, dib, rect{tr.Left + 1, tr.Top + 1, tr.Right - 1, tr.Bottom - 1})
			} else {
				drawIcon(hdc, "play", rect{(tr.Left+tr.Right)/2 - a.px(11), (tr.Top+tr.Bottom)/2 - a.px(11), (tr.Left+tr.Right)/2 + a.px(11), (tr.Top+tr.Bottom)/2 + a.px(11)}, colSubtle, a.stroke())
			}
			if it.DurationSec > 0 {
				dur := formatDur(it.DurationSec)
				dw := a.px(48)
				if len(dur) >= 7 {
					dw = a.px(62)
				}
				dr := rect{tr.Right - dw - a.px(6), tr.Bottom - a.px(22), tr.Right - a.px(6), tr.Bottom - a.px(6)}
				fillSolidRect(hdc, dr, colBlack)
				drawTextRect(hdc, a.fontMonoS, dur, dr, colText, dtCenter|dtVCenter|dtSingleLine)
			}
			item := it
			// Never show a floating tooltip over thumbnail artwork.
			a.addHit(tr, "", func() { a.enqueueURL(item.URL, item.Title, item.ThumbnailURL, appFormats[a.quickFmtIdx]) })
			drawTextRect(hdc, a.fontBold, it.Title, rect{cardX, cardY + thumbH + a.px(6), cardX + cwCard - a.px(74), cardY + thumbH + a.px(42)}, colText, dtLeft|dtWordBreak|dtEndEllip)
			drawTextRect(hdc, a.fontSmall, it.Uploader, rect{cardX, cardY + thumbH + a.px(44), cardX + cwCard - a.px(74), cardY + thumbH + a.px(62)}, colSubtle, dtVCenter|dtSingleLine|dtEndEllip)
			// Crisp icon-only Watch + Download buttons
			a.drawIconBtn(hdc, rect{cardX + cwCard - a.px(68), cardY + thumbH + a.px(10), cardX + cwCard - a.px(38), cardY + thumbH + a.px(40)}, "play", "outline", "Watch", func() {
				a.watchOnline(item.URL, item.Title, false)
			})
			a.drawIconBtn(hdc, rect{cardX + cwCard - a.px(32), cardY + thumbH + a.px(10), cardX + cwCard, cardY + thumbH + a.px(40)}, "download", "primary", "Download", func() {
				a.enqueueURL(item.URL, item.Title, item.ThumbnailURL, appFormats[a.quickFmtIdx])
			})
			fillSolidRect(hdc, rect{cardX, cardY + cardH - 1, cardRight, cardY + cardH}, colBorder)
		}
	}
	rows := (int32(len(results)) + cols - 1) / cols
	return (y + rows*(cardH+cgap) + a.px(12)) - startY
}

func (a *nativeApp) gridCols(w int32) int32 {
	if w >= a.px(1180) {
		return 4
	}
	if w >= a.px(820) {
		return 3
	}
	return 2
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
	sum := fmt.Sprintf("%d", len(jobs))
	if active > 0 {
		sum = fmt.Sprintf("%d / %d", active, len(jobs))
	}
	drawIcon(hdc, "download", rect{x, y + a.px(6), x + a.px(20), y + a.px(26)}, colMuted, a.stroke())
	drawTextRect(hdc, a.fontMono, sum, rect{x + a.px(28), y, x + a.px(120), y + a.px(32)}, colMuted, dtVCenter|dtSingleLine)
	if spd > 0 {
		drawTextRect(hdc, a.fontMono, formatBytes(spd)+"/s", rect{x + a.px(124), y, x + a.px(250), y + a.px(32)}, colSuccess, dtVCenter|dtSingleLine)
	}
	a.drawIconBtn(hdc, rect{x + w - a.px(116), y, x + w - a.px(82), y + a.px(32)}, "pause", "outline", "Pause all", func() {
		_ = a.engine.Action("", "pause_all")
		a.invalidate()
	})
	a.drawIconBtn(hdc, rect{x + w - a.px(76), y, x + w - a.px(42), y + a.px(32)}, "play", "outline", "Resume all", func() {
		_ = a.engine.Action("", "resume_all")
		a.invalidate()
	})
	a.drawIconBtn(hdc, rect{x + w - a.px(36), y, x + w, y + a.px(32)}, "clear", "outline", "Clear done", func() {
		_ = a.engine.Action("", "clear")
		a.invalidate()
	})
	y += a.px(42)
	fillSolidRect(hdc, rect{x, y, x + w, y + 1}, colBorder)
	y += a.px(8)

	if len(jobs) == 0 {
		drawIcon(hdc, "download", rect{x + w/2 - a.px(18), y + a.px(48), x + w/2 + a.px(18), y + a.px(84)}, colBorderH, a.stroke())
		return (y + a.px(120)) - startY
	}

	for _, j := range jobs {
		rowH := a.px(84)
		if y+rowH >= a.headerH()-a.px(10) && y <= a.winH {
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
				drawIcon(hdc, "play", rect{(tr.Left+tr.Right)/2 - a.px(8), (tr.Top+tr.Bottom)/2 - a.px(8), (tr.Left+tr.Right)/2 + a.px(8), (tr.Top+tr.Bottom)/2 + a.px(8)}, colSubtle, a.stroke())
			}
			tx := tr.Right + a.px(14)
			drawTextRect(hdc, a.fontBold, j.Title, rect{tx, y + a.px(8), x + w - a.px(170), y + a.px(30)}, colText, dtVCenter|dtSingleLine|dtEndEllip)
			stCol := uintptr(colText)
			switch j.Status {
			case StatusPaused:
				stCol = colWarning
			case StatusCompleted:
				stCol = colSuccess
			case StatusFailed:
				stCol = colDanger
			}
			meta := fmt.Sprintf("%s · %.0f%%", strings.ToUpper(j.Format.Ext), j.Progress)
			switch j.Status {
			case StatusFailed:
				meta = fmt.Sprintf("%s · Failed", strings.ToUpper(j.Format.Ext))
				if strings.TrimSpace(j.Error) != "" {
					meta += " · " + strings.TrimSpace(j.Error)
				}
			case StatusPaused:
				meta = fmt.Sprintf("%s · Paused · %.0f%%", strings.ToUpper(j.Format.Ext), j.Progress)
			case StatusMerging:
				meta = fmt.Sprintf("%s · Saving file…", strings.ToUpper(j.Format.Ext))
			case StatusCompleted:
				meta = fmt.Sprintf("%s · Saved", strings.ToUpper(j.Format.Ext))
			case StatusCancelled:
				meta = fmt.Sprintf("%s · Cancelled", strings.ToUpper(j.Format.Ext))
			default:
				if j.SpeedText != "" {
					meta += " · " + j.SpeedText
				}
				if j.EtaText != "" && j.Status == StatusDownloading {
					meta += " · " + j.EtaText
				}
			}
			drawTextRect(hdc, a.fontMonoS, meta, rect{tx, y + a.px(30), x + w - a.px(126), y + a.px(48)}, stCol, dtVCenter|dtSingleLine|dtEndEllip)

			bx := x + w
			jobID := j.ID
			outName := j.OutputName
			if j.Status == StatusDownloading || j.Status == StatusQueued {
				a.drawIconBtn(hdc, rect{bx - a.px(32), y + a.px(12), bx, y + a.px(44)}, "pause", "outline", "Pause", func() {
					_ = a.engine.Action(jobID, "pause")
					a.invalidate()
				})
				bx -= a.px(38)
			} else if j.Status == StatusPaused {
				a.drawIconBtn(hdc, rect{bx - a.px(32), y + a.px(12), bx, y + a.px(44)}, "play", "primary", "Resume", func() {
					_ = a.engine.Action(jobID, "resume")
					a.invalidate()
				})
				bx -= a.px(38)
			}
			if j.Status == StatusDownloading || j.Status == StatusQueued || j.Status == StatusPaused || j.Status == StatusMerging {
				a.drawIconBtn(hdc, rect{bx - a.px(32), y + a.px(12), bx, y + a.px(44)}, "close", "outline", "Cancel", func() {
					_ = a.engine.Action(jobID, "cancel")
					a.invalidate()
				})
			} else if j.Status == StatusFailed || j.Status == StatusCancelled {
				a.drawIconBtn(hdc, rect{bx - a.px(32), y + a.px(12), bx, y + a.px(44)}, "close", "outline", "Dismiss", func() {
					_ = a.engine.Action(jobID, "dismiss")
					a.invalidate()
				})
				bx -= a.px(38)
				a.drawIconBtn(hdc, rect{bx - a.px(32), y + a.px(12), bx, y + a.px(44)}, "retry", "primary", "Retry", func() {
					_ = a.engine.Action(jobID, "retry")
					a.invalidate()
				})
			} else if j.Status == StatusCompleted && outName != "" {
				a.drawIconBtn(hdc, rect{bx - a.px(32), y + a.px(12), bx, y + a.px(44)}, "close", "outline", "Dismiss", func() {
					_ = a.engine.Action(jobID, "dismiss")
					a.invalidate()
				})
				bx -= a.px(38)
				a.drawIconBtn(hdc, rect{bx - a.px(32), y + a.px(12), bx, y + a.px(44)}, "folder", "outline", "Reveal", func() {
					_ = revealInExplorer(filepath.Join(a.engine.GetDownloadDir(), outName), true)
				})
				bx -= a.px(38)
				a.drawIconBtn(hdc, rect{bx - a.px(32), y + a.px(12), bx, y + a.px(44)}, "play", "primary", "Play", func() {
					_ = openWithDefaultPlayer(filepath.Join(a.engine.GetDownloadDir(), outName))
				})
			}

			pct := a.displayPct(j.ID, j.Progress)
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			pbr := rect{x, y + a.px(66), x + w, y + a.px(70)}
			fillSolidRect(hdc, pbr, colBorder)
			if fw := int32(float64(w) * pct / 100.0); fw > 0 {
				fillSolidRect(hdc, rect{pbr.Left, pbr.Top, pbr.Left + fw, pbr.Bottom}, stCol)
			}
			fillSolidRect(hdc, rect{x, y + rowH - 1, x + w, y + rowH}, colBorder)
		}
		y += rowH
	}
	return y - startY
}

func (a *nativeApp) paintBatch(hdc uintptr, x, y, yOff, w int32) int32 {
	startY := y
	pr := rect{x, y, x + w, y + a.px(214)}
	drawRoundBox(hdc, pr, a.px(10), colSurface, colBorder)
	er := rect{pr.Left + a.px(14), pr.Top + a.px(12), pr.Right - a.px(14), pr.Top + a.px(164)}
	drawRoundBox(hdc, er, a.px(8), colSurface, colBorder)

	a.mu.Lock()
	busy := a.batchBusy
	rows := append([]batchRow(nil), a.batchRows...)
	a.mu.Unlock()

	by := pr.Top + a.px(174)
	loadIcon := "download"
	if busy {
		loadIcon = "refresh"
	}
	a.drawIconBtn(hdc, rect{pr.Left + a.px(14), by, pr.Left + a.px(54), by + a.px(32)}, loadIcon, "primary", "Load links", func() {
		if !busy {
			a.expandBatch()
		}
	})
	a.drawBtn(hdc, rect{pr.Left + a.px(62), by, pr.Left + a.px(140), by + a.px(32)}, shortFmtLabel(appFormats[a.batchFmtIdx].ID), "outline", func() {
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
		a.drawIconBtn(hdc, rect{pr.Left + a.px(148), by, pr.Left + a.px(184), by + a.px(32)}, "check", "outline", "Toggle all", func() {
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
		a.drawBtn(hdc, rect{pr.Right - a.px(108), by, pr.Right - a.px(14), by + a.px(32)}, fmt.Sprintf("↓  %d", sel), "accent", func() {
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
			a.toast(fmt.Sprintf("Queued %d", added))
			a.setView(viewQueue)
		})
	}

	y = pr.Bottom + a.px(12)
	for i, br := range rows {
		rr := rect{x, y, x + w, y + a.px(36)}
		box := rect{rr.Left + a.px(6), rr.Top + a.px(10), rr.Left + a.px(22), rr.Top + a.px(26)}
		fillC := uintptr(colSurface)
		if br.checked {
			fillC = colAccent
		}
		drawRoundBox(hdc, box, a.px(4), fillC, colBorderH)
		idx := i
		a.addHit(rr, "", func() {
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
		drawTextRect(hdc, a.fontBody, lbl, rect{box.Right + a.px(12), rr.Top, rr.Right - a.px(64), rr.Bottom}, colText, dtVCenter|dtSingleLine|dtEndEllip)
		drawTextRect(hdc, a.fontMonoS, formatDur(br.entry.DurationSec), rect{rr.Right - a.px(60), rr.Top, rr.Right, rr.Bottom}, colSubtle, dtRight|dtVCenter|dtSingleLine)
		fillSolidRect(hdc, rect{rr.Left, rr.Bottom - 1, rr.Right, rr.Bottom}, colBorder)
		y += a.px(36)
	}
	return y - startY
}

func (a *nativeApp) paintLibrary(hdc uintptr, x, y, yOff, w int32) int32 {
	startY := y
	chips := []struct{ id, icon, tip string }{
		{"all", "batch", "All"},
		{"video", "play", "Video"},
		{"audio", "music", "Audio"},
	}
	cx := x
	for _, c := range chips {
		st := "outline"
		if a.libFilter == c.id {
			st = "primary"
		}
		id := c.id
		a.drawIconBtn(hdc, rect{cx, y, cx + a.px(40), y + a.px(32)}, c.icon, st, c.tip, func() {
			a.libFilter = id
			a.refreshLibraryAsync()
			a.invalidate()
		})
		cx += a.px(46)
	}
	fr := rect{x + w - a.px(262), y, x + w - a.px(46), y + a.px(32)}
	drawRoundBox(hdc, fr, a.px(8), colSurface, colBorder)
	a.drawIconBtn(hdc, rect{x + w - a.px(38), y, x + w, y + a.px(32)}, "refresh", "outline", "Refresh", func() {
		a.refreshLibraryAsync()
	})
	y += a.px(42)
	fillSolidRect(hdc, rect{x, y, x + w, y + 1}, colBorder)
	y += a.px(6) + yOff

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
		drawIcon(hdc, "library", rect{x + w/2 - a.px(18), y + a.px(48), x + w/2 + a.px(18), y + a.px(84)}, colBorderH, a.stroke())
		return (y + a.px(120)) - startY
	}
	for _, it := range items {
		rh := a.px(52)
		if y+rh >= a.headerH()-a.px(10) && y <= a.winH {
			ic := "music"
			if it.IsVideo {
				ic = "play"
			}
			tile := rect{x, y + a.px(7), x + a.px(38), y + a.px(45)}
			drawRoundBox(hdc, tile, a.px(8), colSurface, colBorder)
			drawIcon(hdc, ic, rect{tile.Left + a.px(10), tile.Top + a.px(10), tile.Right - a.px(10), tile.Bottom - a.px(10)}, colMuted, a.stroke())
			full := filepath.Join(a.engine.GetDownloadDir(), it.Name)
			a.addHit(tile, "", func() { _ = openWithDefaultPlayer(full) })
			drawTextRect(hdc, a.fontBold, it.Name, rect{x + a.px(50), y + a.px(7), x + w - a.px(120), y + a.px(27)}, colText, dtVCenter|dtSingleLine|dtEndEllip)
			drawTextRect(hdc, a.fontMonoS, fmt.Sprintf("%s · %s", it.Ext, formatBytes(it.SizeBytes)), rect{x + a.px(50), y + a.px(27), x + w - a.px(120), y + a.px(45)}, colSubtle, dtVCenter|dtSingleLine)
			name := it.Name
			a.drawIconBtn(hdc, rect{x + w - a.px(108), y + a.px(10), x + w - a.px(76), y + a.px(42)}, "play", "primary", "Play", func() {
				_ = openWithDefaultPlayer(full)
			})
			a.drawIconBtn(hdc, rect{x + w - a.px(70), y + a.px(10), x + w - a.px(38), y + a.px(42)}, "folder", "outline", "Reveal", func() {
				_ = revealInExplorer(full, true)
			})
			a.drawIconBtn(hdc, rect{x + w - a.px(32), y + a.px(10), x + w, y + a.px(42)}, "trash", "danger", "Delete", func() {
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
	leftW := int32(float64(w-a.px(14)) * 0.55)
	rightX := x + leftW + a.px(14)
	rightW := w - leftW - a.px(14)

	lp := rect{x, y, x + leftW, y + a.px(372)}
	drawRoundBox(hdc, lp, a.px(10), colSurface, colBorder)
	ry := lp.Top + a.px(18)
	drawTextRect(hdc, a.fontBold, "Quality", rect{lp.Left + a.px(18), ry, lp.Right - a.px(18), ry + a.px(20)}, colText, dtLeft|dtSingleLine)
	ry += a.px(28)
	qx := lp.Left + a.px(18)
	for i, f := range appFormats {
		sty := "chip"
		if st.DefaultQuality == f.ID {
			sty = "chip-active"
		}
		lbl := shortFmtLabel(f.ID)
		cw := a.px(60)
		if qx+cw > lp.Right-a.px(16) {
			break
		}
		fid := f.ID
		idx := i
		a.drawBtn(hdc, rect{qx, ry, qx + cw, ry + a.px(30)}, lbl, sty, func() {
			_, _ = a.settings.ApplyPatch(SettingsPatch{DefaultQuality: fid})
			a.quickFmtIdx = idx
			a.batchFmtIdx = idx
			a.invalidate()
		})
		qx += cw + a.px(8)
	}
	ry += a.px(44)
	fillSolidRect(hdc, rect{lp.Left + a.px(18), ry, lp.Right - a.px(18), ry + 1}, colBorder)
	ry += a.px(14)

	drawTextRect(hdc, a.fontBold, "Folder", rect{lp.Left + a.px(18), ry, lp.Right - a.px(96), ry + a.px(20)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontMonoS, st.DownloadDir, rect{lp.Left + a.px(18), ry + a.px(20), lp.Right - a.px(96), ry + a.px(38)}, colSubtle, dtLeft|dtSingleLine|dtEndEllip)
	a.drawIconBtn(hdc, rect{lp.Right - a.px(90), ry + a.px(4), lp.Right - a.px(56), ry + a.px(36)}, "search", "outline", "Browse", func() {
		a.browseFolderAsync()
	})
	a.drawIconBtn(hdc, rect{lp.Right - a.px(50), ry + a.px(4), lp.Right - a.px(16), ry + a.px(36)}, "folder", "outline", "Open", func() {
		_ = revealInExplorer(a.engine.GetDownloadDir(), false)
	})
	ry += a.px(52)
	fillSolidRect(hdc, rect{lp.Left + a.px(18), ry, lp.Right - a.px(18), ry + 1}, colBorder)
	ry += a.px(14)

	drawTextRect(hdc, a.fontBold, "Parallel", rect{lp.Left + a.px(18), ry, lp.Right - a.px(180), ry + a.px(30)}, colText, dtVCenter|dtSingleLine)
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
			a.invalidate()
		})
	}
	ry += a.px(46)
	fillSolidRect(hdc, rect{lp.Left + a.px(18), ry, lp.Right - a.px(18), ry + 1}, colBorder)
	ry += a.px(12)

	ry = a.paintToggleRow(hdc, lp.Left+a.px(18), lp.Right-a.px(18), ry, "Thumbnails", "FFmpeg", st.EmbedThumb, func() {
		next := !st.EmbedThumb
		_, _ = a.settings.ApplyPatch(SettingsPatch{EmbedThumb: &next})
		a.invalidate()
	})
	a.paintToggleRow(hdc, lp.Left+a.px(18), lp.Right-a.px(18), ry, "Subtitles", "FFmpeg", st.EmbedSubs, func() {
		next := !st.EmbedSubs
		_, _ = a.settings.ApplyPatch(SettingsPatch{EmbedSubs: &next})
		a.invalidate()
	})

	// Right panel: System, engines, installed path, app update + PK Intelligence
	rp := rect{rightX, y, rightX + rightW, y + a.px(388)}
	drawRoundBox(hdc, rp, a.px(10), colSurface, colBorder)
	sy := rp.Top + a.px(18)
	sy = a.paintToggleRow(hdc, rp.Left+a.px(18), rp.Right-a.px(18), sy, "Start with Windows", "Tray background", st.AutoStartup, func() {
		next := !st.AutoStartup
		if _, err := a.settings.ApplyPatch(SettingsPatch{AutoStartup: &next}); err != nil {
			a.toast(err.Error())
		}
		a.invalidate()
	})

	ver, status, ready, ffReady, ffStatus, ffPct, ffBusy := a.engine.EngineState()
	drawTextRect(hdc, a.fontBold, "yt-dlp", rect{rp.Left + a.px(18), sy, rp.Right - a.px(64), sy + a.px(20)}, colText, dtLeft|dtSingleLine)
	ytSub := status
	if ready {
		ytSub = ver
	}
	drawTextRect(hdc, a.fontMonoS, ytSub, rect{rp.Left + a.px(18), sy + a.px(20), rp.Right - a.px(64), sy + a.px(36)}, colSubtle, dtLeft|dtSingleLine)
	a.drawIconBtn(hdc, rect{rp.Right - a.px(52), sy + a.px(2), rp.Right - a.px(18), sy + a.px(34)}, "refresh", "primary", "Update yt-dlp", func() {
		a.updateYtdlpAsync()
	})
	sy += a.px(48)
	fillSolidRect(hdc, rect{rp.Left + a.px(18), sy, rp.Right - a.px(18), sy + 1}, colBorder)
	sy += a.px(12)

	drawTextRect(hdc, a.fontBold, "FFmpeg", rect{rp.Left + a.px(18), sy, rp.Right - a.px(64), sy + a.px(20)}, colText, dtLeft|dtSingleLine)
	ffTxt := ffStatus
	if ffReady {
		ffTxt = "Ready"
	} else if ffBusy {
		ffTxt = fmt.Sprintf("%d%%", ffPct)
	}
	drawTextRect(hdc, a.fontMonoS, ffTxt, rect{rp.Left + a.px(18), sy + a.px(20), rp.Right - a.px(64), sy + a.px(36)}, colSubtle, dtLeft|dtSingleLine)
	a.drawIconBtn(hdc, rect{rp.Right - a.px(52), sy + a.px(2), rp.Right - a.px(18), sy + a.px(34)}, "download", "accent", "Install FFmpeg", func() {
		if !ffBusy {
			a.installFFmpegAsync()
		}
	})
	sy += a.px(48)
	fillSolidRect(hdc, rect{rp.Left + a.px(18), sy, rp.Right - a.px(18), sy + 1}, colBorder)
	sy += a.px(12)

	drawTextRect(hdc, a.fontBold, "Server", rect{rp.Left + a.px(18), sy, rp.Right - a.px(18), sy + a.px(20)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontMonoS, a.serverAddr, rect{rp.Left + a.px(18), sy + a.px(20), rp.Right - a.px(18), sy + a.px(36)}, colSuccess, dtLeft|dtSingleLine)
	sy += a.px(48)
	fillSolidRect(hdc, rect{rp.Left + a.px(18), sy, rp.Right - a.px(18), sy + 1}, colBorder)
	sy += a.px(12)

	drawTextRect(hdc, a.fontBold, "Installed", rect{rp.Left + a.px(18), sy, rp.Right - a.px(64), sy + a.px(20)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontMonoS, installDirPath(), rect{rp.Left + a.px(18), sy + a.px(20), rp.Right - a.px(64), sy + a.px(36)}, colSubtle, dtLeft|dtSingleLine|dtEndEllip)
	a.drawIconBtn(hdc, rect{rp.Right - a.px(52), sy + a.px(2), rp.Right - a.px(18), sy + a.px(34)}, "trash", "danger", "Uninstall", func() {
		go func() {
			if runUninstall(8899, false) {
				_, _, _ = procPostMessageW.Call(a.hwnd, wmAppQuit, 0, 0)
			}
		}()
	})
	sy += a.px(48)
	fillSolidRect(hdc, rect{rp.Left + a.px(18), sy, rp.Right - a.px(18), sy + 1}, colBorder)
	sy += a.px(12)

	var ust AppUpdateState
	if a.updater != nil {
		ust = a.updater.State()
	}
	updCol := uintptr(colSubtle)
	updSub := "v" + a.version + " · " + ust.Status
	if ust.Available {
		updCol = colSuccess
		if ust.SizeBytes > 0 {
			updSub = fmt.Sprintf("v%s ready · %s", ust.LatestVersion, formatBytes(ust.SizeBytes))
		} else {
			updSub = fmt.Sprintf("v%s ready", ust.LatestVersion)
		}
	} else if ust.Error != "" {
		updCol = colDanger
		updSub = ust.Error
	} else if ust.Downloading {
		updCol = colText
		updSub = fmt.Sprintf("Downloading %d%%", ust.Progress)
	}
	drawTextRect(hdc, a.fontBold, "App update", rect{rp.Left + a.px(18), sy, rp.Right - a.px(64), sy + a.px(20)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontMonoS, updSub, rect{rp.Left + a.px(18), sy + a.px(20), rp.Right - a.px(64), sy + a.px(36)}, updCol, dtLeft|dtSingleLine|dtEndEllip)
	if ust.Downloading {
		pbr := rect{rp.Left + a.px(18), sy + a.px(38), rp.Right - a.px(64), sy + a.px(42)}
		fillSolidRect(hdc, pbr, colBorder)
		if fw := int32(float64(pbr.Right-pbr.Left) * float64(ust.Progress) / 100.0); fw > 0 {
			fillSolidRect(hdc, rect{pbr.Left, pbr.Top, pbr.Left + fw, pbr.Bottom}, colAccent)
		}
	}
	if ust.Available && !ust.Downloading {
		a.drawIconBtn(hdc, rect{rp.Right - a.px(52), sy + a.px(2), rp.Right - a.px(18), sy + a.px(34)}, "download", "primary", "Update & restart", func() {
			a.installAppUpdateAsync()
		})
	} else {
		a.drawIconBtn(hdc, rect{rp.Right - a.px(52), sy + a.px(2), rp.Right - a.px(18), sy + a.px(34)}, "refresh", "outline", "Check for updates", func() {
			a.checkAppUpdateAsync(true)
		})
	}

	ap := rect{rightX, rp.Bottom + a.px(14), rightX + rightW, rp.Bottom + a.px(94)}
	drawRoundBox(hdc, ap, a.px(10), colSurface, colBorder)
	if a.pkLogo != nil {
		lsz := a.px(48)
		drawDIB(hdc, a.pkLogo, rect{ap.Left + a.px(16), ap.Top + a.px(16), ap.Left + a.px(16) + lsz, ap.Top + a.px(16) + lsz})
	}
	drawTextRect(hdc, a.fontTitle, "PK Intelligence", rect{ap.Left + a.px(78), ap.Top + a.px(18), ap.Right - a.px(16), ap.Top + a.px(42)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontMonoS, "KON Media · v"+a.version, rect{ap.Left + a.px(78), ap.Top + a.px(42), ap.Right - a.px(16), ap.Top + a.px(62)}, colMuted, dtLeft|dtSingleLine)

	return (maxI32(lp.Bottom, ap.Bottom) + a.px(24)) - startY
}

func (a *nativeApp) paintToggleRow(hdc uintptr, left, right, y int32, label, desc string, on bool, onClick func()) int32 {
	drawTextRect(hdc, a.fontBold, label, rect{left, y, right - a.px(56), y + a.px(20)}, colText, dtLeft|dtSingleLine)
	drawTextRect(hdc, a.fontSmall, desc, rect{left, y + a.px(20), right - a.px(56), y + a.px(36)}, colSubtle, dtLeft|dtSingleLine)
	tr := rect{right - a.px(42), y + a.px(6), right, y + a.px(28)}
	bg, bdr, knob := uintptr(colAlt), uintptr(colBorder), uintptr(colMuted)
	kx := tr.Left + a.px(11)
	if on {
		bg, bdr, knob = colText, colText, colBG
		kx = tr.Right - a.px(11)
	}
	drawRoundBox(hdc, tr, a.px(22), bg, bdr)
	drawCircle(hdc, kx, (tr.Top+tr.Bottom)/2, a.px(7), knob)
	a.addHit(rect{tr.Left - a.px(6), tr.Top - a.px(6), tr.Right + a.px(6), tr.Bottom + a.px(6)}, "", onClick)
	ny := y + a.px(46)
	fillSolidRect(hdc, rect{left, ny, right, ny + 1}, colBorder)
	return ny + a.px(12)
}

func engineHead(ready bool, ver, status string) string {
	if ready {
		if ver != "" {
			return ver
		}
		return "OK"
	}
	return status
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
