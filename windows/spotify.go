package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	spotifyIDRe         = regexp.MustCompile(`^[A-Za-z0-9]{15,32}$`)
	spotifyNextDataRe   = regexp.MustCompile(`(?s)<script[^>]+id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	spotifyURIRe        = regexp.MustCompile(`(?i)^spotify:(track|album|playlist):([A-Za-z0-9]{15,32})$`)
	spotifyURIFindRe    = regexp.MustCompile(`(?i)spotify:(track|album|playlist):([A-Za-z0-9]{15,32})`)
	spotifyLocaleRe     = regexp.MustCompile(`(?i)^intl-[a-z]{2}(?:-[a-z]{2})?$`)
	httpURLFindRe       = regexp.MustCompile(`(?i)https?://[^\s<>'"\]]+`)
	spotifyOpenLinkInRe = regexp.MustCompile(`(?i)https?://open\.spotify\.com/(?:intl-[a-z]{2}(?:-[a-z]{2})?/)?(?:embed/)?(track|album|playlist)/([A-Za-z0-9]{15,32})`)
	metaRefreshRe       = regexp.MustCompile(`(?is)<meta[^>]+http-equiv=["']refresh["'][^>]+content=["'][^"']*url=([^"';\s>]+)`)
	ogMetaRe            = regexp.MustCompile(`(?is)<meta[^>]+(?:property|name)=["']([^"']+)["'][^>]+content=["']([^"']*)["']`)
	ogMetaRevRe         = regexp.MustCompile(`(?is)<meta[^>]+content=["']([^"']*)["'][^>]+(?:property|name)=["']([^"']+)["']`)
	htmlTitleTagRe      = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	featClauseRe        = regexp.MustCompile(`(?i)\s*[\(\[](?:feat\.?|ft\.?|featuring|with)\s+[^\)\]]+[\)\]]`)
	remasterSuffixRe    = regexp.MustCompile(`(?i)\s*[-–—]\s*(?:\d{4}\s+)?(?:remaster(?:ed)?(?:\s+\d{4})?|radio\s+edit|single\s+version|album\s+version|explicit|clean|bonus\s+track|original\s+mix).*$`)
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

type SpotifyCandidate struct {
	URL            string `json:"url"`
	ID             string `json:"id"`
	Title          string `json:"title"`
	Uploader       string `json:"uploader"`
	DurationSec    int64  `json:"durationSec"`
	OfficialArtist bool   `json:"officialArtist,omitempty"`
	Score          int    `json:"score"`
}

type SpotifyMatchResult struct {
	Track        SpotifyTrack       `json:"track"`
	MatchedURL   string             `json:"matchedUrl"`
	MatchedID    string             `json:"matchedId"`
	MatchedTitle string             `json:"matchedTitle"`
	Uploader     string             `json:"uploader"`
	DurationSec  int64              `json:"durationSec"`
	Score        int                `json:"score"`
	Candidates   []SpotifyCandidate `json:"candidates,omitempty"`
}

type cachedSpotifyMatch struct {
	at  time.Time
	res *SpotifyMatchResult
}

var (
	spotifyMatchCacheMu sync.Mutex
	spotifyMatchCache   = make(map[string]cachedSpotifyMatch)
)

const spotifyMatchCacheTTL = 10 * time.Minute

func isSpotifyHostname(hostname string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostname), "."))
	switch h {
	case "spotify.com", "spotify.link", "spotify.app.link":
		return true
	}
	return strings.HasSuffix(h, ".spotify.com") ||
		strings.HasSuffix(h, ".spotify.link") ||
		strings.HasSuffix(h, ".spotify.app.link")
}

// extractFirstURL extracts the first HTTP(S) URL or spotify: URI from shared text/clipboard content.
func extractFirstURL(text string) string {
	s := strings.TrimSpace(text)
	if s == "" {
		return ""
	}
	if m := httpURLFindRe.FindString(s); m != "" {
		clean := strings.TrimRight(m, ".,;:!?)]}\"'")
		low := strings.ToLower(clean)
		if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
			return clean
		}
	}
	if m := spotifyURIFindRe.FindStringSubmatch(s); m != nil {
		return fmt.Sprintf("https://open.spotify.com/%s/%s", strings.ToLower(m[1]), m[2])
	}
	return ""
}

