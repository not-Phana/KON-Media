package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	spotifyIDRe       = regexp.MustCompile(`^[A-Za-z0-9]{15,32}$`)
	spotifyNextDataRe = regexp.MustCompile(`(?s)<script[^>]+id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	spotifyURIRe      = regexp.MustCompile(`(?i)^spotify:(track|album|playlist):([A-Za-z0-9]{15,32})$`)
	spotifyLocaleRe   = regexp.MustCompile(`(?i)^intl-[a-z]{2}(?:-[a-z]{2})?$`)
)

type SpotifyRef struct {
	Type         string `json:"type"` // "track", "album", "playlist"
	ID           string `json:"id"`
	CanonicalURL string `json:"canonicalUrl"`
}

type SpotifyTrack struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Artist       string `json:"artist"`
	DurationSec  int64  `json:"durationSec"`
	ThumbnailURL string `json:"thumbnailUrl"`
	CanonicalURL string `json:"canonicalUrl"`
}

type SpotifyCollection struct {
	Type         string         `json:"type"`
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Artist       string         `json:"artist"`
	ThumbnailURL string         `json:"thumbnailUrl"`
	Tracks       []SpotifyTrack `json:"tracks"`
}

type SpotifyMatchResult struct {
	Track        SpotifyTrack `json:"track"`
	MatchedURL   string       `json:"matchedUrl"`
	MatchedID    string       `json:"matchedId"`
	MatchedTitle string       `json:"matchedTitle"`
	Uploader     string       `json:"uploader"`
	DurationSec  int64        `json:"durationSec"`
	Score        int          `json:"score"`
}

func isSpotifyHostname(hostname string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostname), "."))
	if h == "spotify.com" || h == "spotify.link" {
		return true
	}
	return strings.HasSuffix(h, ".spotify.com") || strings.HasSuffix(h, ".spotify.link")
}

// normalizeSpotifyInput converts spotify:track:/album:/playlist: URIs to canonical https://open.spotify.com URLs.
func normalizeSpotifyInput(raw string) string {
	s := strings.TrimSpace(raw)
	if m := spotifyURIRe.FindStringSubmatch(s); m != nil {
		return fmt.Sprintf("https://open.spotify.com/%s/%s", strings.ToLower(m[1]), m[2])
	}
	return s
}

func isSpotifyURL(raw string) bool {
	norm := normalizeSpotifyInput(raw)
	u, err := url.Parse(norm)
	if err != nil {
		return false
	}
	return isSpotifyHostname(u.Hostname())
}

func parseSpotifyRef(raw string) *SpotifyRef {
	norm := normalizeSpotifyInput(raw)
	u, err := url.Parse(norm)
	if err != nil || !isSpotifyHostname(u.Hostname()) {
		return nil
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	var clean []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if len(clean) == 0 && (spotifyLocaleRe.MatchString(p) || strings.EqualFold(p, "embed")) {
			continue
		}
		clean = append(clean, p)
	}
	if len(clean) >= 2 {
		kind := strings.ToLower(clean[0])
		id := clean[1]
		if (kind == "track" || kind == "album" || kind == "playlist") && spotifyIDRe.MatchString(id) {
			return &SpotifyRef{
				Type:         kind,
				ID:           id,
				CanonicalURL: fmt.Sprintf("https://open.spotify.com/%s/%s", kind, id),
			}
		}
	}
	return nil
}

func isSpotifyCollectionURL(raw string) bool {
	if ref := parseSpotifyRef(raw); ref != nil {
		return ref.Type == "album" || ref.Type == "playlist"
	}
	return false
}

func isSpotifyTrackURL(raw string) bool {
	if ref := parseSpotifyRef(raw); ref != nil {
		return ref.Type == "track"
	}
	return false
}

func cleanSpotifySpace(s string) string {
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.Join(strings.Fields(s), " ")
}

func formatSpotifyDisplayTitle(artist, title string) string {
	a := cleanSpotifySpace(artist)
	t := cleanSpotifySpace(title)
	if t == "" {
		return a
	}
	if a == "" {
		return t
	}
	if strings.Contains(strings.ToLower(t), strings.ToLower(a)) {
		return t
	}
	return a + " - " + t
}

func (e *MediaEngine) resolveSpotifyRef(raw string) (*SpotifyRef, error) {
	norm := normalizeSpotifyInput(raw)
	if ref := parseSpotifyRef(norm); ref != nil {
		return ref, nil
	}
	u, err := validatePublicHTTPURL(norm)
	if err != nil {
		return nil, err
	}
	if !isSpotifyHostname(u.Hostname()) {
		return nil, errors.New("not a Spotify URL")
	}

	// Follow redirects for spotify.link / share URLs (staying strictly on Spotify hosts).
	cur := u.String()
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	for i := 0; i < 6; i++ {
		req, err := http.NewRequest("GET", cur, nil)
		if err != nil {
			break
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		resp, err := client.Do(req)
		if err != nil {
			break
		}
		loc := resp.Header.Get("Location")
		code := resp.StatusCode
		_ = resp.Body.Close()
		if code >= 300 && code < 400 && loc != "" {
			nextURL, err := u.Parse(loc)
			if err != nil {
				break
			}
			cur = nextURL.String()
			if ref := parseSpotifyRef(cur); ref != nil {
				return ref, nil
			}
			if !isSpotifyHostname(nextURL.Hostname()) {
				break
			}
			u = nextURL
			continue
		}
		break
	}
	return nil, errors.New("could not recognize this Spotify link (try a track, album, or playlist URL)")
}

func (e *MediaEngine) fetchSpotifyOEmbed(canonicalURL string) (title, thumb string) {
	oe := "https://open.spotify.com/oembed?url=" + url.QueryEscape(canonicalURL)
	req, err := http.NewRequest("GET", oe, nil)
	if err != nil {
		return "", ""
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	resp, err := e.httpClient.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", ""
	}
	var payload struct {
		Title        string `json:"title"`
		ThumbnailURL string `json:"thumbnail_url"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&payload) != nil {
		return "", ""
	}
	return cleanSpotifySpace(payload.Title), strings.TrimSpace(payload.ThumbnailURL)
}

