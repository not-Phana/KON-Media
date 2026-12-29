package main

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestParseSpotifyRefAndSecurity(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		kind string
		id   string
	}{
		{"https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT?si=abc123", true, "track", "4cOdK2wGLETKBW3PvgPWqT"},
		{"https://open.spotify.com/intl-en/track/0VjIjW4GlUZAMYd2vXMi3b", true, "track", "0VjIjW4GlUZAMYd2vXMi3b"},
		{"https://open.spotify.com/embed/album/4aawyAB9vmqN3uQ7FjRGTy", true, "album", "4aawyAB9vmqN3uQ7FjRGTy"},
		{"https://open.spotify.com/playlist/37i9dQZF1DXcBWIGoYBM5M", true, "playlist", "37i9dQZF1DXcBWIGoYBM5M"},
		{"spotify:track:4cOdK2wGLETKBW3PvgPWqT", true, "track", "4cOdK2wGLETKBW3PvgPWqT"},
		{"spotify:playlist:37i9dQZF1DXcBWIGoYBM5M", true, "playlist", "37i9dQZF1DXcBWIGoYBM5M"},
		{"Listen to this song! https://open.spotify.com/track/0VjIjW4GlUZAMYd2vXMi3b?si=xyz!", true, "track", "0VjIjW4GlUZAMYd2vXMi3b"},
		{"https://spotify.com.evil.org/track/4cOdK2wGLETKBW3PvgPWqT", false, "", ""},
		{"https://not-spotify.com/track/4cOdK2wGLETKBW3PvgPWqT", false, "", ""},
		{"https://youtube.com/watch?v=dQw4w9WgXcQ", false, "", ""},
	}
	for _, tc := range cases {
		ref := parseSpotifyRef(tc.in)
		if tc.ok && ref == nil {
			t.Fatalf("expected valid ref for %q, got nil", tc.in)
		}
		if !tc.ok && ref != nil {
			t.Fatalf("expected nil ref for %q, got %+v", tc.in, ref)
		}
		if tc.ok && (ref.Type != tc.kind || ref.ID != tc.id) {
			t.Fatalf("for %q got (%s,%s), want (%s,%s)", tc.in, ref.Type, ref.ID, tc.kind, tc.id)
		}
	}

	if got := extractFirstURL("Check this out: spotify:track:4cOdK2wGLETKBW3PvgPWqT"); got != "https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT" {
		t.Fatalf("extractFirstURL spotify URI = %q", got)
	}
	if !isSpotifyHostname("spotify.app.link") || !isSpotifyHostname("play.spotify.com") || isSpotifyHostname("evil-spotify.link") {
		t.Fatal("hostname guard failed")
	}
}

func TestExtractSpotifyRefFromHTMLBody(t *testing.T) {
	body := `<html><head><meta http-equiv="refresh" content="0;url=https://open.spotify.com/track/0VjIjW4GlUZAMYd2vXMi3b?si=abc"></head></html>`
	ref := extractSpotifyRefFromHTMLBody(body)
	if ref == nil || ref.Type != "track" || ref.ID != "0VjIjW4GlUZAMYd2vXMi3b" {
		t.Fatalf("unexpected ref from meta refresh: %+v", ref)
	}
}

func TestUnicodeFoldAndCleanQueryTitle(t *testing.T) {
	if got := foldSpotifyText("ROSÉ & Bruno Mars"); got != "rose & bruno mars" {
		t.Fatalf("foldSpotifyText Latin = %q", got)
	}
	if got := foldSpotifyText("ចម្ប៉ាបាត់ដំបង"); got != "ចម្ប៉ាបាត់ដំបង" {
		t.Fatalf("foldSpotifyText Khmer corrupted: %q", got)
	}
	if got := cleanSpotifyQueryTitle("Time To Rise (feat. Master Kong Nay) - Remastered 2024"); got != "Time To Rise" {
		t.Fatalf("cleanSpotifyQueryTitle = %q", got)
	}
	if got := cleanSpotifyQueryTitle("Blinding Lights (Remix)"); got != "Blinding Lights (Remix)" {
		t.Fatalf("cleanSpotifyQueryTitle should keep Remix: %q", got)
	}
}

