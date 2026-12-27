//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

const (
	// Window classes / styles
	wsOverlappedWindow = 0x00CF0000
	wsChild            = 0x40000000
	wsVisible          = 0x10000000
	wsClipChildren     = 0x02000000
	wsTabStop          = 0x00010000
	wsVScroll          = 0x00200000
	wsExClientEdge     = 0x00000200

	esAutoHScroll = 0x0080
	esMultiLine   = 0x0004
	esAutoVScroll = 0x0040
	esWantReturn  = 0x1000

	csHRedraw = 0x0002
	csVRedraw = 0x0001

	swHide    = 0
	swShow    = 5
	swRestore = 9

	// Messages
	wmCreate         = 0x0001
	wmDestroy        = 0x0002
	wmSize           = 0x0005
	wmPaint          = 0x000F
	wmClose          = 0x0010
	wmQuit           = 0x0012
	wmEraseBkgnd     = 0x0014
	wmSetCursor      = 0x0020
	wmGetMinMaxInfo  = 0x0024
	wmSetFont        = 0x0030
	wmCommand        = 0x0111
	wmTimer          = 0x0113
	wmCtlColorEdit   = 0x0133
	wmCtlColorStatic = 0x0138
	wmNCCalcSize     = 0x0083
	wmNCHitTest      = 0x0084
	wmSysCommand     = 0x0112
	wmMouseMove      = 0x0200
	wmLButtonDown    = 0x0201
	wmLButtonUp      = 0x0202
	wmLButtonDblClk  = 0x0203
	wmRButtonUp      = 0x0205
	wmMouseWheel     = 0x020A
	wmMouseLeave     = 0x02A3
	wmDpiChanged     = 0x02E0
	wmSetIcon        = 0x0080

	tmeLeave = 0x00000002

	// WM_NCHITTEST codes
	htClient      = 1
	htCaption     = 2
	htLeft        = 10
	htRight       = 11
	htTop         = 12
	htTopLeft     = 13
	htTopRight    = 14
	htBottom      = 15
	htBottomLeft  = 16
	htBottomRight = 17

	// WM_SYSCOMMAND codes
	scMinimize = 0xF020
	scMaximize = 0xF030
	scRestore  = 0xF120

	// Monitor lookup
	monitorDefaultToNearest = 2

	wmUser        = 0x0400
	wmAppRefresh  = wmUser + 1
	wmAppTray     = wmUser + 2
	wmAppRestore  = wmUser + 10
	wmAppSearchOK = wmUser + 11
	wmAppBatchOK  = wmUser + 12
	wmAppLibOK    = wmUser + 13
	wmAppToast    = wmUser + 14
	wmAppThumb    = wmUser + 15
	wmAppQuit     = wmUser + 16

	emSetCueBanner = 0x1501

	// Mouse / cursor / icons
	idcArrow     = 32512
	idcHand      = 32649
	imageIcon    = 1
	lrDefaultSz  = 0x0040
	lrShared     = 0x8000
	iconSmall    = 0
	iconBig      = 1
	smCxScreen   = 0
	smCyScreen   = 1
	transparent  = 1
	psSolid      = 0
	dtLeft       = 0x00000000
	dtCenter     = 0x00000001
	dtRight      = 0x00000002
	dtVCenter    = 0x00000004
	dtWordBreak  = 0x00000010
	dtSingleLine = 0x00000020
	dtNoPrefix   = 0x00000800
	dtEndEllip   = 0x00008000
	dtEditCtrl   = 0x00002000

	srccopy      = 0x00CC0020
	halftone     = 4
	dibRGBColors = 0
	biRGB        = 0

	// Tray icon
	nimAdd       = 0x00000000
	nimModify    = 0x00000001
	nimDelete    = 0x00000002
	nifMessage   = 0x00000001
	nifIcon      = 0x00000002
	nifTip       = 0x00000004
	nifInfo      = 0x00000010
	niifInfo     = 0x00000001
	niifNoSound  = 0x00000010

	mfString     = 0x00000000
	mfSeparator  = 0x00000800
	mfChecked    = 0x00000008
	tpmRightBtn  = 0x0002
	tpmBottomAln = 0x0020
	tpmReturnCmd = 0x0100

	// DWM dark chrome + Win11 rounded corners
	dwmUseImmersiveDarkMode    = 20
	dwmWindowCornerPreference  = 33
	dwmwcpRound                = 2
	dwmBorderColor             = 34
	dwmCaptionColor            = 35
	dwmTextColor               = 36

	// Fonts
	fwNormal         = 400
	fwMedium         = 500
	fwSemiBold       = 600
	fwBold           = 700
	defaultCharset   = 1
	cleartypeQuality = 5

	// Colors (Windows COLORREF = 0x00BBGGRR)
	colBG      = 0x00101111 // #111110
	colBar     = 0x00121415 // #151412
	colSurface = 0x00171A1B // #1B1A17
	colAlt     = 0x001E2224 // #24221E
	colBorder  = 0x00282D30 // #302D28
	colBorderH = 0x003F464A // #4A463F
	colText    = 0x00EAF1F4 // #F4F1EA
	colMuted   = 0x0098A3A9 // #A9A398
	colSubtle  = 0x00687075 // #757068
	colAccent  = 0x003240E0 // #E04032
	colAccSoft = 0x001C1E33 // dark vermilion tint
	colAccBdr  = 0x002A337A // vermilion border
	colSuccess = 0x007AB85C // #5CB87A
	colWarning = 0x00389BD9 // #D99B38
	colWarnBg  = 0x001A2029 // dark amber tint
	colDanger  = 0x004E5AE0 // #E05A4E
	colBlack   = 0x000D0D0C

	appUserModelID  = "PKIntelligence.KONMedia"
	mainWindowClass = "KONMediaNativeWin"
	mainWindowTitle = "KON Media"
)

