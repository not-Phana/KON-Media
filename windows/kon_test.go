package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidatePublicHTTPURL(t *testing.T) {
	blocked := []string{
		"",
		"file:///etc/passwd",
		"ftp://example.com/a.mp4",
		"http://localhost:8080/a.mp4",
		"http://127.0.0.1/video.mp4",
		"http://169.254.169.254/latest/meta-data/",
		"http://192.168.1.5/test.mp4",
		"http://10.0.0.2/test.mp4",
	}
	for _, raw := range blocked {
		if _, err := validatePublicHTTPURL(raw); err == nil {
			t.Fatalf("expected URL to be blocked: %s", raw)
		}
	}
	if _, err := validatePublicHTTPURL("https://8.8.8.8/sample.mp4"); err != nil {
		t.Fatalf("expected public IP URL to be allowed, got: %v", err)
	}
}

func TestSanitizeFilename(t *testing.T) {
	if got := sanitizeFilename("CON", "mp4"); got != "_CON.mp4" {
		t.Fatalf("expected _CON.mp4, got %s", got)
	}
	if got := sanitizeFilename(`My:Video/Name*?"<>|`, "MP4"); got != "My Video Name.mp4" {
		t.Fatalf("unexpected sanitized name: %s", got)
	}
	if got := sanitizeFilename("   ...  ", ""); got != "KON_Media.mp4" {
		t.Fatalf("unexpected fallback name: %s", got)
	}
}

func TestResolveSafeChildBlocksTraversal(t *testing.T) {
	dir := t.TempDir()
	if _, err := resolveSafeChild(dir, "../secret.txt"); err == nil {
		t.Fatal("expected traversal to fail")
	}
	if _, err := resolveSafeChild(dir, `sub\file.mp4`); err == nil {
		t.Fatal("expected backslash traversal to fail")
	}
	p, err := resolveSafeChild(dir, "video.mp4")
	if err != nil || !strings.HasPrefix(p, dir) {
		t.Fatalf("expected valid path inside dir, got %s (%v)", p, err)
	}
}

func TestAPIServerEndToEnd(t *testing.T) {
	dataDir := t.TempDir()
	dlDir := t.TempDir()
	sample := filepath.Join(dlDir, "demo.mp4")
	content := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	if err := os.WriteFile(sample, content, 0o644); err != nil {
		t.Fatal(err)
	}

	settings := newSettingsStore(dataDir, dlDir)
	engine := newMediaEngine(dataDir, dlDir)
	srv := &Server{engine: engine, settings: settings, version: "1.0.0"}
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()

	// Health
	res, err := http.Get(ts.URL + "/api/health")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("health failed: %v", err)
	}
	_ = res.Body.Close()

	// Embedded UI & PK logo
	for _, asset := range []string{"/", "/pk-intelligence.png"} {
		r, err := http.Get(ts.URL + asset)
		if err != nil || r.StatusCode != 200 {
			t.Fatalf("asset %s failed: %v", asset, err)
		}
		_ = r.Body.Close()
	}

	// Library list
	res, err = http.Get(ts.URL + "/api/library?filter=video")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("library failed: %v", err)
	}
	var libResp struct {
		Items []LibraryItem `json:"items"`
	}
	_ = json.NewDecoder(res.Body).Decode(&libResp)
	_ = res.Body.Close()
	if len(libResp.Items) != 1 || libResp.Items[0].Name != "demo.mp4" {
		t.Fatalf("unexpected library items: %+v", libResp.Items)
	}

	// HTTP 206 Range streaming
	req, _ := http.NewRequest("GET", ts.URL+"/api/library/file?name=demo.mp4", nil)
	req.Header.Set("Range", "bytes=10-19")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206, got %d", res.StatusCode)
	}
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(res.Body)
	if buf.String() != "abcdefghij" {
		t.Fatalf("expected range 'abcdefghij', got %q", buf.String())
	}

	// Settings startup toggle
	body := []byte(`{"defaultQuality":"1080","autoStartup":true}`)
	res, err = http.Post(ts.URL+"/api/settings", "application/json", bytes.NewReader(body))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("settings POST failed: %v", err)
	}
	var updated AppSettings
	_ = json.NewDecoder(res.Body).Decode(&updated)
	_ = res.Body.Close()
	if updated.DefaultQuality != "1080" || !updated.AutoStartup {
		t.Fatalf("unexpected updated settings: %+v", updated)
	}

	// Direct HTTP download + Pause/Resume state machine against a public check
	if err := engine.Action("missing", "pause"); err == nil {
		t.Fatal("expected missing job error")
	}
}
