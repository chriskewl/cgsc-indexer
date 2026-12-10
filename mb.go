package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// MusicBrainz asks for at most one request a second and a User-Agent
// that names the application and a way to reach its author.
var mbBase = "https://musicbrainz.org/ws/2"

const userAgent = "cgsc-indexer/" + Version + " ( https://chriskewl.com )"

type MB struct {
	mu      sync.Mutex
	last    time.Time
	gap     time.Duration // time between requests: grows after a 503, eases back after successes
	cacheMu sync.Mutex
	cache   map[string]string
	path    string
	dirty   int
	client  *http.Client
	Offline bool

	cfgMu       sync.Mutex
	Server, Key string    // your own MusicBrainz server, and its access key ("" = MusicBrainz.org)
	homeFails   int       // your server's failed requests in a row
	homeOff     bool      // failed over to MusicBrainz.org until your server answers again
	homeGen     int       // which failover the checking goroutine belongs to
	canaryAt    time.Time // when yours last found "Yesterday" (its search index works)
	workNoteAt  time.Time // when the Log last said its work search is out
	logMu       sync.Mutex
	MinScore    int // automatic matches need this MusicBrainz score or more
	Notify      func(string)
}

func newMB(cachePath string) *MB {
	if v := os.Getenv("CGSCIDX_MB_URL"); v != "" {
		mbBase = v
	}
	m := &MB{cache: map[string]string{}, path: cachePath, client: &http.Client{Timeout: 30 * time.Second}}
	if d, err := os.ReadFile(cachePath); err == nil {
		json.Unmarshal(d, &m.cache)
	}
	// answers saved by earlier versions were keyed by the whole address
	for k, v := range m.cache {
		if i := strings.Index(k, "/ws/2/"); i >= 0 {
			delete(m.cache, k)
			m.cache[k[i+len("/ws/2"):]] = v
		}
	}
	m.MinScore = 90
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

// cacheKey is a request without its server, so answers from MusicBrainz.org
// and from your own copy of it are shared.
func cacheKey(path string, q url.Values) string { return path + "?" + q.Encode() }

// get fetches a MusicBrainz web-service path, from the cache when it was
// asked before; else from your own server if one is set (no pacing), else -
// or if yours is down - from MusicBrainz.org at its polite pace.
func (m *MB) get(path string, q url.Values) ([]byte, error) { return m.fetchCached(path, q, false) }

// fetchCached is get; with fresh it skips the cached answer and asks again
// (the new answer replaces the old one in the cache).
func (m *MB) fetchCached(path string, q url.Values, fresh bool) ([]byte, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("fmt", "json")
	key := cacheKey(path, q)
	m.cacheMu.Lock()
	if v, ok := m.cache[key]; ok && !fresh {
		m.cacheMu.Unlock()
		return []byte(v), nil
	}
	m.cacheMu.Unlock()

	var body []byte
	var err error
	save := true
	if own, okey := m.ownServer(); own != "" {
		if path == "/work" && q.Has("query") {
			body, err = m.fetch(own+path+"?"+q.Encode(), okey) // no retries: see below
		} else {
			body, err = m.fromHome(own+path+"?"+q.Encode(), okey)
		}
		switch {
		case err == nil && path == "/recording" && q.Has("query") && emptySearch(body) && !m.ownSearchWorks(own, okey):
			// found nothing, and its search index is empty too (still loading,
			// or being rebuilt): ask MusicBrainz.org instead of calling it "none"
			m.failOver("its search index is empty (loading or being rebuilt)", true)
			body, err = m.orgFetch(path, q)
		case err == nil:
			// your server answers in a fraction of a second, so its answers
			// aren't saved (the whole CGSC's would fill gigabytes)
			save = false
		case isKeyError(err):
			return nil, err // never fall back: the key needs fixing
		case path == "/work" && q.Has("query"):
			if _, down := isUnavailable(err); down {
				// its work search is out (that search index not loaded yet, say)
				// while the rest answers: skip it, don't count it against the server
				return nil, &workSearchError{err}
			}
		default:
			if _, down := isUnavailable(err); down {
				m.homeFailed(err)
				body, err = m.orgFetch(path, q) // this request from MusicBrainz.org
			}
		}
	} else {
		body, err = m.orgFetch(path, q)
	}
	if err != nil {
		return nil, err
	}
	if save {
		m.cacheMu.Lock()
		m.cache[key] = string(body)
		m.dirty++
		d := m.dirty
		m.cacheMu.Unlock()
		if d >= 25 {
			go m.save()
		}
	}
	return body, nil
}

// orgFetch asks MusicBrainz.org, one request at a time at its polite pace.
func (m *MB) orgFetch(path string, q url.Values) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.politeFetch(mbBase + path + "?" + q.Encode())
}

// ---------------------------------------------------------------- your server

// fromHome asks your own server, with no pacing (several at once are fine).
// A request that times out is tried again 3 times (after about 1, 3 and 10
// seconds), since a cold server can be slow; a server that can't be reached,
// or answers 502/504, isn't.
func (m *MB) fromHome(u, key string) ([]byte, error) {
	delays := homeRetryDelays
	for i := 0; ; i++ {
		body, err := m.fetch(u, key)
		if err == nil {
			m.homeOK()
			return body, nil
		}
		ue, ok := isUnavailable(err)
		if !ok || i >= len(delays) || (ue.kind != kindSlow && ue.kind != kindBusy) {
			return nil, err
		}
		wait := delays[i] + time.Duration(rand.Int63n(int64(delays[i]/2)))
		if ue.retryAfter > wait {
			wait = ue.retryAfter
		}
		time.Sleep(wait)
	}
}

var homeRetryDelays = []time.Duration{time.Second, 3 * time.Second, 10 * time.Second}

// homeOK and homeFailed keep count of your server's failures in a row. After
// 3, lookups go to MusicBrainz.org until a check every 30 seconds finds your
// server answering again. Before that, only the failed request itself goes to
// MusicBrainz.org.
func (m *MB) homeOK() {
	m.cfgMu.Lock()
	m.homeFails = 0
	m.cfgMu.Unlock()
}

func (m *MB) homeFailed(err error) {
	m.cfgMu.Lock()
	m.homeFails++
	n := m.homeFails
	m.cfgMu.Unlock()
	if n >= 3 {
		m.failOver("it failed 3 times in a row (last: "+err.Error()+")", false)
	} else {
		m.note(fmt.Sprintf("%v. Asking MusicBrainz.org for this one.", err))
	}
}