var (
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modGdi32    = syscall.NewLazyDLL("gdi32.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")
	modDwmAPI   = syscall.NewLazyDLL("dwmapi.dll")

	procGetModuleHandleW   = modKernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW   = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW    = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW     = modUser32.NewProc("DefWindowProcW")
	procDestroyWindow      = modUser32.NewProc("DestroyWindow")
	procShowWindow         = modUser32.NewProc("ShowWindow")
	procUpdateWindow       = modUser32.NewProc("UpdateWindow")
	procSetForegroundWin   = modUser32.NewProc("SetForegroundWindow")
	procFindWindowW        = modUser32.NewProc("FindWindowW")
	procGetMessageW        = modUser32.NewProc("GetMessageW")
	procTranslateMessage   = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW   = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage    = modUser32.NewProc("PostQuitMessage")
	procPostMessageW       = modUser32.NewProc("PostMessageW")
	procSendMessageW       = modUser32.NewProc("SendMessageW")
	procBeginPaint         = modUser32.NewProc("BeginPaint")
	procEndPaint           = modUser32.NewProc("EndPaint")
	procInvalidateRect     = modUser32.NewProc("InvalidateRect")
	procGetClientRect      = modUser32.NewProc("GetClientRect")
	procGetWindowRect      = modUser32.NewProc("GetWindowRect")
	procIsZoomed           = modUser32.NewProc("IsZoomed")
	procMonitorFromWindow  = modUser32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW    = modUser32.NewProc("GetMonitorInfoW")
	procGetSystemMetrics   = modUser32.NewProc("GetSystemMetrics")
	procGetDpiForWindow    = modUser32.NewProc("GetDpiForWindow")
	procLoadCursorW        = modUser32.NewProc("LoadCursorW")
	procSetCursor          = modUser32.NewProc("SetCursor")
	procLoadImageW         = modUser32.NewProc("LoadImageW")
	procSetTimer           = modUser32.NewProc("SetTimer")
	procKillTimer          = modUser32.NewProc("KillTimer")
	procSetWindowPos       = modUser32.NewProc("SetWindowPos")
	procGetWindowTextLenW  = modUser32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW     = modUser32.NewProc("GetWindowTextW")
	procSetWindowTextW     = modUser32.NewProc("SetWindowTextW")
	procSetFocus           = modUser32.NewProc("SetFocus")
	procFillRect           = modUser32.NewProc("FillRect")
	procDrawTextW          = modUser32.NewProc("DrawTextW")
	procCreatePopupMenu    = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW        = modUser32.NewProc("AppendMenuW")
	procSetMenuDefaultItem = modUser32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu     = modUser32.NewProc("TrackPopupMenu")
	procDestroyMenu        = modUser32.NewProc("DestroyMenu")
	procGetCursorPos       = modUser32.NewProc("GetCursorPos")
	procTrackMouseEvent    = modUser32.NewProc("TrackMouseEvent")
	procRegisterWindowMsgW = modUser32.NewProc("RegisterWindowMessageW")
	procIsDialogMessageW   = modUser32.NewProc("IsDialogMessageW")
	procGetKeyState        = modUser32.NewProc("GetKeyState")
	procOpenClipboard      = modUser32.NewProc("OpenClipboard")
	procCloseClipboard     = modUser32.NewProc("CloseClipboard")
	procGetClipboardData   = modUser32.NewProc("GetClipboardData")
	procGlobalLock         = modKernel32.NewProc("GlobalLock")
	procGlobalUnlock       = modKernel32.NewProc("GlobalUnlock")

	procCreateCompatibleDC     = modGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = modGdi32.NewProc("CreateCompatibleBitmap")
	procDeleteDC               = modGdi32.NewProc("DeleteDC")
	procSelectObject           = modGdi32.NewProc("SelectObject")
	procDeleteObject           = modGdi32.NewProc("DeleteObject")
	procBitBlt                 = modGdi32.NewProc("BitBlt")
	procCreateSolidBrush       = modGdi32.NewProc("CreateSolidBrush")
	procCreatePen              = modGdi32.NewProc("CreatePen")
	procRoundRect              = modGdi32.NewProc("RoundRect")
	procRectangle              = modGdi32.NewProc("Rectangle")
	procEllipse                = modGdi32.NewProc("Ellipse")
	procSetBkMode              = modGdi32.NewProc("SetBkMode")
	procSetBkColor             = modGdi32.NewProc("SetBkColor")
	procSetTextColor           = modGdi32.NewProc("SetTextColor")
	procCreateFontIndirectW    = modGdi32.NewProc("CreateFontIndirectW")
	procSetStretchBltMode      = modGdi32.NewProc("SetStretchBltMode")
	procSetBrushOrgEx          = modGdi32.NewProc("SetBrushOrgEx")
	procStretchDIBits          = modGdi32.NewProc("StretchDIBits")
	procGetDeviceCaps          = modGdi32.NewProc("GetDeviceCaps")

	procShellNotifyIconW = modShell32.NewProc("Shell_NotifyIconW")
	procSetAUM           = modShell32.NewProc("SetCurrentProcessExplicitAppUserModelID")
	procDwmSetAttr       = modDwmAPI.NewProc("DwmSetWindowAttribute")
)

