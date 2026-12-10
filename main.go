package main

import (
	"io"
	"bytes"
	"strconv"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"
)

const Version = "1.0R2"

//go:embed ui.html
var uiHTML []byte

//go:embed assets/logo.svg
var logoSVG []byte

const AppName = "CGSC Indexer"

type Settings struct {
	Archive  string `json:"archive"`
	MBServer string `json:"mbServer"` // your own MusicBrainz server ("" = MusicBrainz.org)
	MBKey    string `json:"mbKey"`    // its access key
	MinScore int    `json:"minScore"` // automatic-match cutoff (0 = 90)
	SID      string `json:"sid"`      // default SID chip for playback: 8580 or 6581
	OnClose  string `json:"onClose"`  // closing the window: "tray" (default, keep running there) or "quit"
	Name     string `json:"name"`     // your name, on the changes you send and the catalogs you publish
	Curator  bool   `json:"curator"`  // you keep the catalog: you publish it and mark songs Verified
	Baseline string `json:"baseline"` // the version of the published catalog you last imported
}

func (a *App) applySettings() {
	a.mb.SetServer(a.settings.MBServer, a.settings.MBKey)
	a.mb.cfgMu.Lock()
	a.mb.MinScore = a.settings.MinScore
	if a.mb.MinScore == 0 {
		a.mb.MinScore = 90
	}
	a.mb.cfgMu.Unlock()
}

type Job struct {
	Running bool     `json:"running"`
	Label   string   `json:"label"`
	Done    int      `json:"done"`
	Total   int      `json:"total"`
	Message string   `json:"message"`
	Log     []string `json:"log"`
	cancel  context.CancelFunc
}

type App struct {
	mu       sync.Mutex // guards settings and job
	dataMu   sync.Mutex // guards INDEX.CSV reads and writes
	settings Settings
	cfgDir   string
	job      Job
	mb       *MB
	lastPing time.Time
	quitting bool
	lastOpen time.Time // when a window was last opened
	winChs   map[chan string]struct{} // messages to the open windows: "focus", "quit"
	quitCh   chan struct{}
	quitOnce sync.Once
	closedAt time.Time
	windows  int
	everOpen bool
	wavMu    sync.Mutex
	wavCache []wavEntry
	cli      bool   // run from the command line: log to the console too
	since    string // command line: skip songs matched at or after this MATCH_DATE
	terms    map[string]termFix // command line -terms: search terms (or a match) chosen by hand, by FOLDER/FILE
	propose  *proposals // command line: write suggestions to a changes file instead of the index files
	web      *webWindow // the web search window beside the Reconcile screen
}

func (a *App) root() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settings.Archive
}

func (a *App) saveSettings() {
	d, _ := json.MarshalIndent(a.settings, "", "  ")
	os.MkdirAll(a.cfgDir, 0755)
	os.WriteFile(filepath.Join(a.cfgDir, "settings.json"), d, 0644)
}

func (a *App) logf(format string, args ...any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := fmt.Sprintf(format, args...)
	if a.cli {
		fmt.Println(time.Now().Format("15:04:05"), s)
	}
	a.job.Log = append(a.job.Log, s)
	if len(a.job.Log) > 400 {
		a.job.Log = a.job.Log[len(a.job.Log)-400:]
	}
	a.job.Message = s
}

func (a *App) progress(done, total int) {
	a.mu.Lock()
	a.job.Done, a.job.Total = done, total
	a.mu.Unlock()
}

// startJob runs fn in the background; only one job runs at a time.
func (a *App) startJob(label string, fn func(ctx context.Context)) error {
	a.mu.Lock()
	if a.job.Running {
		a.mu.Unlock()
		return fmt.Errorf("%s is still running", a.job.Label)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.job = Job{Running: true, Label: label, cancel: cancel}
	a.mu.Unlock()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				a.logf("Stopped with an error: %v", r)
			}
			a.mb.save()
			a.mu.Lock()
			a.job.Running = false
			a.mu.Unlock()
		}()
		fn(ctx)
	}()
	return nil
}

// ---------------------------------------------------------------- jobs

func (a *App) scanJob(folders []string, force bool) func(ctx context.Context) {
	return func(ctx context.Context) {
		root := a.root()
		var lengths *SongLengths
		if p := findSongLengths(root); p != "" {
			lengths = loadSongLengths(p)
			a.logf("Song lengths from %s", filepath.Base(p))
		}
		var tot ScanResult
		for i, f := range folders {
			if ctx.Err() != nil {
				a.logf("Stopped.")
				break
			}
			a.progress(i, len(folders))
			a.dataMu.Lock()
			res, err := scanFolder(root, f, lengths, force)
			a.dataMu.Unlock()
			if err != nil {
				a.logf("%s: %v", f, err)
				continue
			}
			tot.Added += res.Added
			tot.Updated += res.Updated
			tot.Unchanged += res.Unchanged
			tot.Removed += res.Removed
			a.logf("%s: %d new, %d updated, %d unchanged, %d removed", f, res.Added, res.Updated, res.Unchanged, res.Removed)
		}
		a.progress(len(folders), len(folders))
		a.dataMu.Lock()
		writeFolders(root)
		a.dataMu.Unlock()
		a.logf("Scan finished: %d new, %d updated, %d unchanged, %d removed.", tot.Added, tot.Updated, tot.Unchanged, tot.Removed)
	}
}

type todo struct {
	folder, file, source string
}

