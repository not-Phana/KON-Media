package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type SearchResult struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Uploader       string `json:"uploader"`
	DurationSec    int64  `json:"durationSec"`
	ThumbnailURL   string `json:"thumbnailUrl"`
	URL            string `json:"url"`
	OfficialArtist bool   `json:"officialArtist,omitempty"`
	Verified       bool   `json:"verified,omitempty"`
}

type FormatOption struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	Ext            string `json:"ext"`
	IsAudio        bool   `json:"isAudio"`
	FormatSelector string `json:"formatSelector"`
}

type MediaInfo struct {
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Uploader     string         `json:"uploader"`
	DurationSec  int64          `json:"durationSec"`
	ThumbnailURL string         `json:"thumbnailUrl"`
	URL          string         `json:"url"`
	Formats      []FormatOption `json:"formats"`
}

type DownloadStatus string

const (
	StatusQueued      DownloadStatus = "queued"
	StatusDownloading DownloadStatus = "downloading"
	StatusPaused      DownloadStatus = "paused"
	StatusMerging     DownloadStatus = "merging"
	StatusCompleted   DownloadStatus = "completed"
	StatusFailed      DownloadStatus = "failed"
	StatusCancelled   DownloadStatus = "cancelled"
)

type DownloadJob struct {
	ID           string         `json:"id"`
	URL          string         `json:"url"`
	Title        string         `json:"title"`
	Format       FormatOption   `json:"format"`
	ThumbnailURL string         `json:"thumbnailUrl"`
	Status       DownloadStatus `json:"status"`
	Progress     float64        `json:"progress"`
	SpeedText    string         `json:"speedText"`
	SpeedBPS     int64          `json:"speedBps"`
	EtaText      string         `json:"etaText"`
	OutputName   string         `json:"outputName,omitempty"`
	Error        string         `json:"error,omitempty"`
	EmbedThumb   bool           `json:"embedThumb"`
	EmbedSubs    bool           `json:"embedSubs"`
	CreatedAt    int64          `json:"createdAt"`
}

type LibraryItem struct {
	Name       string `json:"name"`
	Ext        string `json:"ext"`
	IsVideo    bool   `json:"isVideo"`
	SizeBytes  int64  `json:"sizeBytes"`
	ModifiedAt int64  `json:"modifiedAt"`
	StreamURL  string `json:"streamUrl"`
}

type LibraryStats struct {
	TotalFiles int           `json:"totalFiles"`
	TotalBytes int64         `json:"totalBytes"`
	VideoCount int           `json:"videoCount"`
	AudioCount int           `json:"audioCount"`
	Recent     []LibraryItem `json:"recent"`
}

type BatchEntry struct {
	URL         string `json:"url"`
	Title       string `json:"title"`
	DurationSec int64  `json:"durationSec"`
	Thumbnail   string `json:"thumbnail"`
}

var (
	ytIDRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	pctRe      = regexp.MustCompile(`(\d+(?:\.\d+)?)%`)
	speedRe    = regexp.MustCompile(`(?i)\bat\s+([0-9.]+)\s*([KMGTP]?)(i?)B/s`)
	etaRe      = regexp.MustCompile(`(?i)\bETA\s+(\d+:\d+(?::\d+)?)`)
	directExts = map[string]bool{"mp4": true, "webm": true, "mkv": true, "mov": true, "mp3": true, "m4a": true, "wav": true, "ogg": true, "flac": true, "aac": true}
	videoExts  = map[string]bool{".mp4": true, ".webm": true, ".mkv": true, ".mov": true, ".m4v": true, ".avi": true}
	audioExts  = map[string]bool{".mp3": true, ".m4a": true, ".wav": true, ".ogg": true, ".flac": true, ".aac": true, ".opus": true}
)

func defaultFormats() []FormatOption {
	return []FormatOption{
		{ID: "best", Label: "4K / Best MP4", Ext: "mp4", IsAudio: false, FormatSelector: "bestvideo[vcodec^=avc1]+bestaudio[acodec^=mp4a]/bestvideo[ext=mp4]+bestaudio[ext=m4a]/bestvideo+bestaudio/best[ext=mp4]/best"},
		{ID: "1080", Label: "1080p MP4", Ext: "mp4", IsAudio: false, FormatSelector: "bestvideo[height<=1080][ext=mp4]+bestaudio[ext=m4a]/bestvideo[height<=1080]+bestaudio/best[height<=1080][ext=mp4]/best[height<=1080]/best"},
		{ID: "720", Label: "720p MP4", Ext: "mp4", IsAudio: false, FormatSelector: "bestvideo[height<=720][ext=mp4]+bestaudio[ext=m4a]/bestvideo[height<=720]+bestaudio/best[height<=720][ext=mp4]/best[height<=720]/best"},
		{ID: "480", Label: "480p MP4", Ext: "mp4", IsAudio: false, FormatSelector: "bestvideo[height<=480][ext=mp4]+bestaudio[ext=m4a]/bestvideo[height<=480]+bestaudio/best[height<=480][ext=mp4]/best[height<=480]/best"},
		{ID: "audio_mp3", Label: "MP3 320k", Ext: "mp3", IsAudio: true, FormatSelector: "bestaudio/best"},
		{ID: "audio_m4a", Label: "M4A Audio", Ext: "m4a", IsAudio: true, FormatSelector: "bestaudio[ext=m4a]/bestaudio/best"},
	}
}

func formatByID(id string) FormatOption {
	for _, f := range defaultFormats() {
		if f.ID == id {
			return f
		}
	}
	return defaultFormats()[1]
}

type activeHandle struct {
	cancel context.CancelFunc
	cmd    *exec.Cmd
	paused bool
	killed bool
}

type MediaEngine struct {
	dataDir     string
	binDir      string
	downloadDir string
	tmpRoot     string
	historyPath string

	mu             sync.RWMutex
	jobs           []*DownloadJob
	handles        map[string]*activeHandle
	runningIDs     map[string]bool
	workers        int
	maxWorkers     int
	engineVersion  string
	engineStatus   string
	ytdlpReady     bool
	ffmpegReady    bool
	ffmpegStatus   string
	ffmpegPct      int
	ffmpegBusy     bool
	lastAutoUpdate time.Time
	updateMu       sync.Mutex
	ffmpegMu       sync.Mutex

	searchCacheMu sync.Mutex
	searchCache   map[string]cachedSearch
	httpClient    *http.Client
}

type cachedSearch struct {
	at      time.Time
	results []SearchResult
}

func newMediaEngine(dataDir, downloadDir string, maxWorkers int) *MediaEngine {
	binDir := filepath.Join(dataDir, "bin")
	tmpRoot := filepath.Join(dataDir, "tmp")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(downloadDir, 0o755)
	_ = os.MkdirAll(tmpRoot, 0o755)
	if maxWorkers < 1 || maxWorkers > 4 {
		maxWorkers = 2
	}

	e := &MediaEngine{
		dataDir:      dataDir,
		binDir:       binDir,
		downloadDir:  downloadDir,
		tmpRoot:      tmpRoot,
		historyPath:  filepath.Join(dataDir, "history.json"),
		handles:      make(map[string]*activeHandle),
		runningIDs:   make(map[string]bool),
		maxWorkers:   maxWorkers,
		engineStatus: "Checking",
		ffmpegStatus: "Missing",
		searchCache:  make(map[string]cachedSearch),
		httpClient:   &http.Client{Timeout: 12 * time.Second},
	}
	e.loadHistory()
	go e.initEngineStatus()
	return e
}

func (e *MediaEngine) SetDownloadDir(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	e.mu.Lock()
	e.downloadDir = dir
	e.mu.Unlock()
	_ = os.MkdirAll(dir, 0o755)
}

func (e *MediaEngine) GetDownloadDir() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.downloadDir
}

func (e *MediaEngine) SetMaxWorkers(n int) {
	if n < 1 {
		n = 1
	}
	if n > 4 {
		n = 4
	}
	e.mu.Lock()
	e.maxWorkers = n
	e.mu.Unlock()
	e.startWorkers()
}

