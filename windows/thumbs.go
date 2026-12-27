package main

import (
	"bytes"
	"image"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"strings"

	_ "golang.org/x/image/webp"
)

// dibImage holds a decoded bottom-up 32-bit BGRA buffer (standard Windows BI_RGB DIB,
// positive BiHeight) ready for StretchDIBits / SetDIBitsToDevice on every Windows GDI driver.
type dibImage struct {
	W    int32
	H    int32
	BGRA []byte
}

type simpleRGBA struct{ r, g, b byte }

func (c simpleRGBA) RGBA() (r, g, b, a uint32) {
	return uint32(c.r) * 257, uint32(c.g) * 257, uint32(c.b) * 257, 0xffff
}

// decodeDIBImage decodes JPEG, PNG, or WebP bytes into a bottom-up 32-bit BGRA DIB
// composited over the specified RGB background color.
func decodeDIBImage(raw []byte, bgR, bgG, bgB byte) *dibImage {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), &image.Uniform{C: simpleRGBA{r: bgR, g: bgG, b: bgB}}, image.Point{}, draw.Src)
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Over)

	bgra := make([]byte, w*h*4)
	rowBytes := w * 4
	for y := 0; y < h; y++ {
		srcRow := y * rgba.Stride
		// Bottom-up DIB layout: image row 0 goes to buffer row h-1.
		dstRow := (h - 1 - y) * rowBytes
		for x := 0; x < w; x++ {
			si := srcRow + x*4
			di := dstRow + x*4
			bgra[di+0] = rgba.Pix[si+2] // B
			bgra[di+1] = rgba.Pix[si+1] // G
			bgra[di+2] = rgba.Pix[si+0] // R
			bgra[di+3] = 255
		}
	}
	return &dibImage{W: int32(w), H: int32(h), BGRA: bgra}
}

// extractYouTubeID pulls an 11-char YouTube video ID from an ID, watch URL, youtu.be URL, or i.ytimg.com URL.
func extractYouTubeID(videoID, pageOrThumbURL string) string {
	id := strings.TrimSpace(videoID)
	if ytIDRe.MatchString(id) {
		return id
	}
	raw := strings.TrimSpace(pageOrThumbURL)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, "youtube.com") {
		if v := u.Query().Get("v"); ytIDRe.MatchString(v) {
			return v
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && ytIDRe.MatchString(parts[1]) {
			return parts[1]
		}
	}
	if host == "youtu.be" {
		seg := strings.Trim(u.Path, "/")
		if ytIDRe.MatchString(seg) {
			return seg
		}
	}
	if strings.Contains(host, "ytimg.com") {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && (parts[0] == "vi" || parts[0] == "vi_webp") && ytIDRe.MatchString(parts[1]) {
			return parts[1]
		}
	}
	return ""
}

// thumbCandidates builds an ordered list of HTTPS thumbnail URLs to try,
// always guaranteeing JPEG fallbacks for YouTube videos.
func thumbCandidates(rawURL, videoID string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 4)
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" {
			return
		}
		if strings.HasPrefix(u, "http://i.ytimg.com") {
			u = "https://" + strings.TrimPrefix(u, "http://")
		}
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			return
		}
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}

	ytID := extractYouTubeID(videoID, rawURL)
	if ytID != "" {
		// mqdefault.jpg (320x180) and hqdefault.jpg (480x360) are fast, 16:9-friendly JPEGs guaranteed on every YouTube video.
		add("https://i.ytimg.com/vi/" + ytID + "/mqdefault.jpg")
		add("https://i.ytimg.com/vi/" + ytID + "/hqdefault.jpg")
	}
	add(rawURL)
	return out
}
