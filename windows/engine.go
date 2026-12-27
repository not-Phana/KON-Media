package main

import (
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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type SearchResult struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Uploader     string `json:"uploader"`
	DurationSec  int64  `json:"durationSec"`
	ThumbnailURL string `json:"thumbnailUrl"`
	URL          string `json:"url"`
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
	EtaText      string         `json:"etaText"`
	OutputName   string         `json:"outputName,omitempty"`
	Error        string         `json:"error,omitempty"`
	CreatedAt    int64          `json:"createdAt"`
}

type LibraryItem struct {
	Name        string `json:"name"`
	Ext         string `json:"ext"`
	IsVideo     bool   `json:"isVideo"`
	SizeBytes   int64  `json:"sizeBytes"`
	ModifiedAt  int64  `json:"modifiedAt"`
	StreamURL   string `json:"streamUrl"`
}

var (
	ytIDRe       = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	pctRe        = regexp.MustCompile(`(\d+(?:\.\d+)?)%`)
	speedRe      = regexp.MustCompile(`(?i)\bat\s+([0-9.]+\s*[KMGTP]?i?B/s)`)
	etaRe        = regexp.MustCompile(`(?i)\bETA\s+(\d+:\d+(?::\d+)?)`)
	directExts   = map[string]bool{"mp4": true, "webm": true, "mkv": true, "mov": true, "mp3": true, "m4a": true, "wav": true, "ogg": true, "flac": true, "aac": true}
	videoExts    = map[string]bool{".mp4": true, ".webm": true, ".mkv": true, ".mov": true, ".m4v": true, ".avi": true}
	audioExts    = map[string]bool{".mp3": true, ".m4a": true, ".wav": true, ".ogg": true, ".flac": true, ".aac": true, ".opus": true}
)

func defaultFormats() []FormatOption {
	return []FormatOption{
		{ID: "1080", Label: "1080p MP4", Ext: "mp4", IsAudio: false, FormatSelector: "bestvideo[height<=1080][ext=mp4]+bestaudio[ext=m4a]/bestvideo[height<=1080]+bestaudio/best[height<=1080][ext=mp4]/best[height<=1080]/best"},
		{ID: "720", Label: "720p MP4", Ext: "mp4", IsAudio: false, FormatSelector: "bestvideo[height<=720][ext=mp4]+bestaudio[ext=m4a]/bestvideo[height<=720]+bestaudio/best[height<=720][ext=mp4]/best[height<=720]/best"},
		{ID: "480", Label: "480p MP4", Ext: "mp4", IsAudio: false, FormatSelector: "bestvideo[height<=480][ext=mp4]+bestaudio[ext=m4a]/bestvideo[height<=480]+bestaudio/best[height<=480][ext=mp4]/best[height<=480]/best"},
		{ID: "best", Label: "Best MP4", Ext: "mp4", IsAudio: false, FormatSelector: "bestvideo[vcodec^=avc1]+bestaudio[acodec^=mp4a]/bestvideo[ext=mp4]+bestaudio[ext=m4a]/bestvideo+bestaudio/best[ext=mp4]/best"},
		{ID: "audio_mp3", Label: "Audio MP3", Ext: "mp3", IsAudio: true, FormatSelector: "bestaudio/best"},
		{ID: "audio_m4a", Label: "Audio M4A", Ext: "m4a", IsAudio: true, FormatSelector: "bestaudio[ext=m4a]/bestaudio/best"},
	}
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

	mu            sync.RWMutex
	jobs          []*DownloadJob
	handles       map[string]*activeHandle
	runningIDs    map[string]bool
	workers       int
	maxWorkers    int
	engineVersion string
	engineStatus  string
	updateMu      sync.Mutex

	searchCacheMu sync.Mutex
	searchCache   map[string]cachedSearch
	httpClient    *http.Client
	queueCh       chan struct{}
}

type cachedSearch struct {
	at      time.Time
	results []SearchResult
}

func newMediaEngine(dataDir, downloadDir string) *MediaEngine {
	binDir := filepath.Join(dataDir, "bin")
	tmpRoot := filepath.Join(dataDir, "tmp")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(downloadDir, 0o755)
	_ = os.MkdirAll(tmpRoot, 0o755)

	e := &MediaEngine{
		dataDir:     dataDir,
		binDir:      binDir,
		downloadDir: downloadDir,
		tmpRoot:     tmpRoot,
		handles:     make(map[string]*activeHandle),
		runningIDs:  make(map[string]bool),
		maxWorkers:  2,
		engineStatus: "Checking",
		searchCache: make(map[string]cachedSearch),
		httpClient: &http.Client{
			Timeout: 12 * time.Second,
		},
		queueCh: make(chan struct{}, 8),
	}
	go e.initEngineStatus()
	return e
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
	local := filepath.Join(e.binDir, "ffmpeg.exe")
	if _, err := os.Stat(local); err == nil {
		return e.binDir
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return filepath.Dir(p)
	}
	return ""
}