func (e *MediaEngine) loadHistory() {
	raw, err := os.ReadFile(e.historyPath)
	if err != nil {
		return
	}
	var saved []DownloadJob
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range saved {
		j := saved[i]
		// Reset previously in-flight jobs to paused/failed gracefully after restart
		if j.Status == StatusDownloading || j.Status == StatusMerging || j.Status == StatusQueued {
			j.Status = StatusPaused
			j.SpeedText = ""
			j.SpeedBPS = 0
			j.EtaText = ""
		}
		cp := j
		e.jobs = append(e.jobs, &cp)
	}
}

func (e *MediaEngine) saveHistory() {
	e.mu.RLock()
	limit := len(e.jobs)
	if limit > 80 {
		limit = 80
	}
	snapshot := make([]DownloadJob, limit)
	for i := 0; i < limit; i++ {
		snapshot[i] = *e.jobs[i]
	}
	e.mu.RUnlock()
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return
	}
	tmp := e.historyPath + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		if os.Rename(tmp, e.historyPath) != nil {
			_ = os.Remove(tmp)
			_ = os.WriteFile(e.historyPath, data, 0o600)
		}
	}
}

func (e *MediaEngine) ytdlpPath() string {
	local := filepath.Join(e.binDir, ytdlpBinaryName())
	if fi, err := os.Stat(local); err == nil && fi.Size() > 500_000 {
		return local
	}
	if p, err := exec.LookPath("yt-dlp"); err == nil {
		return p
	}
	return ""
}

func (e *MediaEngine) ffmpegDir() string {
	exeName := "ffmpeg"
	if runtime.GOOS == "windows" {
		exeName = "ffmpeg.exe"
	}
	local := filepath.Join(e.binDir, exeName)
	if fi, err := os.Stat(local); err == nil && fi.Size() > 500_000 {
		return e.binDir
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return filepath.Dir(p)
	}
	return ""
}

func (e *MediaEngine) initEngineStatus() {
	hasFF := e.ffmpegDir() != ""
	e.mu.Lock()
	e.ffmpegReady = hasFF
	if hasFF {
		e.ffmpegStatus = "Ready"
	} else {
		e.ffmpegStatus = "Not installed"
	}
	e.mu.Unlock()

	if p := e.ytdlpPath(); p != "" {
		ver := e.readYtdlpVersion(p)
		e.mu.Lock()
		e.engineVersion = ver
		e.engineStatus = "Ready"
		e.ytdlpReady = true
		e.mu.Unlock()
		return
	}
	e.mu.Lock()
	e.ytdlpReady = false
	e.engineStatus = "Downloading engine"
	e.mu.Unlock()
	if _, err := e.UpdateEngine(); err != nil {
		e.mu.Lock()
		e.ytdlpReady = false
		e.engineStatus = "Engine missing"
		e.mu.Unlock()
	}
}

func (e *MediaEngine) readYtdlpVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (e *MediaEngine) EngineState() (version, status string, ready bool, ffReady bool, ffStatus string, ffPct int, ffBusy bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	ready = e.ytdlpReady && e.engineStatus != "Updating"
	if e.engineStatus != "" {
		status = e.engineStatus
	} else if ready {
		status = "Ready"
	} else {
		status = "Not installed"
	}
	ffReady = e.ffmpegReady
	ffStatus = e.ffmpegStatus
	if ffReady && !e.ffmpegBusy {
		ffStatus = "Ready"
	}
	return e.engineVersion, status, ready, ffReady, ffStatus, e.ffmpegPct, e.ffmpegBusy
}

func (e *MediaEngine) UpdateEngine() (string, error) {
	e.updateMu.Lock()
	defer e.updateMu.Unlock()

	e.mu.Lock()
	e.engineStatus = "Updating"
	e.mu.Unlock()

	target := filepath.Join(e.binDir, ytdlpBinaryName())
	tmp := target + ".new"
	_ = os.Remove(tmp)

	client := &http.Client{Timeout: 60 * time.Second}
	req, err := http.NewRequest("GET", ytdlpAssetURL(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "KON-Media-Windows/2.0")
	req.Header.Set("Cache-Control", "no-cache")

	resp, err := client.Do(req)
	if err != nil {
		e.mu.Lock()
		e.engineStatus = "Update failed"
		e.mu.Unlock()
		return "", fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e.mu.Lock()
		e.engineStatus = "Update failed"
		e.mu.Unlock()
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	out, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(out, resp.Body)
	_ = out.Close()
	if err != nil || n < 500_000 {
		_ = os.Remove(tmp)
		return "", errors.New("incomplete engine download")
	}
	_ = os.Chmod(tmp, 0o755)
	_ = os.Rename(tmp, target)

	ver := e.readYtdlpVersion(target)
	e.mu.Lock()
	e.engineVersion = ver
	e.engineStatus = "Ready"
	e.mu.Unlock()
	if ver == "" {
		return "Updated", nil
	}
	return "Ready · " + ver, nil
}

// InstallFFmpeg downloads official static ffmpeg.exe + ffprobe.exe for Windows into bin/.
func (e *MediaEngine) InstallFFmpeg() error {
	if runtime.GOOS != "windows" {
		return errors.New("FFmpeg auto-installer is for Windows builds")
	}
	e.ffmpegMu.Lock()
	if e.ffmpegBusy {
		e.ffmpegMu.Unlock()
		return errors.New("FFmpeg installation already running")
	}
	e.mu.Lock()
	e.ffmpegBusy = true
	e.ffmpegPct = 0
	e.ffmpegStatus = "Downloading FFmpeg…"
	e.mu.Unlock()
	e.ffmpegMu.Unlock()

	go func() {
		defer func() {
			e.mu.Lock()
			e.ffmpegBusy = false
			e.mu.Unlock()
		}()

		urls := []string{
			"https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/ffmpeg-master-latest-win64-gpl.zip",
			"https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip",
		}
		zipPath := filepath.Join(e.tmpRoot, "ffmpeg_download.zip")
		var lastErr error
		downloaded := false

		for _, u := range urls {
			_ = os.Remove(zipPath)
			err := e.downloadSimpleWithProgress(u, zipPath, func(pct int) {
				e.mu.Lock()
				e.ffmpegPct = pct
				e.ffmpegStatus = fmt.Sprintf("Downloading FFmpeg %d%%", pct)
				e.mu.Unlock()
			})
			if err == nil {
				downloaded = true
				break
			}
			lastErr = err
		}
		if !downloaded {
			e.mu.Lock()
			e.ffmpegStatus = "Failed: " + lastErr.Error()
			e.mu.Unlock()
			return
		}

		e.mu.Lock()
		e.ffmpegStatus = "Extracting FFmpeg…"
		e.mu.Unlock()

		if err := extractFFmpegZip(zipPath, e.binDir); err != nil {
			_ = os.Remove(zipPath)
			e.mu.Lock()
			e.ffmpegStatus = "Extract failed"
			e.mu.Unlock()
			return
		}
		_ = os.Remove(zipPath)
		e.mu.Lock()
		e.ffmpegReady = true
		e.ffmpegPct = 100
		e.ffmpegStatus = "Ready"
		e.mu.Unlock()
	}()
	return nil
}

func (e *MediaEngine) downloadSimpleWithProgress(rawURL, dest string, onPct func(int)) error {
	client := &http.Client{Timeout: 5 * time.Minute}
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "KON-Media-Windows/2.0")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()
	buf := make([]byte, 128*1024)
	var written int64
	lastPct := -1
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return werr
			}
			written += int64(n)
			if resp.ContentLength > 0 {
				pct := int((written * 100) / resp.ContentLength)
				if pct > 100 {
					pct = 100
				}
				if pct != lastPct {
					lastPct = pct
					onPct(pct)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return nil
}

func extractFFmpegZip(zipPath, binDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	found := 0
	for _, f := range zr.File {
		base := strings.ToLower(filepath.Base(f.Name))
		if base != "ffmpeg.exe" && base != "ffprobe.exe" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		target := filepath.Join(binDir, base)
		tmp := target + ".new"
		out, err := os.Create(tmp)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		_ = out.Close()
		_ = rc.Close()
		if err != nil {
			_ = os.Remove(tmp)
			return err
		}
		_ = os.Rename(tmp, target)
		found++
	}
	if found == 0 {
		return errors.New("ffmpeg.exe not found in archive")
	}
	return nil
}

func (e *MediaEngine) Search(query string, limit int) ([]SearchResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []SearchResult{}, nil
	}
	if limit <= 0 || limit > 30 {
		limit = 16
	}
	key := strings.ToLower(q) + "|" + strconv.Itoa(limit)
	e.searchCacheMu.Lock()
	if c, ok := e.searchCache[key]; ok && time.Since(c.at) < 5*time.Minute {
		e.searchCacheMu.Unlock()
		return c.results, nil
	}
	e.searchCacheMu.Unlock()

	fetchLimit := limit + 10
	if fetchLimit > 40 {
		fetchLimit = 40
	}

	results, err := e.searchInnerTube(q, fetchLimit)
	if err == nil && len(results) > 0 {
		results = dedupeSearchResults(results, limit)
		e.searchCacheMu.Lock()
		e.searchCache[key] = cachedSearch{at: time.Now(), results: results}
		e.searchCacheMu.Unlock()
		return results, nil
	}

	bin := e.ytdlpPath()
	if bin == "" {
		if err != nil {
			return nil, err
		}
		return []SearchResult{}, nil
	}
	results, err = e.searchWithYtdlp(bin, q, fetchLimit)
	if err == nil && len(results) > 0 {
		results = dedupeSearchResults(results, limit)
		e.searchCacheMu.Lock()
		e.searchCache[key] = cachedSearch{at: time.Now(), results: results}
		e.searchCacheMu.Unlock()
	}
	return results, err
}

// searchRaw returns YouTube results deduplicated ONLY by videoId (no title collapsing),
// so Spotify exact-song matching can compare studio audio vs Official Artist Channel vs MV head-to-head.
func (e *MediaEngine) searchRaw(query string, limit int) ([]SearchResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []SearchResult{}, nil
	}
	if limit <= 0 || limit > 25 {
		limit = 12
	}
	results, err := e.searchInnerTube(q, limit)
	if err == nil && len(results) > 0 {
		return results, nil
	}
	bin := e.ytdlpPath()
	if bin == "" {
		if err != nil {
			return nil, err
		}
		return []SearchResult{}, nil
	}
	return e.searchWithYtdlp(bin, q, limit)
}

