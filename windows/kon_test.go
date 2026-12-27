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

func TestAPIServerV2EndToEnd(t *testing.T) {
	dataDir := t.TempDir()
	dlDir := t.TempDir()
	sample := filepath.Join(dlDir, "demo.mp4")
	content := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	if err := os.WriteFile(sample, content, 0o644); err != nil {
		t.Fatal(err)
	}

	settings := newSettingsStore(dataDir, dlDir)
	engine := newMediaEngine(dataDir, dlDir, 2)
	srv := &Server{engine: engine, settings: settings, version: "2.0.0"}
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()

	// Embedded assets & manifest
	for _, asset := range []string{"/", "/kon-icon.png", "/favicon.ico", "/pk-intelligence.png", "/manifest.webmanifest"} {
		r, err := http.Get(ts.URL + asset)
		if err != nil || r.StatusCode != 200 {
			t.Fatalf("asset %s failed: %v", asset, err)
		}
		_ = r.Body.Close()
	}

	// Dashboard
	res, err := http.Get(ts.URL + "/api/dashboard")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("dashboard failed: %v", err)
	}
	var dash struct {
		Library LibraryStats `json:"library"`
	}
	_ = json.NewDecoder(res.Body).Decode(&dash)
	_ = res.Body.Close()
	if dash.Library.TotalFiles != 1 || dash.Library.VideoCount != 1 {
		t.Fatalf("unexpected dashboard stats: %+v", dash.Library)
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

	// Settings v2 patch
	body := []byte(`{"defaultQuality":"best","maxConcurrent":3,"embedSubs":true,"autoStartup":true}`)
	res, err = http.Post(ts.URL+"/api/settings", "application/json", bytes.NewReader(body))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("settings POST failed: %v", err)
	}
	var updated AppSettings
	_ = json.NewDecoder(res.Body).Decode(&updated)
	_ = res.Body.Close()
	if updated.DefaultQuality != "best" || updated.MaxConcurrent != 3 || !updated.EmbedSubs || !updated.AutoStartup {
		t.Fatalf("unexpected updated settings: %+v", updated)
	}

	// Batch expand direct public URLs (non-playlist)
	res, err = http.Post(ts.URL+"/api/batch/expand", "application/json", bytes.NewReader([]byte(`{"text":"https://8.8.8.8/a.mp4\nhttps://1.1.1.1/b.mp4\nhttp://127.0.0.1/blocked.mp4"}`)))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("batch expand failed: %v", err)
	}
	var be struct {
		Entries []BatchEntry `json:"entries"`
	}
	_ = json.NewDecoder(res.Body).Decode(&be)
	_ = res.Body.Close()
	if len(be.Entries) != 2 {
		t.Fatalf("expected 2 safe batch entries, got %+v", be.Entries)
	}
}

func TestNormalizeSearchTitleAndDedupe(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Midnight City (Official Video) [4K]", "midnight city"},
		{"  midnight city - lyrics!! ", "midnight city lyrics"},
		{"Song Name 【MV】", "song name"},
		{"[Official Trailer]", "official trailer"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeSearchTitle(tc.in); got != tc.want {
			t.Fatalf("normalizeSearchTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	raw := []SearchResult{
		{ID: "aaa11111111", Title: "Midnight City (Official Video)", Uploader: "Channel A"},
		{ID: "aaa11111111", Title: "Midnight City (Official Video)", Uploader: "Channel A"},
		{ID: "bbb22222222", Title: "MIDNIGHT CITY [4K REMASTER]", Uploader: "Channel B"},
		{ID: "ccc33333333", Title: "Different Song!", Uploader: "Channel C"},
		{ID: "ddd44444444", Title: "Different Song (HD)", Uploader: "Channel D"},
		{ID: "eee55555555", Title: "Third Track", Uploader: "Channel E"},
	}
	got := dedupeSearchResults(raw, 10)
	if len(got) != 3 {
		t.Fatalf("expected 3 unique results, got %d: %+v", len(got), got)
	}
	if got[0].ID != "aaa11111111" || got[1].ID != "ccc33333333" || got[2].ID != "eee55555555" {
		t.Fatalf("unexpected deduped order: %+v", got)
	}
	limited := dedupeSearchResults(raw, 2)
	if len(limited) != 2 {
		t.Fatalf("expected limit 2, got %d", len(limited))
	}
}