// failOver sends lookups to MusicBrainz.org and starts checking your server
// every 30 seconds (with the "Yesterday" search when its index was empty, else
// with a quick artist lookup), switching back as soon as it answers.
func (m *MB) failOver(why string, index bool) {
	m.cfgMu.Lock()
	if m.homeOff {
		m.cfgMu.Unlock()
		return
	}
	m.homeOff = true
	m.homeGen++
	gen, server, key := m.homeGen, wsBase(m.Server), m.Key
	m.cfgMu.Unlock()
	name, every := upperFirst(serverName(server)), probeEvery
	m.note(name + " isn't usable: " + why + ". Using MusicBrainz.org (one lookup every 1.5 s) and checking your server every 30 seconds.")
	go func() {
		for {
			time.Sleep(every)
			m.cfgMu.Lock()
			stale := m.homeGen != gen || !m.homeOff
			m.cfgMu.Unlock()
			if stale {
				return
			}
			var ok bool
			if index {
				body, err := m.fetch(server+"/recording?"+canaryQuery.Encode(), key)
				ok = err == nil && !emptySearch(body)
			} else {
				_, err := m.fetch(server+probePath, key)
				ok = err == nil
			}
			if ok {
				m.cfgMu.Lock()
				if m.homeGen == gen {
					m.homeOff, m.homeFails = false, 0
					if index {
						m.canaryAt = time.Now()
					}
				}
				m.cfgMu.Unlock()
				m.note(name + " is answering again; using it.")
				return
			}
		}
	}()
}

var probeEvery = 30 * time.Second

// probePath is a cheap lookup (The Beatles) for checking your server is back.
const probePath = "/artist/b10bbbfc-cf9e-42e0-be17-e2c3e1d2600d?fmt=json"

// emptySearch tells whether a recording search found nothing.
func emptySearch(body []byte) bool {
	var r struct {
		Recordings []json.RawMessage `json:"recordings"`
	}
	return json.Unmarshal(body, &r) == nil && len(r.Recordings) == 0
}

// canaryQuery is a song every copy of MusicBrainz has; finding nothing for it
// means the server's search index is empty.
var canaryQuery = url.Values{"query": {`recording:"Yesterday" AND artist:"The Beatles"`}, "limit": {"1"}, "fmt": {"json"}}

// ownSearchWorks checks (at most every 2 minutes) that your server's search
// index has songs in it.
func (m *MB) ownSearchWorks(own, key string) bool {
	m.cfgMu.Lock()
	recent := time.Since(m.canaryAt) < 2*time.Minute
	m.cfgMu.Unlock()
	if recent {
		return true
	}
	body, err := m.fetch(own+"/recording?"+canaryQuery.Encode(), key)
	if err != nil || emptySearch(body) {
		return false
	}
	m.cfgMu.Lock()
	m.canaryAt = time.Now()
	m.cfgMu.Unlock()
	return true
}

// ownServer returns your server's ws/2 address and access key, unless none is
// set or lookups have failed over to MusicBrainz.org.
func (m *MB) ownServer() (string, string) {
	m.cfgMu.Lock()
	defer m.cfgMu.Unlock()
	if m.Server == "" || m.homeOff {
		return "", ""
	}
	return wsBase(m.Server), m.Key
}

// UsingOwn tells whether lookups go to your own server right now.
func (m *MB) UsingOwn() bool { s, _ := m.ownServer(); return s != "" }

// wsBase turns what someone typed ("mb.example.com", "https://mb.example.com/")
// into the web-service address.
func wsBase(server string) string {
	s := strings.TrimRight(strings.TrimSpace(server), "/")
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		s = "https://" + s
	}
	if !strings.HasSuffix(s, "/ws/2") {
		s += "/ws/2"
	}
	return s
}

// politeFetch asks MusicBrainz.org: about one request every 1.5 s, at random
// intervals as MusicBrainz asks, slower after a 503 (its limit is about one a
// second per connection, averaged, and it refuses everything while you're over).
func (m *MB) politeFetch(u string) ([]byte, error) {
	if m.gap < minGap {
		m.gap = minGap
	}
	if wait := m.gap + time.Duration(rand.Int63n(int64(300*time.Millisecond))) - time.Since(m.last); wait > 0 {
		time.Sleep(wait)
	}
	body, err := m.fetch(u, "")
	m.last = time.Now()
	if _, busy := isUnavailable(err); busy {
		m.slower()
	} else if err == nil && m.gap > minGap { // answering again: ease back toward the normal pace
		m.gap = max(minGap, m.gap*9/10)
	}
	return body, err
}

// fetch makes one request; key, if set, goes as "Authorization: Bearer <key>".
// Every request goes in requests.log: which server, the answer and the time.
func (m *MB) fetch(u, key string) ([]byte, error) {
	start := time.Now()
	body, status, err := m.fetch1(u, key)
	m.logRequest(u, status, time.Since(start), err)
	return body, nameServer(u, err)
}

// serverName says which MusicBrainz an address is: "MusicBrainz.org", or
// "your MusicBrainz server (mb.example.com)".
func serverName(u string) string {
	pu, err := url.Parse(u)
	if err != nil {
		return "MusicBrainz"
	}
	if ob, err := url.Parse(mbBase); err == nil && ob.Host == pu.Host {
		return "MusicBrainz.org"
	}
	return "your MusicBrainz server (" + pu.Host + ")"
}

// nameServer puts the server's name in front of an error, so a message always
// says which one had the trouble.
func nameServer(u string, err error) error {
	if err == nil {
		return nil
	}
	n := serverName(u)
	switch e := err.(type) {
	case *unavailableError:
		e.msg = upperFirst(n) + ": " + e.msg
		return e
	case *keyError:
		e.server = n
		return e
	}
	return fmt.Errorf("%s: %w", upperFirst(n), err)
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (m *MB) fetch1(u, key string) ([]byte, int, error) {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil, 0, &unavailableError{msg: "didn't answer within 30 seconds", kind: kindSlow}
		}
		return nil, 0, &unavailableError{msg: "can't be reached: " + shortNetErr(err), kind: kindDown}
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil, resp.StatusCode, &unavailableError{msg: "didn't finish answering within 30 seconds", kind: kindSlow}
		}
		return nil, resp.StatusCode, &unavailableError{msg: "the answer was cut off: " + shortNetErr(err), kind: kindDown}
	}
	switch c := resp.StatusCode; {
	case c == 503 || c == 429:
		ue := &unavailableError{msg: fmt.Sprintf("busy (%d)", c), kind: kindBusy}
		if ra, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && ra > 0 {
			ue.retryAfter = time.Duration(ra) * time.Second
		}
		return nil, c, ue
	case c == 502 || c == 504:
		return nil, c, &unavailableError{msg: fmt.Sprintf("its gateway answered %d", c), kind: kindDown}
	case c == 401 || c == 403:
		return nil, c, &keyError{code: c}
	case c == 404:
		return nil, c, fmt.Errorf("not found")
	case c != 200:
		return nil, c, fmt.Errorf("answered %d", c)
	}
	return body, 200, nil
}