type point struct {
	X int32
	Y int32
}

type rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type msgStruct struct {
	Hwnd    uintptr
	Message uint32
	_       uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	_       uint32
}

type paintStruct struct {
	Hdc         uintptr
	FErase      int32
	RcPaint     rect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
	_           [4]byte
}

type minMaxInfo struct {
	PtReserved     point
	PtMaxSize      point
	PtMaxPosition  point
	PtMinTrackSize point
	PtMaxTrackSize point
}

type logFontW struct {
	LfHeight         int32
	LfWidth          int32
	LfEscapement     int32
	LfOrientation    int32
	LfWeight         int32
	LfItalic         byte
	LfUnderline      byte
	LfStrikeOut      byte
	LfCharSet        byte
	LfOutPrecision   byte
	LfClipPrecision  byte
	LfQuality        byte
	LfPitchAndFamily byte
	LfFaceName       [32]uint16
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	BmiHeader bitmapInfoHeader
	BmiColors [1]uint32
}

// notifyIconDataW matches Win7+ x64 NOTIFYICONDATAW (976 bytes).
type notifyIconDataW struct {
	CbSize           uint32
	_                uint32
	Hwnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	_                uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

// Compile-time struct size verification for Windows amd64 ABI.
var (
	_ [48]byte  = [unsafe.Sizeof(msgStruct{})]byte{}
	_ [72]byte  = [unsafe.Sizeof(paintStruct{})]byte{}
	_ [92]byte  = [unsafe.Sizeof(logFontW{})]byte{}
	_ [40]byte  = [unsafe.Sizeof(bitmapInfoHeader{})]byte{}
	_ [976]byte = [unsafe.Sizeof(notifyIconDataW{})]byte{}
)

func utf16Ptr(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

func copyUTF16(dst []uint16, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil || len(u) == 0 {
		return
	}
	n := len(u)
	if n > len(dst) {
		n = len(dst)
		u[n-1] = 0
	}
	copy(dst[:n], u[:n])
}

func setAppUserModelID() {
	_, _, _ = procSetAUM.Call(uintptr(unsafe.Pointer(utf16Ptr(appUserModelID))))
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
}

var _ [40]byte = [unsafe.Sizeof(monitorInfo{})]byte{}

func applyDarkTitleBar(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	dark := uint32(1)
	corner := uint32(dwmwcpRound)
	caption := uint32(colBar)
	text := uint32(colText)
	border := uint32(colBorder)
	_, _, _ = procDwmSetAttr.Call(hwnd, dwmUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
	_, _, _ = procDwmSetAttr.Call(hwnd, dwmWindowCornerPreference, uintptr(unsafe.Pointer(&corner)), unsafe.Sizeof(corner))
	_, _, _ = procDwmSetAttr.Call(hwnd, dwmCaptionColor, uintptr(unsafe.Pointer(&caption)), unsafe.Sizeof(caption))
	_, _, _ = procDwmSetAttr.Call(hwnd, dwmTextColor, uintptr(unsafe.Pointer(&text)), unsafe.Sizeof(text))
	_, _, _ = procDwmSetAttr.Call(hwnd, dwmBorderColor, uintptr(unsafe.Pointer(&border)), unsafe.Sizeof(border))
}

func isMaximized(hwnd uintptr) bool {
	r, _, _ := procIsZoomed.Call(hwnd)
	return r != 0
}

func focusExistingWindow() bool {
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(utf16Ptr(mainWindowClass))), uintptr(unsafe.Pointer(utf16Ptr(mainWindowTitle))))
	if hwnd == 0 {
		return false
	}
	_, _, _ = procPostMessageW.Call(hwnd, wmAppRestore, 0, 0)
	return true
}

func getWindowDPI(hwnd uintptr) int {
	if procGetDpiForWindow.Find() == nil && hwnd != 0 {
		dpi, _, _ := procGetDpiForWindow.Call(hwnd)
		if dpi >= 72 && dpi <= 480 {
			return int(dpi)
		}
	}
	return 96
}

func makeFont(face string, heightPx int, weight int) uintptr {
	var lf logFontW
	lf.LfHeight = -int32(heightPx)
	lf.LfWeight = int32(weight)
	lf.LfCharSet = defaultCharset
	lf.LfQuality = cleartypeQuality
	copyUTF16(lf.LfFaceName[:], face)
	h, _, _ := procCreateFontIndirectW.Call(uintptr(unsafe.Pointer(&lf)))
	return h
}

func getEditText(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLenW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	_, _, _ = procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return syscall.UTF16ToString(buf)
}

func setEditText(hwnd uintptr, s string) {
	_, _, _ = procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(utf16Ptr(s))))
}

