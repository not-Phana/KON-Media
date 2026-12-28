package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var defaultWindowsVersionURLs = []string{
	"https://raw.githubusercontent.com/not-Phana/KON-Media/windows/windows-version.json",
	"https://github.com/not-Phana/KON-Media/raw/windows/windows-version.json",
}

const defaultWindowsExeURL = "https://github.com/not-Phana/KON-Media/raw/windows/KON-Media.exe"

type windowsVersionManifest struct {
	App         string `json:"app"`
	Platform    string `json:"platform"`
	Version     string `json:"version"`
	SizeBytes   int64  `json:"sizeBytes"`
	SHA256      string `json:"sha256"`
	DownloadURL string `json:"downloadUrl"`
	Notes       string `json:"notes"`
}

type AppUpdateState struct {
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
	Available      bool   `json:"available"`
	Checking       bool   `json:"checking"`
	Downloading    bool   `json:"downloading"`
	Progress       int    `json:"progress"`
	SizeBytes      int64  `json:"sizeBytes"`
	SHA256         string `json:"sha256"`
	DownloadURL    string `json:"downloadUrl"`
	Notes          string `json:"notes"`
	Error          string `json:"error"`
	Status         string `json:"status"`
	CheckedOnce    bool   `json:"checkedOnce"`
}

type AppUpdater struct {
	currentVersion string
	updatesDir     string
	manifestURLs   []string
	httpClient     *http.Client

	mu       sync.RWMutex
	state    AppUpdateState
	onChange func()
}

func newAppUpdater(dataDir, currentVersion string) *AppUpdater {
	return &AppUpdater{
		currentVersion: strings.TrimSpace(currentVersion),
		updatesDir:     filepath.Join(dataDir, "updates"),
		manifestURLs:   append([]string(nil), defaultWindowsVersionURLs...),
		httpClient:     &http.Client{Timeout: 120 * time.Second},
		state: AppUpdateState{
			CurrentVersion: strings.TrimSpace(currentVersion),
			Status:         "Not checked",
		},
	}
}

func (u *AppUpdater) SetOnChange(fn func()) {
	u.mu.Lock()
	u.onChange = fn
	u.mu.Unlock()
}

func (u *AppUpdater) notify() {
	u.mu.RLock()
	fn := u.onChange
	u.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (u *AppUpdater) State() AppUpdateState {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.state
}

func compareSemver(a, b string) int {
	parse := func(v string) []int {
		v = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V"))
		if v == "" {
			return nil
		}
		fields := strings.FieldsFunc(v, func(r rune) bool {
			return r == '.' || r == '-' || r == '_'
		})
		out := make([]int, 0, len(fields))
		for _, f := range fields {
			n, err := strconv.Atoi(f)
			if err != nil {
				break
			}
			out = append(out, n)
		}
		return out
	}
	pa, pb := parse(a), parse(b)
	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va != vb {
			if va > vb {
				return 1
			}
			return -1
		}
	}
	return 0
}

func toRawWindowsFallback(primary string) string {
	alt := strings.Replace(
		primary,
		"github.com/not-Phana/KON-Media/raw/windows/",
		"raw.githubusercontent.com/not-Phana/KON-Media/windows/",
		1,
	)
	if alt != primary {
		return alt
	}
	return primary
}

func (u *AppUpdater) Check() (AppUpdateState, error) {
	u.mu.Lock()
	if u.state.Checking || u.state.Downloading {
		st := u.state
		u.mu.Unlock()
		return st, nil
	}
	u.state.Checking = true
	u.state.Error = ""
	u.state.Status = "Checking…"
	u.mu.Unlock()
	u.notify()

	stamp := time.Now().UnixMilli()
	var lastErr error
	var parsed *windowsVersionManifest

	client := &http.Client{Timeout: 12 * time.Second}
	for _, base := range u.manifestURLs {
		sep := "?"
		if strings.Contains(base, "?") {
			sep = "&"
		}
		req, err := http.NewRequest("GET", fmt.Sprintf("%s%st=%d", base, sep, stamp), nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "KON-Media-Windows-Updater/"+u.currentVersion)
		req.Header.Set("Cache-Control", "no-cache")
		req.Header.Set("Pragma", "no-cache")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = fmt.Errorf("update server returned HTTP %d", resp.StatusCode)
			continue
		}
		if readErr != nil {
			lastErr = readErr
			continue
		}
		var m windowsVersionManifest
		if err := json.Unmarshal(body, &m); err != nil {
			lastErr = fmt.Errorf("invalid update manifest: %w", err)
			continue
		}
		if strings.TrimSpace(m.Version) == "" {
			lastErr = errors.New("update manifest missing version")
			continue
		}
		parsed = &m
		break
	}

	u.mu.Lock()
	u.state.Checking = false
	u.state.CheckedOnce = true
	if parsed == nil {
		if lastErr == nil {
			lastErr = errors.New("could not check for updates")
		}
		u.state.Error = lastErr.Error()
		u.state.Status = "Check failed"
		st := u.state
		u.mu.Unlock()
		u.notify()
		return st, lastErr
	}

	remoteVer := strings.TrimSpace(parsed.Version)
	dlURL := strings.TrimSpace(parsed.DownloadURL)
	if dlURL == "" {
		dlURL = defaultWindowsExeURL
	}
	avail := compareSemver(remoteVer, u.currentVersion) > 0
	u.state.LatestVersion = remoteVer
	u.state.Available = avail
	u.state.SizeBytes = parsed.SizeBytes
	u.state.SHA256 = strings.ToLower(strings.TrimSpace(parsed.SHA256))
	u.state.DownloadURL = dlURL
	u.state.Notes = strings.TrimSpace(parsed.Notes)
	u.state.Error = ""
	if avail {
		u.state.Status = fmt.Sprintf("v%s available", remoteVer)
	} else {
		u.state.Status = "Up to date"
	}
	st := u.state
	u.mu.Unlock()
	u.notify()
	return st, nil
}

