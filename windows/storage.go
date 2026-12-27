package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type AppSettings struct {
	DefaultQuality string   `json:"defaultQuality"`
	DownloadDir    string   `json:"downloadDir"`
	AutoStartup    bool     `json:"autoStartup"`
	AutoUpdate     bool     `json:"autoUpdate"`
	MaxConcurrent  int      `json:"maxConcurrent"`
	EmbedThumb     bool     `json:"embedThumb"`
	EmbedSubs      bool     `json:"embedSubs"`
	RecentSearches []string `json:"recentSearches"`
}

var validQualities = map[string]bool{
	"1080": true, "720": true, "480": true, "best": true, "audio_mp3": true, "audio_m4a": true,
}

type SettingsStore struct {
	mu       sync.RWMutex
	path     string
	settings AppSettings
}

func newSettingsStore(dataDir, defaultDownloadDir string) *SettingsStore {
	s := &SettingsStore{
		path: filepath.Join(dataDir, "settings.json"),
		settings: AppSettings{
			DefaultQuality: "1080",
			DownloadDir:    defaultDownloadDir,
			AutoStartup:    isStartupEnabled(),
			AutoUpdate:     true,
			MaxConcurrent:  2,
			EmbedThumb:     true,
			EmbedSubs:      false,
			RecentSearches: []string{},
		},
	}
	s.load()
	return s
}

func (s *SettingsStore) load() {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var loaded AppSettings
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if validQualities[loaded.DefaultQuality] {
		s.settings.DefaultQuality = loaded.DefaultQuality
	}
	if strings.TrimSpace(loaded.DownloadDir) != "" {
		s.settings.DownloadDir = strings.TrimSpace(loaded.DownloadDir)
	}
	if loaded.MaxConcurrent >= 1 && loaded.MaxConcurrent <= 4 {
		s.settings.MaxConcurrent = loaded.MaxConcurrent
	}
	s.settings.AutoUpdate = loaded.AutoUpdate
	s.settings.EmbedThumb = loaded.EmbedThumb
	s.settings.EmbedSubs = loaded.EmbedSubs
	if loaded.RecentSearches != nil {
		cleaned, changed := cleanRecentSearches(loaded.RecentSearches)
		s.settings.RecentSearches = cleaned
		if changed {
			_ = s.saveLocked()
		}
	}
	s.settings.AutoStartup = isStartupEnabled()
}

func (s *SettingsStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.settings, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return os.WriteFile(s.path, data, 0o600)
	}
	return nil
}

func (s *SettingsStore) Get() AppSettings {
	s.mu.RLock()
	out := s.settings
	if out.RecentSearches != nil {
		cp := make([]string, len(out.RecentSearches))
		copy(cp, out.RecentSearches)
		out.RecentSearches = cp
	}
	s.mu.RUnlock()
	return out
}

func (s *SettingsStore) RefreshStartup() bool {
	enabled := isStartupEnabled()
	s.mu.Lock()
	s.settings.AutoStartup = enabled
	s.mu.Unlock()
	return enabled
}

type SettingsPatch struct {
	DefaultQuality      string `json:"defaultQuality"`
	DownloadDir         string `json:"downloadDir"`
	AutoStartup         *bool  `json:"autoStartup"`
	AutoUpdate          *bool  `json:"autoUpdate"`
	MaxConcurrent       *int   `json:"maxConcurrent"`
	EmbedThumb          *bool  `json:"embedThumb"`
	EmbedSubs           *bool  `json:"embedSubs"`
	ClearRecentSearches bool   `json:"clearRecentSearches"`
}

func (s *SettingsStore) ApplyPatch(p SettingsPatch) (AppSettings, error) {
	if p.AutoStartup != nil {
		if err := setStartupEnabled(*p.AutoStartup); err != nil {
			return s.Get(), err
		}
	}
	s.mu.Lock()
	if p.DefaultQuality != "" && validQualities[p.DefaultQuality] {
		s.settings.DefaultQuality = p.DefaultQuality
	}
	if d := strings.TrimSpace(p.DownloadDir); d != "" {
		if abs, err := filepath.Abs(d); err == nil {
			_ = os.MkdirAll(abs, 0o755)
			s.settings.DownloadDir = abs
		}
	}
	if p.AutoStartup != nil {
		s.settings.AutoStartup = *p.AutoStartup
	}
	if p.AutoUpdate != nil {
		s.settings.AutoUpdate = *p.AutoUpdate
	}
	if p.MaxConcurrent != nil {
		mc := *p.MaxConcurrent
		if mc < 1 {
			mc = 1
		}
		if mc > 4 {
			mc = 4
		}
		s.settings.MaxConcurrent = mc
	}
	if p.EmbedThumb != nil {
		s.settings.EmbedThumb = *p.EmbedThumb
	}
	if p.EmbedSubs != nil {
		s.settings.EmbedSubs = *p.EmbedSubs
	}
	if p.ClearRecentSearches {
		s.settings.RecentSearches = []string{}
	}
	err := s.saveLocked()
	s.mu.Unlock()
	return s.Get(), err
}

const (
	maxRecentSearches    = 8
	maxRecentSearchRunes = 100
)

func sanitizeRecentSearch(query string) string {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
		return ""
	}
	low := strings.ToLower(trimmed)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return ""
	}
	collapsed := strings.Join(strings.Fields(trimmed), " ")
	if collapsed == "" || len([]rune(collapsed)) > maxRecentSearchRunes {
		return ""
	}
	return collapsed
}

func cleanRecentSearches(list []string) ([]string, bool) {
	cleaned := make([]string, 0, min(len(list), maxRecentSearches))
	seen := make(map[string]bool, maxRecentSearches)
	changed := false
	for _, raw := range list {
		q := sanitizeRecentSearch(raw)
		if q == "" {
			changed = true
			continue
		}
		key := strings.ToLower(q)
		if seen[key] {
			changed = true
			continue
		}
		if q != raw {
			changed = true
		}
		seen[key] = true
		cleaned = append(cleaned, q)
		if len(cleaned) >= maxRecentSearches {
			if len(list) > len(cleaned) {
				changed = true
			}
			break
		}
	}
	if len(cleaned) != len(list) {
		changed = true
	}
	return cleaned, changed
}

func (s *SettingsStore) AddRecentSearch(query string) {
	q := sanitizeRecentSearch(query)
	if q == "" {
		return
	}
	s.mu.Lock()
	next := make([]string, 0, maxRecentSearches)
	next = append(next, q)
	qLow := strings.ToLower(q)
	for _, raw := range s.settings.RecentSearches {
		old := sanitizeRecentSearch(raw)
		if old == "" || strings.ToLower(old) == qLow {
			continue
		}
		dup := false
		for _, kept := range next {
			if strings.EqualFold(kept, old) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		next = append(next, old)
		if len(next) >= maxRecentSearches {
			break
		}
	}
	s.settings.RecentSearches = next
	_ = s.saveLocked()
	s.mu.Unlock()
}
