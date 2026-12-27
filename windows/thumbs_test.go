package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestDecodeDIBImageBottomUp(t *testing.T) {
	// 2x2 image: top-left = pure red, bottom-left = pure blue
	im := image.NewRGBA(image.Rect(0, 0, 2, 2))
	im.Set(0, 0, color.RGBA{255, 0, 0, 255})
	im.Set(1, 0, color.RGBA{0, 255, 0, 255})
	im.Set(0, 1, color.RGBA{0, 0, 255, 255})
	im.Set(1, 1, color.RGBA{255, 255, 255, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	dib := decodeDIBImage(buf.Bytes(), 0, 0, 0)
	if dib == nil || dib.W != 2 || dib.H != 2 {
		t.Fatalf("unexpected dib: %+v", dib)
	}
	// Bottom-up: buffer row 0 is source row 1 (blue at x=0 => B=255,G=0,R=0,A=255)
	if dib.BGRA[0] != 255 || dib.BGRA[1] != 0 || dib.BGRA[2] != 0 || dib.BGRA[3] != 255 {
		t.Fatalf("expected blue at bottom-up row 0 col 0, got %v", dib.BGRA[:4])
	}
	// Buffer row 1 (offset 8) is source row 0 (red at x=0 => B=0,G=0,R=255,A=255)
	if dib.BGRA[8] != 0 || dib.BGRA[9] != 0 || dib.BGRA[10] != 255 || dib.BGRA[11] != 255 {
		t.Fatalf("expected red at bottom-up row 1 col 0, got %v", dib.BGRA[8:12])
	}
}

func TestThumbCandidates(t *testing.T) {
	c := thumbCandidates("https://i.ytimg.com/vi_webp/4xQ2go7zv5Q/hq720.webp", "")
	if len(c) < 3 {
		t.Fatalf("expected at least 3 candidates, got %v", c)
	}
	if c[0] != "https://i.ytimg.com/vi/4xQ2go7zv5Q/mqdefault.jpg" {
		t.Fatalf("expected mqdefault.jpg first, got %q", c[0])
	}
	if c[1] != "https://i.ytimg.com/vi/4xQ2go7zv5Q/hqdefault.jpg" {
		t.Fatalf("expected hqdefault.jpg second, got %q", c[1])
	}

	if got := extractYouTubeID("", "https://youtu.be/A1dnxXrpN-o"); got != "A1dnxXrpN-o" {
		t.Fatalf("unexpected youtu.be id: %q", got)
	}
}

func TestDecodeLiveYouTubeThumb(t *testing.T) {
	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Get("https://i.ytimg.com/vi/4xQ2go7zv5Q/mqdefault.jpg")
	if err != nil {
		t.Skipf("offline: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	dib := decodeDIBImage(raw, 0x1B, 0x1A, 0x17)
	if dib == nil || dib.W != 320 || dib.H != 180 {
		t.Fatalf("failed to decode real YouTube mqdefault.jpg: %+v", dib)
	}
	// Ensure thumbnail is not a flat solid box
	same := true
	first := dib.BGRA[:4]
	for i := 4; i < len(dib.BGRA); i += 4 {
		if dib.BGRA[i] != first[0] || dib.BGRA[i+1] != first[1] || dib.BGRA[i+2] != first[2] {
			same = false
			break
		}
	}
	if same {
		t.Fatal("decoded thumbnail pixels are unexpectedly flat")
	}
}