func extractSpotifyEntityFromHTML(html string) (map[string]any, error) {
	m := spotifyNextDataRe.FindStringSubmatch(html)
	if m == nil {
		return nil, errors.New("Spotify embed metadata missing")
	}
	var root struct {
		Props struct {
			PageProps struct {
				State struct {
					Data struct {
						Entity map[string]any `json:"entity"`
					} `json:"data"`
				} `json:"state"`
			} `json:"pageProps"`
		} `json:"props"`
	}
	if err := json.Unmarshal([]byte(m[1]), &root); err != nil {
		return nil, err
	}
	if len(root.Props.PageProps.State.Data.Entity) == 0 {
		return nil, errors.New("Spotify entity empty")
	}
	return root.Props.PageProps.State.Data.Entity, nil
}

func (e *MediaEngine) fetchSpotifyEntity(ref *SpotifyRef) (map[string]any, error) {
	embedURL := fmt.Sprintf("https://open.spotify.com/embed/%s/%s", ref.Type, ref.ID)
	req, err := http.NewRequest("GET", embedURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := e.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Spotify returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	return extractSpotifyEntityFromHTML(string(body))
}

func parseSpotifyTrackEntity(ref *SpotifyRef, ent map[string]any, thumb string) SpotifyTrack {
	title, _ := ent["title"].(string)
	if title == "" {
		title, _ = ent["name"].(string)
	}
	title = cleanSpotifySpace(title)

	var artistNames []string
	if arr, ok := ent["artists"].([]any); ok {
		for _, item := range arr {
			if am, ok := item.(map[string]any); ok {
				if n, ok := am["name"].(string); ok && strings.TrimSpace(n) != "" {
					artistNames = append(artistNames, cleanSpotifySpace(n))
				}
			}
		}
	}
	artist := strings.Join(artistNames, ", ")
	if artist == "" {
		if sub, ok := ent["subtitle"].(string); ok {
			artist = cleanSpotifySpace(sub)
		}
	}
	var durSec int64
	if dms, ok := ent["duration"].(float64); ok && dms > 0 {
		durSec = int64(dms / 1000.0)
	}
	return SpotifyTrack{
		ID:           ref.ID,
		Title:        title,
		Artist:       artist,
		DurationSec:  durSec,
		ThumbnailURL: thumb,
		CanonicalURL: ref.CanonicalURL,
	}
}

func parseSpotifyCollectionEntity(ref *SpotifyRef, ent map[string]any, thumb string) SpotifyCollection {
	name, _ := ent["title"].(string)
	if name == "" {
		name, _ = ent["name"].(string)
	}
	colArtist, _ := ent["subtitle"].(string)
	col := SpotifyCollection{
		Type:         ref.Type,
		ID:           ref.ID,
		Title:        cleanSpotifySpace(name),
		Artist:       cleanSpotifySpace(colArtist),
		ThumbnailURL: thumb,
	}
	if list, ok := ent["trackList"].([]any); ok {
		for _, rawItem := range list {
			item, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			tTitle, _ := item["title"].(string)
			tTitle = cleanSpotifySpace(tTitle)
			if tTitle == "" {
				continue
			}
			tArtist, _ := item["subtitle"].(string)
			tArtist = cleanSpotifySpace(tArtist)
			if tArtist == "" && ref.Type == "album" {
				tArtist = col.Artist
			}
			uri, _ := item["uri"].(string)
			tID := ""
			if parts := strings.Split(uri, ":"); len(parts) == 3 && strings.EqualFold(parts[1], "track") {
				tID = parts[2]
			}
			canon := ""
			if spotifyIDRe.MatchString(tID) {
				canon = "https://open.spotify.com/track/" + tID
			}
			var durSec int64
			if dms, ok := item["duration"].(float64); ok && dms > 0 {
				durSec = int64(dms / 1000.0)
			}
			col.Tracks = append(col.Tracks, SpotifyTrack{
				ID:           tID,
				Title:        tTitle,
				Artist:       tArtist,
				DurationSec:  durSec,
				ThumbnailURL: thumb,
				CanonicalURL: canon,
			})
			if len(col.Tracks) >= 100 {
				break
			}
		}
	}
	return col
}

func (e *MediaEngine) FetchSpotifyTrack(rawURL string) (*SpotifyTrack, error) {
	ref, err := e.resolveSpotifyRef(rawURL)
	if err != nil {
		return nil, err
	}
	if ref.Type != "track" {
		return nil, errors.New("this Spotify link is an album or playlist — open Batch / Playlist to download all tracks")
	}
	oeTitle, oeThumb := e.fetchSpotifyOEmbed(ref.CanonicalURL)
	ent, err := e.fetchSpotifyEntity(ref)
	if err != nil {
		if oeTitle == "" {
			return nil, fmt.Errorf("could not load Spotify track info: %w", err)
		}
		return &SpotifyTrack{
			ID:           ref.ID,
			Title:        oeTitle,
			ThumbnailURL: oeThumb,
			CanonicalURL: ref.CanonicalURL,
		}, nil
	}
	tr := parseSpotifyTrackEntity(ref, ent, oeThumb)
	if tr.Title == "" {
		tr.Title = oeTitle
	}
	if tr.Title == "" {
		return nil, errors.New("could not read Spotify track title")
	}
	return &tr, nil
}

func (e *MediaEngine) FetchSpotifyCollection(rawURL string) (*SpotifyCollection, error) {
	ref, err := e.resolveSpotifyRef(rawURL)
	if err != nil {
		return nil, err
	}
	if ref.Type != "album" && ref.Type != "playlist" {
		return nil, errors.New("not a Spotify album or playlist")
	}
	oeTitle, oeThumb := e.fetchSpotifyOEmbed(ref.CanonicalURL)
	ent, err := e.fetchSpotifyEntity(ref)
	if err != nil {
		return nil, fmt.Errorf("could not load Spotify %s: %w", ref.Type, err)
	}
	col := parseSpotifyCollectionEntity(ref, ent, oeThumb)
	if col.Title == "" {
		col.Title = oeTitle
	}
	if len(col.Tracks) == 0 {
		return nil, fmt.Errorf("no tracks found in this Spotify %s", ref.Type)
	}
	return &col, nil
}

func (e *MediaEngine) ExpandSpotifyBatch(rawURL string) ([]BatchEntry, string, error) {
	col, err := e.FetchSpotifyCollection(rawURL)
	if err != nil {
		return nil, "", err
	}
	entries := make([]BatchEntry, 0, len(col.Tracks))
	for _, tr := range col.Tracks {
		if tr.CanonicalURL == "" {
			continue
		}
		entries = append(entries, BatchEntry{
			URL:         tr.CanonicalURL,
			Title:       formatSpotifyDisplayTitle(tr.Artist, tr.Title),
			DurationSec: tr.DurationSec,
			Thumbnail:   tr.ThumbnailURL,
		})
	}
	if len(entries) == 0 {
		return nil, "", errors.New("could not extract track links from Spotify")
	}
	return entries, col.Title, nil
}

func splitAlphaNumTokens(s string) []string {
	low := strings.ToLower(s)
	var out []string
	var cur strings.Builder
	for _, r := range low {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			tok := cur.String()
			if len(tok) > 1 {
				out = append(out, tok)
			}
			cur.Reset()
		}
	}
	if cur.Len() > 1 {
		out = append(out, cur.String())
	}
	return out
}

