package main

// Import and reconcile. Two kinds of zip come in:
//
//   - index files (Export Index Files, or a curator's published catalog):
//     every folder's index.csv, under the collection's own folder name, and a
//     catalog.json when the curator published it;
//   - changes (Export My Changes): changes.csv, one line per field a
//     contributor changed, with the value it had in the catalog they started
//     from (their baseline) and the value they gave it.
//
// Nothing is written until the person decides. A field that only fills a
// blank goes in by itself; a field that would replace a value is a conflict,
// shown with both sides (like Windows' "replace or skip" when copying files):
// keep mine, take theirs, or edit. Songs the curator marked Verified always
// come up for review. With a changes file the merge is three-way: only the
// fields the contributor changed from their baseline count, so a BPM someone
// timed can't disturb anything else, and an old value of theirs can't undo a
// newer one of the curator's.

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// mergeFields are what a merge compares, field by field: the tags, the crop,
// and the match (MATCH stands for the whole match: matchFollow go with it).
var mergeFields = append(append([]string{}, TagTypes...), "CROP", "MATCH")

var matchFollow = []string{"MATCH_DATE", "MB_ID", "MB_TYPE", "MB_SCORE", "Q_TITLE", "Q_ARTIST"}

var fieldLabel = map[string]string{"TK": "Track", "TI": "Title", "AR": "Artist", "AL": "Album", "YR": "Year",
	"RD": "Released", "SD": "SID Date", "GN": "Genre", "BP": "BPM", "CO": "Composer", "LY": "Lyricist",
	"AN": "Arranger", "SY": "Synced By", "CROP": "Picture Crop", "MATCH": "Match"}

// catalogInfo is catalog.json: what a curator's published catalog says of itself.
type catalogInfo struct {
	Catalog   string `json:"catalog"`
	Version   string `json:"version"`
	Curator   string `json:"curator"`
	Published bool   `json:"published"`
}

// theirSong is one song as the zip has it.
type theirSong struct {
	folder, file, source, md5 string
	vals                      map[string]string // the fields they give
	old                       map[string]string // changes: the value in their baseline
	by, date                  string
}

// CField is one field of a conflict.
type CField struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Mine   string `json:"mine"`
	Theirs string `json:"theirs"`
	Base   string `json:"base,omitempty"` // changes: what it was in their baseline
	Stale  bool   `json:"stale"`          // you changed it since their baseline
}

// Conflict is a song where taking theirs would replace something of yours.
type Conflict struct {
	Key      string   `json:"key"`
	Folder   string   `json:"folder"`
	File     string   `json:"file"`
	Source   string   `json:"source"`
	Title    string   `json:"title"`
	Text     string   `json:"text"`
	PIC      string   `json:"pic"`
	Verified bool     `json:"verified"`
	QTitle   string   `json:"qTitle"`  // the title and artist read from the song,
	QArtist  string   `json:"qArtist"` // for a web search to compare with
	By       string   `json:"by"`
	Date     string   `json:"date"`
	Fields   []CField `json:"fields"`
}

type fill struct {
	key, folder, file, source string
	field, val                string
	by                        string
}

// ImportSession is one zip being reconciled, until it's applied or dropped.
type ImportSession struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind"` // "index" or "changes"
	From        string     `json:"from"` // who: the contributor, or the curator
	Base        string     `json:"base"` // changes: the catalog version they started from
	Version     string     `json:"version"`
	Published   bool       `json:"published"`
	Songs       int        `json:"songs"`     // songs in the zip that you have
	Fills       int        `json:"fills"`     // fields that only fill a blank
	FillSongs   int        `json:"fillSongs"` // songs those are in
	Same        int        `json:"same"`      // songs where nothing differs
	Different   int        `json:"different"` // same name, different music: left alone
	NotHere     int        `json:"notHere"`   // songs you don't have
	Missing     []string   `json:"missing"`   // folders you don't have
	ToScan      []string   `json:"toScan"`    // your folders not scanned yet (scanned first)
	Conflicts   []Conflict `json:"conflicts"`
	VerifiedSet int        `json:"verifiedSet"` // published catalogs: songs it marks verified
	KeptBefore  int        `json:"keptBefore"`  // fields you kept yours for when this came in before
	kept        map[string]bool
	decided     map[string]bool // conflicts already applied one by one
	fills       []fill
	theirs      map[string]*theirSong
	raw         []byte
}