var bracketTagRe = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]|\{[^}]*\}|【[^】]*】`)

// normalizeSearchTitle lowercases a video title and strips bracketed tags and punctuation
// so near-identical uploads/re-uploads from different channels collapse into one entry.
func normalizeSearchTitle(title string) string {
	s := strings.ToLower(strings.TrimSpace(title))
	if s == "" {
		return ""
	}
	stripped := strings.TrimSpace(bracketTagRe.ReplaceAllString(s, " "))
	if stripped == "" {
		stripped = s
	}
	var b strings.Builder
	b.Grow(len(stripped))
	lastSpace := true
	for _, r := range stripped {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// dedupeSearchResults removes duplicate search entries by video ID and normalized title.
func dedupeSearchResults(items []SearchResult, limit int) []SearchResult {
	if len(items) == 0 {
		return []SearchResult{}
	}
	if limit <= 0 {
		limit = len(items)
	}
	seenID := make(map[string]bool, len(items))
	seenTitle := make(map[string]bool, len(items))
	out := make([]SearchResult, 0, min(limit, len(items)))
	for _, it := range items {
		id := strings.TrimSpace(it.ID)
		if id != "" && seenID[id] {
			continue
		}
		norm := normalizeSearchTitle(it.Title)
		if norm != "" && seenTitle[norm] {
			continue
		}
		if id != "" {
			seenID[id] = true
		}
		if norm != "" {
			seenTitle[norm] = true
		}
		out = append(out, it)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (e *MediaEngine) searchInnerTube(query string, limit int) ([]SearchResult, error) {
	payload := map[string]any{
		"context": map[string]any{
			"client": map[string]any{
				"clientName":    "WEB",
				"clientVersion": "2.20261201.00.00",
				"hl":            "en",
				"gl":            "US",
			},
		},
		"query": query,
	}
	rawBody, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", "https://www.youtube.com/youtubei/v1/search?prettyPrint=false", bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := e.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("search HTTP %d", resp.StatusCode)
	}
	var root any
	if err := json.NewDecoder(resp.Body).Decode(&root); err != nil {
		return nil, err
	}
	out := make([]SearchResult, 0, limit)
	seen := make(map[string]bool)
	collectVideoRenderers(root, &out, seen, limit)
	return out, nil
}

func collectVideoRenderers(node any, out *[]SearchResult, seen map[string]bool, limit int) {
	if len(*out) >= limit || node == nil {
		return
	}
	switch v := node.(type) {
	case map[string]any:
		if vr, ok := v["videoRenderer"].(map[string]any); ok {
			id, _ := vr["videoId"].(string)
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				title := extractYTText(vr["title"])
				if title != "" {
					uploader := extractYTText(vr["ownerText"])
					if uploader == "" {
						uploader = extractYTText(vr["shortBylineText"])
					}
					durText := extractYTText(vr["lengthText"])
					thumb := extractLastThumb(vr["thumbnail"])
					if thumb == "" && ytIDRe.MatchString(id) {
						thumb = "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"
					}
					officialArtist, verified := false, false
					if badges, ok := vr["ownerBadges"].([]any); ok {
						for _, b := range badges {
							bm, _ := b.(map[string]any)
							mbr, _ := bm["metadataBadgeRenderer"].(map[string]any)
							tip, _ := mbr["tooltip"].(string)
							lowTip := strings.ToLower(tip)
							if strings.Contains(lowTip, "official artist") {
								officialArtist = true
							}
							if strings.Contains(lowTip, "verified") {
								verified = true
							}
						}
					}
					seen[id] = true
					*out = append(*out, SearchResult{
						ID:             id,
						Title:          title,
						Uploader:       uploader,
						DurationSec:    parseDurationSec(durText),
						ThumbnailURL:   thumb,
						URL:            "https://www.youtube.com/watch?v=" + id,
						OfficialArtist: officialArtist,
						Verified:       verified,
					})
					if len(*out) >= limit {
						return
					}
				}
			}
		}
		for _, child := range v {
			collectVideoRenderers(child, out, seen, limit)
			if len(*out) >= limit {
				return
			}
		}
	case []any:
		for _, child := range v {
			collectVideoRenderers(child, out, seen, limit)
			if len(*out) >= limit {
				return
			}
		}
	}
}

func extractYTText(node any) string {
	m, ok := node.(map[string]any)
	if !ok {
		return ""
	}
	if s, ok := m["simpleText"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	if runs, ok := m["runs"].([]any); ok {
		var sb strings.Builder
		for _, r := range runs {
			if rm, ok := r.(map[string]any); ok {
				if t, ok := rm["text"].(string); ok {
					sb.WriteString(t)
				}
			}
		}
		return strings.TrimSpace(sb.String())
	}
	return ""
}

func extractLastThumb(node any) string {
	m, ok := node.(map[string]any)
	if !ok {
		return ""
	}
	thumbs, ok := m["thumbnails"].([]any)
	if !ok || len(thumbs) == 0 {
		return ""
	}
	last, ok := thumbs[len(thumbs)-1].(map[string]any)
	if !ok {
		return ""
	}
	u, _ := last["url"].(string)
	if strings.HasPrefix(u, "http://i.ytimg.com") {
		u = "https://" + strings.TrimPrefix(u, "http://")
	}
	return strings.TrimSpace(u)
}

func parseDurationSec(raw string) int64 {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0
	}
	var total int64
	for _, p := range parts {
		n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil || n < 0 {
			return 0
		}
		total = total*60 + n
	}
	return total
}

func (e *MediaEngine) searchWithYtdlp(bin, query string, limit int) ([]SearchResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--dump-json", "--flat-playlist", "--no-warnings", fmt.Sprintf("ytsearch%d:%s", limit, query))
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	results := make([]SearchResult, 0, limit)
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var item map[string]any
		if json.Unmarshal(sc.Bytes(), &item) != nil {
			continue
		}
		id, _ := item["id"].(string)
		title, _ := item["title"].(string)
		if id == "" || title == "" {
			continue
		}
		uploader, _ := item["uploader"].(string)
		if uploader == "" {
			uploader, _ = item["channel"].(string)
		}
		var dur int64
		if d, ok := item["duration"].(float64); ok {
			dur = int64(d)
		}
		thumb, _ := item["thumbnail"].(string)
		if thumb == "" && ytIDRe.MatchString(id) {
			thumb = "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"
		}
		pageURL, _ := item["webpage_url"].(string)
		if !strings.HasPrefix(pageURL, "http") {
			pageURL = "https://www.youtube.com/watch?v=" + id
		}
		results = append(results, SearchResult{
			ID:           id,
			Title:        title,
			Uploader:     uploader,
			DurationSec:  dur,
			ThumbnailURL: thumb,
			URL:          pageURL,
		})
	}
	return results, nil
}

// ExpandBatch parses multi-line URLs and expands YouTube/Spotify playlists and albums.
func (e *MediaEngine) ExpandBatch(raw string) ([]BatchEntry, error) {
	lines := strings.Split(raw, "\n")
	urls := make([]string, 0, len(lines))
	seen := make(map[string]bool)
	for _, ln := range lines {
		u := extractFirstURL(ln)
		if u == "" {
			continue
		}
		if !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return nil, errors.New("no valid http(s) or spotify links found")
	}

	out := make([]BatchEntry, 0, len(urls))
	bin := e.ytdlpPath()
	for _, rawURL := range urls {
		if _, err := validatePublicHTTPURL(rawURL); err != nil {
			continue
		}
		if isSpotifyURL(rawURL) {
			if ref, rerr := e.resolveSpotifyRef(rawURL); rerr == nil && ref != nil {
				if ref.Type == "album" || ref.Type == "playlist" {
					entries, _, serr := e.ExpandSpotifyBatch(ref.CanonicalURL)
					if serr == nil && len(entries) > 0 {
						for _, ent := range entries {
							out = append(out, ent)
							if len(out) >= 100 {
								break
							}
						}
						if len(out) >= 100 {
							break
						}
						continue
					}
					return nil, serr
				}
				if tr, terr := e.FetchSpotifyTrack(ref.CanonicalURL); terr == nil && tr != nil {
					out = append(out, BatchEntry{
						URL:         tr.CanonicalURL,
						Title:       formatSpotifyDisplayTitle(tr.Artist, tr.Title),
						DurationSec: tr.DurationSec,
						Thumbnail:   tr.ThumbnailURL,
					})
					if len(out) >= 100 {
						break
					}
					continue
				}
			}
			out = append(out, BatchEntry{URL: rawURL, Title: rawURL})
			if len(out) >= 100 {
				break
			}
			continue
		}
		isPlaylist := strings.Contains(strings.ToLower(rawURL), "list=") || strings.Contains(strings.ToLower(rawURL), "/playlist")
		if isPlaylist && bin != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			cmd := exec.CommandContext(ctx, bin, "--flat-playlist", "-J", "--no-warnings", rawURL)
			hideWindow(cmd)
			data, err := cmd.Output()
			cancel()
			if err == nil {
				var parsed struct {
					Entries []map[string]any `json:"entries"`
				}
				if json.Unmarshal(data, &parsed) == nil && len(parsed.Entries) > 0 {
					for _, ent := range parsed.Entries {
						id, _ := ent["id"].(string)
						title, _ := ent["title"].(string)
						entryURL, _ := ent["url"].(string)
						if !strings.HasPrefix(entryURL, "http") && id != "" {
							entryURL = "https://www.youtube.com/watch?v=" + id
						}
						if entryURL == "" {
							continue
						}
						var dur int64
						if d, ok := ent["duration"].(float64); ok {
							dur = int64(d)
						}
						thumb := ""
						if ytIDRe.MatchString(id) {
							thumb = "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"
						}
						if title == "" {
							title = entryURL
						}
						out = append(out, BatchEntry{URL: entryURL, Title: title, DurationSec: dur, Thumbnail: thumb})
						if len(out) >= 100 {
							break
						}
					}
					continue
				}
			}
		}
		out = append(out, BatchEntry{URL: rawURL, Title: rawURL})
		if len(out) >= 100 {
			break
		}
	}
	if len(out) == 0 {
		return nil, errors.New("could not expand links")
	}
	return out, nil
}

func (e *MediaEngine) InspectURL(rawURL string) (*MediaInfo, error) {
	rawURL = normalizeSpotifyInput(rawURL)
	u, err := validatePublicHTTPURL(rawURL)
	if err != nil {
		return nil, err
	}
	if isSpotifyURL(u.String()) {
		tr, err := e.FetchSpotifyTrack(u.String())
		if err != nil {
			return nil, err
		}
		audioFirst := []FormatOption{
			formatByID("audio_mp3"),
			formatByID("audio_m4a"),
		}
		return &MediaInfo{
			ID:           tr.ID,
			Title:        formatSpotifyDisplayTitle(tr.Artist, tr.Title),
			Uploader:     tr.Artist,
			DurationSec:  tr.DurationSec,
			ThumbnailURL: tr.ThumbnailURL,
			URL:          tr.CanonicalURL,
			Formats:      audioFirst,
		}, nil
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(u.Path), "."))
	if directExts[ext] {
		name := strings.TrimSuffix(filepath.Base(u.Path), filepath.Ext(u.Path))
		if name == "" {
			name = "Media"
		}
		isAudio := audioExts["."+ext]
		return &MediaInfo{
			ID:      randomID(),
			Title:   strings.ReplaceAll(strings.ReplaceAll(name, "_", " "), "-", " "),
			URL:     u.String(),
			Formats: []FormatOption{{ID: "direct", Label: strings.ToUpper(ext), Ext: ext, IsAudio: isAudio, FormatSelector: "best"}},
		}, nil
	}

	bin := e.ytdlpPath()
	if bin == "" {
		return &MediaInfo{
			ID:      randomID(),
			Title:   rawURL,
			URL:     u.String(),
			Formats: defaultFormats(),
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--dump-single-json", "--no-playlist", "--no-warnings", u.String())
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New("could not load link details")
	}
	var item map[string]any
	if err := json.Unmarshal(out, &item); err != nil {
		return nil, errors.New("invalid video metadata")
	}
	id, _ := item["id"].(string)
	title, _ := item["title"].(string)
	if title == "" {
		title = "Video"
	}
	uploader, _ := item["uploader"].(string)
	var dur int64
	if d, ok := item["duration"].(float64); ok {
		dur = int64(d)
	}
	thumb, _ := item["thumbnail"].(string)
	if thumb == "" && ytIDRe.MatchString(id) {
		thumb = "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"
	}
	return &MediaInfo{
		ID:           id,
		Title:        title,
		Uploader:     uploader,
		DurationSec:  dur,
		ThumbnailURL: thumb,
		URL:          u.String(),
		Formats:      defaultFormats(),
	}, nil
}

func (e *MediaEngine) ResolveStream(rawURL string, isAudio bool) (string, string, error) {
	rawURL = normalizeSpotifyInput(rawURL)
	u, err := validatePublicHTTPURL(rawURL)
	if err != nil {
		return "", "", err
	}
	displayTitle := "Playing"
	if isSpotifyURL(u.String()) {
		matched, merr := e.MatchSpotifyTrack(u.String(), "")
		if merr != nil {
			return "", "", merr
		}
		u, err = validatePublicHTTPURL(matched.MatchedURL)
		if err != nil {
			return "", "", err
		}
		isAudio = true
		if t := formatSpotifyDisplayTitle(matched.Track.Artist, matched.Track.Title); t != "" {
			displayTitle = t
		}
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(u.Path), "."))
	if directExts[ext] {
		return strings.TrimSuffix(filepath.Base(u.Path), filepath.Ext(u.Path)), u.String(), nil
	}
	bin := e.ytdlpPath()
	if bin == "" {
		return "", "", errors.New("engine is still downloading")
	}
	format := "best[ext=mp4]/best[vcodec!=none][acodec!=none]/best"
	if isAudio {
		format = "bestaudio[ext=m4a]/bestaudio/best"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	streamArgs := []string{"-g", "-f", format, "--no-playlist", "--no-warnings"}
	if isYouTubeURL(u.String()) {
		streamArgs = append(streamArgs, "--extractor-args", "youtube:player_client=default,ios_producer,-visionos")
	}
	streamArgs = append(streamArgs, u.String())
	cmd := exec.CommandContext(ctx, bin, streamArgs...)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", "", errors.New("stream unavailable")
	}
	streamURL := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	if !strings.HasPrefix(streamURL, "http") {
		return "", "", errors.New("stream unavailable")
	}
	return displayTitle, streamURL, nil
}

func (e *MediaEngine) Enqueue(rawURL, title, thumb string, format FormatOption, embedThumb, embedSubs bool) (*DownloadJob, error) {
	rawURL = normalizeSpotifyInput(rawURL)
	u, err := validatePublicHTTPURL(rawURL)
	if err != nil {
		return nil, err
	}
	if format.FormatSelector == "" {
		format = formatByID("1080")
	}
	if isSpotifyURL(u.String()) && !format.IsAudio {
		format = formatByID("audio_mp3")
	}
	if format.Ext == "" {
		format.Ext = "mp4"
	}
	job := &DownloadJob{
		ID:           randomID(),
		URL:          u.String(),
		Title:        strings.TrimSpace(title),
		Format:       format,
		ThumbnailURL: thumb,
		Status:       StatusQueued,
		EmbedThumb:   embedThumb,
		EmbedSubs:    embedSubs,
		CreatedAt:    time.Now().UnixMilli(),
	}
	if job.Title == "" {
		job.Title = "Media"
	}
	e.mu.Lock()
	e.jobs = append([]*DownloadJob{job}, e.jobs...)
	e.mu.Unlock()
	e.saveHistory()
	e.startWorkers()
	return e.cloneJob(job), nil
}

func (e *MediaEngine) ListJobs() []DownloadJob {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]DownloadJob, len(e.jobs))
	for i, j := range e.jobs {
		out[i] = *j
	}
	return out
}

func (e *MediaEngine) cloneJob(j *DownloadJob) *DownloadJob {
	c := *j
	return &c
}

func (e *MediaEngine) Action(jobID, action string) error {
	e.mu.Lock()

	switch action {
	case "pause_all":
		for _, j := range e.jobs {
			if j.Status == StatusQueued || j.Status == StatusDownloading {
				j.Status = StatusPaused
				j.SpeedText = ""
				j.SpeedBPS = 0
				j.EtaText = ""
				if h, ok := e.handles[j.ID]; ok {
					h.paused = true
					h.cancel()
					if h.cmd != nil {
						go killProcessTree(h.cmd)
					}
				}
			}
		}
		e.mu.Unlock()
		e.saveHistory()
		return nil
	case "resume_all":
		for _, j := range e.jobs {
			if j.Status == StatusPaused {
				j.Status = StatusQueued
				j.SpeedText = "Resuming…"
				j.SpeedBPS = 0
				j.EtaText = ""
				j.Error = ""
			}
		}
		e.mu.Unlock()
		e.saveHistory()
		e.startWorkers()
		return nil
	case "clear":
		next := make([]*DownloadJob, 0, len(e.jobs))
		for _, j := range e.jobs {
			if j.Status == StatusQueued || j.Status == StatusDownloading || j.Status == StatusMerging || j.Status == StatusPaused {
				next = append(next, j)
			}
		}
		e.jobs = next
		e.mu.Unlock()
		e.saveHistory()
		return nil
	}

	var target *DownloadJob
	for _, j := range e.jobs {
		if j.ID == jobID {
			target = j
			break
		}
	}
	if target == nil {
		e.mu.Unlock()
		return errors.New("job not found")
	}

	switch action {
	case "pause":
		if target.Status == StatusQueued || target.Status == StatusDownloading {
			target.Status = StatusPaused
			target.SpeedText = ""
			target.SpeedBPS = 0
			target.EtaText = ""
			if h, ok := e.handles[jobID]; ok {
				h.paused = true
				h.cancel()
				if h.cmd != nil {
					go killProcessTree(h.cmd)
				}
			}
		}
	case "resume":
		if target.Status == StatusPaused {
			target.Status = StatusQueued
			target.SpeedText = "Resuming…"
			target.SpeedBPS = 0
			target.EtaText = ""
			target.Error = ""
			e.mu.Unlock()
			e.saveHistory()
			e.startWorkers()
			return nil
		}
	case "cancel":
		if target.Status == StatusQueued || target.Status == StatusDownloading || target.Status == StatusPaused || target.Status == StatusMerging {
			target.Status = StatusCancelled
			target.SpeedText = ""
			target.SpeedBPS = 0
			target.EtaText = ""
			if h, ok := e.handles[jobID]; ok {
				h.killed = true
				h.cancel()
				if h.cmd != nil {
					go killProcessTree(h.cmd)
				}
			}
			tmpDir := filepath.Join(e.tmpRoot, jobID)
			go func() { _ = os.RemoveAll(tmpDir) }()
		}
	case "retry":
		if target.Status == StatusFailed || target.Status == StatusCancelled {
			target.Status = StatusQueued
			target.Progress = 0
			target.SpeedText = ""
			target.SpeedBPS = 0
			target.EtaText = ""
			target.Error = ""
			target.OutputName = ""
			e.mu.Unlock()
			e.saveHistory()
			e.startWorkers()
			return nil
		}
	case "dismiss":
		if target.Status != StatusQueued && target.Status != StatusDownloading && target.Status != StatusMerging && target.Status != StatusPaused {
			next := make([]*DownloadJob, 0, len(e.jobs)-1)
			for _, j := range e.jobs {
				if j.ID != jobID {
					next = append(next, j)
				}
			}
			e.jobs = next
		}
	default:
		e.mu.Unlock()
		return errors.New("unknown action")
	}
	e.mu.Unlock()
	e.saveHistory()
	return nil
}

func (e *MediaEngine) startWorkers() {
	e.mu.Lock()
	for e.workers < e.maxWorkers {
		hasQueued := false
		for _, j := range e.jobs {
			if j.Status == StatusQueued && !e.runningIDs[j.ID] {
				hasQueued = true
				break
			}
		}
		if !hasQueued {
			break
		}
		e.workers++
		go e.workerLoop()
	}
	e.mu.Unlock()
}

func (e *MediaEngine) workerLoop() {
	defer func() {
		e.mu.Lock()
		e.workers--
		e.mu.Unlock()
		e.startWorkers()
	}()

	for {
		e.mu.Lock()
		if e.workers > e.maxWorkers {
			e.mu.Unlock()
			return
		}
		var job *DownloadJob
		for i := len(e.jobs) - 1; i >= 0; i-- {
			cand := e.jobs[i]
			if cand.Status == StatusQueued && !e.runningIDs[cand.ID] {
				cand.Status = StatusDownloading
				if cand.Progress == 0 {
					cand.SpeedText = "Starting…"
				}
				e.runningIDs[cand.ID] = true
				job = cand
				break
			}
		}
		if job == nil {
			e.mu.Unlock()
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		h := &activeHandle{cancel: cancel}
		e.handles[job.ID] = h
		jobSnapshot := *job
		e.mu.Unlock()

		e.runJob(ctx, job, jobSnapshot, h)

		e.mu.Lock()
		delete(e.handles, job.ID)
		delete(e.runningIDs, job.ID)
		e.mu.Unlock()
		e.saveHistory()
		cancel()
	}
}

func (e *MediaEngine) runJob(ctx context.Context, live *DownloadJob, snap DownloadJob, h *activeHandle) {
	tmpDir := filepath.Join(e.tmpRoot, snap.ID)
	dlDir := e.GetDownloadDir()
	isResume := snap.Progress > 0
	if !isResume {
		_ = os.RemoveAll(tmpDir)
	}
	_ = os.MkdirAll(tmpDir, 0o755)
	_ = os.MkdirAll(dlDir, 0o755)

	u, err := url.Parse(snap.URL)
	var outFile string
	var backupSpotifyURLs []string
	if err == nil && isSpotifyURL(snap.URL) {
		e.mu.Lock()
		live.Status = StatusDownloading
		live.SpeedText = "Matching exact song…"
		live.SpeedBPS = 0
		live.EtaText = ""
		e.mu.Unlock()

		matched, merr := e.MatchSpotifyTrack(snap.URL, snap.Title)
		e.mu.Lock()
		aborted := h.paused || h.killed || ctx.Err() != nil
		e.mu.Unlock()
		if !aborted {
			if merr != nil {
				err = merr
			} else {
				dispTitle := formatSpotifyDisplayTitle(matched.Track.Artist, matched.Track.Title)
				e.mu.Lock()
				if dispTitle != "" && (strings.TrimSpace(live.Title) == "" || strings.HasPrefix(strings.ToLower(live.Title), "http") || strings.HasPrefix(strings.ToLower(live.Title), "spotify:")) {
					live.Title = dispTitle
				}
				if live.ThumbnailURL == "" && matched.Track.ThumbnailURL != "" {
					live.ThumbnailURL = matched.Track.ThumbnailURL
				}
				live.SpeedText = "Fetching audio…"
				e.mu.Unlock()
				snap.URL = matched.MatchedURL
				for _, c := range matched.Candidates {
					if c.URL != "" && c.URL != matched.MatchedURL {
						backupSpotifyURLs = append(backupSpotifyURLs, c.URL)
					}
				}
				if dispTitle != "" {
					snap.Title = dispTitle
				}
				if !snap.Format.IsAudio {
					snap.Format = formatByID("audio_mp3")
				}
				u, err = url.Parse(snap.URL)
			}
		} else {
			err = ctx.Err()
		}
	}
	if err == nil && !h.paused && !h.killed {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(u.Path), "."))
		if directExts[ext] {
			outFile, err = e.downloadDirect(ctx, live, snap, tmpDir, ext, h)
		} else {
			outFile, err = e.downloadYtdlp(ctx, live, snap, tmpDir, h)
			// If #1 matched YouTube upload is blocked/unavailable/region-locked, try verified exact-same-song backups.
			for bi, bURL := range backupSpotifyURLs {
				if err == nil || h.paused || h.killed || ctx.Err() != nil {
					break
				}
				e.mu.Lock()
				live.Status = StatusDownloading
				live.Progress = 0
				live.SpeedBPS = 0
				live.EtaText = ""
				live.SpeedText = fmt.Sprintf("Trying match %d/%d…", bi+2, len(backupSpotifyURLs)+1)
				e.mu.Unlock()
				clearTempFiles(tmpDir)
				snap.URL = bURL
				outFile, err = e.downloadYtdlp(ctx, live, snap, tmpDir, h)
			}
		}
	}

	e.mu.Lock()
	if h.paused {
		live.Status = StatusPaused
		live.SpeedText = ""
		live.SpeedBPS = 0
		live.EtaText = ""
		live.Error = ""
		e.mu.Unlock()
		return
	}
	if h.killed || live.Status == StatusCancelled {
		live.Status = StatusCancelled
		live.SpeedText = ""
		live.SpeedBPS = 0
		live.EtaText = ""
		live.Error = ""
		e.mu.Unlock()
		_ = os.RemoveAll(tmpDir)
		return
	}
	if err != nil {
		live.Status = StatusFailed
		live.SpeedText = ""
		live.SpeedBPS = 0
		live.EtaText = ""
		live.Error = err.Error()
		e.mu.Unlock()
		_ = os.RemoveAll(tmpDir)
		return
	}
	e.mu.Unlock()

	if outFile == "" {
		e.failJob(live, "File missing after download")
		_ = os.RemoveAll(tmpDir)
		return
	}

	ext := strings.TrimPrefix(filepath.Ext(outFile), ".")
	if ext == "" {
		ext = snap.Format.Ext
	}
	e.mu.RLock()
	finalTitle := live.Title
	e.mu.RUnlock()
	if strings.TrimSpace(finalTitle) == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(finalTitle)), "http") {
		base := strings.TrimSuffix(filepath.Base(outFile), filepath.Ext(outFile))
		if strings.TrimSpace(base) != "" {
			finalTitle = base
		} else {
			finalTitle = snap.Title
		}
	}
	safeName := sanitizeFilename(finalTitle, ext)
	dest := uniquePath(dlDir, safeName)

	if err := moveFile(outFile, dest); err != nil {
		e.failJob(live, "Could not save file: "+err.Error())
		_ = os.RemoveAll(tmpDir)
		return
	}
	_ = os.RemoveAll(tmpDir)

	e.mu.Lock()
	live.Status = StatusCompleted
	live.Progress = 100
	live.SpeedText = ""
	live.SpeedBPS = 0
	live.EtaText = ""
	live.OutputName = filepath.Base(dest)
	live.Error = ""
	e.mu.Unlock()
}

func (e *MediaEngine) failJob(live *DownloadJob, msg string) {
	e.mu.Lock()
	live.Status = StatusFailed
	live.SpeedText = ""
	live.SpeedBPS = 0
	live.EtaText = ""
	live.Error = msg
	e.mu.Unlock()
}

func (e *MediaEngine) downloadDirect(ctx context.Context, live *DownloadJob, snap DownloadJob, tmpDir, ext string, h *activeHandle) (string, error) {
	partPath := filepath.Join(tmpDir, "direct."+ext+".part")
	var existing int64
	if fi, err := os.Stat(partPath); err == nil {
		existing = fi.Size()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", snap.URL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "KON-Media-Windows/2.0")
	if existing > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", existing))
	}
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && existing > 0 {
		_ = os.Remove(partPath)
		existing = 0
		req2, _ := http.NewRequestWithContext(ctx, "GET", snap.URL, nil)
		resp, err = client.Do(req2)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	isPartial := resp.StatusCode == http.StatusPartialContent && existing > 0
	flags := os.O_CREATE | os.O_WRONLY
	if isPartial {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
		existing = 0
	}
	out, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return "", err
	}
	total := resp.ContentLength
	if isPartial && total > 0 {
		total += existing
	}

	buf := make([]byte, 128*1024)
	downloaded := existing
	session := int64(0)
	start := time.Now()
	lastEmit := time.Time{}

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				return "", werr
			}
			downloaded += int64(n)
			session += int64(n)
			if time.Since(lastEmit) >= 120*time.Millisecond {
				lastEmit = time.Now()
				elapsed := time.Since(start).Seconds()
				if elapsed < 0.1 {
					elapsed = 0.1
				}
				bps := int64(float64(session) / elapsed)
				var pct float64
				if total > 0 {
					pct = float64(downloaded) * 100.0 / float64(total)
					if pct > 99 {
						pct = 99
					}
				}
				eta := ""
				if total > 0 && bps > 0 {
					eta = formatETA(int64(float64(total-downloaded) / float64(bps)))
				}
				e.mu.Lock()
				if !h.paused && !h.killed {
					live.Progress = pct
					live.SpeedBPS = bps
					live.SpeedText = formatBytes(bps) + "/s"
					live.EtaText = eta
				}
				e.mu.Unlock()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = out.Close()
			return "", rerr
		}
	}
	_ = out.Close()
	finalPath := filepath.Join(tmpDir, "direct."+ext)
	_ = os.Rename(partPath, finalPath)
	return finalPath, nil
}

type ytdlpAttempt struct {
	label         string
	format        string
	concurrent    int
	embedThumb    bool
	embedSubs     bool
	mergeMP4      bool
	geoBypass     bool
	forceIPv4     bool
	extractorArgs []string
	cleanPart     bool
	updateFirst   bool
}

func isYouTubeURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "youtu.be" || strings.HasSuffix(host, "youtube.com") || strings.HasSuffix(host, "youtube-nocookie.com")
}

func isYtdlpUpdateWorthyError(errMsg string) bool {
	low := strings.ToLower(errMsg)
	for _, kw := range []string{
		"403", "forbidden", "sabr", "nsig", "signature",
		"unable to extract", "player response", "failed to extract",
		"requested format is not available", "no video formats",
		"sign in", "bot", "416", "range not satisfiable",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func friendlyDownloadError(raw string) string {
	msg := strings.TrimSpace(raw)
	if msg == "" {
		return "Download failed"
	}
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "sign in to confirm") || strings.Contains(low, "not a bot"):
		return "YouTube blocked this request (bot check / sign-in required)"
	case strings.Contains(low, "private video"):
		return "Video is private"
	case strings.Contains(low, "video unavailable") || strings.Contains(low, "has been removed"):
		return "Video unavailable or removed"
	case strings.Contains(low, "members-only") || strings.Contains(low, "join this channel"):
		return "Members-only video"
	case strings.Contains(low, "age-restricted") || strings.Contains(low, "confirm your age"):
		return "Age-restricted video (sign-in required)"
	case strings.Contains(low, "ffmpeg") && strings.Contains(low, "not installed"):
		return "FFmpeg needed for this format (install in Settings)"
	case strings.Contains(low, "403") || strings.Contains(low, "forbidden"):
		return "Access denied (HTTP 403) — update yt-dlp in Settings"
	case strings.Contains(low, "429") || strings.Contains(low, "too many requests"):
		return "Rate limited (HTTP 429) — wait a moment and retry"
	case strings.Contains(low, "timed out") || strings.Contains(low, "connection reset"):
		return "Connection dropped — click Retry"
	}
	if len(msg) > 120 {
		return msg[:117] + "…"
	}
	return msg
}

func titleFromYtdlpLine(line string) string {
	const dlPrefix = "[download] Destination:"
	const mergePrefix = `[Merger] Merging formats into "`
	const extPrefix = "[ExtractAudio] Destination:"
	var path string
	switch {
	case strings.HasPrefix(line, dlPrefix):
		path = strings.TrimSpace(strings.TrimPrefix(line, dlPrefix))
	case strings.HasPrefix(line, extPrefix):
		path = strings.TrimSpace(strings.TrimPrefix(line, extPrefix))
	case strings.HasPrefix(line, mergePrefix):
		rest := strings.TrimPrefix(line, mergePrefix)
		path = strings.TrimSuffix(strings.TrimSpace(rest), `"`)
	default:
		return ""
	}
	if path == "" {
		return ""
	}
	norm := strings.ReplaceAll(path, `\`, "/")
	base := strings.TrimSuffix(filepath.Base(norm), filepath.Ext(norm))
	// Strip trailing format tags like ".f137" or " [uHBhY4olGsQ]"
	if idx := strings.LastIndex(base, ".f"); idx > 0 && idx >= len(base)-6 {
		base = base[:idx]
	}
	if idx := strings.LastIndex(base, " ["); idx > 0 && strings.HasSuffix(base, "]") {
		base = strings.TrimSpace(base[:idx])
	}
	return strings.TrimSpace(base)
}

func buildDownloadAttempts(snap DownloadJob, hasFF, isYT bool) []ytdlpAttempt {
	primaryFmt := snap.Format.FormatSelector
	if !hasFF {
		if snap.Format.IsAudio {
			primaryFmt = "bestaudio[ext=m4a]/bestaudio/best[ext=mp4]/best"
		} else {
			primaryFmt = "best[ext=mp4]/best"
		}
	}

	fbFmt := "best[ext=mp4]/bestvideo[ext=mp4]+bestaudio[ext=m4a]/bestvideo+bestaudio/best"
	if snap.Format.IsAudio {
		fbFmt = "bestaudio[ext=m4a]/bestaudio/best"
	} else if !hasFF {
		fbFmt = "best[ext=mp4]/best"
	}

	compatFmt := "best[ext=mp4]/bestvideo+bestaudio/best"
	if snap.Format.IsAudio {
		compatFmt = "bestaudio/best"
	} else if !hasFF {
		compatFmt = "best"
	}

	var ytArgs1, ytArgs2, ytArgs3 []string
	if isYT {
		// Upstream yt-dlp#18323: visionos intermittently throws HTTP 403; ios_producer keeps NO-JS Windows working while QuickJS/Node/Deno use tv_samsung.
		ytArgs1 = []string{"--extractor-args", "youtube:player_client=default,ios_producer,-visionos"}
		ytArgs2 = []string{"--extractor-args", "youtube:player_client=default,ios_producer,-visionos"}
		ytArgs3 = []string{"--extractor-args", "youtube:player_client=tv_simply,default"}
	}

	return []ytdlpAttempt{
		{
			label:         "primary",
			format:        primaryFmt,
			concurrent:    4,
			embedThumb:    snap.EmbedThumb && hasFF,
			embedSubs:     snap.EmbedSubs && !snap.Format.IsAudio && hasFF,
			mergeMP4:      !snap.Format.IsAudio && hasFF,
			extractorArgs: ytArgs1,
		},
		{
			label:         "fallback-client",
			format:        fbFmt,
			concurrent:    1,
			embedThumb:    false,
			embedSubs:     false,
			mergeMP4:      !snap.Format.IsAudio && hasFF,
			forceIPv4:     true,
			extractorArgs: ytArgs2,
			cleanPart:     true,
		},
		{
			label:         "universal-compat",
			format:        compatFmt,
			concurrent:    1,
			embedThumb:    false,
			embedSubs:     false,
			mergeMP4:      false,
			geoBypass:     true,
			forceIPv4:     true,
			extractorArgs: ytArgs3,
			cleanPart:     true,
			updateFirst:   true,
		},
	}
}

func (e *MediaEngine) maybeAutoUpdateEngine(live *DownloadJob, h *activeHandle) bool {
	e.mu.Lock()
	if h.paused || h.killed || (!e.lastAutoUpdate.IsZero() && time.Since(e.lastAutoUpdate) < 10*time.Minute) {
		e.mu.Unlock()
		return false
	}
	e.lastAutoUpdate = time.Now()
	live.SpeedText = "Updating yt-dlp…"
	live.SpeedBPS = 0
	live.EtaText = ""
	e.mu.Unlock()

	_, err := e.UpdateEngine()
	return err == nil
}

func clearTempFiles(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		_ = os.RemoveAll(filepath.Join(dir, ent.Name()))
	}
}

func (e *MediaEngine) downloadYtdlp(ctx context.Context, live *DownloadJob, snap DownloadJob, tmpDir string, h *activeHandle) (string, error) {
	bin := e.ytdlpPath()
	if bin == "" {
		if _, err := e.UpdateEngine(); err != nil {
			return "", errors.New("yt-dlp engine missing — install in Settings")
		}
		bin = e.ytdlpPath()
	}

	ff := e.ffmpegDir()
	attempts := buildDownloadAttempts(snap, ff != "", isYouTubeURL(snap.URL))
	var lastErr string

	for idx, att := range attempts {
		e.mu.RLock()
		aborted := h.paused || h.killed || ctx.Err() != nil
		e.mu.RUnlock()
		if aborted {
			return "", ctx.Err()
		}

		if idx > 0 {
			if att.updateFirst && isYtdlpUpdateWorthyError(lastErr) {
				if e.maybeAutoUpdateEngine(live, h) {
					if updatedBin := e.ytdlpPath(); updatedBin != "" {
						bin = updatedBin
					}
				}
			}
			e.mu.Lock()
			if h.paused || h.killed {
				e.mu.Unlock()
				return "", ctx.Err()
			}
			live.Status = StatusDownloading
			live.Progress = 0
			live.SpeedBPS = 0
			live.EtaText = ""
			live.SpeedText = fmt.Sprintf("Retrying (%d/%d)…", idx+1, len(attempts))
			e.mu.Unlock()

			if att.cleanPart {
				clearTempFiles(tmpDir)
			}
		}

		outFile, errMsg, waitErr := e.runYtdlpAttempt(ctx, bin, ff, live, snap, tmpDir, h, att)
		if waitErr == nil && outFile != "" {
			return outFile, nil
		}
		if h.paused || h.killed || ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errMsg != "" {
			lastErr = errMsg
		} else if waitErr != nil {
			lastErr = waitErr.Error()
		}
	}

	return "", errors.New(friendlyDownloadError(lastErr))
}

func (e *MediaEngine) runYtdlpAttempt(ctx context.Context, bin, ff string, live *DownloadJob, snap DownloadJob, tmpDir string, h *activeHandle, att ytdlpAttempt) (string, string, error) {
	args := []string{
		"-o", filepath.Join(tmpDir, "%(title).80s [%(id)s].%(ext)s"),
		"-f", att.format,
		"--continue",
		"--no-playlist",
		"--no-mtime",
		"--newline",
		"--progress",
		"--windows-filenames",
		"--trim-filenames", "100",
		"--retries", "2",
		"--fragment-retries", "2",
		"--extractor-retries", "2",
		"--file-access-retries", "3",
		"--retry-sleep", "exp=1:5",
		"--socket-timeout", "15",
		"--concurrent-fragments", strconv.Itoa(att.concurrent),
	}
	if att.geoBypass {
		args = append(args, "--geo-bypass")
	}
	if att.forceIPv4 {
		args = append(args, "--force-ipv4")
	}
	if len(att.extractorArgs) > 0 {
		args = append(args, att.extractorArgs...)
	}
	if ff != "" {
		args = append(args, "--ffmpeg-location", ff)
	}
	if snap.Format.IsAudio {
		if ff != "" {
			args = append(args, "-x", "--audio-format", strings.ToLower(snap.Format.Ext), "--audio-quality", "0")
		}
	} else if att.mergeMP4 && ff != "" {
		args = append(args, "--merge-output-format", "mp4")
	}
	if att.embedThumb && ff != "" {
		args = append(args, "--embed-thumbnail")
	}
	if att.embedSubs && !snap.Format.IsAudio && ff != "" {
		args = append(args, "--write-subs", "--write-auto-subs", "--sub-langs", "en.*", "--embed-subs")
	}
	args = append(args, snap.URL)

	cmd := exec.CommandContext(ctx, bin, args...)
	hideWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", "", err
	}
	cmd.Stderr = cmd.Stdout

	e.mu.Lock()
	h.cmd = cmd
	e.mu.Unlock()

	if err := cmd.Start(); err != nil {
		return "", "", err
	}

	var lastErr string
	var lastWarn string
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 32*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "error:") || strings.Contains(lower, "] error:") {
			if idx := strings.Index(lower, "error:"); idx >= 0 {
				msg := strings.TrimSpace(line[idx+len("error:"):])
				if msg != "" {
					lastErr = msg
				}
			}
		} else if strings.HasPrefix(lower, "warning:") && (strings.Contains(lower, "403") || strings.Contains(lower, "http error") || strings.Contains(lower, "sign in") || strings.Contains(lower, "ffmpeg") || strings.Contains(lower, "sabr")) {
			lastWarn = strings.TrimSpace(line[len("warning:"):])
		}

		if resolved := titleFromYtdlpLine(line); resolved != "" {
			e.mu.Lock()
			if live.Title == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(live.Title)), "http") {
				live.Title = resolved
			}
			e.mu.Unlock()
		}

		e.mu.Lock()
		if h.paused || h.killed {
			e.mu.Unlock()
			continue
		}
		if strings.Contains(lower, "[merger]") || strings.Contains(lower, "[extractaudio]") || strings.Contains(lower, "merging formats") {
			live.Status = StatusMerging
			if live.Progress < 98 {
				live.Progress = 98
			}
			live.SpeedText = "Saving file…"
			live.SpeedBPS = 0
			live.EtaText = ""
		} else {
			if m := pctRe.FindStringSubmatch(line); len(m) > 1 && strings.Contains(lower, "[download]") {
				if p, perr := strconv.ParseFloat(m[1], 64); perr == nil && p > live.Progress {
					if p > 99.5 {
						p = 99.5
					}
					live.Progress = p
				}
			}
			if m := speedRe.FindStringSubmatch(line); len(m) > 2 {
				val, _ := strconv.ParseFloat(m[1], 64)
				unit := strings.ToUpper(m[2])
				mult := 1.0
				switch unit {
				case "K":
					mult = 1024
				case "M":
					mult = 1024 * 1024
				case "G":
					mult = 1024 * 1024 * 1024
				}
				bps := int64(val * mult)
				live.SpeedBPS = bps
				live.SpeedText = fmt.Sprintf("%.1f %sB/s", val, unit)
				if unit == "" {
					live.SpeedText = fmt.Sprintf("%d B/s", bps)
				}
			} else if live.Progress == 0 {
				if strings.Contains(lower, "extracting") || strings.Contains(lower, "downloading webpage") {
					live.SpeedText = "Finding video…"
				} else if strings.Contains(lower, "destination:") {
					live.SpeedText = "Starting…"
				}
			}
			if m := etaRe.FindStringSubmatch(line); len(m) > 1 {
				live.EtaText = m[1]
			}
		}
		e.mu.Unlock()
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		if h.paused || h.killed {
			return "", "", ctx.Err()
		}
		if lastErr == "" {
			lastErr = lastWarn
		}
		return "", lastErr, waitErr
	}

	outFile, err := pickOutputFile(tmpDir)
	if err != nil {
		return "", err.Error(), err
	}
	return outFile, "", nil
}

func pickOutputFile(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	ignored := map[string]bool{".part": true, ".ytdl": true, ".tmp": true, ".temp": true, ".jpg": true, ".png": true, ".webp": true, ".json": true, ".vtt": true, ".srt": true}
	var bestPath string
	var bestSize int64
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(ent.Name()))
		if ignored[ext] {
			continue
		}
		fi, err := ent.Info()
		if err != nil || fi.Size() <= 0 {
			continue
		}
		if fi.Size() > bestSize {
			bestSize = fi.Size()
			bestPath = filepath.Join(dir, ent.Name())
		}
	}
	if bestPath == "" {
		return "", errors.New("file missing after download")
	}
	return bestPath, nil
}

func (e *MediaEngine) ListLibrary(filter string) ([]LibraryItem, error) {
	dlDir := e.GetDownloadDir()
	_ = os.MkdirAll(dlDir, 0o755)
	entries, err := os.ReadDir(dlDir)
	if err != nil {
		return nil, err
	}
	items := make([]LibraryItem, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(ent.Name()))
		isVid := videoExts[ext]
		isAud := audioExts[ext]
		if !isVid && !isAud {
			continue
		}
		if filter == "video" && !isVid {
			continue
		}
		if filter == "audio" && !isAud {
			continue
		}
		fi, err := ent.Info()
		if err != nil {
			continue
		}
		items = append(items, LibraryItem{
			Name:       ent.Name(),
			Ext:        strings.ToUpper(strings.TrimPrefix(ext, ".")),
			IsVideo:    isVid,
			SizeBytes:  fi.Size(),
			ModifiedAt: fi.ModTime().UnixMilli(),
			StreamURL:  "/api/library/file?name=" + url.QueryEscape(ent.Name()),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].ModifiedAt > items[j].ModifiedAt
	})
	return items, nil
}

func (e *MediaEngine) GetLibraryStats() LibraryStats {
	items, err := e.ListLibrary("all")
	if err != nil {
		return LibraryStats{Recent: []LibraryItem{}}
	}
	stats := LibraryStats{TotalFiles: len(items)}
	for _, it := range items {
		stats.TotalBytes += it.SizeBytes
		if it.IsVideo {
			stats.VideoCount++
		} else {
			stats.AudioCount++
		}
	}
	if len(items) > 4 {
		stats.Recent = items[:4]
	} else {
		stats.Recent = items
	}
	return stats
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = os.Remove(src)
	return nil
}

func randomID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func formatBytes(b int64) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	if b < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(b)/1024)
	}
	if b < 1024*1024*1024 {
		return fmt.Sprintf("%.1f MB", float64(b)/(1024*1024))
	}
	return fmt.Sprintf("%.2f GB", float64(b)/(1024*1024*1024))
}

func formatETA(sec int64) string {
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
