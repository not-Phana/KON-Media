package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"7.4.0", "7.3.2", 1},
		{"7.10.0", "7.9.9", 1},
		{"v7.4.0", "7.4.0", 0},
		{"7.3.2", "7.4.0", -1},
		{"8.0", "7.9.9", 1},
		{"7.3.2", "7.3.2", 0},
	}
	for _, tc := range cases {
		if got := compareSemver(tc.a, tc.b); got != tc.want {
			t.Errorf("compareSemver(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func fakePEBytes() []byte {
	b := make([]byte, 256)
	b[0] = 'M'
	b[1] = 'Z'
	b[0x3C] = 0x80
	b[0x80] = 'P'
	b[0x81] = 'E'
	b[0x82] = 0
	b[0x83] = 0
	return b
}

func TestAppUpdaterCheckDownloadAndVerify(t *testing.T) {
	pe := fakePEBytes()
	sum := sha256.Sum256(pe)
	goodSHA := hex.EncodeToString(sum[:])

	var serveSHA = goodSHA
	var servePayload = pe
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/windows-version.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"app":         "KON Media",
				"version":     "7.5.0",
				"sizeBytes":   len(pe),
				"sha256":      serveSHA,
				"downloadUrl": ts.URL + "/KON-Media.exe",
				"notes":       "Test update",
			})
		case "/KON-Media.exe":
			_, _ = w.Write(servePayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	dir := t.TempDir()
	u := newAppUpdater(dir, "7.4.0")
	u.manifestURLs = []string{ts.URL + "/windows-version.json"}

	st, err := u.Check()
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !st.Available || st.LatestVersion != "7.5.0" || st.SizeBytes != int64(len(pe)) {
		t.Fatalf("unexpected update state: %+v", st)
	}

	// Happy path download + SHA-256 + PE check
	path, err := u.DownloadUpdate()
	if err != nil {
		t.Fatalf("DownloadUpdate failed: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || len(got) != len(pe) {
		t.Fatalf("downloaded file invalid: err=%v len=%d", err, len(got))
	}

	// Tampered SHA-256 must fail
	serveSHA = "0000000000000000000000000000000000000000000000000000000000000000"
	if _, err := u.DownloadUpdate(); err == nil {
		t.Fatal("expected checksum mismatch error for tampered SHA-256")
	}

	// Invalid PE magic must fail even with matching SHA-256
	badPayload := []byte("not a windows exe at all")
	badSum := sha256.Sum256(badPayload)
	servePayload = badPayload
	serveSHA = hex.EncodeToString(badSum[:])
	// Recreate updater so manifest size matches badPayload
	ts2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/windows-version.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"app":         "KON Media",
				"version":     "7.6.0",
				"sizeBytes":   len(badPayload),
				"sha256":      serveSHA,
				"downloadUrl": ts.URL + "/KON-Media.exe",
			})
		}
	}))
	defer ts2.Close()
	u2 := newAppUpdater(dir, "7.4.0")
	u2.manifestURLs = []string{ts2.URL + "/windows-version.json"}
	if _, err := u2.DownloadUpdate(); err == nil {
		t.Fatal("expected invalid PE error")
	}
}