// keyError: your server refused the access key. Lookups stop (and don't go
// to MusicBrainz.org instead) until it's fixed in Settings.
type keyError struct {
	code   int
	server string
}

func (e *keyError) Error() string {
	n := e.server
	if n == "" {
		n = "your MusicBrainz server"
	}
	return fmt.Sprintf("%s refused the access key (%d). Check it in Settings", upperFirst(n), e.code)
}

func isKeyError(err error) bool {
	var k *keyError
	return errors.As(err, &k)
}

// logRequest adds a line to requests.log (next to the saved answers):
// time, server, status or error, milliseconds, the request. When it passes
// 5 MB it becomes requests.old.log and a new one starts.
func (m *MB) logRequest(u string, status int, took time.Duration, err error) {
	if m.path == "" {
		return
	}
	host, what := "musicbrainz.org", u
	if pu, e := url.Parse(u); e == nil {
		host = pu.Host
		what = strings.TrimPrefix(pu.Path, "/ws/2") + "?" + pu.RawQuery
	}
	res := fmt.Sprint(status)
	if err != nil {
		res = fmt.Sprintf("%d %v", status, err)
	}
	line := fmt.Sprintf("%s  %s  %s  %d ms  %s\r\n", time.Now().Format("2006-01-02 15:04:05"), host, res, took.Milliseconds(), what)
	m.logMu.Lock()
	defer m.logMu.Unlock()
	p := filepath.Join(filepath.Dir(m.path), "requests.log")
	if fi, e := os.Stat(p); e == nil && fi.Size() > 5<<20 {
		os.Rename(p, filepath.Join(filepath.Dir(m.path), "requests.old.log"))
	}
	if f, e := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644); e == nil {
		f.WriteString(line)
		f.Close()
	}
}

// SetServer chooses your own MusicBrainz server ("" = MusicBrainz.org).
func (m *MB) SetServer(server, key string) {
	m.cfgMu.Lock()
	m.Server, m.Key = strings.TrimSpace(server), strings.TrimSpace(key)
	m.homeOff, m.homeFails = false, 0
	m.homeGen++
	m.cfgMu.Unlock()
}

// Test asks a server (yours, or MusicBrainz.org when server is "") for one
// recording and says how long it took.
// The int is how many recordings its search found for a song every copy of
// MusicBrainz has (0 means its search index isn't built yet).
func (m *MB) Test(server, key string) (time.Duration, int, error) {
	base := mbBase
	if strings.TrimSpace(server) != "" {
		base = wsBase(server)
	}
	start := time.Now()
	body, err := m.fetch(base+"/recording?"+canaryQuery.Encode(), strings.TrimSpace(key))
	if err != nil {
		return 0, 0, err
	}
	var r struct {
		Recordings []mbRecording `json:"recordings"`
	}
	if json.Unmarshal(body, &r) != nil {
		return 0, 0, fmt.Errorf("that address answered, but not like a MusicBrainz server")
	}
	return time.Since(start), len(r.Recordings), nil
}

func (m *MB) note(msg string) {
	if m.Notify != nil {
		m.Notify(msg)
	}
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
	kind       int           // kindBusy, kindSlow or kindDown
	retryAfter time.Duration // what MusicBrainz asked for, if it said
}

func (e *unavailableError) Error() string { return e.msg }

const (
	kindBusy = iota // 503 or 429: wait (as long as it asks) and ask again
	kindSlow        // no answer within 30 seconds
	kindDown        // can't be reached, or its gateway answered 502/504
)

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
	Video            bool             `json:"video"`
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
	return m.search(title, artist, false)
}

// search is Search; fresh asks MusicBrainz again instead of using the cache.
func (m *MB) search(title, artist string, fresh bool) ([]mbRecording, error) {
	return m.searchQ(title, artist, "", fresh)
}

// luceneTerms is a title as loose words, not a phrase: "Cats in the Cradle"
// then finds "Cat’s in the Cradle" too.
func luceneTerms(s string) string {
	var w []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		w = append(w, f)
	}
	return "(" + strings.Join(w, " ") + ")"
}

