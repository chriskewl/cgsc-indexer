package main

import (
	"encoding/json"
	"math/rand"
	"strconv"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// MusicBrainz asks for at most one request a second and a User-Agent
// that names the application and a way to reach its author.
var mbBase = "https://musicbrainz.org/ws/2"

const userAgent = "cgsc-indexer/" + Version + " ( https://chriskewl.com )"

type MB struct {
	mu       sync.Mutex
	last     time.Time
	gap      time.Duration // time between requests: grows after a 503, eases back after successes
	cacheMu  sync.Mutex
	cache    map[string]string
	path     string
	dirty    int
	client   *http.Client
	Offline  bool
}

func newMB(cachePath string) *MB {
	if v := os.Getenv("CGSCIDX_MB_URL"); v != "" {
		mbBase = v
	}
	m := &MB{cache: map[string]string{}, path: cachePath, client: &http.Client{Timeout: 30 * time.Second}}
	if d, err := os.ReadFile(cachePath); err == nil {
		json.Unmarshal(d, &m.cache)
	}
	return m
}

func (m *MB) save() {
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	if m.dirty == 0 {
		return
	}
	d, _ := json.Marshal(m.cache)
	os.MkdirAll(filepath.Dir(m.path), 0755)
	if os.WriteFile(m.path+".tmp", d, 0644) == nil {
		os.Rename(m.path+".tmp", m.path)
	}
	m.dirty = 0
}

// get fetches a MusicBrainz URL, from the cache when it was asked before.
func (m *MB) get(path string, q url.Values) ([]byte, error) {
	u := mbBase + path
	if q == nil {
		q = url.Values{}
	}
	q.Set("fmt", "json")
	u += "?" + q.Encode()
	m.cacheMu.Lock()
	if v, ok := m.cache[u]; ok {
		m.cacheMu.Unlock()
		return []byte(v), nil
	}
	m.cacheMu.Unlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	// MusicBrainz allows about one request a second per IP, averaged, and
	// declines everything while you're over. Stay well under it, at random
	// intervals as MusicBrainz asks, and back off after a 503.
	if m.gap < minGap {
		m.gap = minGap
	}
	if wait := m.gap + time.Duration(rand.Int63n(int64(300*time.Millisecond))) - time.Since(m.last); wait > 0 {
		time.Sleep(wait)
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := m.client.Do(req)
	m.last = time.Now()
	if err != nil {
		m.slower()
		return nil, &unavailableError{msg: "MusicBrainz can't be reached (" + shortNetErr(err) + ")"}
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	switch {
	case resp.StatusCode == 503 || resp.StatusCode == 429 || resp.StatusCode == 502 || resp.StatusCode == 504:
		m.slower()
		ue := &unavailableError{msg: fmt.Sprintf("MusicBrainz is busy (%d)", resp.StatusCode)}
		if ra, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && ra > 0 {
			ue.retryAfter = time.Duration(ra) * time.Second
		}
		return nil, ue
	case resp.StatusCode == 404:
		return nil, fmt.Errorf("not found")
	case resp.StatusCode != 200:
		return nil, fmt.Errorf("MusicBrainz answered %d", resp.StatusCode)
	}
	if m.gap > minGap { // answering again: ease back toward the normal pace
		m.gap = max(minGap, m.gap*9/10)
	}
	m.cacheMu.Lock()
	m.cache[u] = string(body)
	m.dirty++
	m.cacheMu.Unlock()
	if m.dirty >= 25 {
		go m.save()
	}
	return body, nil
}

const (
	minGap = 1500 * time.Millisecond // normal pace: well under one a second
	maxGap = 8 * time.Second
)

// slower doubles the gap between requests after a refusal (called with m.mu held).
func (m *MB) slower() {
	m.gap = min(max(m.gap*2, minGap*2), maxGap)
}

// unavailableError means MusicBrainz is busy (503, 429...) or out of reach:
// worth waiting and asking again, unlike a real error.
type unavailableError struct {
	msg        string
	retryAfter time.Duration // what MusicBrainz asked for, if it said
}

func (e *unavailableError) Error() string { return e.msg }

func isUnavailable(err error) (*unavailableError, bool) {
	ue, ok := err.(*unavailableError)
	return ue, ok
}

func shortNetErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 {
		s = s[i+2:]
	}
	return s
}

// ---------------------------------------------------------------- data

type mbArtistCredit struct {
	Name       string `json:"name"`
	JoinPhrase string `json:"joinphrase"`
	Artist     struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"artist"`
}

type mbRelease struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Status       string `json:"status"`
	Date         string `json:"date"`
	ReleaseGroup struct {
		ID             string   `json:"id"`
		PrimaryType    string   `json:"primary-type"`
		SecondaryTypes []string `json:"secondary-types"`
	} `json:"release-group"`
}

type mbRecording struct {
	ID               string           `json:"id"`
	Score            int              `json:"score"`
	Title            string           `json:"title"`
	Length           int              `json:"length"`
	Disambiguation   string           `json:"disambiguation"`
	ArtistCredit     []mbArtistCredit `json:"artist-credit"`
	FirstReleaseDate string           `json:"first-release-date"`
	Releases         []mbRelease      `json:"releases"`
	Genres           []mbGenre        `json:"genres"`
	Tags             []mbGenre        `json:"tags"`
	Relations        []mbRelation     `json:"relations"`
}

type mbGenre struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type mbRelation struct {
	Type string `json:"type"`
	Work *struct {
		ID        string       `json:"id"`
		Title     string       `json:"title"`
		Relations []mbRelation `json:"relations"` // with inc=work-level-rels
	} `json:"work"`
	Artist *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"artist"`
}

func creditName(ac []mbArtistCredit) string {
	var b strings.Builder
	for _, a := range ac {
		b.WriteString(a.Name)
		b.WriteString(a.JoinPhrase)
	}
	return b.String()
}

// Candidate is a recording the review screen can offer.
type Candidate struct {
	ID     string `json:"id"`
	Score  int    `json:"score"`
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Year   string `json:"year"`
	Album  string `json:"album"`
	Length string `json:"length"`
	Note   string `json:"note"`
}

func luceneQuote(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
	return `"` + s + `"`
}

// Search looks for recordings by title and (when known) artist.
func (m *MB) Search(title, artist string) ([]mbRecording, error) {
	q := "recording:" + luceneQuote(title)
	if artist != "" {
		q += " AND artist:" + luceneQuote(artist)
	}
	body, err := m.get("/recording", url.Values{"query": {q}, "limit": {"15"}})
	if err != nil {
		return nil, err
	}
	var res struct {
		Recordings []mbRecording `json:"recordings"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	return res.Recordings, nil
}

// bestAlbum picks the earliest official album, else the earliest release.
func bestAlbum(rs []mbRelease) (mbRelease, bool) {
	var albums, official, any []mbRelease
	for _, r := range rs {
		any = append(any, r)
		if r.Status == "Official" || r.Status == "" {
			official = append(official, r)
			if r.ReleaseGroup.PrimaryType == "Album" && len(r.ReleaseGroup.SecondaryTypes) == 0 {
				albums = append(albums, r)
			}
		}
	}
	pick := func(l []mbRelease) (mbRelease, bool) {
		if len(l) == 0 {
			return mbRelease{}, false
		}
		sort.SliceStable(l, func(i, j int) bool {
			di, dj := l[i].Date, l[j].Date
			if di == "" {
				return false
			}
			if dj == "" {
				return true
			}
			return di < dj
		})
		return l[0], true
	}
	if r, ok := pick(albums); ok {
		return r, true
	}
	if r, ok := pick(official); ok {
		return r, true
	}
	return pick(any)
}

func toCandidate(r mbRecording) Candidate {
	c := Candidate{ID: r.ID, Score: r.Score, Title: r.Title, Artist: creditName(r.ArtistCredit), Note: r.Disambiguation}
	if len(r.FirstReleaseDate) >= 4 {
		c.Year = r.FirstReleaseDate[:4]
	}
	if a, ok := bestAlbum(r.Releases); ok {
		c.Album = a.Title
	}
	if r.Length > 0 {
		s := r.Length / 1000
		c.Length = fmt.Sprintf("%d:%02d", s/60, s%60)
	}
	return c
}

// stripTitle drops "(live)", "[remix]" and the like for comparing titles.
func stripTitle(s string) string {
	s = reFileTag.ReplaceAllString(s, " ")
	if i := strings.Index(s, "["); i > 0 {
		s = s[:i]
	}
	if i := strings.Index(s, " - "); i > 0 {
		s = s[:i]
	}
	return norm(s)
}

func titleMatches(want, got string) bool {
	w, g := stripTitle(want), stripTitle(got)
	if w == "" || g == "" {
		return false
	}
	if w == g {
		return true
	}
	// "Theme from Star Trek" vs "Star Trek"
	for _, p := range []string{"themefrom", "the", "a"} {
		if strings.TrimPrefix(w, p) == strings.TrimPrefix(g, p) {
			return true
		}
	}
	return false
}

func artistMatches(want, got string) bool {
	w, g := norm(want), norm(got)
	if w == "" || g == "" {
		return false
	}
	return w == g || strings.TrimPrefix(w, "the") == strings.TrimPrefix(g, "the") ||
		(len(w) >= 5 && strings.Contains(g, w)) || (len(g) >= 5 && strings.Contains(w, g))
}

// rankCandidates puts likely recordings first: matching title and artist,
// then score, then earliest release.
func rankCandidates(recs []mbRecording, title, artist string) []mbRecording {
	type sc struct {
		r mbRecording
		v int
	}
	var l []sc
	for _, r := range recs {
		v := r.Score
		if titleMatches(title, r.Title) {
			v += 100
		}
		if artistMatches(artist, creditName(r.ArtistCredit)) {
			v += 100
		}
		l = append(l, sc{r, v})
	}
	sort.SliceStable(l, func(i, j int) bool {
		if l[i].v != l[j].v {
			return l[i].v > l[j].v
		}
		di, dj := l[i].r.FirstReleaseDate, l[j].r.FirstReleaseDate
		if di == "" {
			return false
		}
		if dj == "" {
			return true
		}
		return di < dj
	})
	out := make([]mbRecording, len(l))
	for i := range l {
		out[i] = l[i].r
	}
	return out
}

// Details fills the tags from one recording: artist, album, year, genre,
// composer and lyricist.
type Details struct {
	AR, AL, YR, GN, CO, LY string
}

func (m *MB) Details(recID string, fromSearch *mbRecording) (Details, error) {
	var d Details
	body, err := m.get("/recording/"+recID, url.Values{"inc": {"artist-credits+releases+release-groups+genres+work-rels+work-level-rels+artist-rels"}})
	if err != nil {
		return d, err
	}
	var r mbRecording
	if err := json.Unmarshal(body, &r); err != nil {
		return d, err
	}
	d.AR = creditName(r.ArtistCredit)
	frd := r.FirstReleaseDate
	if frd == "" && fromSearch != nil {
		frd = fromSearch.FirstReleaseDate
	}
	rels := r.Releases
	if len(rels) == 0 && fromSearch != nil {
		rels = fromSearch.Releases
	}
	if a, ok := bestAlbum(rels); ok {
		d.AL = a.Title
		if frd == "" {
			frd = a.Date
		}
	}
	if len(frd) >= 4 {
		d.YR = frd[:4]
	}
	d.GN = topGenre(r.Genres)
	if d.GN == "" && len(r.ArtistCredit) > 0 && r.ArtistCredit[0].Artist.ID != "" {
		if ab, err := m.get("/artist/"+r.ArtistCredit[0].Artist.ID, url.Values{"inc": {"genres"}}); err == nil {
			var a struct {
				Genres []mbGenre `json:"genres"`
			}
			json.Unmarshal(ab, &a)
			d.GN = topGenre(a.Genres)
		}
	}
	for _, rel := range r.Relations {
		if rel.Type != "performance" || rel.Work == nil {
			continue
		}
		// the work's credits usually come with the recording (work-level-rels);
		// ask for the work on its own only if they didn't
		var w struct {
			Relations []mbRelation `json:"relations"`
		}
		w.Relations = rel.Work.Relations
		if len(w.Relations) == 0 {
			wb, err := m.get("/work/"+rel.Work.ID, url.Values{"inc": {"artist-rels"}})
			if err != nil {
				break
			}
			json.Unmarshal(wb, &w)
		}
		var comp, lyr, writ []string
		for _, wr := range w.Relations {
			if wr.Artist == nil {
				continue
			}
			switch wr.Type {
			case "composer":
				comp = appendUnique(comp, wr.Artist.Name)
			case "lyricist":
				lyr = appendUnique(lyr, wr.Artist.Name)
			case "writer":
				writ = appendUnique(writ, wr.Artist.Name)
			}
		}
		if len(comp) == 0 {
			comp = writ // "writer" means words and music
		}
		if len(lyr) == 0 {
			lyr = writ
		}
		d.CO = strings.Join(comp, ", ")
		d.LY = strings.Join(lyr, ", ")
		break
	}
	return d, nil
}

func appendUnique(l []string, s string) []string {
	for _, x := range l {
		if x == s {
			return l
		}
	}
	return append(l, s)
}

func topGenre(g []mbGenre) string {
	best, n := "", -1
	for _, x := range g {
		if x.Count > n {
			best, n = x.Name, x.Count
		}
	}
	return titleCase(strings.ToUpper(best))
}

func applyDetails(r Row, d Details) {
	set := func(k, v string) {
		v = cleanTag(v)
		if v != "" {
			r[k] = v
		}
	}
	set("AR", d.AR)
	set("AL", d.AL)
	set("YR", d.YR)
	set("GN", d.GN)
	set("CO", d.CO)
	set("LY", d.LY)
}

// MatchRow looks a song up. A recording is accepted automatically only when
// its title and artist both agree with the song and MusicBrainz scores it 90
// or more; anything less is left for review with its candidates.
func (m *MB) MatchRow(r Row) error {
	title, artist := r["Q_TITLE"], r["Q_ARTIST"]
	if title == "" {
		r["MATCH"] = MatchNone
		return nil
	}
	recs, err := m.Search(title, artist)
	if err != nil {
		return err
	}
	if len(recs) == 0 && artist != "" {
		recs, err = m.Search(title, "")
		if err != nil {
			return err
		}
	}
	if len(recs) == 0 {
		r["MATCH"] = MatchNone
		r["MB_ID"], r["MB_SCORE"] = "", ""
		return nil
	}
	recs = rankCandidates(recs, title, artist)
	top := recs[0]
	r["MB_ID"] = top.ID
	r["MB_SCORE"] = fmt.Sprint(top.Score)
	if artist != "" && top.Score >= 90 && titleMatches(title, top.Title) && artistMatches(artist, creditName(top.ArtistCredit)) {
		d, err := m.Details(top.ID, &top)
		if err != nil {
			return err
		}
		applyDetails(r, d)
		r["MATCH"] = MatchAuto
		return nil
	}
	r["MATCH"] = MatchReview
	return nil
}

// Candidates returns ranked candidates for the review screen.
func (m *MB) Candidates(title, artist string) ([]Candidate, error) {
	recs, err := m.Search(title, artist)
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 && artist != "" {
		if recs, err = m.Search(title, ""); err != nil {
			return nil, err
		}
	}
	recs = rankCandidates(recs, title, artist)
	var out []Candidate
	for _, r := range recs {
		out = append(out, toCandidate(r))
	}
	return out, nil
}

// Prefetch looks up a recording's details in the background, so picking it
// later is instant (the answers land in the cache).
func (m *MB) Prefetch(recID string) {
	go func() {
		m.Details(recID, nil)
		m.save()
	}()
}