var (
	sessMu   sync.Mutex
	sessions = map[string]*ImportSession{}
)

func songKey(folder, file, source string) string {
	return folder + "|" + strings.ToLower(file) + "|" + source
}

// analyzeImport reads a zip and works out, without changing anything, what
// would fill blanks and what would conflict with your catalog.
// keptKey names one suggestion someone turned down: the song, the field and
// the value offered. The same offer isn't asked again.
func keptKey(songKey, field, val string) string { return songKey + "|" + field + "|" + val }

func analyzeImport(root string, data []byte, me string, kept map[string]bool) (*ImportSession, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("that isn't a zip file")
	}
	s := &ImportSession{theirs: map[string]*theirSong{}, raw: data, kept: kept, decided: map[string]bool{}}
	b := make([]byte, 8)
	rand.Read(b)
	s.ID = hex.EncodeToString(b)
	for _, f := range zr.File {
		name := path.Clean(strings.ReplaceAll(f.Name, `\`, "/"))
		switch path.Base(name) {
		case "catalog.json":
			if d, err := readZipFile(f); err == nil {
				var ci catalogInfo
				if json.Unmarshal(d, &ci) == nil {
					s.Version, s.Published, s.From = ci.Version, ci.Published, ci.Curator
				}
			}
		case "changes.csv":
			s.Kind = "changes"
			if err := s.readChanges(f); err != nil {
				return nil, err
			}
		}
	}
	if s.Kind == "" {
		s.Kind = "index"
		missing := map[string]bool{}
		for _, f := range zr.File {
			name := path.Clean(strings.ReplaceAll(f.Name, `\`, "/"))
			if path.Base(name) != IndexName || strings.HasPrefix(name, "../") || strings.HasPrefix(name, "/") {
				continue
			}
			rel := zipFolder(root, path.Dir(name))
			if _, err := safeRel(rel); err != nil || rel == "" {
				continue
			}
			if !isDir(filepath.Join(root, filepath.FromSlash(rel))) {
				missing[rel] = true
				continue
			}
			rows, err := readZipCSV(f)
			if err != nil {
				continue
			}
			for _, r := range rows {
				t := &theirSong{folder: rel, file: r["FILE"], source: r["SOURCE"], md5: r["MUS_MD5"], vals: map[string]string{}}
				for _, c := range append(append(append([]string{}, mergeFields...), matchFollow...), "PIC", "VERIFIED") {
					t.vals[c] = r[c]
				}
				s.theirs[songKey(rel, t.file, t.source)] = t
			}
		}
		for m := range missing {
			s.Missing = append(s.Missing, m)
		}
		sort.Strings(s.Missing)
	}
	if len(s.theirs) == 0 && len(s.Missing) == 0 {
		return nil, fmt.Errorf("no songs in that zip: it should be from Export Index Files or Export My Changes")
	}
	s.compare(root)
	return s, nil
}

// zipFolder maps a zip's folder ("CGSC/DC_Starr") to one of yours: without
// the collection's own folder name when that's a folder you have.
func zipFolder(root, dir string) string {
	i := strings.Index(dir, "/")
	switch {
	case i > 0 && isDir(filepath.Join(root, filepath.FromSlash(dir[i+1:]))):
		return dir[i+1:]
	case dir != "." && isDir(filepath.Join(root, filepath.FromSlash(dir))):
		return dir
	case i > 0:
		return dir[i+1:]
	}
	return dir
}

// readChanges reads changes.csv: FOLDER, FILE, SOURCE, MUS_MD5, FIELD, OLD,
// NEW, BY, DATE, BASE.
func (s *ImportSession) readChanges(f *zip.File) error {
	d, err := readZipFile(f)
	if err != nil {
		return err
	}
	cr := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(d, []byte("\xef\xbb\xbf"))))
	cr.FieldsPerRecord = -1
	recs, err := cr.ReadAll()
	if err != nil || len(recs) < 1 {
		return fmt.Errorf("changes.csv can't be read")
	}
	col := map[string]int{}
	for i, h := range recs[0] {
		col[h] = i
	}
	get := func(rec []string, k string) string {
		if i, ok := col[k]; ok && i < len(rec) {
			return rec[i]
		}
		return ""
	}
	for _, rec := range recs[1:] {
		folder, file, source := get(rec, "FOLDER"), get(rec, "FILE"), get(rec, "SOURCE")
		field := get(rec, "FIELD")
		if file == "" || field == "VERIFIED" {
			continue // verifying is the curator's alone
		}
		if _, err := safeRel(folder); err != nil {
			continue
		}
		k := songKey(folder, file, source)
		t := s.theirs[k]
		if t == nil {
			t = &theirSong{folder: folder, file: file, source: source, md5: get(rec, "MUS_MD5"),
				vals: map[string]string{}, old: map[string]string{}, by: get(rec, "BY"), date: get(rec, "DATE")}
			s.theirs[k] = t
		}
		t.vals[field], t.old[field] = get(rec, "NEW"), get(rec, "OLD")
		if s.From == "" {
			s.From = t.by
		}
		if b := get(rec, "BASE"); b != "" {
			s.Base = b
		}
	}
	return nil
}

func same(a, b string) bool { return strings.TrimSpace(a) == strings.TrimSpace(b) }

// matchSummary describes a row's match in a few words, for the conflict view.
func matchSummary(v map[string]string) string {
	m := v["MATCH"]
	if m == "" {
		m = MatchPending
	}
	parts := []string{m}
	if v["MB_ID"] != "" {
		t := "recording"
		if v["MB_TYPE"] == "work" {
			t = "composition"
		}
		parts = append(parts, "MusicBrainz "+t+" "+v["MB_ID"][:min(8, len(v["MB_ID"]))])
	}
	if v["MATCH_DATE"] != "" {
		parts = append(parts, v["MATCH_DATE"])
	}
	return strings.Join(parts, ", ")
}

// compare sorts every field of theirs into same, fill or conflict.
func (s *ImportSession) compare(root string) {
	byFolder := map[string][]*theirSong{}
	for _, t := range s.theirs {
		byFolder[t.folder] = append(byFolder[t.folder], t)
	}
	folders := make([]string, 0, len(byFolder))
	for f := range byFolder {
		folders = append(folders, f)
	}
	sort.Strings(folders)
	for _, folder := range folders {
		dir := filepath.Join(root, filepath.FromSlash(folder))
		if !isDir(dir) {
			s.Missing = appendUnique(s.Missing, folder)
			continue
		}
		mine := map[string]Row{}
		rows, err := readCSV(filepath.Join(dir, IndexName))
		if err != nil {
			s.ToScan = append(s.ToScan, folder)
		}
		for _, r := range rows {
			mine[songKey(folder, r["FILE"], r["SOURCE"])] = r
		}
		ts := byFolder[folder]
		sort.Slice(ts, func(i, j int) bool { return ts[i].file < ts[j].file })
		for _, t := range ts {
			k := songKey(folder, t.file, t.source)
			m := mine[k]
			if m == nil && err == nil {
				s.NotHere++
				continue
			}
			if m == nil {
				m = Row{} // not scanned yet: everything of theirs fills a blank
			}
			s.Songs++
			if t.md5 != "" && m["MUS_MD5"] != "" && t.md5 != m["MUS_MD5"] {
				s.Different++
				continue
			}
			verified := m["VERIFIED"] == "Y"
			c := Conflict{Key: k, Folder: folder, File: t.file, Source: t.source, Title: firstNonEmpty(m["TI"], t.vals["TI"], t.file),
				Text: m["TEXT"], PIC: m["PIC"], Verified: verified, By: t.by, Date: t.date,
				QTitle: firstNonEmpty(m["Q_TITLE"], m["TI"], t.file), QArtist: m["Q_ARTIST"]}
			fills := 0
			for _, f := range mergeFields {
				tv, given := t.vals[f]
				if !given {
					continue
				}
				mv := m[f]
				if f == "MATCH" {
					if tv == "" || tv == MatchPending {
						continue // they have no match to offer
					}
					if same(mv, tv) && same(m["MB_ID"], t.vals["MB_ID"]) {
						continue
					}
					if mv == "" || mv == MatchPending {
						if verified {
							if s.kept[keptKey(k, f, t.vals["MATCH"]+"/"+t.vals["MB_ID"])] {
								s.KeptBefore++
								continue
							}
							c.Fields = append(c.Fields, CField{Name: f, Label: fieldLabel[f], Mine: matchSummary(m), Theirs: matchSummary(t.vals)})
						} else {
							s.fills = append(s.fills, fill{k, folder, t.file, t.source, f, tv, t.by})
							fills++
						}
						continue
					}
					if s.kept[keptKey(k, f, t.vals["MATCH"]+"/"+t.vals["MB_ID"])] {
						s.KeptBefore++
						continue
					}
					cf := CField{Name: f, Label: fieldLabel[f], Mine: matchSummary(m), Theirs: matchSummary(t.vals)}
					if t.old != nil {
						cf.Base = t.old["MATCH"]
						cf.Stale = !same(mv, t.old["MATCH"])
					}
					c.Fields = append(c.Fields, cf)
					continue
				}
				if f == "CROP" && t.vals["PIC"] != "" && t.vals["PIC"] != m["PIC"] {
					continue // their crop is for another picture
				}
				if same(mv, tv) {
					continue
				}
				if tv == "" && t.old == nil {
					continue // a blank in their whole catalog isn't a change
				}
				if mv == "" && !verified {
					s.fills = append(s.fills, fill{k, folder, t.file, t.source, f, cleanTagCol(f, tv), t.by})
					fills++
					continue
				}
				if s.kept[keptKey(k, f, cleanTagCol(f, tv))] {
					s.KeptBefore++ // turned down before: not asked again
					continue
				}
				cf := CField{Name: f, Label: fieldLabel[f], Mine: mv, Theirs: cleanTagCol(f, tv)}
				if t.old != nil {
					cf.Base = t.old[f]
					cf.Stale = !same(mv, t.old[f]) // you changed it after they started
				}
				c.Fields = append(c.Fields, cf)
			}
			if s.Published && t.vals["VERIFIED"] == "Y" && !verified {
				s.VerifiedSet++
			}
			if fills > 0 {
				s.Fills += fills
				s.FillSongs++
			}
			if len(c.Fields) > 0 {
				s.Conflicts = append(s.Conflicts, c)
			} else if fills == 0 {
				s.Same++
			}
		}
	}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// Decision is what the person chose for one conflict.
type Decision struct {
	Mode   string            `json:"mode"`   // "mine", "theirs" or "edit"
	Values map[string]string `json:"values"` // edit: the value to keep, per field
}

// ApplyReport says what an import did.
type ApplyReport struct {
	Filled  int `json:"filled"`
	Kept    int `json:"kept"`
	Taken   int `json:"taken"`
	Edited  int `json:"edited"`
	Scanned int `json:"scanned"`
	Songs   int `json:"songs"`
}

// apply writes the fills and the decisions, folder by folder, each index.csv
// backed up first, and adds a line per changed field to the import log.
func (s *ImportSession) apply(root string, decisions map[string]Decision, scan func(rel string) error, logPath, me string) (ApplyReport, error) {
	return s.applyOnly(root, decisions, nil, scan, logPath)
}

// keptFields lists, for the conflicts decided, the offers turned down (yours
// kept), so the same offer isn't asked again next time.
func (s *ImportSession) keptFields(decisions map[string]Decision, only map[string]bool) []string {
	var out []string
	for _, c := range s.Conflicts {
		if only != nil && !only[c.Key] {
			continue
		}
		d, ok := decisions[c.Key]
		if !ok || s.decided[c.Key] && only == nil {
			continue
		}
		t := s.theirs[c.Key]
		for _, cf := range c.Fields {
			keep := d.Mode == "mine" || d.Mode == ""
			if d.Mode == "edit" {
				ev, has := d.Values[cf.Name]
				keep = !has || ev == cf.Mine || (cf.Name == "MATCH" && ev != "theirs")
			}
			if !keep {
				continue
			}
			v := cf.Theirs
			if cf.Name == "MATCH" && t != nil {
				v = t.vals["MATCH"] + "/" + t.vals["MB_ID"]
			}
			out = append(out, keptKey(c.Key, cf.Name, v))
		}
	}
	return out
}

// applyOnly applies the decisions; with only set, just those conflicts (one
// decided in the Reconcile screen, applied right away) and no fills.
func (s *ImportSession) applyOnly(root string, decisions map[string]Decision, only map[string]bool, scan func(rel string) error, logPath string) (ApplyReport, error) {
	var rep ApplyReport
	type edit struct {
		vals   map[string]string
		follow bool // take their match's details too
		by     string
	}
	perFolder := map[string]map[string]*edit{}
	get := func(folder, k, by string) *edit {
		if perFolder[folder] == nil {
			perFolder[folder] = map[string]*edit{}
		}
		e := perFolder[folder][k]
		if e == nil {
			e = &edit{vals: map[string]string{}, by: by}
			perFolder[folder][k] = e
		}
		return e
	}
	for _, f := range s.fills {
		if only != nil {
			break
		}
		e := get(f.folder, f.key, f.by)
		e.vals[f.field] = f.val
		if f.field == "MATCH" {
			e.follow = true
		}
		rep.Filled++
	}
	for _, c := range s.Conflicts {
		if (only != nil && !only[c.Key]) || (only == nil && s.decided[c.Key]) {
			continue // not this time, or applied already
		}
		d, ok := decisions[c.Key]
		if !ok || d.Mode == "mine" || d.Mode == "" {
			rep.Kept++
			continue
		}
		t := s.theirs[c.Key]
		e := get(c.Folder, c.Key, c.By)
		for _, cf := range c.Fields {
			v := cf.Theirs
			if d.Mode == "edit" {
				ev, has := d.Values[cf.Name]
				if !has || ev == cf.Mine {
					continue // kept yours
				}
				if cf.Name == "MATCH" {
					if ev != "theirs" {
						continue
					}
				} else {
					v = cleanTagCol(cf.Name, ev)
				}
			}
			if cf.Name == "MATCH" {
				e.vals["MATCH"] = t.vals["MATCH"]
				e.follow = true
			} else {
				e.vals[cf.Name] = v
			}
		}
		if d.Mode == "edit" {
			rep.Edited++
		} else {
			rep.Taken++
		}
	}
	// a published catalog's Verified marks come in with it
	if s.Published && only == nil {
		for k, t := range s.theirs {
			if t.vals["VERIFIED"] == "Y" {
				get(t.folder, k, t.by).vals["VERIFIED"] = "Y"
			}
		}
	}
	var log [][]string
	now := time.Now().Format("2006-01-02 15:04")
	folders := make([]string, 0, len(perFolder))
	for f := range perFolder {
		folders = append(folders, f)
	}
	sort.Strings(folders)
	for _, folder := range folders {
		edits := perFolder[folder]
		idx := filepath.Join(root, filepath.FromSlash(folder), IndexName)
		if _, err := os.Stat(idx); err != nil {
			if err := scan(folder); err != nil {
				continue
			}
			rep.Scanned++
		}
		rows, err := readCSV(idx)
		if err != nil {
			continue
		}
		changed := false
		for _, r := range rows {
			k := songKey(folder, r["FILE"], r["SOURCE"])
			e := edits[k]
			if e == nil {
				continue
			}
			t := s.theirs[k]
			if t != nil && t.md5 != "" && r["MUS_MD5"] != "" && t.md5 != r["MUS_MD5"] {
				continue
			}
			for f, v := range e.vals {
				if r[f] == v {
					continue
				}
				log = append(log, []string{now, s.From, firstNonEmpty(e.by, s.From), folder, r["FILE"], f, r[f], v})
				r[f] = v
				changed = true
			}
			if e.follow && t != nil {
				for _, f := range matchFollow {
					if v, ok := t.vals[f]; ok {
						r[f] = v
					}
				}
			}
			rep.Songs++
		}
		if changed {
			backupIndex(root, folder)
			if err := writeCSV(idx, Columns, rows); err != nil {
				return rep, err
			}
		}
	}
	writeImportLog(logPath, log)
	return rep, nil
}

// writeImportLog adds lines to import-log.csv: when, from whom (the file), who
// suggested the change, where, which field, old and new.
func writeImportLog(p string, lines [][]string) {
	if p == "" || len(lines) == 0 {
		return
	}
	_, err := os.Stat(p)
	f, e := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if e != nil {
		return
	}
	defer f.Close()
	w := csv.NewWriter(f)
	w.UseCRLF = true
	if err != nil {
		f.WriteString("\xef\xbb\xbf")
		w.Write([]string{"WHEN", "FROM", "SUGGESTED BY", "FOLDER", "FILE", "FIELD", "OLD", "NEW"})
	}
	w.WriteAll(lines)
}

// ---------------------------------------------------------------- export my changes

// exportChanges compares your catalog with your baseline (the published
// catalog you last imported) and writes only what you changed, field by
// field, to CGSC_changes_<name>_<date>.zip beside the archive.
func exportChanges(root string, baseline []byte, baseVersion, me string) (string, int, int, error) {
	if len(baseline) == 0 {
		return "", 0, 0, fmt.Errorf("import the curator's published catalog first: your changes are what you changed from it")
	}
	zr, err := zip.NewReader(bytes.NewReader(baseline), int64(len(baseline)))
	if err != nil {
		return "", 0, 0, fmt.Errorf("the saved catalog can't be read: import the published catalog again")
	}
	base := map[string]Row{}
	for _, f := range zr.File {
		name := path.Clean(strings.ReplaceAll(f.Name, `\`, "/"))
		if path.Base(name) != IndexName {
			continue
		}
		rel := zipFolder(root, path.Dir(name))
		rows, err := readZipCSV(f)
		if err != nil {
			continue
		}
		for _, r := range rows {
			base[songKey(rel, r["FILE"], r["SOURCE"])] = r
		}
	}
	fields := append(append([]string{}, mergeFields...), matchFollow...)
	var out [][]string
	songs := 0
	now := time.Now().Format("2006-01-02 15:04")
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != IndexName {
			return nil
		}
		rel, _ := filepath.Rel(root, filepath.Dir(p))
		rel = filepath.ToSlash(rel)
		rows, err := readCSV(p)
		if err != nil {
			return nil
		}
		for _, r := range rows {
			b := base[songKey(rel, r["FILE"], r["SOURCE"])]
			if b == nil || (b["MUS_MD5"] != "" && r["MUS_MD5"] != "" && b["MUS_MD5"] != r["MUS_MD5"]) {
				continue
			}
			n := 0
			for _, f := range fields {
				if !same(r[f], b[f]) {
					out = append(out, []string{rel, r["FILE"], r["SOURCE"], r["MUS_MD5"], f, b[f], r[f], me, now, baseVersion})
					n++
				}
			}
			if n > 0 {
				songs++
			}
		}
		return nil
	})
	if err != nil {
		return "", 0, 0, err
	}
	if len(out) == 0 {
		return "", 0, 0, fmt.Errorf("you haven't changed anything since the catalog you imported")
	}
	var buf bytes.Buffer
	buf.WriteString("\xef\xbb\xbf")
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	w.Write([]string{"FOLDER", "FILE", "SOURCE", "MUS_MD5", "FIELD", "OLD", "NEW", "BY", "DATE", "BASE"})
	w.WriteAll(out)
	name := "CGSC_changes"
	if me != "" {
		name += "_" + fileSafe(me)
	}
	name += "_" + time.Now().Format("2006-01-02")
	dest := uniquePath(filepath.Join(filepath.Dir(filepath.Clean(root)), name), ".zip")
	f, err := os.Create(dest + ".tmp")
	if err != nil {
		return "", 0, 0, err
	}
	zw := zip.NewWriter(f)
	zf, _ := zw.Create("changes.csv")
	zf.Write(buf.Bytes())
	err = zw.Close()
	f.Close()
	if err != nil {
		os.Remove(dest + ".tmp")
		return "", 0, 0, err
	}
	if err := os.Rename(dest+".tmp", dest); err != nil {
		return "", 0, 0, err
	}
	return dest, songs, len(out), nil
}

func fileSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		case r == ' ' || r == '_' || r == '.':
			b.WriteRune('_')
		}
	}
	return b.String()
}

// uniquePath is base+ext, or base_2+ext, base_3+ext... whichever is free.
func uniquePath(base, ext string) string {
	p := base + ext
	for i := 2; ; i++ {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return p
		}
		p = fmt.Sprintf("%s_%d%s", base, i, ext)
	}
}

// ---------------------------------------------------------------- helpers

// cleanTagCol keeps imported tags within the .SAX rules; other columns as given.
func cleanTagCol(c, v string) string {
	for _, t := range TagTypes {
		if t == c {
			if c == "SD" {
				if n, ok := normalizeSD(v); ok {
					return n
				}
			}
			return cleanTag(v)
		}
	}
	if c == "Q_TITLE" || c == "Q_ARTIST" {
		return cleanTag(v)
	}
	return v
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func readZipFile(f *zip.File) ([]byte, error) {
	if f.UncompressedSize64 > 64<<20 {
		return nil, fmt.Errorf("too big")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 64<<20))
}

func readZipCSV(f *zip.File) ([]Row, error) {
	d, err := readZipFile(f)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp("", "cgsc-import-*.csv")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	tmp.Write(d)
	tmp.Close()
	return readCSV(tmp.Name())
}

// ---------------------------------------------------------------- proposals

// proposals collects suggested changes (a lookup's results, say) as the lines
// of a changes file, for someone to review with Import instead of having them
// written straight into the index files.
type proposals struct {
	mu    sync.Mutex
	by    string
	lines [][]string
	songs int
}

func (p *proposals) add(folder string, old, nw Row) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now().Format("2006-01-02 15:04")
	differs := false
	for _, f := range mergeFields {
		if v, ok := nw[f]; ok && v != "" && !same(v, old[f]) {
			differs = true
		}
	}
	if !differs {
		return // the same as it was (a lookup date alone isn't a change)
	}
	n := 0
	for _, f := range append(append([]string{}, mergeFields...), matchFollow...) {
		if v, ok := nw[f]; ok && !same(v, old[f]) && (v != "" || f == "MATCH") {
			p.lines = append(p.lines, []string{folder, old["FILE"], old["SOURCE"], old["MUS_MD5"], f, old[f], v, p.by, now, ""})
			n++
		}
	}
	if n > 0 {
		p.songs++
	}
}

// write saves the suggestions as a changes zip; "" if there are none.
func (p *proposals) write(dest string) (string, error) {
	if len(p.lines) == 0 {
		return "", nil
	}
	var buf bytes.Buffer
	buf.WriteString("\xef\xbb\xbf")
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	w.Write([]string{"FOLDER", "FILE", "SOURCE", "MUS_MD5", "FIELD", "OLD", "NEW", "BY", "DATE", "BASE"})
	w.WriteAll(p.lines)
	f, err := os.Create(dest)
	if err != nil {
		return "", err
	}
	zw := zip.NewWriter(f)
	zf, _ := zw.Create("changes.csv")
	zf.Write(buf.Bytes())
	err = zw.Close()
	f.Close()
	return dest, err
}