// normalizeSpotifyInput converts spotify:track:/album:/playlist: URIs (even inside share text) to canonical URLs.
func normalizeSpotifyInput(raw string) string {
	s := strings.TrimSpace(raw)
	if m := spotifyURIRe.FindStringSubmatch(s); m != nil {
		return fmt.Sprintf("https://open.spotify.com/%s/%s", strings.ToLower(m[1]), m[2])
	}
	if ext := extractFirstURL(s); ext != "" && isSpotifyHostURL(ext) {
		return ext
	}
	return s
}

func isSpotifyHostURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return isSpotifyHostname(u.Hostname())
}

func isSpotifyURL(raw string) bool {
	norm := normalizeSpotifyInput(raw)
	return isSpotifyHostURL(norm)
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
	s = strings.ReplaceAll(s, "\u200b", "")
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
	if strings.Contains(foldSpotifyText(t), foldSpotifyText(a)) {
		return t
	}
	return a + " - " + t
}

func cleanSpotifyQueryTitle(title string) string {
	t := cleanSpotifySpace(title)
	t = featClauseRe.ReplaceAllString(t, " ")
	t = remasterSuffixRe.ReplaceAllString(t, "")
	t = cleanSpotifySpace(t)
	if t == "" {
		return cleanSpotifySpace(title)
	}
	return t
}

func extractSpotifyRefFromHTMLBody(body string) *SpotifyRef {
	if m := spotifyOpenLinkInRe.FindStringSubmatch(body); m != nil {
		kind := strings.ToLower(m[1])
		id := m[2]
		return &SpotifyRef{
			Type:         kind,
			ID:           id,
			CanonicalURL: fmt.Sprintf("https://open.spotify.com/%s/%s", kind, id),
		}
	}
	if m := metaRefreshRe.FindStringSubmatch(body); m != nil {
		target := html.UnescapeString(strings.TrimSpace(m[1]))
		if ref := parseSpotifyRef(target); ref != nil {
			return ref
		}
	}
	for _, prop := range parseMetaTags(body) {
		if ref := parseSpotifyRef(prop); ref != nil {
			return ref
		}
	}
	return nil
}