// matchJob looks songs up: pending ones, and with redo those marked review or
// none, and with redoAuto those matched automatically before (they change
// only if the new lookup is automatic too; manual and original never change).
func (a *App) matchJob(folders []string, redo, redoAuto bool) func(ctx context.Context) {
	return func(ctx context.Context) {
		root := a.root()
		var list []todo
		a.dataMu.Lock()
		for _, f := range folders {
			rows, err := readCSV(filepath.Join(root, filepath.FromSlash(f), IndexName))
			if err != nil {
				a.logf("%s has not been scanned yet; skipped.", f)
				continue
			}
			for _, r := range rows {
				m := r["MATCH"]
				if a.since != "" && r["MATCH_DATE"] >= a.since {
					continue
				}
				_, fixed := a.terms[f+"/"+r["FILE"]]
				if fixed && (m == MatchManual || m == MatchOriginal) {
					fixed = false // never over a match made by hand
				}
				if fixed || m == "" || m == MatchPending || (redo && (m == MatchReview || m == MatchNone)) || (redoAuto && m == MatchAuto) {
					list = append(list, todo{f, r["FILE"], r["SOURCE"]})
				}
			}
		}
		a.dataMu.Unlock()
		// your own server takes several lookups at once; MusicBrainz.org one
		// at a time (its pace is kept in one place, so extra workers just wait)
		workers := 1
		if a.mb.UsingOwn() {
			workers = 3
			a.logf("Looking up %d songs on your MusicBrainz server, 3 at a time.", len(list))
		} else {
			a.logf("Looking up %d songs on MusicBrainz.org (one lookup every 1.5 seconds or so).", len(list))
		}
		counts := map[string]int{}
		var cmu sync.Mutex
		fails, next, done := 0, 0, 0
		stopped := false
		stop := func(msg string) {
			cmu.Lock()
			if !stopped {
				stopped = true
				a.logf("%s", msg)
			}
			cmu.Unlock()
		}
		one := func(t todo) {
			a.dataMu.Lock()
			rows, _ := readCSV(filepath.Join(root, filepath.FromSlash(t.folder), IndexName))
			var row Row
			for _, r := range rows {
				if r["FILE"] == t.file && r["SOURCE"] == t.source {
					row = r
				}
			}
			a.dataMu.Unlock()
			if row == nil {
				return
			}
			work := Row{}
			for k, v := range row {
				work[k] = v
			}
			wasAuto := work["MATCH"] == MatchAuto
			retry := wasAuto || work["MATCH"] == MatchReview || work["MATCH"] == MatchNone
			if wasAuto { // the old match's album, year and genre make way for the new one's
				work["AL"], work["YR"], work["GN"] = "", "", ""
			}
			tf, fixed := a.terms[t.folder+"/"+t.file]
			if fixed {
				if wasAuto { // the old automatic match's tags go with it
					for _, k := range []string{"AR", "AL", "YR", "GN", "CO", "LY"} {
						work[k] = ""
					}
				}
				wasAuto = false // chosen by hand: it replaces what was there
				tf.apply(work)
			}
			var err error
			if fixed && tf.MBID != "" {
				err = a.mb.MatchChosen(work, tf.MBID, tf.Type)
			} else {
				err = a.mb.MatchRow(work, retry)
			}
			// MusicBrainz busy (503) or out of reach: pause on this song and ask
			// again, for as long as it takes (Stop still works). An error never
			// makes a song "none": it stays as it was (pending stays pending).
			for backoff := 5 * time.Second; err != nil && ctx.Err() == nil; {
				ue, busy := isUnavailable(err)
				if !busy {
					break
				}
				wait := backoff
				if ue.retryAfter > wait {
					wait = ue.retryAfter
				}
				a.logf("%s: %v. Trying again in %d seconds.", t.file, err, int(wait.Seconds()))
				a.mu.Lock()
				a.job.Message = fmt.Sprintf("%v. Waiting %d seconds, then trying %s again…", err, int(wait.Seconds()), t.file)
				a.mu.Unlock()
				select {
				case <-ctx.Done():
				case <-time.After(wait):
				}
				if ctx.Err() != nil {
					break
				}
				backoff = min(backoff*2, time.Minute)
				err = a.mb.MatchRow(work, retry)
				if err == nil {
					a.logf("MusicBrainz is answering again.")
				}
			}
			if ctx.Err() != nil {
				return
			}
			if isKeyError(err) {
				stop("Stopped: " + err.Error() + ".")
				return
			}
			cmu.Lock()
			defer cmu.Unlock()
			if err != nil {
				fails++
				a.logf("%s: %v (skipped; it stays %s)", t.file, err, map[bool]string{true: "pending", false: "as it was"}[row["MATCH"] == "" || row["MATCH"] == MatchPending])
				if fails >= 5 && !stopped {
					stopped = true
					a.logf("Stopped after 5 errors in a row.")
				}
				return
			}
			fails = 0
			if wasAuto && !betterMatch(row, work) {
				counts["kept"]++ // nothing better found: the earlier match stays
				return
			}
			if wasAuto && work["MB_ID"] != row["MB_ID"] {
				counts["changed"]++
			}
			counts[work["MATCH"]]++
			work["MATCH_DATE"] = matchDate()
			if a.propose != nil {
				// suggest, don't write: what would change goes in a changes file
				a.propose.add(t.folder, row, work)
				return
			}
			a.dataMu.Lock()
			updateRow(root, t.folder, t.file, t.source, func(r Row) {
				for k, v := range work {
					r[k] = v
				}
			})
			a.dataMu.Unlock()
			a.mu.Lock()
			a.job.Message = fmt.Sprintf("%s: %s", t.file, work["MATCH"])
			a.mu.Unlock()
		}
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					cmu.Lock()
					if stopped || ctx.Err() != nil || next >= len(list) {
						cmu.Unlock()
						return
					}
					t := list[next]
					next++
					a.progress(done, len(list))
					cmu.Unlock()
					one(t)
					cmu.Lock()
					done++
					cmu.Unlock()
				}
			}()
		}
		wg.Wait()
		if ctx.Err() != nil {
			a.logf("Stopped. The songs not reached yet stay as they were (pending ones stay pending).")
		}
		a.progress(len(list), len(list))
		a.dataMu.Lock()
		writeFolders(root)
		a.dataMu.Unlock()
		a.logf("Lookups finished: %d matched, %d to review, %d not found.", counts[MatchAuto], counts[MatchReview], counts[MatchNone])
		if redoAuto {
			a.logf("Automatic matches redone: %d now point to a different recording or composition; %d kept as they were (the new lookup wasn't sure).", counts["changed"], counts["kept"])
		}
	}
}

