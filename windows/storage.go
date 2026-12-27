package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

type AppSettings struct {
	DefaultQuality string `json:"defaultQuality"`
	DownloadDir    string `json:"downloadDir"`
	AutoStartup    bool   `json:"autoStartup"`
	AutoUpdate     bool   `json:"autoUpdate"`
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
			DefaultQuality: "720",
			DownloadDir:    defaultDownloadDir,
			AutoStartup:    isStartupEnabled(),
			AutoUpdate:     true,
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
	if loaded.DownloadDir != "" {
		s.settings.DownloadDir = loaded.DownloadDir
	}
	s.settings.AutoUpdate = loaded.AutoUpdate
	// Always reflect real OS startup state
	s.settings.AutoStartup = isStartupEnabled()
}

func (s *SettingsStore) Get() AppSettings {
	s.mu.RLock()
	out := s.settings
	s.mu.RUnlock()
	out.AutoStartup = isStartupEnabled()
	return out
}

func (s *SettingsStore) Update(defaultQuality string, autoStartup *bool, autoUpdate *bool) (AppSettings, error) {
	s.mu.Lock()
	if defaultQuality != "" && validQualities[defaultQuality] {
		s.settings.DefaultQuality = defaultQuality
	}
	if autoUpdate != nil {
		s.settings.AutoUpdate = *autoUpdate
	}
	snapshot := s.settings
	s.mu.Unlock()

	if autoStartup != nil {
		if err := setStartupEnabled(*autoStartup); err != nil {
			return s.Get(), err
		}
		s.mu.Lock()
		s.settings.AutoStartup = *autoStartup
		snapshot = s.settings
		s.mu.Unlock()
	}

	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return snapshot, err
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return snapshot, err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return snapshot, err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return snapshot, os.WriteFile(s.path, data, 0o600)
	}
	return s.Get(), nil
}
