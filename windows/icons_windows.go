//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	procMoveToEx = modGdi32.NewProc("MoveToEx")
	procLineTo   = modGdi32.NewProc("LineTo")
	procPolygon  = modGdi32.NewProc("Polygon")
	procPolyline = modGdi32.NewProc("Polyline")
)

func moveTo(hdc uintptr, x, y int32) {
	_, _, _ = procMoveToEx.Call(hdc, uintptr(x), uintptr(y), 0)
}

func lineTo(hdc uintptr, x, y int32) {
	_, _, _ = procLineTo.Call(hdc, uintptr(x), uintptr(y))
}

func strokeLine(hdc uintptr, x1, y1, x2, y2 int32) {
	moveTo(hdc, x1, y1)
	lineTo(hdc, x2, y2)
}

func withPen(hdc uintptr, width int32, col uintptr, fn func()) {
	if width < 1 {
		width = 1
	}
	pen, _, _ := procCreatePen.Call(psSolid, uintptr(width), col)
	nullBr := getStockNullBrush()
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	oldBr, _, _ := procSelectObject.Call(hdc, nullBr)
	fn()
	_, _, _ = procSelectObject.Call(hdc, oldPen)
	_, _, _ = procSelectObject.Call(hdc, oldBr)
	_, _, _ = procDeleteObject.Call(pen)
}

func withSolid(hdc uintptr, col uintptr, fn func()) {
	br, _, _ := procCreateSolidBrush.Call(col)
	pen, _, _ := procCreatePen.Call(psSolid, 1, col)
	oldBr, _, _ := procSelectObject.Call(hdc, br)
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	fn()
	_, _, _ = procSelectObject.Call(hdc, oldBr)
	_, _, _ = procSelectObject.Call(hdc, oldPen)
	_, _, _ = procDeleteObject.Call(br)
	_, _, _ = procDeleteObject.Call(pen)
}

var procGetStockObject = modGdi32.NewProc("GetStockObject")

func getStockNullBrush() uintptr {
	const nullBrush = 5
	h, _, _ := procGetStockObject.Call(nullBrush)
	return h
}

func drawPoly(hdc uintptr, pts []point) {
	if len(pts) < 3 {
		return
	}
	_, _, _ = procPolygon.Call(hdc, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts)))
}

func drawPolyline(hdc uintptr, pts []point) {
	if len(pts) < 2 {
		return
	}
	_, _, _ = procPolyline.Call(hdc, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts)))
}