func (e *MediaEngine) initEngineStatus() {
	if p := e.ytdlpPath(); p != "" {
		ver := e.readYtdlpVersion(p)
		e.mu.Lock()
		e.engineVersion = ver
		e.engineStatus = "Ready"
		e.mu.Unlock()
		return
	}
	e.mu.Lock()
	e.engineStatus = "Downloading engine"
	e.mu.Unlock()
	if _, err := e.UpdateEngine(); err != nil {
		e.mu.Lock()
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

func (e *MediaEngine) EngineState() (version, status string, ready bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	ready = e.ytdlpPath() != ""
	if e.engineStatus != "" {
		status = e.engineStatus
	} else if ready {
		status = "Ready"
	} else {
		status = "Not installed"
	}
	return e.engineVersion, status, ready
}

// UpdateEngine downloads the latest standalone yt-dlp binary into %LOCALAPPDATA%\KON-Media\bin.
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
	req.Header.Set("User-Agent", "KON-Media-Windows/1.0")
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

// Search uses fast native YouTube InnerTube HTTP search, with yt-dlp fallback.
func (e *MediaEngine) Search(query string, limit int) ([]SearchResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []SearchResult{}, nil
	}
	if limit <= 0 || limit > 25 {
		limit = 12
	}
	key := strings.ToLower(q) + "|" + strconv.Itoa(limit)
	e.searchCacheMu.Lock()
	if c, ok := e.searchCache[key]; ok && time.Since(c.at) < 5*time.Minute {
		e.searchCacheMu.Unlock()
		return c.results, nil
	}
	e.searchCacheMu.Unlock()

	results, err := e.searchInnerTube(q, limit)
	if err == nil && len(results) > 0 {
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
	results, err = e.searchWithYtdlp(bin, q, limit)
	if err == nil && len(results) > 0 {
		e.searchCacheMu.Lock()
		e.searchCache[key] = cachedSearch{at: time.Now(), results: results}
		e.searchCacheMu.Unlock()
	}
	return results, err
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
					seen[id] = true
					*out = append(*out, SearchResult{
						ID:           id,
						Title:        title,
						Uploader:     uploader,
						DurationSec:  parseDurationSec(durText),
						ThumbnailURL: thumb,
						URL:          "https://www.youtube.com/watch?v=" + id,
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

func (e *MediaEngine) InspectURL(rawURL string) (*MediaInfo, error) {
	u, err := validatePublicHTTPURL(rawURL)
	if err != nil {
		return nil, err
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
	u, err := validatePublicHTTPURL(rawURL)
	if err != nil {
		return "", "", err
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
	cmd := exec.CommandContext(ctx, bin, "-g", "-f", format, "--no-playlist", "--no-warnings", u.String())
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", "", errors.New("stream unavailable")
	}
	streamURL := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	if !strings.HasPrefix(streamURL, "http") {
		return "", "", errors.New("stream unavailable")
	}
	return "Playing", streamURL, nil
}

func (e *MediaEngine) Enqueue(rawURL, title, thumb string, format FormatOption) (*DownloadJob, error) {
	u, err := validatePublicHTTPURL(rawURL)
	if err != nil {
		return nil, err
	}
	if format.FormatSelector == "" {
		format = defaultFormats()[1]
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
		CreatedAt:    time.Now().UnixMilli(),
	}
	if job.Title == "" {
		job.Title = "Media"
	}
	e.mu.Lock()
	e.jobs = append([]*DownloadJob{job}, e.jobs...)
	e.mu.Unlock()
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
	var target *DownloadJob
	for _, j := range e.jobs {
		if j.ID == jobID {
			target = j
			break
		}
	}
	if target == nil && action != "clear" {
		e.mu.Unlock()
		return errors.New("job not found")
	}

	switch action {
	case "pause":
		if target.Status == StatusQueued || target.Status == StatusDownloading {
			target.Status = StatusPaused
			target.SpeedText = ""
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
			target.EtaText = ""
			target.Error = ""
			e.mu.Unlock()
			e.startWorkers()
			return nil
		}
	case "cancel":
		if target.Status == StatusQueued || target.Status == StatusDownloading || target.Status == StatusPaused || target.Status == StatusMerging {
			target.Status = StatusCancelled
			target.SpeedText = ""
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
			target.EtaText = ""
			target.Error = ""
			target.OutputName = ""
			e.mu.Unlock()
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
	case "clear":
		next := make([]*DownloadJob, 0, len(e.jobs))
		for _, j := range e.jobs {
			if j.Status == StatusQueued || j.Status == StatusDownloading || j.Status == StatusMerging || j.Status == StatusPaused {
				next = append(next, j)
			}
		}
		e.jobs = next
	default:
		e.mu.Unlock()
		return errors.New("unknown action")
	}
	e.mu.Unlock()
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
		cancel()
	}
}

func (e *MediaEngine) runJob(ctx context.Context, live *DownloadJob, snap DownloadJob, h *activeHandle) {
	tmpDir := filepath.Join(e.tmpRoot, snap.ID)
	isResume := snap.Progress > 0
	if !isResume {
		_ = os.RemoveAll(tmpDir)
	}
	_ = os.MkdirAll(tmpDir, 0o755)
	_ = os.MkdirAll(e.downloadDir, 0o755)

	u, err := url.Parse(snap.URL)
	var outFile string
	if err == nil {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(u.Path), "."))
		if directExts[ext] {
			outFile, err = e.downloadDirect(ctx, live, snap, tmpDir, ext, h)
		} else {
			outFile, err = e.downloadYtdlp(ctx, live, snap, tmpDir, h)
		}
	}

	e.mu.Lock()
	if h.paused {
		live.Status = StatusPaused
		live.SpeedText = ""
		live.EtaText = ""
		live.Error = ""
		e.mu.Unlock()
		return
	}
	if h.killed || live.Status == StatusCancelled {
		live.Status = StatusCancelled
		live.SpeedText = ""
		live.EtaText = ""
		live.Error = ""
		e.mu.Unlock()
		_ = os.RemoveAll(tmpDir)
		return
	}
	if err != nil {
		live.Status = StatusFailed
		live.SpeedText = ""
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
	safeName := sanitizeFilename(snap.Title, ext)
	dest := uniquePath(e.downloadDir, safeName)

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
	live.EtaText = ""
	live.OutputName = filepath.Base(dest)
	live.Error = ""
	e.mu.Unlock()
}

func (e *MediaEngine) failJob(live *DownloadJob, msg string) {
	e.mu.Lock()
	live.Status = StatusFailed
	live.SpeedText = ""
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
	req.Header.Set("User-Agent", "KON-Media-Windows/1.0")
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
				bps := float64(session) / elapsed
				var pct float64
				if total > 0 {
					pct = float64(downloaded) * 100.0 / float64(total)
					if pct > 99 {
						pct = 99
					}
				}
				eta := ""
				if total > 0 && bps > 0 {
					eta = formatETA(int64(float64(total-downloaded) / bps))
				}
				e.mu.Lock()
				if !h.paused && !h.killed {
					live.Progress = pct
					live.SpeedText = formatBytes(int64(bps)) + "/s"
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

func (e *MediaEngine) downloadYtdlp(ctx context.Context, live *DownloadJob, snap DownloadJob, tmpDir string, h *activeHandle) (string, error) {
	bin := e.ytdlpPath()
	if bin == "" {
		if _, err := e.UpdateEngine(); err != nil {
			return "", errors.New("yt-dlp engine missing — click Update Engine")
		}
		bin = e.ytdlpPath()
	}

	args := []string{
		"-o", filepath.Join(tmpDir, "%(title).100s [%(id)s].%(ext)s"),
		"-f", snap.Format.FormatSelector,
		"--continue",
		"--no-playlist",
		"--no-mtime",
		"--newline",
		"--progress",
		"--concurrent-fragments", "8",
	}
	if ff := e.ffmpegDir(); ff != "" {
		args = append(args, "--ffmpeg-location", ff)
	}
	if snap.Format.IsAudio {
		args = append(args, "-x", "--audio-format", strings.ToLower(snap.Format.Ext), "--audio-quality", "0")
	} else {
		args = append(args, "--merge-output-format", "mp4")
	}
	args = append(args, snap.URL)

	cmd := exec.CommandContext(ctx, bin, args...)
	hideWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	cmd.Stderr = cmd.Stdout

	e.mu.Lock()
	h.cmd = cmd
	e.mu.Unlock()

	if err := cmd.Start(); err != nil {
		return "", err
	}

	var lastErr string
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 32*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "error:") {
			lastErr = strings.TrimSpace(strings.TrimPrefix(line, "ERROR:"))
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
			if m := speedRe.FindStringSubmatch(line); len(m) > 1 {
				live.SpeedText = strings.ReplaceAll(m[1], " ", "")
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
			return "", ctx.Err()
		}
		if lastErr != "" {
			return "", errors.New(lastErr)
		}
		return "", errors.New("download failed")
	}

	return pickOutputFile(tmpDir)
}

func pickOutputFile(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	ignored := map[string]bool{".part": true, ".ytdl": true, ".tmp": true, ".temp": true, ".jpg": true, ".png": true, ".webp": true, ".json": true}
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
	_ = os.MkdirAll(e.downloadDir, 0o755)
	entries, err := os.ReadDir(e.downloadDir)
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
