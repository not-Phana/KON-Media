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

func TestDownloadFallbackHelpers(t *testing.T) {
	if !isYouTubeURL("https://www.youtube.com/watch?v=uHBhY4olGsQ") {
		t.Fatal("expected youtube.com URL to match")
	}
	if !isYouTubeURL("https://youtu.be/uHBhY4olGsQ") {
		t.Fatal("expected youtu.be URL to match")
	}
	if isYouTubeURL("https://www.tiktok.com/@user/video/123") {
		t.Fatal("expected tiktok URL not to match YouTube")
	}

	if !isYtdlpUpdateWorthyError("HTTP Error 403: Forbidden") {
		t.Fatal("expected 403 to trigger update")
	}
	if !isYtdlpUpdateWorthyError("SABR streaming missing url") {
		t.Fatal("expected SABR error to trigger update")
	}
	if isYtdlpUpdateWorthyError("Video is private") {
		t.Fatal("expected private video not to trigger update")
	}

	if got := friendlyDownloadError("ERROR: HTTP Error 403: Forbidden"); !strings.Contains(got, "403") {
		t.Fatalf("unexpected friendly 403 error: %s", got)
	}
	if got := friendlyDownloadError("Sign in to confirm you're not a bot"); !strings.Contains(got, "bot check") {
		t.Fatalf("unexpected friendly bot error: %s", got)
	}

	if got := titleFromYtdlpLine(`[download] Destination: C:\tmp\Cool Song [uHBhY4olGsQ].f137.mp4`); got != "Cool Song" {
		t.Fatalf("unexpected title from Destination: %q", got)
	}
	if got := titleFromYtdlpLine(`[Merger] Merging formats into "C:\tmp\My Video [uHBhY4olGsQ].mp4"`); got != "My Video" {
		t.Fatalf("unexpected title from Merger: %q", got)
	}

	snap := DownloadJob{URL: "https://www.youtube.com/watch?v=uHBhY4olGsQ", Format: formatByID("1080"), EmbedThumb: true, EmbedSubs: true}
	ytAttempts := buildDownloadAttempts(snap, true, true)
	if len(ytAttempts) != 3 {
		t.Fatalf("expected 3 attempts, got %d", len(ytAttempts))
	}
	if !ytAttempts[0].embedThumb || !ytAttempts[0].embedSubs || ytAttempts[0].concurrent != 4 {
		t.Fatalf("unexpected primary attempt: %+v", ytAttempts[0])
	}
	if ytAttempts[1].embedThumb || ytAttempts[1].embedSubs || ytAttempts[1].concurrent != 1 || len(ytAttempts[1].extractorArgs) == 0 || !ytAttempts[1].cleanPart {
		t.Fatalf("unexpected fallback attempt: %+v", ytAttempts[1])
	}
	if ytAttempts[2].mergeMP4 || !ytAttempts[2].forceIPv4 || !ytAttempts[2].geoBypass || !ytAttempts[2].updateFirst {
		t.Fatalf("unexpected compat attempt: %+v", ytAttempts[2])
	}

	noFFAttempts := buildDownloadAttempts(snap, false, false)
	if noFFAttempts[0].format != "best[ext=mp4]/best" || noFFAttempts[0].mergeMP4 || noFFAttempts[0].embedThumb {
		t.Fatalf("expected progressive format when FFmpeg missing, got %+v", noFFAttempts[0])
	}
	if len(noFFAttempts[1].extractorArgs) != 0 {
		t.Fatalf("expected no YouTube extractor args for non-YouTube URL, got %+v", noFFAttempts[1].extractorArgs)
	}
}

func TestRecentSearchSanitization(t *testing.T) {
	dir := t.TempDir()
	store := newSettingsStore(dir, dir)

	store.AddRecentSearch("  bleach   opening  ")
	store.AddRecentSearch("BLEACH opening")
	store.AddRecentSearch("https://www.youtube.com/watch?v=abc")
	store.AddRecentSearch("line one\nline two")
	store.AddRecentSearch(strings.Repeat("a", maxRecentSearchRunes+25))
	store.AddRecentSearch("lofi hip hop mix")

	got := store.Get().RecentSearches
	if len(got) != 2 || got[0] != "lofi hip hop mix" || got[1] != "BLEACH opening" {
		t.Fatalf("unexpected sanitized recent searches: %#v", got)
	}

	// Simulate an already-corrupted settings.json from an older build.
	dirty := `{"defaultQuality":"1080","recentSearches":["Fix the Home screen\nwith a huge prompt","bleach","Fix the Home screen\nwith a huge prompt","` + strings.Repeat("x", maxRecentSearchRunes+40) + `","Bleach","  tech   review  ","1","2","3","4","5","6","7","8"]}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(dirty), 0o600); err != nil {
		t.Fatalf("write dirty settings: %v", err)
	}
	reloaded := newSettingsStore(dir, dir)
	cleaned := reloaded.Get().RecentSearches
	if len(cleaned) != 8 {
		t.Fatalf("expected 8 cleaned recent searches, got %d: %#v", len(cleaned), cleaned)
	}
	if cleaned[0] != "bleach" || cleaned[1] != "tech review" {
		t.Fatalf("unexpected cleaned order/values: %#v", cleaned)
	}
	for _, q := range cleaned {
		if strings.ContainsAny(q, "\r\n") || len([]rune(q)) > maxRecentSearchRunes {
			t.Fatalf("found unsanitized entry after reload: %q", q)
		}
	}
}