// searchQ is search with an extra Lucene clause (" AND status:official").
func (m *MB) searchQ(title, artist, extra string, fresh bool) ([]mbRecording, error) {
	title, artist = undecorate(title), undecorate(artist)
	q := "recording:" + luceneQuote(title)
	if strings.HasPrefix(extra, "~terms") { // the title as loose words
		extra = strings.TrimPrefix(extra, "~terms")
		q = "recording:" + luceneTerms(title)
	}
	if artist != "" {
		q += " AND artist:" + luceneQuote(artist)
	}
	q += extra
	body, err := m.fetchCached("/recording", url.Values{"query": {q}, "limit": {searchLimit(artist)}}, fresh)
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

// searchOriginal finds and ranks a song's recordings. A search returns 25 at
// most, and for a famous song those can all be remasters, compilations,
// videos and demos while the original sits further down. So when the best
// that agrees with the song isn't an original studio recording, it asks
// again for official album/single/EP recordings only; and when it is, it
// asks for official ones first released before it, in case an older one
// (the real original) didn't make the first list.
func (m *MB) searchOriginal(title, artist string, fresh bool) ([]mbRecording, error) {
	recs, err := m.search(title, artist, fresh)
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 && artist != "" {
		recs, err = m.search(title, "", fresh)
		return rankCandidates(recs, title, artist), err
	}
	recs = rankCandidates(recs, title, artist)
	if artist == "" {
		return recs, nil
	}
	best := func() (mbRecording, bool) {
		for _, r := range recs {
			if titleMatches(title, r.Title) && artistMatches(artist, creditName(r.ArtistCredit)) {
				return r, true
			}
		}
		return mbRecording{}, false
	}
	add := func(extra string) error {
		more, err := m.searchQ(title, artist, extra, fresh)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, r := range recs {
			seen[r.ID] = true
		}
		for _, r := range more {
			if !seen[r.ID] {
				recs = append(recs, r)
			}
		}
		recs = rankCandidates(recs, title, artist)
		return nil
	}
	// few answers: the title may be spelled another way there ("Cats" for
	// "Cat’s"), so ask again with its words loose
	if len(recs) < 10 && len(strings.Fields(title)) > 1 {
		if err := add("~terms"); err != nil {
			return nil, err
		}
	}
	if b, ok := best(); !ok || originality(b) < 2 {
		if err := add(" AND status:official AND primarytype:(album OR single OR ep) AND video:false"); err != nil {
			return nil, err
		}
	}
	// step back toward the first release: ask for anything before the
	// earliest one so far, again while that finds earlier ones (all of Roy
	// Orbison's "Crying"s score 100, and his 1961 single isn't among the
	// first 25; three or four steps reach it)
	earliest := func() int {
		e := 0
		for _, r := range recs {
			if len(r.FirstReleaseDate) < 4 || !titleMatches(title, r.Title) || !artistMatches(artist, creditName(r.ArtistCredit)) {
				continue
			}
			if y, err := strconv.Atoi(r.FirstReleaseDate[:4]); err == nil && y > 1900 && (e == 0 || y < e) {
				e = y
			}
		}
		return e
	}
	for i, y := 0, earliest(); i < 5 && y > 1900; i++ {
		if err := add(fmt.Sprintf(" AND status:official AND video:false AND firstreleasedate:[* TO %d-12-31]", y-1)); err != nil {
			return nil, err
		}
		e := earliest()
		if e >= y || e == 0 {
			break
		}
		y = e
	}
	return recs, nil
}

// searchLimit is how many recordings a search asks for: 25 when the artist
// is known (the original is rarely further down among that artist's own
// recordings), 15 for a title alone. More made broad searches ("Stardust")
// return 100 full recordings each, the slowest answers by far.
func searchLimit(artist string) string {
	if artist != "" {
		return "25"
	}
	return "15"
}

// studioRelease tells whether a release is an official album, single or EP of
// its own (not a compilation, live album, soundtrack, remix album...).
func studioRelease(r mbRelease) bool {
	if r.Status != "Official" && r.Status != "" {
		return false
	}
	switch r.ReleaseGroup.PrimaryType {
	case "Album", "Single", "EP":
		return len(r.ReleaseGroup.SecondaryTypes) == 0
	}
	return false
}

// bestAlbum picks the earliest official album of its own, else the earliest
// official single or EP, else the earliest official release that isn't a
// compilation or live, else the earliest official release, else the earliest.
func bestAlbum(rs []mbRelease) (mbRelease, bool) {
	var albums, studio, plain, official, any []mbRelease
	for _, r := range rs {
		any = append(any, r)
		if r.Status == "Official" || r.Status == "" {
			official = append(official, r)
			if studioRelease(r) {
				studio = append(studio, r)
				if r.ReleaseGroup.PrimaryType == "Album" {
					albums = append(albums, r)
				}
			}
			if !hasType(r, "Compilation") && !hasType(r, "Live") {
				plain = append(plain, r)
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
	if r, ok := pick(studio); ok {
		return r, true
	}
	if r, ok := pick(plain); ok {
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

func hasType(r mbRelease, t string) bool {
	for _, x := range r.ReleaseGroup.SecondaryTypes {
		if strings.EqualFold(x, t) {
			return true
		}
	}
	return false
}

// reNotOriginal finds the words MusicBrainz uses (in a recording's title or
// disambiguation) for versions that aren't the original studio recording.
var reNotOriginal = regexp.MustCompile(`(?i)\b(live|demo|remix|reprise|\d{4} (re)?mix|(\d\.\d|atmos|surround|quadraphonic|binaural) (re)?mix|songs of surrender|re-?make|new version|\d{4} version|taylor's version|early version|alternate|outtake|karaoke|instrumental|acoustic|re-?record(ed|ing)?|rehearsal|session|take \d+|unplugged|cover|tribute|medley|a cappella|in the style of|originally performed)\b`)

// originality rates how likely a recording is the original studio version:
// 2 = it came out on an album, single or EP of its own and isn't marked
// live/demo/remix/..., 1 = it's only on compilations or other releases,
// 0 = it's marked as a live, demo, remix, karaoke... version, or only on
// live albums and bootlegs.
func originality(r mbRecording) int {
	if r.Video {
		return 0 // a music video, not the record
	}
	tail := ""
	if i := strings.Index(r.Title, " - "); i > 0 {
		tail = r.Title[i+3:] // "Crying - Live: Melbourne Festival Hall"
	}
	if reNotOriginal.MatchString(r.Disambiguation) || reNotOriginal.MatchString(stripParts(r.Title)) || reNotOriginal.MatchString(tail) {
		return 0
	}
	studio, liveOnly := false, len(r.Releases) > 0
	for _, rel := range r.Releases {
		if studioRelease(rel) {
			studio = true
		}
		if !hasType(rel, "Live") && rel.Status != "Bootleg" {
			liveOnly = false
		}
	}
	switch {
	case liveOnly:
		return 0
	case studio:
		return 2
	}
	return 1
}

// yearOf is a date's year, or 0.
func yearOf(d string) int {
	if len(d) < 4 {
		return 0
	}
	y, _ := strconv.Atoi(d[:4])
	return y
}

// stripParts keeps only the bracketed parts of a title ("Song (live)" ->
// "(live)"), so a song called "Live and Let Die" isn't taken for a live one.
func stripParts(t string) string {
	var b strings.Builder
	depth := 0
	for _, c := range t {
		switch c {
		case '(', '[':
			depth++
		case ')', ']':
			if depth > 0 {
				depth--
			}
		}
		if depth > 0 {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// firstDate is when a recording first came out: MusicBrainz's own
// first-release-date, else (search answers sometimes leave it out) the
// earliest of its releases' dates.
func firstDate(r mbRecording) string {
	if r.FirstReleaseDate != "" {
		return r.FirstReleaseDate
	}
	d := ""
	for _, rel := range r.Releases {
		if rel.Date != "" && (d == "" || rel.Date < d) {
			d = rel.Date
		}
	}
	return d
}

// rankCandidates puts the likely original recording first. Recordings whose
// title and artist agree with the song come first; among those, the original
// studio version (originality), then the earliest first release, then
// MusicBrainz's score. A score of 100 only says the words matched, and a
// compilation matches as well as the original does.
func rankCandidates(recs []mbRecording, title, artist string) []mbRecording {
	type sc struct {
		r                 mbRecording
		agree, org, exact int
		late              bool // ten years or more after the earliest such recording: a reissue
	}
	var l []sc
	for _, r := range recs {
		a, ex := 0, 0
		if titleMatches(title, r.Title) {
			a += 3
		}
		if artistMatches(artist, creditName(r.ArtistCredit)) {
			a += 2
			if norm(artist) == norm(creditName(r.ArtistCredit)) {
				ex = 1 // the artist alone, not "Ironik feat. Elton John"
			}
		}
		l = append(l, sc{r: r, agree: a, org: originality(r), exact: ex})
	}
	// the earliest year among the recordings that agree best and aren't
	// live or the like; one ten years or more after it is a reissue ("The
	// End of the World", 1962, put out again as a single in 2024)
	top, first := 0, 0
	for _, x := range l {
		top = max(top, x.agree)
	}
	for _, x := range l {
		if y := yearOf(firstDate(x.r)); x.agree == top && x.org >= 1 && y > 0 && (first == 0 || y < first) {
			first = y
		}
	}
	for i := range l {
		// (one with no date at all is no better: it can't show it's first)
		if y := yearOf(firstDate(l[i].r)); first > 0 && (y == 0 || y >= first+10) {
			l[i].late = true
		}
	}
	sort.SliceStable(l, func(i, j int) bool {
		if l[i].agree != l[j].agree {
			return l[i].agree > l[j].agree
		}
		// an original studio recording first, even over a name spelled just
		// like the card's: "Anderson" on a 1988 Christmas compilation is not
		// Leroy Anderson's 1950 "Sleigh Ride"
		if l[i].late != l[j].late {
			return !l[i].late
		}
		if l[i].org != l[j].org {
			return l[i].org > l[j].org
		}
		if l[i].exact != l[j].exact {
			return l[i].exact > l[j].exact
		}
		di, dj := firstDate(l[i].r), firstDate(l[j].r)
		if di != dj {
			if di == "" {
				return false
			}
			if dj == "" {
				return true
			}
			// compare years only: a few days' difference is the same release
			if di[:min(4, len(di))] != dj[:min(4, len(dj))] {
				return di < dj
			}
		}
		return l[i].r.Score > l[j].r.Score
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
	TI, AR, AL, YR, GN, CO, LY string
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
	d.TI = r.Title // MusicBrainz's spelling of the title, not the title card's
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
	set("TI", d.TI)
	set("AR", d.AR)
	set("AL", d.AL)
	set("YR", d.YR)
	set("GN", d.GN)
	set("CO", d.CO)
	set("LY", d.LY)
}

// MatchRow looks a song up. A recording is accepted automatically only when
// its title and artist both agree with the song and MusicBrainz scores it 90
// or more; anything less is left for review with its candidates. fresh
// searches MusicBrainz again rather than reusing a cached answer (Retry
// Unmatched, so a newer or different server gets its say).
func (m *MB) MatchRow(r Row, fresh bool) error {
	title, artist := r["Q_TITLE"], r["Q_ARTIST"]
	if title == "" {
		r["MATCH"] = MatchNone
		return nil
	}
	// a piece written before records (classical, traditional, hymns): the
	// composition is the song, not any one of its thousands of recordings.
	// With no artist on the card, by its title alone: taken only when the
	// pieces of that title from before records all have the same composer,
	// or the first is well ahead ("Abide with Me": W. H. Monk's tune, 100,
	// before Samuel Liddle's, 89); else left for review with them first.
	{
		var w *mbWork
		sure := true
		if artist != "" {
			found, err := m.findWork(title, artist, fresh)
			if err != nil {
				return err
			}
			w = found
		} else {
			works, err := m.findWorks(title, "", fresh, 3)
			if err != nil {
				return err
			}
			if len(works) > 0 {
				w = &works[0]
				// one piece, or one far ahead of the rest (MusicBrainz's score)
				sure = sameComposers(works) || works[0].Score-works[1].Score >= 10
			}
		}
		if w != nil {
			r["MB_ID"], r["MB_TYPE"], r["MB_SCORE"] = w.ID, "work", fmt.Sprint(w.Score)
			if w.Score < m.minScore() || !sure {
				r["MATCH"] = MatchReview
				return nil
			}
			d, err := m.WorkDetails(w.ID)
			if err != nil {
				return err
			}
			applyDetails(r, d)
			r["MATCH"] = MatchAuto
			return nil
		}
	}
	r["MB_TYPE"] = "recording"
	recs, err := m.searchOriginal(title, artist, fresh)
	if err != nil {
		return err
	}
	if len(recs) == 0 {
		if artist != "" {
			if ok, err := m.composerWork(r, title, artist, fresh); err != nil || ok {
				return err
			}
		}
		r["MATCH"] = MatchNone
		r["MB_ID"], r["MB_TYPE"], r["MB_SCORE"] = "", "", ""
		return nil
	}
	top := recs[0]
	r["MB_ID"] = top.ID
	r["MB_SCORE"] = fmt.Sprint(top.Score)
	// MusicBrainz scores a recording lower when its credit has more names than
	// the search ("Gloria Estefan and Miami Sound Machine" for "Miami Sound
	// Machine"), so an original studio recording whose title and artist both
	// agree needs 20 points less
	need := m.minScore()
	if originality(top) == 2 {
		need -= 20
	}
	// a live, demo or remix version is never taken by itself: a person decides
	if artist != "" && originality(top) >= 1 && top.Score >= need && titleMatches(title, top.Title) && artistMatches(artist, creditName(top.ArtistCredit)) {
		d, err := m.Details(top.ID, &top)
		if err != nil {
			return err
		}
		applyDetails(r, d)
		r["MATCH"] = MatchAuto
		return nil
	}
	if artist != "" {
		if ok, err := m.composerWork(r, title, artist, fresh); err != nil || ok {
			return err
		}
	}
	r["MATCH"] = MatchReview
	return nil
}

// composerWork: no recording by the card's artist, but a piece of that title
// by him as composer (a march by Henry Fillmore, born 1881, too late for the
// before-records rule): the composition is the song.
func (m *MB) composerWork(r Row, title, artist string, fresh bool) (bool, error) {
	w, err := m.findWorkEra(title, artist, fresh, true)
	if err != nil || w == nil || w.Score < m.minScore() {
		return false, err
	}
	d, err := m.WorkDetails(w.ID)
	if err != nil {
		return false, err
	}
	r["MB_ID"], r["MB_TYPE"], r["MB_SCORE"] = w.ID, "work", fmt.Sprint(w.Score)
	applyDetails(r, d)
	r["MATCH"] = MatchAuto
	return true, nil
}

// MatchChosen matches a song to a recording or work picked by a person (a
// review, or a -terms file): its tags are filled in from it, as manual.
func (m *MB) MatchChosen(r Row, id, typ string) error {
	var d Details
	var err error
	if typ == "work" {
		d, err = m.WorkDetails(id)
	} else {
		typ = "recording"
		d, err = m.Details(id, nil)
	}
	if err != nil {
		return err
	}
	for _, t := range []string{"AR", "AL", "YR", "GN", "CO", "LY"} {
		r[t] = "" // the chosen one's, not the last guess's
	}
	applyDetails(r, d)
	r["MB_ID"], r["MB_TYPE"], r["MB_SCORE"] = id, typ, "100"
	r["MATCH"] = MatchManual
	return nil
}

// sameComposers says whether works all have the same composers: one piece,
// not several of the same title.
func sameComposers(works []mbWork) bool {
	key := func(w mbWork) string {
		c, _ := writers(w)
		var ids []string
		for _, r := range c {
			if r.Artist != nil {
				ids = append(ids, r.Artist.ID)
			}
		}
		sort.Strings(ids)
		return strings.Join(ids, ",")
	}
	for _, w := range works[1:] {
		if key(w) != key(works[0]) {
			return false
		}
	}
	return true
}

// Candidates returns ranked candidates for the review screen.
func (m *MB) Candidates(title, artist string) ([]Candidate, error) {
	var out []Candidate
	{ // compositions from before records come first (by title alone when there's no artist)
		works, err := m.findWorks(title, artist, false, 3)
		if err != nil {
			return nil, err
		}
		for _, w := range works {
			c := Candidate{ID: "work:" + w.ID, Score: w.Score, Title: w.Title, Note: "composition"}
			if d, err := m.WorkDetails(w.ID); err == nil {
				c.Artist, c.Year, c.Album = d.AR, d.YR, d.AL
			}
			out = append(out, c)
		}
	}
	recs, err := m.searchOriginal(title, artist, false)
	if err != nil {
		return nil, err
	}
	for _, r := range recs {
		c := toCandidate(r)
		if c.Note == "" {
			switch {
			case originality(r) == 0:
				c.Note = "live or other version"
			case originality(r) == 1:
				c.Note = "compilations only"
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// Prefetch looks up a recording's details in the background, so picking it
// later is instant (the answers land in the cache).
func (m *MB) Prefetch(recID string) {
	go func() {
		if id, ok := strings.CutPrefix(recID, "work:"); ok {
			m.WorkDetails(id)
		} else {
			m.Details(recID, nil)
		}
		m.save()
	}()
}

func (m *MB) minScore() int {
	m.cfgMu.Lock()
	defer m.cfgMu.Unlock()
	if m.MinScore < 50 || m.MinScore > 100 {
		return 90
	}
	return m.MinScore
}

// ---------------------------------------------------------------- works

// Classical pieces, folk songs and carols were written long before anyone
// recorded them, so no recording is "the original": MusicBrainz lists
// thousands, all scoring 100. For those the song is the work (the
// composition): the artist is its composer, the year the year it was
// written, and the album its catalog name ("Bagatelle in A minor, WoO 59")
// or the larger work it belongs to ("Symphony No. 9 in D minor, op. 125").

type mbWorkRel struct {
	Type      string `json:"type"`
	Direction string `json:"direction"`
	Begin     string `json:"begin"`
	End       string `json:"end"`
	Artist    *struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		SortName string `json:"sort-name"`
	} `json:"artist"`
	Work *struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"work"`
}

type mbWork struct {
	ID             string      `json:"id"`
	Score          int         `json:"score"`
	Title          string      `json:"title"`
	Type           string      `json:"type"`
	Disambiguation string      `json:"disambiguation"`
	Relations      []mbWorkRel `json:"relations"`
}

// workSearchError: your server answers, but its work search doesn't (its
// work index isn't loaded). Pieces are then matched to recordings.
type workSearchError struct{ err error }

func (e *workSearchError) Error() string { return e.err.Error() }

// recordsBegan: a composer born before this year wrote the piece before it
// could have been recorded by its first performers.
const recordsBegan = 1870

func (m *MB) searchWorks(title, artist string, fresh bool) ([]mbWork, error) {
	title, artist = undecorate(title), undecorate(artist)
	q := "work:" + luceneQuote(title)
	if artist != "" {
		q += " AND artist:" + luceneQuote(artist)
	}
	body, err := m.fetchCached("/work", url.Values{"query": {q}, "limit": {"25"}}, fresh)
	if err != nil {
		return nil, err
	}
	var res struct {
		Works []mbWork `json:"works"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	return res.Works, nil
}

func (m *MB) lookupWork(id string) (mbWork, error) {
	var w mbWork
	body, err := m.get("/work/"+id, url.Values{"inc": {"artist-rels+work-rels"}})
	if err != nil {
		return w, err
	}
	err = json.Unmarshal(body, &w)
	return w, err
}

// writers returns a work's composers (else its writers) and lyricists.
func writers(w mbWork) (comp, lyr []mbWorkRel) {
	var writ []mbWorkRel
	for _, r := range w.Relations {
		if r.Artist == nil {
			continue
		}
		switch r.Type {
		case "composer":
			comp = append(comp, r)
		case "lyricist", "librettist":
			lyr = append(lyr, r)
		case "writer":
			writ = append(writ, r)
		}
	}
	if len(comp) == 0 {
		comp = writ
	}
	return comp, lyr
}

// workTitleMatches also accepts a song title inside the work's catalog name:
// "Fur Elise" in "Bagatelle in A minor, WoO 59 "Fur Elise"".
func workTitleMatches(want, got string) bool {
	if titleMatches(want, got) {
		return true
	}
	w := stripTitle(want)
	return len(w) >= 5 && strings.Contains(norm(got), w)
}

// artistName turns MusicBrainz's special artists ("[traditional]",
// "[anonymous]") into plain words.
func artistName(n string) string {
	if strings.HasPrefix(n, "[") && strings.HasSuffix(n, "]") {
		return titleCase(strings.ToUpper(strings.Trim(n, "[]")))
	}
	return n
}

// dropUnknown leaves out "Unknown" and "Anonymous" beside a named writer
// ("Unknown, Thomas A. Dorsey" is Thomas A. Dorsey).
func dropUnknown(names []string) []string {
	var out []string
	for _, n := range names {
		if n != "Unknown" && n != "Anonymous" {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return names
	}
	return out
}

type mbArtist struct {
	Genres   []mbGenre `json:"genres"`
	LifeSpan struct {
		Begin string `json:"begin"`
	} `json:"life-span"`
}

func (m *MB) artist(id string) (mbArtist, error) {
	var a mbArtist
	body, err := m.get("/artist/"+id, url.Values{"inc": {"genres"}})
	if err != nil {
		return a, err
	}
	err = json.Unmarshal(body, &a)
	return a, err
}

// beforeRecords tells whether a composer's music predates recording:
// "[traditional]" and "[anonymous]", or someone born before 1870.
func (m *MB) beforeRecords(c mbWorkRel) (bool, error) {
	return m.bornBefore(c, recordsBegan)
}

// composersEnd: a composer born before this wrote for bands, orchestras and
// parlors, not records (Fillmore 1881, Sousa 1854); his piece is matched
// as a composition when no recording of it by him turns up.
const composersEnd = 1900

// bornBefore tells whether a work's composer was born before year (the
// traditional, anonymous and unknown count as before).
func (m *MB) bornBefore(c mbWorkRel, year int) (bool, error) {
	if c.Artist == nil {
		return false, nil
	}
	if strings.HasPrefix(c.Artist.Name, "[") {
		n := strings.ToLower(c.Artist.Name)
		return n == "[traditional]" || n == "[anonymous]" || n == "[unknown]", nil
	}
	a, err := m.artist(c.Artist.ID)
	if err != nil {
		return false, err
	}
	y, _ := strconv.Atoi(a.LifeSpan.Begin[:min(4, len(a.LifeSpan.Begin))])
	return y > 0 && y < year, nil
}

// findWorks returns up to max works whose title holds the song's and whose
// composer (or lyricist) is the song's artist, and whose composer's music
// predates records. Pop songs fall through to the recording search.
func (m *MB) findWorks(title, artist string, fresh bool, max int) ([]mbWork, error) {
	return m.findWorksEra(title, artist, fresh, max, false)
}

// findWorksEra is findWorks; with anyEra, a piece by the song's composer is
// taken when he was born before 1900 (Henry Fillmore's marches), not only
// before records.
func (m *MB) findWorksEra(title, artist string, fresh bool, max int, anyEra bool) ([]mbWork, error) {
	out, err := m.findWorksIn(title, artist, fresh, max, anyEra, artist)
	if err != nil || len(out) > 0 || artist == "" {
		return out, err
	}
	// none with the card's spelling of the composer ("Modest Petrovitch
	// Mussorgsky", "Tschaikowsky"): search the title alone and keep those by
	// a composer of (nearly) that surname
	return m.findWorksIn(title, artist, fresh, max, anyEra, "")
}

// findWorksIn is findWorksEra with the name the search itself is given
// (searchAs: the artist, or "" for the title alone).
func (m *MB) findWorksIn(title, artist string, fresh bool, max int, anyEra bool, searchAs string) ([]mbWork, error) {
	want := max
	if artist != "" {
		max = max + 4 // a few more, to put the composer's own first (below)
	}
	out, err := m.findWorksAll(title, artist, fresh, max, anyEra, searchAs)
	if err != nil || artist == "" {
		return out, err
	}
	// the piece itself before an arrangement of it with more writers
	// (Emerson, Lake & Palmer's "The Old Castle" has Mussorgsky too)
	others := func(w mbWork) int {
		comp, _ := writers(w)
		n := 0
		for _, c := range comp {
			if c.Artist != nil && !artistMatches(artist, artistName(c.Artist.Name)) && !sameSurname(artist, c.Artist.SortName, c.Artist.Name) {
				n++
			}
		}
		return n
	}
	sort.SliceStable(out, func(i, j int) bool { return others(out[i]) < others(out[j]) })
	if len(out) > want {
		out = out[:want]
	}
	return out, nil
}

func (m *MB) findWorksAll(title, artist string, fresh bool, max int, anyEra bool, searchAs string) ([]mbWork, error) {
	works, err := m.searchWorks(title, searchAs, fresh)
	var we *workSearchError
	if errors.As(err, &we) {
		m.cfgMu.Lock()
		say := time.Since(m.workNoteAt) > 10*time.Minute
		if say {
			m.workNoteAt = time.Now()
		}
		m.cfgMu.Unlock()
		if say {
			m.note(fmt.Sprintf("%v: its work search isn't working (its work index may not be loaded), so classical and traditional pieces are matched to recordings for now. Redo Automatic Matches later puts them right.", we.err))
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []mbWork
	looked := 0
	for _, w := range works {
		if len(out) >= max || looked >= 8 {
			break
		}
		if searchAs == "" && artist == "" && !titleMatches(title, w.Title) {
			continue // by title alone: the same title, not one inside a longer name
		}
		if !workTitleMatches(title, w.Title) {
			continue
		}
		comp, lyr := writers(w)
		if len(comp) == 0 { // search answers can leave the credits out
			looked++
			full, err := m.lookupWork(w.ID)
			if err != nil {
				return nil, err
			}
			full.Score = w.Score
			w = full
			comp, lyr = writers(w)
		}
		if artist != "" { // its composer or lyricist must be the song's artist
			var who *mbWorkRel
			for _, c := range append(comp, lyr...) {
				if c.Artist != nil && (artistMatches(artist, artistName(c.Artist.Name)) || sameSurname(artist, c.Artist.SortName, c.Artist.Name)) {
					c := c
					who = &c
					break
				}
			}
			if who == nil {
				continue
			}
		}
		old := false
		before := recordsBegan
		if anyEra && artist != "" {
			before = composersEnd
		}
		for _, c := range comp {
			if ok, err := m.bornBefore(c, before); err != nil {
				return nil, err
			} else if ok {
				old = true
			}
		}
		if old {
			out = append(out, w)
		}
	}
	return out, nil
}

// relName is a writer's name in letters a tag can hold: MusicBrainz names
// some in their own script ("Пётр Ильич Чайковский"), so then its sort name,
// turned round ("Tchaikovsky, Pyotr Ilyich" -> "Pyotr Ilyich Tchaikovsky").
func relName(c mbWorkRel) string {
	n := artistName(c.Artist.Name)
	if cleanTag(n) != "" && norm(cleanTag(n)) != "" && latinish(n) {
		return n
	}
	if sn := c.Artist.SortName; sn != "" && latinish(sn) {
		if i := strings.Index(sn, ", "); i > 0 {
			return sn[i+2:] + " " + sn[:i]
		}
		return sn
	}
	return n
}

// latinish: written in Latin letters (accents allowed), not Cyrillic, Greek...
func latinish(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) && !unicode.In(r, unicode.Latin) {
			return false
		}
	}
	return true
}

// sameSurname tells whether a card's name and a MusicBrainz artist have the
// same surname, allowing for an old spelling: "Peter Ilyitch Tschaikowsky" and
// "Tchaikovsky, Pyotr Ilyich", "Fredrick Chopin" and "Chopin, Frédéric".
func sameSurname(card, sortName, name string) bool {
	f := strings.Fields(strings.NewReplacer(",", " ", ".", " ").Replace(card))
	for len(f) > 1 && reNameSuffix.MatchString(f[len(f)-1]) {
		f = f[:len(f)-1]
	}
	if len(f) < 2 { // a surname alone is too little to go on
		return false
	}
	want := norm(f[len(f)-1])
	got := ""
	if i := strings.Index(sortName, ","); i > 0 {
		got = norm(sortName[:i])
	} else if g := strings.Fields(name); len(g) > 0 {
		got = norm(g[len(g)-1])
	}
	if len(want) < 4 || got == "" {
		return false
	}
	if len(want) < 8 { // a short name must be spelled the same ("Lennon" is not "Lennox")
		return want == got
	}
	return levenshtein(want, got) <= 2
}

var reNameSuffix = regexp.MustCompile(`(?i)^(jr|sr|i|ii|iii|iv)$`)

// levenshtein is the edit distance between two strings.
func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			c := 1
			if ra[i-1] == rb[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev = cur
	}
	return prev[len(rb)]
}

// canonicalArtist is MusicBrainz's own spelling of a name, found through its
// aliases ("Peter Ilyitch Tschaikowsky" is Pyotr Ilyich Tchaikovsky), or ""
// when it has no sure answer or the name is already its own.
func (m *MB) canonicalArtist(name string, fresh bool) (string, error) {
	q := "artist:" + luceneQuote(name) + " OR alias:" + luceneQuote(name)
	body, err := m.fetchCached("/artist", url.Values{"query": {q}, "limit": {"3"}}, fresh)
	if err != nil {
		return "", err
	}
	var res struct {
		Artists []struct {
			Name  string `json:"name"`
			Score int    `json:"score"`
		} `json:"artists"`
	}
	if json.Unmarshal(body, &res) != nil || len(res.Artists) == 0 {
		return "", nil
	}
	a := res.Artists[0]
	if a.Score < 95 || (len(res.Artists) > 1 && res.Artists[1].Score >= 95) || norm(a.Name) == norm(name) {
		return "", nil
	}
	return a.Name, nil
}

// findWork is the best work for a song, or nil if it isn't one from before
// records.
func (m *MB) findWork(title, artist string, fresh bool) (*mbWork, error) {
	return m.findWorkEra(title, artist, fresh, false)
}

// findWorkEra is findWork, trying MusicBrainz's spelling of the composer's
// name when the card's finds nothing ("Tschaikowsky").
func (m *MB) findWorkEra(title, artist string, fresh, anyEra bool) (*mbWork, error) {
	l, err := m.findWorksEra(title, artist, fresh, 1, anyEra)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 && artist != "" {
		if c, err := m.canonicalArtist(artist, fresh); err == nil && c != "" {
			l, err = m.findWorksEra(title, c, fresh, 1, anyEra)
			if err != nil {
				return nil, err
			}
		}
	}
	if len(l) == 0 {
		return nil, nil
	}
	return &l[0], nil
}

// WorkDetails fills the tags from a work: artist and composer = its composer,
// lyricist, year = when it was written (from the composer credit, or the
// larger work's), album = the larger work it's part of, else its own catalog
// name, genre = the composer's (Classical if MusicBrainz has none for a
// composer born before 1870).
func (m *MB) WorkDetails(id string) (Details, error) {
	var d Details
	w, err := m.lookupWork(id)
	if err != nil {
		return d, err
	}
	comp, lyr := writers(w)
	var cn, ln []string
	for _, c := range comp {
		cn = appendUnique(cn, relName(c))
		if d.YR == "" && len(c.Begin) >= 4 {
			d.YR = c.Begin[:4]
		}
	}
	for _, c := range lyr {
		ln = appendUnique(ln, relName(c))
	}
	cn, ln = dropUnknown(cn), dropUnknown(ln)
	d.AR = strings.Join(cn, ", ")
	d.CO = d.AR
	d.LY = strings.Join(ln, ", ")
	d.AL = w.Title
	for _, r := range w.Relations {
		if r.Type == "parts" && r.Direction == "backward" && r.Work != nil {
			d.AL = r.Work.Title
			if d.YR == "" {
				if p, err := m.lookupWork(r.Work.ID); err == nil {
					pc, _ := writers(p)
					for _, c := range pc {
						if len(c.Begin) >= 4 {
							d.YR = c.Begin[:4]
							break
						}
					}
				}
			}
			break
		}
	}
	for _, c := range comp {
		if c.Artist == nil || strings.HasPrefix(c.Artist.Name, "[") {
			continue
		}
		if a, err := m.artist(c.Artist.ID); err == nil {
			d.GN = topGenre(a.Genres)
			y, _ := strconv.Atoi(a.LifeSpan.Begin[:min(4, len(a.LifeSpan.Begin))])
			if d.GN == "" && y > 0 && y < recordsBegan {
				d.GN = "Classical"
			}
		}
		break
	}
	return d, nil
}
