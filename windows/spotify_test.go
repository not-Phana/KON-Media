package main

import (
	"testing"
)

func TestParseSpotifyRefAndSecurity(t *testing.T) {
	cases := []struct {
		raw      string
		wantType string
		wantID   string
		wantOK   bool
	}{
		{"https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT?si=abc123", "track", "4cOdK2wGLETKBW3PvgPWqT", true},
		{"https://open.spotify.com/intl-de/track/4cOdK2wGLETKBW3PvgPWqT", "track", "4cOdK2wGLETKBW3PvgPWqT", true},
		{"https://open.spotify.com/album/4aawyAB9vmqN3uQ7FjRGTy", "album", "4aawyAB9vmqN3uQ7FjRGTy", true},
		{"https://open.spotify.com/playlist/37i9dQZF1DXcBWIGoYBM5M", "playlist", "37i9dQZF1DXcBWIGoYBM5M", true},
		{"https://open.spotify.com/embed/track/4cOdK2wGLETKBW3PvgPWqT", "track", "4cOdK2wGLETKBW3PvgPWqT", true},
		{"spotify:track:4cOdK2wGLETKBW3PvgPWqT", "track", "4cOdK2wGLETKBW3PvgPWqT", true},
		{"https://spotify.com.evil.org/track/4cOdK2wGLETKBW3PvgPWqT", "", "", false},
		{"https://not-spotify.com/track/4cOdK2wGLETKBW3PvgPWqT", "", "", false},
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "", "", false},
	}

	for _, tc := range cases {
		ref := parseSpotifyRef(tc.raw)
		if !tc.wantOK {
			if ref != nil {
				t.Errorf("expected nil for %q, got %+v", tc.raw, ref)
			}
			continue
		}
		if ref == nil || ref.Type != tc.wantType || ref.ID != tc.wantID {
			t.Errorf("parseSpotifyRef(%q) = %+v, want %s/%s", tc.raw, ref, tc.wantType, tc.wantID)
		}
	}
}

func TestScoreYouTubeAudioMatch(t *testing.T) {
	sp := SpotifyTrack{Title: "Never Gonna Give You Up", Artist: "Rick Astley", DurationSec: 213}
	good := SearchResult{Title: "Rick Astley - Never Gonna Give You Up (Official Audio)", Uploader: "Rick Astley - Topic", DurationSec: 213}
	badCover := SearchResult{Title: "Never Gonna Give You Up (Piano Cover)", Uploader: "Random Covers", DurationSec: 213}
	badSlowed := SearchResult{Title: "Never Gonna Give You Up (Slowed + Reverb 1 hour loop)", Uploader: "Chill Edits", DurationSec: 3600}

	sGood := scoreYouTubeAudioMatch(good, sp)
	sCover := scoreYouTubeAudioMatch(badCover, sp)
	sSlow := scoreYouTubeAudioMatch(badSlowed, sp)

	if sGood <= sCover || sGood <= sSlow {
		t.Fatalf("expected official audio (%d) > cover (%d) and slowed loop (%d)", sGood, sCover, sSlow)
	}
}

func TestLiveSpotifyMatch(t *testing.T) {
	dir := t.TempDir()
	eng := newMediaEngine(dir, dir, 1)
	res, err := eng.MatchSpotifyTrack("https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT", "")
	if err != nil {
		t.Skipf("network unavailable or Spotify changed: %v", err)
	}
	if res.Track.Title == "" || res.MatchedURL == "" {
		t.Fatalf("incomplete match result: %+v", res)
	}
	t.Logf("Matched %q by %q -> %q (%s, score=%d)", res.Track.Title, res.Track.Artist, res.MatchedTitle, res.MatchedURL, res.Score)
}

func TestParseSpotifyEmbedJSON(t *testing.T) {
	html := `<html><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"state":{"data":{"entity":{"title":"Test\u00a0Song","artists":[{"name":"Cool Artist"}],"duration":195000}}}}}}</script></html>`
	ent, err := extractSpotifyEntityFromHTML(html)
	if err != nil {
		t.Fatal(err)
	}
	ref := &SpotifyRef{Type: "track", ID: "4cOdK2wGLETKBW3PvgPWqT", CanonicalURL: "https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT"}
	tr := parseSpotifyTrackEntity(ref, ent, "https://i.scdn.co/image/test")
	if tr.Title != "Test Song" || tr.Artist != "Cool Artist" || tr.DurationSec != 195 {
		t.Fatalf("unexpected parsed track: %+v", tr)
	}
}