// betterMatch tells whether a new automatic lookup should replace an earlier
// automatic match (Redo Automatic Matches). Only when it's surer to be the
// original: matched to the composition now, or to a recording first released
// earlier (or with a year where the old had none). A later year, or the same
// one, keeps the old match: a server whose index is incomplete, or a remaster
// ranked higher, mustn't undo a good match.
func betterMatch(old, nw Row) bool {
	if nw["MATCH"] != MatchAuto {
		return false
	}
	if nw["MB_TYPE"] == "work" && old["MB_TYPE"] != "work" {
		return true
	}
	if nw["MB_ID"] == old["MB_ID"] {
		return true // the same one, its tags read again
	}
	if old["MB_TYPE"] == "work" && nw["MB_TYPE"] != "work" {
		return false // a composition is never swapped for one of its recordings
	}
	oy, ny := old["YR"], nw["YR"]
	if ny == "" {
		return false
	}
	return oy == "" || ny < oy
}

// loadKept reads the suggestions turned down before (import-kept.json).
func (a *App) loadKept() map[string]bool {
	m := map[string]bool{}
	var l []string
	if d, err := os.ReadFile(filepath.Join(a.cfgDir, "import-kept.json")); err == nil {
		json.Unmarshal(d, &l)
	}
	for _, k := range l {
		m[k] = true
	}
	return m
}

// saveKept adds suggestions turned down to import-kept.json.
func (a *App) saveKept(add []string) {
	if len(add) == 0 {
		return
	}
	m := a.loadKept()
	for _, k := range add {
		m[k] = true
	}
	l := make([]string, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	sort.Strings(l)
	d, _ := json.MarshalIndent(l, "", " ")
	os.WriteFile(filepath.Join(a.cfgDir, "import-kept.json"), d, 0644)
}

// ---------------------------------------------------------------- HTTP

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, err error, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func readBody(r *http.Request, v any) error {
	return json.NewDecoder(r.Body).Decode(v)
}

// safeRel keeps a folder inside the archive.
func safeRel(rel string) (string, error) {
	rel = filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if rel == "" {
		rel = "."
	}
	if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("folder outside the archive")
	}
	return rel, nil
}