func parseMetaTags(body string) map[string]string {
	out := make(map[string]string)
	for _, m := range ogMetaRe.FindAllStringSubmatch(body, -1) {
		k := strings.ToLower(strings.TrimSpace(m[1]))
		v := cleanSpotifySpace(html.UnescapeString(m[2]))
		if k != "" && v != "" {
			if _, exists := out[k]; !exists {
				out[k] = v
			}
		}
	}
	for _, m := range ogMetaRevRe.FindAllStringSubmatch(body, -1) {
		k := strings.ToLower(strings.TrimSpace(m[2]))
		v := cleanSpotifySpace(html.UnescapeString(m[1]))
		if k != "" && v != "" {
			if _, exists := out[k]; !exists {
				out[k] = v
			}
		}
	}
	return out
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

	// Follow redirects (both HTTP 3xx and HTML meta/JS landing pages) strictly on Spotify hosts.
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
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		resp, err := client.Do(req)
		if err != nil {
			break
		}
		loc := resp.Header.Get("Location")
		code := resp.StatusCode
		var body []byte
		if code >= 200 && code < 300 {
			body, _ = io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		}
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
		if len(body) > 0 {
			if ref := extractSpotifyRefFromHTMLBody(string(body)); ref != nil {
				return ref, nil
			}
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

func (e *MediaEngine) fetchSpotifyOpenGraph(ref *SpotifyRef) *SpotifyTrack {
	req, err := http.NewRequest("GET", ref.CanonicalURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := e.httpClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024))
	if err != nil || len(body) == 0 {
		return nil
	}
	s := string(body)
	meta := parseMetaTags(s)

	title := meta["og:title"]
	if title == "" {
		if m := htmlTitleTagRe.FindStringSubmatch(s); m != nil {
			title = cleanSpotifySpace(html.UnescapeString(m[1]))
			title = strings.TrimSuffix(title, "| Spotify")
			if idx := strings.Index(title, " - song and lyrics by "); idx > 0 {
				title = strings.TrimSpace(title[:idx])
			} else if idx := strings.Index(title, " - song by "); idx > 0 {
				title = strings.TrimSpace(title[:idx])
			}
		}
	}
	if title == "" || strings.EqualFold(title, "Spotify") {
		return nil
	}

	artist := meta["music:musician_description"]
	if artist == "" {
		desc := meta["og:description"]
		// Typical Spotify og:description: "Artist · Album · Song · 2020" or "Listen to X on Spotify. Artist · Song · 2020."
		if idx := strings.Index(desc, ". "); idx > 0 && strings.HasPrefix(strings.ToLower(desc), "listen to ") {
			desc = desc[idx+2:]
		}
		if parts := strings.Split(desc, "·"); len(parts) >= 2 {
			artist = cleanSpotifySpace(parts[0])
		}
	}
	var durSec int64
	if rawDur := meta["music:duration"]; rawDur != "" {
		if n, err := strconv.ParseInt(rawDur, 10, 64); err == nil && n > 0 {
			durSec = n
		}
	}
	thumb := meta["og:image"]
	return &SpotifyTrack{
		ID:           ref.ID,
		Title:        title,
		Artist:       artist,
		DurationSec:  durSec,
		ThumbnailURL: thumb,
		CanonicalURL: ref.CanonicalURL,
	}
}

func extractSpotifyEntityFromHTML(htmlBody string) (map[string]any, error) {
	m := spotifyNextDataRe.FindStringSubmatch(htmlBody)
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
		if og := e.fetchSpotifyOpenGraph(ref); og != nil {
			if og.ThumbnailURL == "" {
				og.ThumbnailURL = oeThumb
			}
			if og.Title == "" {
				og.Title = oeTitle
			}
			if og.Title != "" {
				return og, nil
			}
		}
		if oeTitle != "" {
			return &SpotifyTrack{
				ID:           ref.ID,
				Title:        oeTitle,
				ThumbnailURL: oeThumb,
				CanonicalURL: ref.CanonicalURL,
			}, nil
		}
		return nil, fmt.Errorf("could not load Spotify track info: %w", err)
	}
	tr := parseSpotifyTrackEntity(ref, ent, oeThumb)
	if tr.Title == "" || tr.Artist == "" || tr.DurationSec == 0 {
		if og := e.fetchSpotifyOpenGraph(ref); og != nil {
			if tr.Title == "" {
				tr.Title = og.Title
			}
			if tr.Artist == "" {
				tr.Artist = og.Artist
			}
			if tr.DurationSec == 0 {
				tr.DurationSec = og.DurationSec
			}
			if tr.ThumbnailURL == "" {
				tr.ThumbnailURL = og.ThumbnailURL
			}
		}
	}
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

var latinFoldMap = map[rune]rune{
	'à': 'a', 'á': 'a', 'â': 'a', 'ã': 'a', 'ä': 'a', 'å': 'a', 'ā': 'a', 'ă': 'a', 'ą': 'a',
	'ç': 'c', 'ć': 'c', 'č': 'c',
	'ď': 'd', 'đ': 'd',
	'è': 'e', 'é': 'e', 'ê': 'e', 'ë': 'e', 'ē': 'e', 'ė': 'e', 'ę': 'e', 'ě': 'e',
	'ğ': 'g', 'ģ': 'g',
	'ì': 'i', 'í': 'i', 'î': 'i', 'ï': 'i', 'ī': 'i', 'į': 'i',
	'ķ': 'k',
	'ĺ': 'l', 'ļ': 'l', 'ľ': 'l', 'ł': 'l',
	'ñ': 'n', 'ń': 'n', 'ņ': 'n', 'ň': 'n',
	'ò': 'o', 'ó': 'o', 'ô': 'o', 'õ': 'o', 'ö': 'o', 'ø': 'o', 'ō': 'o', 'ő': 'o',
	'ŕ': 'r', 'ř': 'r',
	'ś': 's', 'ş': 's', 'š': 's', 'ș': 's',
	'ť': 't', 'ț': 't',
	'ù': 'u', 'ú': 'u', 'û': 'u', 'ü': 'u', 'ū': 'u', 'ů': 'u', 'ű': 'u', 'ų': 'u',
	'ý': 'y', 'ÿ': 'y',
	'ź': 'z', 'ż': 'z', 'ž': 'z',
}

// foldSpotifyText lowercases and folds common Latin diacritics (ROSÉ -> rose)
// while preserving non-Latin scripts and combining marks (Khmer, Japanese, Korean, Thai, etc.).
func foldSpotifyText(s string) string {
	low := strings.ToLower(cleanSpotifySpace(s))
	var b strings.Builder
	b.Grow(len(low))
	for _, r := range low {
		if rep, ok := latinFoldMap[r]; ok {
			b.WriteRune(rep)
			continue
		}
		if unicode.Is(unicode.Mn, r) && r < 0x0370 {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// splitUnicodeTokens keeps Unicode letters, combining marks, and digits so Khmer/CJK/Thai/Latin all match.
func splitUnicodeTokens(s string) []string {
	folded := foldSpotifyText(s)
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		tok := cur.String()
		runes := []rune(tok)
		if len(runes) > 1 || (len(runes) == 1 && runes[0] > 127) {
			out = append(out, tok)
		}
		cur.Reset()
	}
	for _, r := range folded {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func scoreYouTubeAudioMatch(cand SearchResult, sp SpotifyTrack) int {
	candTitle := foldSpotifyText(cand.Title)
	candUp := foldSpotifyText(cand.Uploader)
	candTitleNoSp := strings.ReplaceAll(candTitle, " ", "")
	candUpNoSp := strings.ReplaceAll(candUp, " ", "")
	spTitle := foldSpotifyText(sp.Title)
	spTitleClean := foldSpotifyText(cleanSpotifyQueryTitle(sp.Title))
	spArtist := foldSpotifyText(sp.Artist)

	score := 0

	// 1. Title token overlap (Unicode-aware, checks cleaned title so "(feat. X)" doesn't hurt official uploads)
	titleTokens := splitUnicodeTokens(spTitleClean)
	if len(titleTokens) == 0 {
		titleTokens = splitUnicodeTokens(spTitle)
	}
	if len(titleTokens) > 0 {
		matched := 0
		for _, tok := range titleTokens {
			if strings.Contains(candTitle, tok) || (len([]rune(tok)) >= 3 && strings.Contains(candTitleNoSp, tok)) {
				matched++
			}
		}
		score += (matched * 50) / len(titleTokens)
		if matched == 0 && len(titleTokens) >= 2 {
			score -= 45
		}
	}

	// 2. Artist matching (supports collaborations like "ROSÉ, Bruno Mars" and spacing variants like "Sinn Si Samouth")
	rawArtists := strings.Split(spArtist, ",")
	var artists []string
	for _, a := range rawArtists {
		if t := strings.TrimSpace(a); t != "" {
			artists = append(artists, t)
		}
	}
	primary := ""
	if len(artists) > 0 {
		primary = artists[0]
	}
	anyArtistMatched := false
	for _, ar := range artists {
		arNoSp := strings.ReplaceAll(ar, " ", "")
		inTitle := strings.Contains(candTitle, ar) || (len([]rune(arNoSp)) >= 4 && strings.Contains(candTitleNoSp, arNoSp))
		inUp := strings.Contains(candUp, ar) || (len([]rune(arNoSp)) >= 4 && strings.Contains(candUpNoSp, arNoSp))
		if inTitle {
			if ar == primary {
				score += 22
			} else {
				score += 10
			}
			anyArtistMatched = true
		}
		if inUp {
			if ar == primary {
				score += 28
			} else {
				score += 14
			}
			anyArtistMatched = true
		}
	}
	if len(artists) > 0 && !anyArtistMatched {
		score -= 50
	}

	// 3. Official artist / Topic / VEVO authenticity
	switch {
	case cand.OfficialArtist:
		score += 30
	case strings.Contains(candUp, " - topic"):
		score += 28
	case strings.Contains(candUp, "vevo"):
		score += 22
	case cand.Verified:
		score += 6
	}

	// 4. Studio audio preference (audio/visualizer/lyric tend to match studio duration better than skit-heavy MVs)
	switch {
	case strings.Contains(candTitle, "official audio"):
		score += 20
	case strings.Contains(candTitle, "visualizer"):
		score += 12
	case strings.Contains(candTitle, "official lyric") || strings.Contains(candTitle, "lyric video"):
		score += 10
	case strings.Contains(candTitle, "audio") || strings.Contains(candTitle, "lyrics"):
		score += 8
	case strings.Contains(candTitle, "official music video") || strings.Contains(candTitle, "official video"):
		score += 4
	}

	// 5. Strict duration closeness (strongest guarantee it's the exact same recording!)
	if sp.DurationSec > 0 && cand.DurationSec > 0 {
		diff := cand.DurationSec - sp.DurationSec
		if diff < 0 {
			diff = -diff
		}
		switch {
		case diff <= 3:
			score += 48
		case diff <= 7:
			score += 38
		case diff <= 15:
			score += 20
		case diff <= 25:
			score += 5
		case diff > 60:
			score -= 55
		case diff > 35:
			score -= 35
		default:
			score -= 15
		}
	}

	// 6. Penalize covers, karaoke, slowed, nightcore, live, remixes, reactions, loops (title + channel for key words!)
	penalties := []struct {
		word      string
		pen       int
		checkChan bool
	}{
		{"cover", 55, true},
		{"karaoke", 65, true},
		{"instrumental", 45, false},
		{"nightcore", 60, true},
		{"slowed", 55, false},
		{"reverb", 40, false},
		{"sped up", 55, false},
		{"8d", 45, false},
		{"remix", 45, false},
		{"live", 35, false},
		{"reaction", 65, true},
		{"tutorial", 65, true},
		{"piano", 35, false},
		{"acoustic", 30, false},
		{"1 hour", 70, false},
		{"10 hours", 70, false},
		{"loop", 50, false},
		{"shorts", 50, false},
		{"parody", 60, true},
		{"mashup", 55, false},
		{"english version", 40, false},
		{"ringtone", 60, false},
		{"teaser", 55, false},
		{"trailer", 55, false},
		{"concert", 40, false},
		{"fancam", 55, false},
	}
	for _, p := range penalties {
		inTitle := strings.Contains(candTitle, p.word)
		inChan := p.checkChan && strings.Contains(candUp, p.word)
		if (inTitle || inChan) && !strings.Contains(spTitle, p.word) {
			score -= p.pen
		}
	}
	return score
}

func (e *MediaEngine) MatchSpotifyTrack(rawURL, hintTitle string) (*SpotifyMatchResult, error) {
	norm := normalizeSpotifyInput(rawURL)
	cacheKey := norm
	if ref := parseSpotifyRef(norm); ref != nil {
		cacheKey = ref.CanonicalURL
	}
	spotifyMatchCacheMu.Lock()
	if c, ok := spotifyMatchCache[cacheKey]; ok && time.Since(c.at) < spotifyMatchCacheTTL && c.res != nil {
		spotifyMatchCacheMu.Unlock()
		return c.res, nil
	}
	spotifyMatchCacheMu.Unlock()

	var tr *SpotifyTrack
	if ref, err := e.resolveSpotifyRef(norm); err == nil && ref.Type == "track" {
		if fetched, ferr := e.FetchSpotifyTrack(ref.CanonicalURL); ferr == nil {
			tr = fetched
		}
	}
	if tr == nil {
		hint := cleanSpotifySpace(hintTitle)
		if hint == "" || strings.HasPrefix(strings.ToLower(hint), "http") || strings.HasPrefix(strings.ToLower(hint), "spotify:") {
			return nil, errors.New("could not load Spotify track details — check the link and internet")
		}
		tr = &SpotifyTrack{Title: hint, CanonicalURL: norm}
		if idx := strings.Index(hint, " - "); idx > 0 {
			tr.Artist = strings.TrimSpace(hint[:idx])
			tr.Title = strings.TrimSpace(hint[idx+3:])
		}
	}

	cleanTitle := cleanSpotifyQueryTitle(tr.Title)
	primaryArtist := ""
	if tr.Artist != "" {
		primaryArtist = strings.TrimSpace(strings.Split(tr.Artist, ",")[0])
	}
	baseQuery := cleanTitle
	if primaryArtist != "" && !strings.Contains(foldSpotifyText(cleanTitle), foldSpotifyText(primaryArtist)) {
		baseQuery = primaryArtist + " " + cleanTitle
	}

	seen := make(map[string]SearchResult)
	addAll := func(items []SearchResult) {
		for _, it := range items {
			if it.ID == "" {
				continue
			}
			if _, exists := seen[it.ID]; !exists {
				seen[it.ID] = it
			}
		}
	}

	// Run 2 complementary raw searches (no title-dedupe!) so studio audio, Topic/Official Artist Channel,
	// and lyric uploads are all compared head-to-head against the MV.
	if res, err := e.searchRaw(baseQuery, 12); err == nil {
		addAll(res)
	}
	if res, err := e.searchRaw(baseQuery+" official audio", 12); err == nil {
		addAll(res)
	}

	scoreAll := func() []SpotifyCandidate {
		cands := make([]SpotifyCandidate, 0, len(seen))
		for _, r := range seen {
			sc := scoreYouTubeAudioMatch(r, *tr)
			cands = append(cands, SpotifyCandidate{
				URL:            r.URL,
				ID:             r.ID,
				Title:          r.Title,
				Uploader:       r.Uploader,
				DurationSec:    r.DurationSec,
				OfficialArtist: r.OfficialArtist,
				Score:          sc,
			})
		}
		sort.SliceStable(cands, func(i, j int) bool {
			return cands[i].Score > cands[j].Score
		})
		return cands
	}

	ranked := scoreAll()
	if len(ranked) == 0 || ranked[0].Score < 85 {
		altQuery := strings.TrimSpace(tr.Title + " " + strings.ReplaceAll(tr.Artist, ",", " "))
		if altQuery != "" && !strings.EqualFold(altQuery, baseQuery) {
			if res, err := e.searchRaw(altQuery, 12); err == nil {
				addAll(res)
				ranked = scoreAll()
			}
		}
	}
	if len(ranked) == 0 {
		return nil, errors.New("could not find a matching YouTube song for this Spotify track")
	}

	best := ranked[0]
	// Collect up to 4 verified backup candidates so download falls back automatically if #1 is blocked/removed.
	var verified []SpotifyCandidate
	minBackupScore := best.Score - 45
	if minBackupScore < 45 {
		minBackupScore = 45
	}
	if minBackupScore > 90 {
		minBackupScore = 90
	}
	for _, c := range ranked {
		if len(verified) == 0 {
			verified = append(verified, c)
			continue
		}
		if len(verified) >= 4 {
			break
		}
		if c.Score < minBackupScore {
			continue
		}
		if tr.DurationSec > 0 && c.DurationSec > 0 {
			diff := c.DurationSec - tr.DurationSec
			if diff < 0 {
				diff = -diff
			}
			maxDiff := int64(20)
			if c.OfficialArtist {
				maxDiff = 35
			}
			if diff > maxDiff {
				continue
			}
		}
		verified = append(verified, c)
	}

	res := &SpotifyMatchResult{
		Track:        *tr,
		MatchedURL:   best.URL,
		MatchedID:    best.ID,
		MatchedTitle: best.Title,
		Uploader:     best.Uploader,
		DurationSec:  best.DurationSec,
		Score:        best.Score,
		Candidates:   verified,
	}
	spotifyMatchCacheMu.Lock()
	spotifyMatchCache[cacheKey] = cachedSpotifyMatch{at: time.Now(), res: res}
	spotifyMatchCacheMu.Unlock()
	return res, nil
}