func scoreYouTubeAudioMatch(cand SearchResult, sp SpotifyTrack) int {
	candTitle := strings.ToLower(cand.Title)
	candUp := strings.ToLower(cand.Uploader)
	spTitle := strings.ToLower(sp.Title)
	spArtist := strings.ToLower(sp.Artist)

	score := 0

	// Title token overlap
	titleTokens := splitAlphaNumTokens(spTitle)
	if len(titleTokens) > 0 {
		matched := 0
		for _, tok := range titleTokens {
			if strings.Contains(candTitle, tok) {
				matched++
			}
		}
		score += (matched * 45) / len(titleTokens)
	}

	// Artist match (use primary artist before comma)
	primaryArtist := strings.TrimSpace(strings.Split(spArtist, ",")[0])
	if primaryArtist != "" {
		if strings.Contains(candTitle, primaryArtist) {
			score += 20
		}
		if strings.Contains(candUp, primaryArtist) {
			score += 25
		}
	}

	// Official audio / Topic channel preference
	if strings.Contains(candUp, " - topic") {
		score += 22
	}
	if strings.Contains(candUp, "vevo") {
		score += 18
	}
	if strings.Contains(candTitle, "official audio") {
		score += 18
	} else if strings.Contains(candTitle, "audio") || strings.Contains(candTitle, "lyrics") {
		score += 8
	}
	if strings.Contains(candTitle, "official video") || strings.Contains(candTitle, "official music video") {
		score += 5
	}

	// Duration closeness (huge signal for matching the exact studio track!)
	if sp.DurationSec > 0 && cand.DurationSec > 0 {
		diff := cand.DurationSec - sp.DurationSec
		if diff < 0 {
			diff = -diff
		}
		switch {
		case diff <= 5:
			score += 35
		case diff <= 15:
			score += 22
		case diff <= 30:
			score += 10
		case diff > 90:
			score -= 35
		case diff > 60:
			score -= 20
		}
	}

	// Penalize covers, karaoke, slowed, nightcore, live, reaction, loops unless Spotify title contains them
	penalties := []struct {
		word string
		pen  int
	}{
		{"cover", 45},
		{"karaoke", 55},
		{"instrumental", 40},
		{"nightcore", 50},
		{"slowed", 45},
		{"reverb", 35},
		{"sped up", 45},
		{"8d", 40},
		{"remix", 35},
		{"live", 25},
		{"reaction", 55},
		{"tutorial", 55},
		{"piano", 30},
		{"acoustic", 25},
		{"1 hour", 60},
		{"10 hours", 60},
		{"loop", 45},
		{"shorts", 40},
	}
	for _, p := range penalties {
		if strings.Contains(candTitle, p.word) && !strings.Contains(spTitle, p.word) {
			score -= p.pen
		}
	}
	return score
}