func (a *App) routes() *http.ServeMux {
	mux := http.NewServeMux()
	// web links from the About page open in the default browser
	mux.HandleFunc("/api/openurl", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ URL string }
		if err := readBody(r, &b); err != nil || !(strings.HasPrefix(b.URL, "https://") || strings.HasPrefix(b.URL, "http://")) {
			httpErr(w, fmt.Errorf("not a web link"), 400)
			return
		}
		if runtime.GOOS == "windows" {
			exec.Command("rundll32", "url.dll,FileProtocolHandler", b.URL).Start()
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/logo.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Write(logoSVG)
	})
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		w.Write(trayIcon)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(uiHTML)
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.lastPing = time.Now()
		j := a.job
		s := a.settings
		a.mu.Unlock()
		a.mu.Lock()
		q := a.quitting
		a.mu.Unlock()
		writeJSON(w, map[string]any{"archive": s.Archive, "version": Version, "job": j, "quitting": q})
	})
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
		go func() {
			a.mu.Lock()
			a.quitting = true // the window sees this and says so
			a.mu.Unlock()
			time.Sleep(2500 * time.Millisecond)
			a.quitApp()
		}()
	})
	// each open window holds this connection; it drops the moment the window closes
	mux.HandleFunc("/api/alive", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming not supported", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		msgs := make(chan string, 2)
		a.mu.Lock()
		a.windows++
		a.everOpen = true
		if a.winChs == nil {
			a.winChs = map[chan string]struct{}{}
		}
		a.winChs[msgs] = struct{}{}
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			delete(a.winChs, msgs)
			a.windows--
			if a.windows == 0 {
				a.closedAt = time.Now()
			}
			a.mu.Unlock()
		}()
		fmt.Fprint(w, ": hello\n\n")
		fl.Flush()
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-t.C:
				fmt.Fprint(w, ": still here\n\n")
				fl.Flush()
			case m := <-msgs:
				fmt.Fprintf(w, "event: %s\ndata: 1\n\n", m)
				fl.Flush()
			}
		}
	})
	// a second start of the program asks the running one to open its window
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		go a.showWindow("http://" + r.Host + "/")
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/closed", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		if a.windows <= 1 {
			a.closedAt = time.Now()
		}
		a.mu.Unlock()
		w.WriteHeader(204)
	})
	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			var b Settings
			if err := readBody(r, &b); err != nil {
				httpErr(w, err, 400)
				return
			}
			if b.MinScore != 0 && (b.MinScore < 50 || b.MinScore > 100) {
				httpErr(w, fmt.Errorf("the match cutoff must be between 50 and 100"), 400)
				return
			}
			if b.SID != "6581" {
				b.SID = "8580"
			}
			a.mu.Lock()
			a.settings.MBServer, a.settings.MBKey = strings.TrimSpace(b.MBServer), strings.TrimSpace(b.MBKey)
			a.settings.MinScore, a.settings.SID = b.MinScore, b.SID
			if b.OnClose != "quit" {
				b.OnClose = "tray"
			}
			a.settings.OnClose = b.OnClose
			a.settings.Name = cleanTag(strings.TrimSpace(b.Name))
			a.settings.Curator = b.Curator
			a.saveSettings()
			a.applySettings()
			a.mu.Unlock()
		}
		a.mu.Lock()
		out := a.settings
		a.mu.Unlock()
		if out.MinScore == 0 {
			out.MinScore = 90
		}
		if out.SID == "" {
			out.SID = "8580"
		}
		if out.OnClose == "" {
			out.OnClose = "tray"
		}
		writeJSON(w, map[string]any{"archive": out.Archive, "mbServer": out.MBServer, "mbKey": out.MBKey,
			"minScore": out.MinScore, "sid": out.SID, "onClose": out.OnClose, "hasTray": hasTray(),
			"name": out.Name, "curator": out.Curator, "baseline": out.Baseline})
	})
	mux.HandleFunc("/api/openfolder", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Select string }
		readBody(r, &b)
		root := a.root()
		if root == "" || runtime.GOOS != "windows" {
			httpErr(w, fmt.Errorf("no archive folder"), 400)
			return
		}
		if b.Select != "" && filepath.Dir(filepath.Clean(b.Select)) == filepath.Dir(filepath.Clean(root)) {
			exec.Command("explorer", explorerSelectArg(b.Select)).Start() // an export, beside the archive
		} else {
			exec.Command("explorer", root).Start()
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/import", func(w http.ResponseWriter, r *http.Request) {
		root := a.root()
		if root == "" {
			httpErr(w, fmt.Errorf("choose the archive folder first"), 400)
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, 512<<20))
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		a.mu.Lock()
		me := a.settings.Name
		a.mu.Unlock()
		a.dataMu.Lock()
		sess, err := analyzeImport(root, data, me, a.loadKept())
		a.dataMu.Unlock()
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		sessMu.Lock()
		sessions = map[string]*ImportSession{sess.ID: sess} // one at a time
		sessMu.Unlock()
		writeJSON(w, sess)
	})
	mux.HandleFunc("/api/import/apply", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			ID        string
			Decisions map[string]Decision
		}
		if err := readBody(r, &b); err != nil {
			httpErr(w, err, 400)
			return
		}
		sessMu.Lock()
		sess := sessions[b.ID]
		delete(sessions, b.ID)
		sessMu.Unlock()
		if sess == nil {
			httpErr(w, fmt.Errorf("that import was already finished or cancelled: pick the file again"), 400)
			return
		}
		root := a.root()
		var lengths *SongLengths
		scan := func(rel string) error {
			if lengths == nil {
				if p := findSongLengths(root); p != "" {
					lengths = loadSongLengths(p)
				}
			}
			_, err := scanFolder(root, rel, lengths, false)
			return err
		}
		a.mu.Lock()
		me := a.settings.Name
		a.mu.Unlock()
		a.dataMu.Lock()
		a.saveKept(sess.keptFields(b.Decisions, nil))
		rep, err := sess.apply(root, b.Decisions, scan, filepath.Join(a.cfgDir, "import-log.csv"), me)
		if err == nil {
			writeFolders(root)
		}
		a.dataMu.Unlock()
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		from := firstNonEmpty(sess.From, "the file")
		a.logf("Imported from %s: %d blanks filled, %d conflicts taken, %d edited, %d kept as yours.", from, rep.Filled, rep.Taken, rep.Edited, rep.Kept)
		if sess.Published && sess.Version != "" {
			// the curator's catalog: what Export My Changes compares with from now on
			os.WriteFile(filepath.Join(a.cfgDir, "baseline.zip"), sess.raw, 0644)
			a.mu.Lock()
			a.settings.Baseline = sess.Version
			a.saveSettings()
			a.mu.Unlock()
			a.logf("Catalog %s is now your starting point for Export My Changes.", sess.Version)
		}
		writeJSON(w, rep)
	})
	mux.HandleFunc("/api/webwin", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			URL        string
			X, Y, W, H int
			Close      bool
		}
		if err := readBody(r, &b); err != nil {
			httpErr(w, err, 400)
			return
		}
		if b.Close {
			go a.web.close()
			writeJSON(w, map[string]bool{"ok": true})
			return
		}
		if !strings.HasPrefix(b.URL, "https://") {
			httpErr(w, fmt.Errorf("not a web address"), 400)
			return
		}
		writeJSON(w, map[string]bool{"ok": a.web.show(b.URL, b.X, b.Y, b.W, b.H)})
	})
	// one conflict decided: applied right away, so stopping halfway keeps the
	// work done (and a suggestion turned down isn't asked again)
	mux.HandleFunc("/api/import/decide", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			ID, Key  string
			Decision Decision
		}
		if err := readBody(r, &b); err != nil {
			httpErr(w, err, 400)
			return
		}
		sessMu.Lock()
		sess := sessions[b.ID]
		sessMu.Unlock()
		if sess == nil {
			httpErr(w, fmt.Errorf("that import was already finished or cancelled: pick the file again"), 400)
			return
		}
		root := a.root()
		dec := map[string]Decision{b.Key: b.Decision}
		only := map[string]bool{b.Key: true}
		a.dataMu.Lock()
		a.saveKept(sess.keptFields(dec, only))
		_, err := sess.applyOnly(root, dec, only, func(string) error { return nil }, filepath.Join(a.cfgDir, "import-log.csv"))
		a.dataMu.Unlock()
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		sessMu.Lock()
		sess.decided[b.Key] = true
		sessMu.Unlock()
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/import/cancel", func(w http.ResponseWriter, r *http.Request) {
		sessMu.Lock()
		sessions = map[string]*ImportSession{}
		sessMu.Unlock()
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/exportchanges", func(w http.ResponseWriter, r *http.Request) {
		root := a.root()
		if root == "" {
			httpErr(w, fmt.Errorf("choose the archive folder first"), 400)
			return
		}
		a.mu.Lock()
		me, ver := a.settings.Name, a.settings.Baseline
		a.mu.Unlock()
		base, _ := os.ReadFile(filepath.Join(a.cfgDir, "baseline.zip"))
		a.dataMu.Lock()
		dest, songs, fields, err := exportChanges(root, base, ver, me)
		a.dataMu.Unlock()
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		a.logf("Exported your changes: %d fields in %d songs, to %s.", fields, songs, dest)
		writeJSON(w, map[string]any{"path": dest, "songs": songs, "fields": fields})
	})
	mux.HandleFunc("/api/export", func(w http.ResponseWriter, r *http.Request) {
		root := a.root()
		if root == "" {
			httpErr(w, fmt.Errorf("choose the archive folder first"), 400)
			return
		}
		a.mu.Lock()
		var cat *catalogInfo
		if a.settings.Curator {
			cat = &catalogInfo{Catalog: filepath.Base(filepath.Clean(root)), Version: time.Now().Format("2006-01-02 15:04"),
				Curator: a.settings.Name, Published: true}
		}
		a.mu.Unlock()
		a.dataMu.Lock()
		dest, n, err := exportIndexes(root, cat)
		a.dataMu.Unlock()
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		if cat != nil {
			a.logf("Published catalog %s: %d index files in %s.", cat.Version, n, dest)
		} else {
			a.logf("Exported %d index files to %s.", n, dest)
		}
		writeJSON(w, map[string]any{"path": dest, "files": n, "published": cat != nil})
	})
	mux.HandleFunc("/api/mbtest", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Server, Key string }
		if err := readBody(r, &b); err != nil {
			httpErr(w, err, 400)
			return
		}
		took, found, err := a.mb.Test(b.Server, b.Key)
		if err != nil {
			httpErr(w, err, 502)
			return
		}
		writeJSON(w, map[string]any{"ms": took.Milliseconds(), "found": found})
	})
	mux.HandleFunc("/api/archive", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Path string }
		if err := readBody(r, &b); err != nil {
			httpErr(w, err, 400)
			return
		}
		st, err := os.Stat(b.Path)
		if err != nil || !st.IsDir() {
			httpErr(w, fmt.Errorf("that folder does not exist"), 400)
			return
		}
		a.mu.Lock()
		a.settings.Archive = filepath.Clean(b.Path)
		a.saveSettings()
		a.mu.Unlock()
		writeJSON(w, map[string]string{"archive": b.Path})
	})
	mux.HandleFunc("/api/browse", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("path")
		if p == "" {
			writeJSON(w, map[string]any{"path": "", "parent": "", "dirs": roots()})
			return
		}
		ents, err := os.ReadDir(p)
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		var dirs []string
		for _, e := range ents {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !strings.HasPrefix(e.Name(), "$") {
				dirs = append(dirs, filepath.Join(p, e.Name()))
			}
		}
		sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i]) < strings.ToLower(dirs[j]) })
		parent := filepath.Dir(p)
		if parent == p {
			parent = ""
		}
		writeJSON(w, map[string]any{"path": p, "parent": parent, "dirs": dirs})
	})
	mux.HandleFunc("/api/folders", func(w http.ResponseWriter, r *http.Request) {
		root := a.root()
		if root == "" {
			writeJSON(w, []FolderStatus{})
			return
		}
		a.dataMu.Lock()
		defer a.dataMu.Unlock()
		var out []FolderStatus
		for _, f := range songFolders(root) {
			out = append(out, folderStatus(root, f))
		}
		if out == nil {
			out = []FolderStatus{}
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("/api/scan", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Folders []string
			Force   bool
		}
		if err := readBody(r, &b); err != nil || len(b.Folders) == 0 {
			httpErr(w, fmt.Errorf("no folders chosen"), 400)
			return
		}
		for i, f := range b.Folders {
			s, err := safeRel(f)
			if err != nil {
				httpErr(w, err, 400)
				return
			}
			b.Folders[i] = s
		}
		if err := a.startJob("Scan", a.scanJob(b.Folders, b.Force)); err != nil {
			httpErr(w, err, 409)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/match", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Folders []string
			Redo    bool
			Auto    bool
		}
		if err := readBody(r, &b); err != nil || len(b.Folders) == 0 {
			httpErr(w, fmt.Errorf("no folders chosen"), 400)
			return
		}
		for i, f := range b.Folders {
			s, err := safeRel(f)
			if err != nil {
				httpErr(w, err, 400)
				return
			}
			b.Folders[i] = s
		}
		if err := a.startJob("MusicBrainz lookup", a.matchJob(b.Folders, b.Redo, b.Auto)); err != nil {
			httpErr(w, err, 409)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/cancel", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		if a.job.Running && a.job.cancel != nil {
			a.job.cancel()
		}
		a.mu.Unlock()
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/songs", func(w http.ResponseWriter, r *http.Request) {
		root := a.root()
		var out []Row
		a.dataMu.Lock()
		defer a.dataMu.Unlock()
		for _, f := range strings.Split(r.URL.Query().Get("folders"), "\n") {
			if f == "" {
				continue
			}
			rel, err := safeRel(f)
			if err != nil {
				continue
			}
			rows, _ := readCSV(filepath.Join(root, filepath.FromSlash(rel), IndexName))
			for _, row := range rows {
				row["FOLDER"] = rel
				out = append(out, row)
			}
		}
		if out == nil {
			out = []Row{}
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("/api/candidates", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		c, err := a.mb.Candidates(q.Get("title"), q.Get("artist"))
		if ue, busy := isUnavailable(err); busy { // one more try after a pause
			time.Sleep(max(3*time.Second, min(ue.retryAfter, 10*time.Second)))
			c, err = a.mb.Candidates(q.Get("title"), q.Get("artist"))
		}
		if _, busy := isUnavailable(err); busy {
			err = fmt.Errorf("%v. Try again in a moment", err)
		}
		a.mb.save()
		if err != nil {
			httpErr(w, err, 502)
			return
		}
		if c == nil {
			c = []Candidate{}
		}
		if len(c) > 0 {
			a.mb.Prefetch(c[0].ID) // the likely pick: have it ready
		}
		writeJSON(w, c)
	})
	mux.HandleFunc("/api/apply", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Folder, File, Source, ID, Title, Artist string }
		if err := readBody(r, &b); err != nil {
			httpErr(w, err, 400)
			return
		}
		rel, err := safeRel(b.Folder)
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		id, isWork := strings.CutPrefix(b.ID, "work:")
		details := func() (Details, error) {
			if isWork {
				return a.mb.WorkDetails(id)
			}
			return a.mb.Details(id, nil)
		}
		d, err := details()
		if ue, busy := isUnavailable(err); busy {
			time.Sleep(max(3*time.Second, min(ue.retryAfter, 10*time.Second)))
			d, err = details()
		}
		if _, busy := isUnavailable(err); busy {
			err = fmt.Errorf("%v. Try again in a moment", err)
		}
		a.mb.save()
		if err != nil {
			httpErr(w, err, 502)
			return
		}
		a.dataMu.Lock()
		defer a.dataMu.Unlock()
		row, err := updateRow(a.root(), rel, b.File, b.Source, func(r Row) {
			r["AL"], r["YR"], r["GN"] = "", "", "" // from MusicBrainz only: the new pick's replace them
			applyDetails(r, d)
			r["MATCH"], r["MATCH_DATE"] = MatchManual, matchDate()
			r["MB_ID"], r["MB_TYPE"] = id, "recording"
			if isWork {
				r["MB_TYPE"] = "work"
			}
			if b.Title != "" {
				r["Q_TITLE"] = cleanTag(b.Title)
			}
			r["Q_ARTIST"] = cleanTag(b.Artist)
		})
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		writeFolders(a.root())
		writeJSON(w, row)
	})
	mux.HandleFunc("/api/save", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Folder, File, Source, Match string
			Tags                        map[string]string
			Verified                    *bool
		}
		if err := readBody(r, &b); err != nil {
			httpErr(w, err, 400)
			return
		}
		rel, err := safeRel(b.Folder)
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		a.mu.Lock()
		curator := a.settings.Curator
		a.mu.Unlock()
		if v, ok := b.Tags["SD"]; ok {
			if _, good := normalizeSD(v); !good {
				httpErr(w, fmt.Errorf("SID Date %q isn't a date: type it like 03/1987, March 1987 or 1987", v), 400)
				return
			}
		}
		if v := strings.TrimSpace(b.Tags["RD"]); v != "" && !reRD.MatchString(v) {
			httpErr(w, fmt.Errorf("Released %q must be a date like 2026-12-09 (year-month-day)", v), 400)
			return
		}
		a.dataMu.Lock()
		defer a.dataMu.Unlock()
		row, err := updateRow(a.root(), rel, b.File, b.Source, func(r Row) {
			for _, t := range append(TagTypes, "Q_TITLE", "Q_ARTIST") {
				if v, ok := b.Tags[t]; ok {
					r[t] = cleanTag(v)
				}
			}
			r["SD"], _ = normalizeSD(r["SD"]) // checked before: always readable here
			if b.Verified != nil && curator {
				r["VERIFIED"] = map[bool]string{true: "Y", false: ""}[*b.Verified]
			}
			switch b.Match {
			case MatchManual, MatchOriginal, MatchNone, MatchReview:
				r["MATCH"], r["MATCH_DATE"] = b.Match, matchDate()
			case MatchPending:
				r["MATCH"], r["MATCH_DATE"] = b.Match, ""
			}
			if b.Match == MatchOriginal { // the arranger wrote and performed it
				if r["AR"] == "" {
					r["AR"] = r["AN"]
				}
				if r["CO"] == "" {
					r["CO"] = r["AR"]
				}
			}
			if b.Match == MatchPending {
				r["MB_ID"], r["MB_TYPE"], r["MB_SCORE"] = "", "", ""
			}
		})
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		writeFolders(a.root())
		writeJSON(w, row)
	})
	mux.HandleFunc("/api/play", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		rel, err := safeRel(q.Get("folder"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		model6581 := q.Get("sid") == "6581"
		wav, err := a.rendered(rel, q.Get("file"), q.Get("source"), model6581)
		if err != nil {
			httpErr(w, err, 404)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "song.wav", time.Time{}, bytes.NewReader(wav))
	})
	mux.HandleFunc("/api/pic", func(w http.ResponseWriter, r *http.Request) {
		rel, err := safeRel(r.URL.Query().Get("folder"))
		file := filepath.Base(r.URL.Query().Get("file"))
		ext := strings.ToLower(filepath.Ext(file))
		if _, isPic := picExts[ext]; err != nil || !isPic {
			http.NotFound(w, r)
			return
		}
		d, err := os.ReadFile(filepath.Join(a.root(), filepath.FromSlash(rel), file))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		_, pic, err := decodePicture(d, ext)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		png, err := renderPic(pic)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(png)
	})
	// choose where square album art is taken from the picture (the PI crop byte)
	mux.HandleFunc("/api/setcrop", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Folder, File, Source string
			Crop                 int
		}
		if err := readBody(r, &b); err != nil || b.Crop < 0 || b.Crop > 2 {
			httpErr(w, fmt.Errorf("crop must be 0 (middle), 1 (left) or 2 (right)"), 400)
			return
		}
		rel, err := safeRel(b.Folder)
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		a.dataMu.Lock()
		defer a.dataMu.Unlock()
		row, err := updateRow(a.root(), rel, b.File, b.Source, func(r Row) { r["CROP"] = strconv.Itoa(b.Crop) })
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		writeJSON(w, row)
	})
	// choose which of a song's pictures is its album art
	mux.HandleFunc("/api/setpic", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Folder, File, Source, Pic string }
		if err := readBody(r, &b); err != nil {
			httpErr(w, err, 400)
			return
		}
		rel, err := safeRel(b.Folder)
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		dir := filepath.Join(a.root(), filepath.FromSlash(rel))
		songs, err := listSongs(dir)
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		sf := songs[strings.ToLower(b.File)]
		if sf == nil {
			httpErr(w, fmt.Errorf("song not found"), 404)
			return
		}
		a.dataMu.Lock()
		defer a.dataMu.Unlock()
		row, err := updateRow(a.root(), rel, b.File, b.Source, func(r Row) {
			setPictures(r, dir, sf.pics, b.Pic)
		})
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		writeFolders(a.root())
		writeJSON(w, row)
	})
	return mux
}