// drawIcon renders razor-sharp vector icons directly via Win32 GDI centered inside r.
func drawIcon(hdc uintptr, name string, r rect, col uintptr, stroke int32) {
	cx := (r.Left + r.Right) / 2
	cy := (r.Top + r.Bottom) / 2
	sz := r.Right - r.Left
	if h := r.Bottom - r.Top; h < sz {
		sz = h
	}
	u := float64(sz) / 24.0
	p := func(dx, dy float64) (int32, int32) {
		return cx + int32((dx-12)*u), cy + int32((dy-12)*u)
	}
	pt := func(dx, dy float64) point {
		x, y := p(dx, dy)
		return point{x, y}
	}
	sw := stroke
	if sw < 1 {
		sw = 1
	}

	switch name {
	case "search":
		withPen(hdc, sw, col, func() {
			l, t := p(4.5, 4.5)
			ri, b := p(16.5, 16.5)
			_, _, _ = procEllipse.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
			x1, y1 := p(15, 15)
			x2, y2 := p(20, 20)
			strokeLine(hdc, x1, y1, x2, y2)
		})

	case "download":
		withPen(hdc, sw, col, func() {
			x1, y1 := p(12, 4)
			x2, y2 := p(12, 15)
			strokeLine(hdc, x1, y1, x2, y2)
			drawPolyline(hdc, []point{pt(7.5, 11), pt(12, 15.5), pt(16.5, 11)})
			drawPolyline(hdc, []point{pt(4.5, 17), pt(4.5, 19.5), pt(19.5, 19.5), pt(19.5, 17)})
		})

	case "batch":
		withPen(hdc, sw, col, func() {
			l, t := p(4, 4.5)
			ri, b := p(20, 9.5)
			_, _, _ = procRoundRect.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b), uintptr(int32(2*u)), uintptr(int32(2*u)))
			l, t = p(4, 11.5)
			ri, b = p(20, 16.5)
			_, _, _ = procRoundRect.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b), uintptr(int32(2*u)), uintptr(int32(2*u)))
			x1, y1 := p(4, 19.5)
			x2, y2 := p(15, 19.5)
			strokeLine(hdc, x1, y1, x2, y2)
		})

	case "library":
		withPen(hdc, sw, col, func() {
			l, t := p(3.5, 5)
			ri, b := p(20.5, 19)
			_, _, _ = procRoundRect.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b), uintptr(int32(3*u)), uintptr(int32(3*u)))
		})
		withSolid(hdc, col, func() {
			drawPoly(hdc, []point{pt(10, 8.8), pt(15.8, 12), pt(10, 15.2)})
		})

	case "settings":
		withPen(hdc, sw, col, func() {
			l, t := p(8.8, 8.8)
			ri, b := p(15.2, 15.2)
			_, _, _ = procEllipse.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
			l, t = p(5.8, 5.8)
			ri, b = p(18.2, 18.2)
			_, _, _ = procEllipse.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
			// 8 solid gear teeth connected to the outer ring
			ticks := [][4]float64{
				{12, 3.0, 12, 5.8}, {12, 18.2, 12, 21.0},
				{3.0, 12, 5.8, 12}, {18.2, 12, 21.0, 12},
				{5.6, 5.6, 7.6, 7.6}, {16.4, 16.4, 18.4, 18.4},
				{18.4, 5.6, 16.4, 7.6}, {7.6, 16.4, 5.6, 18.4},
			}
			for _, tk := range ticks {
				x1, y1 := p(tk[0], tk[1])
				x2, y2 := p(tk[2], tk[3])
				strokeLine(hdc, x1, y1, x2, y2)
			}
		})

	case "folder":
		withPen(hdc, sw, col, func() {
			drawPoly(hdc, []point{
				pt(3.5, 6), pt(9.5, 6), pt(11.5, 8.2), pt(20.5, 8.2),
				pt(20.5, 18.5), pt(3.5, 18.5),
			})
		})

	case "power":
		withPen(hdc, sw, col, func() {
			x1, y1 := p(12, 4)
			x2, y2 := p(12, 11.5)
			strokeLine(hdc, x1, y1, x2, y2)
			drawPolyline(hdc, []point{
				pt(7.8, 6.8), pt(5.3, 9.5), pt(5, 13.5), pt(7.2, 17.3),
				pt(12, 19.5), pt(16.8, 17.3), pt(19, 13.5), pt(18.7, 9.5), pt(16.2, 6.8),
			})
		})

	case "play":
		withSolid(hdc, col, func() {
			drawPoly(hdc, []point{pt(7.5, 5.5), pt(18.5, 12), pt(7.5, 18.5)})
		})

	case "pause":
		withSolid(hdc, col, func() {
			l, t := p(6.5, 5.5)
			ri, b := p(10.5, 18.5)
			_, _, _ = procRoundRect.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b), uintptr(int32(2*u)), uintptr(int32(2*u)))
			l, t = p(13.5, 5.5)
			ri, b = p(17.5, 18.5)
			_, _, _ = procRoundRect.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b), uintptr(int32(2*u)), uintptr(int32(2*u)))
		})

	case "paste":
		withPen(hdc, sw, col, func() {
			l, t := p(7, 5.5)
			ri, b := p(17, 19.5)
			_, _, _ = procRoundRect.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b), uintptr(int32(2*u)), uintptr(int32(2*u)))
			l, t = p(9.5, 3.8)
			ri, b = p(14.5, 7)
			_, _, _ = procRoundRect.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b), uintptr(int32(1*u)), uintptr(int32(1*u)))
		})

	case "link":
		withPen(hdc, sw, col, func() {
			drawPolyline(hdc, []point{pt(10.5, 13.5), pt(13.5, 10.5)})
			drawPolyline(hdc, []point{pt(9, 9.5), pt(6, 12.5), pt(6, 16.5), pt(9, 18.5), pt(12, 16.5)})
			drawPolyline(hdc, []point{pt(15, 14.5), pt(18, 11.5), pt(18, 7.5), pt(15, 5.5), pt(12, 7.5)})
		})

	case "trash":
		withPen(hdc, sw, col, func() {
			x1, y1 := p(5, 7)
			x2, y2 := p(19, 7)
			strokeLine(hdc, x1, y1, x2, y2)
			drawPolyline(hdc, []point{pt(9, 7), pt(9, 4.5), pt(15, 4.5), pt(15, 7)})
			drawPolyline(hdc, []point{pt(6.5, 7), pt(7.5, 19.5), pt(16.5, 19.5), pt(17.5, 7)})
			x1, y1 = p(10, 10.5)
			x2, y2 = p(10, 16.5)
			strokeLine(hdc, x1, y1, x2, y2)
			x1, y1 = p(14, 10.5)
			x2, y2 = p(14, 16.5)
			strokeLine(hdc, x1, y1, x2, y2)
		})

	case "refresh":
		withPen(hdc, sw, col, func() {
			drawPolyline(hdc, []point{
				pt(18.5, 9), pt(16, 5.8), pt(12, 4.8), pt(7.5, 6.2),
				pt(5.2, 10), pt(5.5, 14.5), pt(8.5, 18), pt(13, 19), pt(17.5, 16.5),
			})
			drawPolyline(hdc, []point{pt(15.5, 9), pt(19, 9.2), pt(19, 5.5)})
		})

	case "retry":
		drawIcon(hdc, "refresh", r, col, stroke)

	case "check":
		withPen(hdc, sw, col, func() {
			drawPolyline(hdc, []point{pt(5, 12.5), pt(9.8, 17.2), pt(19, 7)})
		})

	case "close", "x":
		withPen(hdc, sw, col, func() {
			x1, y1 := p(6.5, 6.5)
			x2, y2 := p(17.5, 17.5)
			strokeLine(hdc, x1, y1, x2, y2)
			x1, y1 = p(17.5, 6.5)
			x2, y2 = p(6.5, 17.5)
			strokeLine(hdc, x1, y1, x2, y2)
		})

	case "min":
		withPen(hdc, sw, col, func() {
			x1, y1 := p(6, 12)
			x2, y2 := p(18, 12)
			strokeLine(hdc, x1, y1, x2, y2)
		})

	case "max":
		withPen(hdc, sw, col, func() {
			l, t := p(6.5, 6.5)
			ri, b := p(17.5, 17.5)
			_, _, _ = procRectangle.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
		})

	case "restore":
		withPen(hdc, sw, col, func() {
			l, t := p(8.5, 5.5)
			ri, b := p(18, 15)
			_, _, _ = procRectangle.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
			l, t = p(6, 8.5)
			ri, b = p(15.5, 18)
			_, _, _ = procRectangle.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
		})

	case "music":
		withPen(hdc, sw, col, func() {
			drawPolyline(hdc, []point{pt(9.5, 17), pt(9.5, 6), pt(18.5, 4.5), pt(18.5, 15)})
		})
		withSolid(hdc, col, func() {
			l, t := p(5.5, 15)
			ri, b := p(10.5, 19.5)
			_, _, _ = procEllipse.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
			l, t = p(14.5, 13)
			ri, b = p(19.5, 17.5)
			_, _, _ = procEllipse.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
		})

	case "disk":
		withPen(hdc, sw, col, func() {
			l, t := p(4.5, 6)
			ri, b := p(19.5, 18)
			_, _, _ = procRoundRect.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b), uintptr(int32(3*u)), uintptr(int32(3*u)))
			x1, y1 := p(4.5, 13.5)
			x2, y2 := p(19.5, 13.5)
			strokeLine(hdc, x1, y1, x2, y2)
		})
		withSolid(hdc, col, func() {
			l, t := p(15, 15)
			ri, b := p(17.2, 17.2)
			_, _, _ = procEllipse.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
		})

	case "cpu":
		withPen(hdc, sw, col, func() {
			l, t := p(6.5, 6.5)
			ri, b := p(17.5, 17.5)
			_, _, _ = procRoundRect.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b), uintptr(int32(2*u)), uintptr(int32(2*u)))
			l, t = p(9.5, 9.5)
			ri, b = p(14.5, 14.5)
			_, _, _ = procRectangle.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
			for _, pos := range []float64{9.5, 14.5} {
				x1, y1 := p(pos, 3.5)
				x2, y2 := p(pos, 6.5)
				strokeLine(hdc, x1, y1, x2, y2)
				x1, y1 = p(pos, 17.5)
				x2, y2 = p(pos, 20.5)
				strokeLine(hdc, x1, y1, x2, y2)
				x1, y1 = p(3.5, pos)
				x2, y2 = p(6.5, pos)
				strokeLine(hdc, x1, y1, x2, y2)
				x1, y1 = p(17.5, pos)
				x2, y2 = p(20.5, pos)
				strokeLine(hdc, x1, y1, x2, y2)
			}
		})

	case "home":
		withPen(hdc, sw, col, func() {
			drawPolyline(hdc, []point{pt(3.5, 11.5), pt(12, 4.2), pt(20.5, 11.5)})
			drawPolyline(hdc, []point{pt(6, 10), pt(6, 19.5), pt(18, 19.5), pt(18, 10)})
		})

	case "back":
		withPen(hdc, sw, col, func() {
			drawPolyline(hdc, []point{pt(15, 6), pt(9, 12), pt(15, 18)})
		})

	case "clear":
		withPen(hdc, sw, col, func() {
			x1, y1 := p(5, 8)
			x2, y2 := p(19, 8)
			strokeLine(hdc, x1, y1, x2, y2)
			x1, y1 = p(5, 12)
			x2, y2 = p(15, 12)
			strokeLine(hdc, x1, y1, x2, y2)
			x1, y1 = p(5, 16)
			x2, y2 = p(12, 16)
			strokeLine(hdc, x1, y1, x2, y2)
			x1, y1 = p(15, 14)
			x2, y2 = p(19, 18)
			strokeLine(hdc, x1, y1, x2, y2)
			x1, y1 = p(19, 14)
			x2, y2 = p(15, 18)
			strokeLine(hdc, x1, y1, x2, y2)
		})

	case "flame":
		withPen(hdc, sw, col, func() {
			drawPoly(hdc, []point{
				pt(12, 3.5), pt(15.5, 8), pt(18.2, 11.5), pt(17.5, 16.5),
				pt(12, 20), pt(6.5, 16.5), pt(5.8, 11.5), pt(8.5, 8.5), pt(10, 10.5),
			})
		})

	case "globe":
		withPen(hdc, sw, col, func() {
			l, t := p(4.5, 4.5)
			ri, b := p(19.5, 19.5)
			_, _, _ = procEllipse.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
			l, t = p(8.5, 4.5)
			ri, b = p(15.5, 19.5)
			_, _, _ = procEllipse.Call(hdc, uintptr(l), uintptr(t), uintptr(ri), uintptr(b))
			x1, y1 := p(4.5, 12)
			x2, y2 := p(19.5, 12)
			strokeLine(hdc, x1, y1, x2, y2)
		})

	case "spark":
		withSolid(hdc, col, func() {
			drawPoly(hdc, []point{
				pt(12, 3.5), pt(14.3, 9.7), pt(20.5, 12), pt(14.3, 14.3),
				pt(12, 20.5), pt(9.7, 14.3), pt(3.5, 12), pt(9.7, 9.7),
			})
		})
	}
	_ = syscall.Errno(0)
}