func setCueBanner(hwnd uintptr, placeholder string) {
	_, _, _ = procSendMessageW.Call(hwnd, emSetCueBanner, 1, uintptr(unsafe.Pointer(utf16Ptr(placeholder))))
}

func getClipboardText() string {
	r, _, _ := procOpenClipboard.Call(0)
	if r == 0 {
		return ""
	}
	defer procCloseClipboard.Call()
	const cfUnicodeText = 13
	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return ""
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return ""
	}
	defer procGlobalUnlock.Call(h)
	var u16 []uint16
	for i := 0; i < 4096; i++ {
		ch := *(*uint16)(unsafe.Pointer(ptr + uintptr(i*2)))
		if ch == 0 {
			break
		}
		u16 = append(u16, ch)
	}
	return syscall.UTF16ToString(u16)
}

func fillSolidRect(hdc uintptr, r rect, color uintptr) {
	br, _, _ := procCreateSolidBrush.Call(color)
	_, _, _ = procFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), br)
	_, _, _ = procDeleteObject.Call(br)
}

func drawRoundBox(hdc uintptr, r rect, radius int32, fillCol, borderCol uintptr) {
	br, _, _ := procCreateSolidBrush.Call(fillCol)
	pen, _, _ := procCreatePen.Call(psSolid, 1, borderCol)
	oldBr, _, _ := procSelectObject.Call(hdc, br)
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	_, _, _ = procRoundRect.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), uintptr(radius), uintptr(radius))
	_, _, _ = procSelectObject.Call(hdc, oldBr)
	_, _, _ = procSelectObject.Call(hdc, oldPen)
	_, _, _ = procDeleteObject.Call(br)
	_, _, _ = procDeleteObject.Call(pen)
}

func drawLine(hdc uintptr, x1, y1, x2, y2 int32, col uintptr) {
	pen, _, _ := procCreatePen.Call(psSolid, 1, col)
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	_, _, _ = procRectangle.Call(hdc, uintptr(x1), uintptr(y1), uintptr(x2), uintptr(y2))
	_, _, _ = procSelectObject.Call(hdc, oldPen)
	_, _, _ = procDeleteObject.Call(pen)
}