// quitApp ends the program: stops any job, saves, and - with a tray icon -
// goes through the tray so Windows removes the icon.
// tellWindows sends a message ("focus", "quit") to every open window over its
// /api/alive stream.
func (a *App) tellWindows(m string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for ch := range a.winChs {
		select {
		case ch <- m:
			n++
		default:
		}
	}
	return n
}

func (a *App) quitApp() {
	a.quitOnce.Do(func() {
		a.shutdown()
		if a.web != nil {
			a.web.close()
		}
		// close the open windows too: they close themselves when told
		if a.tellWindows("quit") > 0 {
			time.Sleep(600 * time.Millisecond)
		}
		if trayRunning.Load() {
			systray.Quit() // runTray returns, then main does
		} else {
			close(a.quitCh)
		}
	})
}

// keepsRunning says whether closing the window leaves the program in the tray.
func (a *App) keepsRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return hasTray() && a.settings.OnClose != "quit"
}

// shutdown stops any job, saves the MusicBrainz answers and tells open
// windows that the program has closed.
func (a *App) shutdown() {
	a.mu.Lock()
	if a.job.cancel != nil {
		a.job.cancel()
	}
	a.quitting = true
	a.mu.Unlock()
	a.mb.save()
	os.Remove(filepath.Join(a.cfgDir, "running.txt"))
}

