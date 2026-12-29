package main

import (
	"embed"
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

//go:embed assets/*
var embeddedAssets embed.FS

type Server struct {
	engine   *MediaEngine
	settings *SettingsStore
	updater  *AppUpdater
	version  string
	onQuit   func()
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/dashboard", s.handleDashboard)
	mux.HandleFunc("/api/search", s.handleSearch)
	mux.HandleFunc("/api/info", s.handleInfo)
	mux.HandleFunc("/api/spotify/match", s.handleSpotifyMatch)
	mux.HandleFunc("/api/stream", s.handleStream)
	mux.HandleFunc("/api/downloads", s.handleDownloads)
	mux.HandleFunc("/api/downloads/action", s.handleDownloadAction)
	mux.HandleFunc("/api/batch/expand", s.handleBatchExpand)
	mux.HandleFunc("/api/batch/enqueue", s.handleBatchEnqueue)
	mux.HandleFunc("/api/library", s.handleLibrary)
	mux.HandleFunc("/api/library/file", s.handleLibraryFile)
	mux.HandleFunc("/api/library/reveal", s.handleLibraryReveal)
	mux.HandleFunc("/api/library/delete", s.handleLibraryDelete)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/settings/browse-folder", s.handleBrowseFolder)
	mux.HandleFunc("/api/engine/update", s.handleEngineUpdate)
	mux.HandleFunc("/api/engine/ffmpeg", s.handleInstallFFmpeg)
	mux.HandleFunc("/api/update/check", s.handleUpdateCheck)
	mux.HandleFunc("/api/update/install", s.handleUpdateInstall)
	mux.HandleFunc("/api/quit", s.handleQuit)

	mux.HandleFunc("/manifest.webmanifest", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
		_, _ = w.Write([]byte(`{
  "name": "KON Media",
  "short_name": "KON Media",
  "start_url": "/",
  "display": "standalone",
  "background_color": "#111110",
  "theme_color": "#111110",
  "icons": [
    { "src": "/kon-icon.png", "sizes": "256x256", "type": "image/png" }
  ]
}`))
	})

	sub, _ := fs.Sub(embeddedAssets, "assets")
	fileServer := http.FileServer(http.FS(sub))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		fileServer.ServeHTTP(w, r)
	}))

	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	ver, status, ready, ffReady, ffStatus, ffPct, ffBusy := s.engine.EngineState()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"app":           "KON Media",
		"version":       s.version,
		"engineVersion": ver,
		"engineStatus":  status,
		"engineReady":   ready,
		"ffmpegReady":   ffReady,
		"ffmpegStatus":  ffStatus,
		"ffmpegPct":     ffPct,
		"ffmpegBusy":    ffBusy,
		"startup":       isStartupEnabled(),
		"downloadDir":   s.engine.GetDownloadDir(),
	})
}

func (s *Server) handleDashboard(w http.ResponseWriter, _ *http.Request) {
	ver, status, ready, ffReady, ffStatus, ffPct, ffBusy := s.engine.EngineState()
	jobs := s.engine.ListJobs()
	var activeCount, pausedCount, doneCount int
	var totalBPS int64
	for _, j := range jobs {
		switch j.Status {
		case StatusQueued, StatusDownloading, StatusMerging:
			activeCount++
			totalBPS += j.SpeedBPS
		case StatusPaused:
			pausedCount++
		case StatusCompleted:
			doneCount++
		}
	}
	libStats := s.engine.GetLibraryStats()
	st := s.settings.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"activeCount":    activeCount,
		"pausedCount":    pausedCount,
		"doneCount":      doneCount,
		"totalSpeedBps":  totalBPS,
		"totalSpeedText": formatBytes(totalBPS) + "/s",
		"library":        libStats,
		"recentSearches": st.RecentSearches,
		"engineVersion":  ver,
		"engineStatus":   status,
		"engineReady":    ready,
		"ffmpegReady":    ffReady,
		"ffmpegStatus":   ffStatus,
		"ffmpegPct":      ffPct,
		"ffmpegBusy":     ffBusy,
		"downloadDir":    s.engine.GetDownloadDir(),
		"version":        s.version,
	})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"results": []SearchResult{}})
		return
	}
	results, err := s.engine.Search(q, limit)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	s.settings.AddRecentSearch(q)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing url"})
		return
	}
	info, err := s.engine.InspectURL(rawURL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	isAudio := r.URL.Query().Get("audio") == "1"
	title, streamURL, err := s.engine.ResolveStream(rawURL, isAudio)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"title": title, "streamUrl": streamURL})
}