func drawCircle(hdc uintptr, cx, cy, rad int32, fillCol uintptr) {
	br, _, _ := procCreateSolidBrush.Call(fillCol)
	pen, _, _ := procCreatePen.Call(psSolid, 1, fillCol)
	oldBr, _, _ := procSelectObject.Call(hdc, br)
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	_, _, _ = procEllipse.Call(hdc, uintptr(cx-rad), uintptr(cy-rad), uintptr(cx+rad), uintptr(cy+rad))
	_, _, _ = procSelectObject.Call(hdc, oldBr)
	_, _, _ = procSelectObject.Call(hdc, oldPen)
	_, _, _ = procDeleteObject.Call(br)
	_, _, _ = procDeleteObject.Call(pen)
}

func drawTextRect(hdc uintptr, font uintptr, text string, r rect, color uintptr, flags uintptr) {
	if text == "" {
		return
	}
	oldFont, _, _ := procSelectObject.Call(hdc, font)
	_, _, _ = procSetTextColor.Call(hdc, color)
	_, _, _ = procSetBkMode.Call(hdc, transparent)
	u, err := syscall.UTF16FromString(text)
	if err == nil && len(u) > 1 {
		_, _, _ = procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), flags|dtNoPrefix)
	}
	_, _, _ = procSelectObject.Call(hdc, oldFont)
}

const colorOnColor = 3

func drawDIB(hdc uintptr, d *dibImage, dst rect) {
	if d == nil || len(d.BGRA) == 0 || d.W <= 0 || d.H <= 0 {
		return
	}
	dstW := dst.Right - dst.Left
	dstH := dst.Bottom - dst.Top
	if dstW <= 0 || dstH <= 0 {
		return
	}
	var bi bitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bitmapInfoHeader{}))
	bi.BmiHeader.BiWidth = d.W
	bi.BmiHeader.BiHeight = d.H // positive = standard bottom-up Windows DIB
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = biRGB
	bi.BmiHeader.BiSizeImage = uint32(len(d.BGRA))

	_, _, _ = procSetStretchBltMode.Call(hdc, halftone)
	_, _, _ = procSetBrushOrgEx.Call(hdc, 0, 0, 0)
	copied, _, _ := procStretchDIBits.Call(
		hdc,
		uintptr(dst.Left), uintptr(dst.Top), uintptr(dstW), uintptr(dstH),
		0, 0, uintptr(d.W), uintptr(d.H),
		uintptr(unsafe.Pointer(&d.BGRA[0])),
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
		srccopy,
	)
	if copied == 0 || int32(copied) < 0 {
		_, _, _ = procSetStretchBltMode.Call(hdc, colorOnColor)
		_, _, _ = procStretchDIBits.Call(
			hdc,
			uintptr(dst.Left), uintptr(dst.Top), uintptr(dstW), uintptr(dstH),
			0, 0, uintptr(d.W), uintptr(d.H),
			uintptr(unsafe.Pointer(&d.BGRA[0])),
			uintptr(unsafe.Pointer(&bi)),
			dibRGBColors,
			srccopy,
		)
	}
}

type trackMouseEventStruct struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

var _ [24]byte = [unsafe.Sizeof(trackMouseEventStruct{})]byte{}

func trackMouseLeave(hwnd uintptr) {
	if hwnd == 0 || procTrackMouseEvent.Find() != nil {
		return
	}
	var tme trackMouseEventStruct
	tme.CbSize = uint32(unsafe.Sizeof(tme))
	tme.DwFlags = tmeLeave
	tme.HwndTrack = hwnd
	_, _, _ = procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
}

func lerpColor(c1, c2 uintptr, t float64) uintptr {
	if t <= 0 {
		return c1
	}
	if t >= 1 {
		return c2
	}
	r1 := float64(c1 & 0xFF)
	g1 := float64((c1 >> 8) & 0xFF)
	b1 := float64((c1 >> 16) & 0xFF)
	r2 := float64(c2 & 0xFF)
	g2 := float64((c2 >> 8) & 0xFF)
	b2 := float64((c2 >> 16) & 0xFF)
	r := uint32(r1 + (r2-r1)*t + 0.5)
	g := uint32(g1 + (g2-g1)*t + 0.5)
	b := uint32(b1 + (b2-b1)*t + 0.5)
	return uintptr(r | (g << 8) | (b << 16))
}

func drawRoundSolid(hdc uintptr, r rect, radius int32, fillCol uintptr) {
	drawRoundBox(hdc, r, radius, fillCol, fillCol)
}