// rendered plays a song into a WAV, keeping the last few for seeking and replay.
func (a *App) rendered(rel, file, source string, model6581 bool) ([]byte, error) {
	dir := filepath.Join(a.root(), filepath.FromSlash(rel))
	songs, err := listSongs(dir)
	if err != nil {
		return nil, err
	}
	sf := songs[strings.ToLower(file)]
	if sf == nil {
		return nil, fmt.Errorf("song not found")
	}
	kind := "mus"
	if source == "SAX" {
		kind = "sax"
	}
	key := fmt.Sprintf("%s|%s|%s|%v|%s", rel, file, source, model6581, sf.signature(kind))
	a.wavMu.Lock()
	defer a.wavMu.Unlock()
	for _, c := range a.wavCache {
		if c.key == key {
			return c.wav, nil
		}
	}
	parts, mx, me, err := songParts(dir, sf, source)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("no music in this song")
	}
	wav := renderSong(parts, mx, model6581, me)
	a.wavCache = append(a.wavCache, wavEntry{key, wav})
	if len(a.wavCache) > 3 {
		a.wavCache = a.wavCache[1:]
	}
	return wav, nil
}

type wavEntry struct {
	key string
	wav []byte
}

// roots lists the drives on Windows, or / elsewhere.
func roots() []string {
	if runtime.GOOS != "windows" {
		h, _ := os.UserHomeDir()
		return []string{"/", h}
	}
	var out []string
	for c := 'C'; c <= 'Z'; c++ {
		p := string(c) + `:\`
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	if h, err := os.UserHomeDir(); err == nil {
		out = append(out, h)
	}
	return out
}

// showWindow brings the open window to the front, or opens one if there is
// none, so clicking the tray icon twice never makes two windows.
func (a *App) showWindow(url string) {
	a.mu.Lock()
	open := a.windows > 0
	opening := !open && time.Since(a.lastOpen) < 6*time.Second // one is on its way
	if !open && !opening {
		a.lastOpen = time.Now()
	}
	a.mu.Unlock()
	if (open || opening) && focusWindow() {
		return
	}
	if opening {
		return // a quick second click: the first window is still starting
	}
	if open {
		// couldn't reach it from here: ask the open window to come forward itself
		a.tellWindows("focus")
		return
	}
	openWindow(url, a.cfgDir)
}

// openWindow shows the app in its own window: Microsoft Edge in app mode
// (no tabs or address bar), else a tab in the default browser.
func openWindow(url, cfgDir string) {
	switch runtime.GOOS {
	case "windows":
		var cands []string
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
			if d := os.Getenv(env); d != "" {
				cands = append(cands, filepath.Join(d, "Microsoft", "Edge", "Application", "msedge.exe"))
			}
		}
		for _, c := range cands {
			if _, err := os.Stat(c); err == nil {
				prof := filepath.Join(cfgDir, "window")
				if exec.Command(c, "--app="+url, "--window-size=1360,880", "--user-data-dir="+prof, "--no-first-run").Start() == nil {
					return
				}
			}
		}
		exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		exec.Command("open", url).Start()
	default:
		fmt.Println(AppName + " is running at", url)
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "match" {
		os.Exit(runCLI(os.Args[2:]))
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		cfg = "."
	}
	cfgDir := filepath.Join(cfg, "cgsc-indexer")
	os.MkdirAll(cfgDir, 0755)
	if lf, err := os.OpenFile(filepath.Join(cfgDir, "cgsc-indexer.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644); err == nil {
		log.SetOutput(lf)
	}
	backupRoot = filepath.Join(cfgDir, "backups")
	a := &App{quitCh: make(chan struct{}), cfgDir: cfgDir, mb: newMB(filepath.Join(cfgDir, "musicbrainz-cache.json")),
		web: &webWindow{dir: filepath.Join(cfgDir, "search")}}
	a.web.logf = a.logf
	if d, err := os.ReadFile(filepath.Join(cfgDir, "settings.json")); err == nil {
		json.Unmarshal(d, &a.settings)
	}
	a.applySettings()
	a.mb.Notify = func(msg string) { a.logf("%s", msg) }
	if v := os.Getenv("CGSCIDX_OWN_MB"); v != "" { // for testing
		a.mb.SetServer(v, os.Getenv("CGSCIDX_OWN_KEY"))
	}
	if len(os.Args) > 1 {
		if st, err := os.Stat(os.Args[1]); err == nil && st.IsDir() {
			a.settings.Archive = filepath.Clean(os.Args[1])
		}
	}
	port := "26464"
	if p := os.Getenv("CGSCIDX_PORT"); p != "" {
		port = p
	}
	lockPath := filepath.Join(cfgDir, "running.txt")
	if old, err := os.ReadFile(lockPath); err == nil {
		oldURL := strings.TrimSpace(string(old))
		if strings.HasPrefix(oldURL, "http://127.0.0.1:") {
			c := &http.Client{Timeout: 2 * time.Second}
			// the same version already running (in the tray, say): open its window and stop here
			if resp, err := c.Get(oldURL + "api/state"); err == nil {
				var st struct{ Version string }
				json.NewDecoder(resp.Body).Decode(&st)
				resp.Body.Close()
				if st.Version == Version {
					if r2, err := c.Post(oldURL+"api/show", "application/json", strings.NewReader("{}")); err == nil {
						r2.Body.Close()
						return
					}
				}
			}
			// another version: close it, this one takes over
			if resp, err := c.Post(oldURL+"api/quit", "application/json", strings.NewReader("{}")); err == nil {
				resp.Body.Close()
				time.Sleep(3500 * time.Millisecond)
			}
		}
	}
	// the old copy needs a moment to let go of the port
	var ln net.Listener
	for try := 0; try < 10; try++ {
		if ln, err = net.Listen("tcp", "127.0.0.1:"+port); err == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0") // port taken: any free one
		if err != nil {
			log.Fatal(err)
		}
	}
	url := "http://" + ln.Addr().String() + "/"
	os.WriteFile(lockPath, []byte(url), 0644)
	log.Println("listening on", url)
	if os.Getenv("CGSCIDX_LOGSTDERR") != "" {
		log.SetOutput(os.Stderr)
	}
	go a.showWindow(url)

	go func() { log.Fatal(http.Serve(ln, a.routes())) }()
	// closing the window (X): its live connection drops (and it says so as it
	// closes; a reload reconnects at once, so allow a few seconds). Then quit -
	// unless the program stays in the tray, which is the default.
	go func() {
		start := time.Now()
		for range time.Tick(time.Second) {
			if a.keepsRunning() || os.Getenv("CGSCIDX_STAY") != "" {
				continue
			}
			a.mu.Lock()
			wins, ever, closed, last := a.windows, a.everOpen, a.closedAt, a.lastPing
			a.mu.Unlock()
			gone := wins == 0 && ever && !closed.IsZero() && time.Since(closed) > 4*time.Second && last.Before(closed.Add(time.Second))
			never := !ever && time.Since(start) > 3*time.Minute
			if gone || never {
				log.Println("window closed: quitting")
				a.quitApp()
				return
			}
		}
	}()
	runTray(a, url)
	a.shutdown()
}