func isValidPE(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	hdr := make([]byte, 64)
	if _, err := io.ReadFull(f, hdr); err != nil {
		return false
	}
	if hdr[0] != 'M' || hdr[1] != 'Z' {
		return false
	}
	peOff := int64(uint32(hdr[0x3C]) | uint32(hdr[0x3D])<<8 | uint32(hdr[0x3E])<<16 | uint32(hdr[0x3F])<<24)
	if peOff <= 0 || peOff > 4096 {
		return false
	}
	if _, err := f.Seek(peOff, io.SeekStart); err != nil {
		return false
	}
	sig := make([]byte, 4)
	if _, err := io.ReadFull(f, sig); err != nil {
		return false
	}
	return sig[0] == 'P' && sig[1] == 'E' && sig[2] == 0 && sig[3] == 0
}

func (u *AppUpdater) DownloadUpdate() (string, error) {
	st, err := u.Check()
	if err != nil {
		return "", err
	}
	if !st.Available {
		return "", errors.New("already up to date")
	}

	u.mu.Lock()
	if u.state.Downloading {
		u.mu.Unlock()
		return "", errors.New("update already downloading")
	}
	u.state.Downloading = true
	u.state.Progress = 0
	u.state.Error = ""
	u.state.Status = "Downloading 0%"
	u.mu.Unlock()
	u.notify()

	if err := os.MkdirAll(u.updatesDir, 0o755); err != nil {
		return u.failDownload(err)
	}
	// Clean stale updater files first.
	if ents, err := os.ReadDir(u.updatesDir); err == nil {
		for _, e := range ents {
			_ = os.Remove(filepath.Join(u.updatesDir, e.Name()))
		}
	}

	safeVer := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, st.LatestVersion)
	tmpPath := filepath.Join(u.updatesDir, "KON-Media-"+safeVer+".exe.part")
	finalPath := filepath.Join(u.updatesDir, "KON-Media-"+safeVer+".exe")

	urls := []string{st.DownloadURL}
	if fb := toRawWindowsFallback(st.DownloadURL); fb != st.DownloadURL {
		urls = append(urls, fb)
	}

	var lastErr error
	for _, dlURL := range urls {
		if err := u.downloadAndVerify(dlURL, tmpPath, st.SizeBytes, st.SHA256); err != nil {
			lastErr = err
			_ = os.Remove(tmpPath)
			continue
		}
		lastErr = nil
		break
	}
	if lastErr != nil {
		return u.failDownload(lastErr)
	}

	_ = os.Remove(finalPath)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return u.failDownload(err)
	}

	u.mu.Lock()
	u.state.Downloading = false
	u.state.Progress = 100
	u.state.Status = "Installing…"
	u.state.Error = ""
	u.mu.Unlock()
	u.notify()
	return finalPath, nil
}

func (u *AppUpdater) failDownload(err error) (string, error) {
	u.mu.Lock()
	u.state.Downloading = false
	u.state.Error = err.Error()
	u.state.Status = "Update failed"
	u.mu.Unlock()
	u.notify()
	return "", err
}

func (u *AppUpdater) downloadAndVerify(rawURL, dest string, expectedSize int64, expectedSHA string) error {
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "KON-Media-Windows-Updater/"+u.currentVersion)
	req.Header.Set("Cache-Control", "no-cache")

	resp, err := u.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}

	total := resp.ContentLength
	if total <= 0 {
		total = expectedSize
	}

	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}

	hasher := sha256.New()
	buf := make([]byte, 128*1024)
	var done int64
	lastPct := -1
	lastEmit := time.Time{}

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				return werr
			}
			_, _ = hasher.Write(buf[:n])
			done += int64(n)
			if total > 0 {
				pct := int(done * 100 / total)
				if pct > 100 {
					pct = 100
				}
				if pct != lastPct && time.Since(lastEmit) >= 120*time.Millisecond {
					lastPct = pct
					lastEmit = time.Now()
					u.mu.Lock()
					u.state.Progress = pct
					u.state.Status = fmt.Sprintf("Downloading %d%%", pct)
					u.mu.Unlock()
					u.notify()
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = out.Close()
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}

	if expectedSize > 0 && done != expectedSize {
		return fmt.Errorf("size mismatch (got %d, expected %d)", done, expectedSize)
	}
	if expectedSHA != "" {
		actual := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(actual, expectedSHA) {
			return errors.New("checksum mismatch — update aborted")
		}
	}
	if !isValidPE(dest) {
		return errors.New("downloaded file is not a valid Windows executable")
	}
	return nil
}

// LaunchUpdate runs the verified downloaded KON-Media.exe from updatesDir.
// Its built-in ensureInstalled() stops this running instance, atomically replaces
// %LOCALAPPDATA%\Programs\KON Media\KON-Media.exe, updates Shortcuts & Installed Apps,
// and relaunches the new version automatically.
func launchUpdateInstaller(exePath string) error {
	cmd := exec.Command(exePath)
	cmd.Dir = filepath.Dir(exePath)
	return cmd.Start()
}