func (e *MediaEngine) MatchSpotifyTrack(rawURL, hintTitle string) (*SpotifyMatchResult, error) {
	var tr *SpotifyTrack
	if ref, err := e.resolveSpotifyRef(rawURL); err == nil && ref.Type == "track" {
		if fetched, ferr := e.FetchSpotifyTrack(ref.CanonicalURL); ferr == nil {
			tr = fetched
		}
	}
	if tr == nil {
		hint := cleanSpotifySpace(hintTitle)
		if hint == "" || strings.HasPrefix(strings.ToLower(hint), "http") {
			return nil, errors.New("could not load Spotify track details")
		}
		tr = &SpotifyTrack{Title: hint, CanonicalURL: normalizeSpotifyInput(rawURL)}
	}

	query := tr.Title
	if tr.Artist != "" {
		primaryArtist := strings.TrimSpace(strings.Split(tr.Artist, ",")[0])
		if !strings.Contains(strings.ToLower(tr.Title), strings.ToLower(primaryArtist)) {
			query = primaryArtist + " " + tr.Title
		}
	}
	searchQuery := query + " official audio"

	candidates, err := e.Search(searchQuery, 8)
	if err != nil || len(candidates) == 0 {
		// Retry without "official audio" suffix
		candidates, err = e.Search(query, 8)
		if err != nil || len(candidates) == 0 {
			return nil, errors.New("could not find a matching YouTube audio stream for this Spotify song")
		}
	}

	best := candidates[0]
	bestScore := scoreYouTubeAudioMatch(best, *tr)
	for _, cand := range candidates[1:] {
		sc := scoreYouTubeAudioMatch(cand, *tr)
		if sc > bestScore {
			best = cand
			bestScore = sc
		}
	}

	return &SpotifyMatchResult{
		Track:        *tr,
		MatchedURL:   best.URL,
		MatchedID:    best.ID,
		MatchedTitle: best.Title,
		Uploader:     best.Uploader,
		DurationSec:  best.DurationSec,
		Score:        bestScore,
	}, nil
}