func TestScoreYouTubeAudioMatch(t *testing.T) {
	sp := SpotifyTrack{Title: "Blinding Lights", Artist: "The Weeknd", DurationSec: 200}
	official := SearchResult{
		Title: "The Weeknd - Blinding Lights (Official Audio)", Uploader: "The Weeknd",
		DurationSec: 204, OfficialArtist: true,
	}
	cover := SearchResult{
		Title: "Blinding Lights (Acoustic Cover)", Uploader: "VeeCovers", DurationSec: 201,
	}
	slowed := SearchResult{
		Title: "Blinding Lights (Slowed + Reverb)", Uploader: "Random", DurationSec: 235,
	}
	wrongArtist := SearchResult{
		Title: "Blinding Lights", Uploader: "Someone Else", DurationSec: 200,
	}
	sOff := scoreYouTubeAudioMatch(official, sp)
	sCov := scoreYouTubeAudioMatch(cover, sp)
	sSlw := scoreYouTubeAudioMatch(slowed, sp)
	sWrg := scoreYouTubeAudioMatch(wrongArtist, sp)
	if sOff <= sCov || sOff <= sSlw || sOff <= sWrg {
		t.Fatalf("expected official (%d) > cover (%d), slowed (%d), wrongArtist (%d)", sOff, sCov, sSlw, sWrg)
	}
}

func TestParseSpotifyEmbedJSON(t *testing.T) {
	sample := `<html><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"state":{"data":{"entity":{"title":"Never Gonna Give You Up","artists":[{"name":"Rick Astley"}],"duration":213560}}}}}}</script></html>`
	ent, err := extractSpotifyEntityFromHTML(sample)
	if err != nil {
		t.Fatalf("extract error: %v", err)
	}
	tr := parseSpotifyTrackEntity(&SpotifyRef{Type: "track", ID: "4cOdK2wGLETKBW3PvgPWqT", CanonicalURL: "https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT"}, ent, "https://i.scdn.co/test.jpg")
	if tr.Title != "Never Gonna Give You Up" || tr.Artist != "Rick Astley" || tr.DurationSec != 213 {
		t.Fatalf("unexpected track: %+v", tr)
	}
}

func TestLiveSpotifyMatch(t *testing.T) {
	eng := &MediaEngine{
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
	cases := []struct {
		url      string
		wantWord string
		maxDiff  int64
	}{
		{"https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT", "never gonna give you up", 10},
		{"https://open.spotify.com/track/0VjIjW4GlUZAMYd2vXMi3b", "blinding lights", 10},
		{"https://open.spotify.com/track/6AI3ezQ4o3HUoP6Dhudph3", "not like us", 10},
		{"https://open.spotify.com/track/7qiZfU4dY1lWllzX7mPBI3", "shape of you", 10},
	}
	for _, tc := range cases {
		res, err := eng.MatchSpotifyTrack(tc.url, "")
		if err != nil {
			t.Fatalf("MatchSpotifyTrack(%s) failed: %v", tc.url, err)
		}
		diff := res.DurationSec - res.Track.DurationSec
		if diff < 0 {
			diff = -diff
		}
		t.Logf("Matched %q by %q (%ds) -> %q by %q (%ds, diff=%ds, score=%d, backups=%d) %s",
			res.Track.Title, res.Track.Artist, res.Track.DurationSec,
			res.MatchedTitle, res.Uploader, res.DurationSec, diff, res.Score, len(res.Candidates)-1, res.MatchedURL)
		if res.MatchedURL == "" || res.Score < 80 {
			t.Fatalf("low confidence match for %s: %+v", tc.url, res)
		}
		if res.Track.DurationSec > 0 && res.DurationSec > 0 && diff > tc.maxDiff {
			t.Fatalf("duration diff too high for %s: got %ds vs %ds (diff=%ds)", tc.url, res.DurationSec, res.Track.DurationSec, diff)
		}
		if !containsFold(res.MatchedTitle, tc.wantWord) {
			t.Fatalf("title mismatch for %s: got %q, want %q", tc.url, res.MatchedTitle, tc.wantWord)
		}
	}
	// Verify collection expansion
	col, err := eng.FetchSpotifyCollection("https://open.spotify.com/playlist/37i9dQZF1DXcBWIGoYBM5M")
	if err != nil || len(col.Tracks) == 0 {
		t.Fatalf("FetchSpotifyCollection failed: %v", err)
	}
	t.Logf("Expanded playlist %q -> %d tracks (first: %s - %s)", col.Title, len(col.Tracks), col.Tracks[0].Artist, col.Tracks[0].Title)
}

func containsFold(hay, needle string) bool {
	return len(needle) == 0 || (len(hay) > 0 && (foldContains(hay, needle)))
}

func foldContains(a, b string) bool {
	fa, fb := foldSpotifyText(a), foldSpotifyText(b)
	return len(fb) == 0 || fmt.Sprintf("%s", fa) != "" && (len(fa) >= len(fb) && stringIndex(fa, fb) >= 0)
}

func stringIndex(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