func (s *Server) handleSpotifyMatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var req struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	res, err := s.engine.MatchSpotifyTrack(req.URL, req.Title)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDownloads(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		jobs := s.engine.ListJobs()
		var totalBPS int64
		for _, j := range jobs {
			if j.Status == StatusDownloading {
				totalBPS += j.SpeedBPS
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"jobs":           jobs,
			"totalSpeedBps":  totalBPS,
			"totalSpeedText": formatBytes(totalBPS) + "/s",
		})
	case http.MethodPost:
		var req struct {
			URL          string       `json:"url"`
			Title        string       `json:"title"`
			ThumbnailURL string       `json:"thumbnailUrl"`
			Format       FormatOption `json:"format"`
			EmbedThumb   *bool        `json:"embedThumb"`
			EmbedSubs    *bool        `json:"embedSubs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
			return
		}
		st := s.settings.Get()
		et := st.EmbedThumb
		es := st.EmbedSubs
		if req.EmbedThumb != nil {
			et = *req.EmbedThumb
		}
		if req.EmbedSubs != nil {
			es = *req.EmbedSubs
		}
		job, err := s.engine.Enqueue(req.URL, req.Title, req.ThumbnailURL, req.Format, et, es)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, job)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Server) handleDownloadAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var req struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	if err := s.engine.Action(req.ID, req.Action); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": s.engine.ListJobs()})
}

func (s *Server) handleBatchExpand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	entries, err := s.engine.ExpandBatch(req.Text)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Server) handleBatchEnqueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var req struct {
		Entries  []BatchEntry `json:"entries"`
		FormatID string       `json:"formatId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	fmtOpt := formatByID(req.FormatID)
	st := s.settings.Get()
	added := 0
	for _, ent := range req.Entries {
		if _, err := s.engine.Enqueue(ent.URL, ent.Title, ent.Thumbnail, fmtOpt, st.EmbedThumb, st.EmbedSubs); err == nil {
			added++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": added})
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	filter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("filter")))
	items, err := s.engine.ListLibrary(filter)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "downloadDir": s.engine.GetDownloadDir()})
}

func (s *Server) handleLibraryFile(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	full, err := resolveSafeChild(s.engine.GetDownloadDir(), name)
	if err != nil {
		http.Error(w, "invalid file", http.StatusBadRequest)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	ext := strings.ToLower(filepath.Ext(full))
	if ct := mime.TypeByExtension(ext); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

func (s *Server) handleLibraryReveal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	dlDir := s.engine.GetDownloadDir()
	if strings.TrimSpace(req.Name) == "" {
		_ = os.MkdirAll(dlDir, 0o755)
		if err := revealInExplorer(dlDir, false); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	full, err := resolveSafeChild(dlDir, req.Name)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err := revealInExplorer(full, true); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLibraryDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	full, err := resolveSafeChild(s.engine.GetDownloadDir(), req.Name)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err := os.Remove(full); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.settings.Get())
	case http.MethodPost:
		var patch SettingsPatch
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
			return
		}
		updated, err := s.settings.ApplyPatch(patch)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "settings": updated})
			return
		}
		s.engine.SetDownloadDir(updated.DownloadDir)
		s.engine.SetMaxWorkers(updated.MaxConcurrent)
		writeJSON(w, http.StatusOK, updated)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Server) handleBrowseFolder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	chosen, err := pickFolderDialog(s.engine.GetDownloadDir())
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if chosen == "" {
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": true, "settings": s.settings.Get()})
		return
	}
	updated, err := s.settings.ApplyPatch(SettingsPatch{DownloadDir: chosen})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.engine.SetDownloadDir(updated.DownloadDir)
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": false, "settings": updated})
}

func (s *Server) handleEngineUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	msg, err := s.engine.UpdateEngine()
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	ver, status, ready, ffReady, ffStatus, ffPct, ffBusy := s.engine.EngineState()
	writeJSON(w, http.StatusOK, map[string]any{
		"message":       msg,
		"engineVersion": ver,
		"engineStatus":  status,
		"engineReady":   ready,
		"ffmpegReady":   ffReady,
		"ffmpegStatus":  ffStatus,
		"ffmpegPct":     ffPct,
		"ffmpegBusy":    ffBusy,
	})
}

func (s *Server) handleInstallFFmpeg(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if err := s.engine.InstallFFmpeg(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Downloading FFmpeg…"})
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "updater unavailable"})
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, s.updater.State())
		return
	}
	st, err := s.updater.Check()
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "state": st})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if s.updater == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "updater unavailable"})
		return
	}
	go func() {
		path, err := s.updater.DownloadUpdate()
		if err != nil {
			return
		}
		if err := launchUpdateInstaller(path); err != nil {
			return
		}
		if s.onQuit != nil {
			s.onQuit()
		}
	}()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Downloading update…"})
}

func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	if s.onQuit != nil {
		go s.onQuit()
	}
}
