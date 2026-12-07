package main

import (
	"crypto/md5"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const ticksPerSecond = 60

var Columns = []string{
	"FILE", "SOURCE", "PARTS", "PART_FILES", "FL", "VIDEO", "LYRICS",
	"TK", "TI", "AR", "AL", "YR", "RD", "GN", "BP", "CO", "LY", "AN", "SY",
	"LN", "ME", "LENGTH", "MX", "PI", "PIC", "PU", "WR",
	"MUS_MD5", "TEXT", "Q_TITLE", "Q_ARTIST", "MATCH", "MB_ID", "MB_SCORE",
	"SIG", "STATUS",
}

var TagTypes = []string{"TK", "TI", "AR", "AL", "YR", "RD", "GN", "BP", "CO", "LY", "AN", "SY"}

// MATCH values
const (
	MatchPending  = "pending"  // not looked up yet
	MatchAuto     = "auto"     // MusicBrainz match accepted automatically
	MatchReview   = "review"   // possible matches found; needs a person
	MatchNone     = "none"     // MusicBrainz found nothing
	MatchManual   = "manual"   // set by hand in the review screen
	MatchOriginal = "original" // original composition; no lookup
)

const IndexName = "index.csv"
const FoldersName = "folders.csv"

type Row map[string]string

func newRow() Row {
	r := Row{}
	for _, c := range Columns {
		r[c] = ""
	}
	return r
}

// ---------------------------------------------------------------- .MUS

type musInfo struct {
	lines    []string
	problems []string
}

func parseMus(d []byte) musInfo {
	var mi musInfo
	if len(d) < 8 {
		mi.problems = append(mi.problems, "too short")
		return mi
	}
	v := [3]int{}
	sum := 0
	for i := 0; i < 3; i++ {
		v[i] = int(d[2+i*2]) | int(d[3+i*2])<<8
		sum += v[i]
	}
	end := 8 + sum
	if end > len(d) {
		mi.problems = append(mi.problems, "voice lengths run past end of file")
		return mi
	}
	pos := 8
	for i := 0; i < 3; i++ {
		if v[i] < 2 || d[pos+v[i]-2] != 0x01 || d[pos+v[i]-1] != 0x4F {
			mi.problems = append(mi.problems, fmt.Sprintf("voice %d does not end in HLT", i+1))
		}
		pos += v[i]
	}
	mi.lines = petsciiLines(d[end:])
	return mi
}

// ---------------------------------------------------------------- .SAX

type saxInfo struct {
	sections map[string][]byte
	parts    map[int][]byte
	problems []string
}

func parseSax(d []byte) saxInfo {
	si := saxInfo{sections: map[string][]byte{}, parts: map[int][]byte{}}
	if len(d) < 6 || string(d[:3]) != "SAX" {
		si.problems = append(si.problems, "not a .SAX file")
		return si
	}
	if d[4] > 1 {
		si.problems = append(si.problems, fmt.Sprintf("needs reader version %d", d[4]))
	}
	pos := int(d[5])
	ended := false
	for pos+4 <= len(d) {
		typ := string(d[pos : pos+2])
		ln := int(d[pos+2]) | int(d[pos+3])<<8
		endv := pos + 4 + ln
		if endv > len(d) {
			si.problems = append(si.problems, "section "+typ+" cut short")
			endv = len(d)
		}
		val := d[pos+4 : endv]
		pos = endv
		if typ == "EN" {
			ended = true
			break
		}
		if typ == "PT" {
			if len(val) > 0 && val[0] >= 1 && val[0] <= 8 {
				if _, ok := si.parts[int(val[0])]; !ok {
					si.parts[int(val[0])] = val[1:]
				}
			}
			continue
		}
		if _, ok := si.sections[typ]; !ok {
			si.sections[typ] = val
		}
	}
	if !ended {
		si.problems = append(si.problems, "no EN section (file cut short)")
	}
	if _, ok := si.parts[1]; !ok {
		si.problems = append(si.problems, "no part 1")
	}
	return si
}

// ---------------------------------------------------------------- pictures

// picType returns the PI type for a classic picture file: 1 Koala, 2 Doodle.
func picType(size int64) int {
	switch size {
	case 10003:
		return 1
	case 9218:
		return 2
	}
	return 0
}

// ---------------------------------------------------------------- song text

var (
	reCredit  = regexp.MustCompile(`(?i)\b(SID|VOICE|VOICES|ARR|ARRG|ARRANGED|ARRANGEMENT|WDS|WORDS BY|LYRICS BY|STEREO|SIDRANGED|PROGRAMMED|ENTERED)\b|DC STAR`)
	reDate    = regexp.MustCompile(`(?i)\b(JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|SEPT|OCT|NOV|DEC)[A-Z]*\.?\s+'?(19|20)?\d\d\b|\b\d{1,2}/(\d{1,2}/)?\d{2,4}\b|^\s*(19|20)\d\d\s*$`)
	rePartSfx = regexp.MustCompile(`_[A-D]$`)
	reOrig    = regexp.MustCompile(`(?i)\bORIGINAL\b`)
	reBy      = regexp.MustCompile(`(?i)^[.\s]*(WRITTEN |PERFORMED |COMPOSED |MUSIC |AS PERFORMED )?BY[\s:\-]+(.+)$`)
	reLetters = regexp.MustCompile(`[A-Za-z]{2}`)
	reFileTag = regexp.MustCompile(`\s*\([^)]*\)\s*`)
)

type songGuess struct {
	title, artist string
	original      bool
}

func fileTitle(base string) string {
	t := rePartSfx.ReplaceAllString(base, "")
	t = reFileTag.ReplaceAllString(t, " ")
	t = strings.ReplaceAll(t, "_", " ")
	return titleCase(strings.ToUpper(strings.TrimSpace(t)))
}

// guessSong works out the title and artist to search for from the song's
// description text and file name.
// cleanArtist drops the arranger's own signature ("DC", "DCS", "DCSTARR")
// and stray single letters left over from text laid out in columns.
func cleanArtist(a, arranger string) string {
	if !strings.Contains(a, " ") && strings.Count(a, "-") >= 2 {
		a = strings.ReplaceAll(a, "-", " ")
	}
	arr := norm(arranger)
	var keep []string
	for _, w := range strings.Fields(a) {
		n := norm(w)
		if n == "" {
			continue
		}
		if arr != "" && ((len(n) <= 3 && strings.HasPrefix(arr, n)) || (len(n) >= 6 && len(arr) >= 6 && n[:6] == arr[:6])) {
			continue
		}
		if len(n) == 1 && !strings.EqualFold(w, "a") && !strings.EqualFold(w, "&") {
			continue
		}
		keep = append(keep, w)
	}
	out := strings.Trim(strings.Join(keep, " "), " .,:-&")
	if len(norm(out)) < 2 {
		return ""
	}
	return out
}

func guessSong(lines []string, base, arranger string) songGuess {
	g := songGuess{}
	ft := fileTitle(base)
	fn := norm(ft)
	titleIdx := -1
	for i, l := range lines {
		ln := norm(l)
		if ln == "" || reCredit.MatchString(l) {
			continue
		}
		if ln == fn {
			titleIdx = i
			g.title = l // same words as the file name, with the punctuation back
			break
		}
		if (len(fn) >= 5 && strings.Contains(ln, fn) && len(ln) <= len(fn)*3) ||
			(len(ln) >= 6 && strings.Contains(fn, ln) && len(ln)*10 >= len(fn)*6) {
			titleIdx = i // the title line, but with extra words: keep the file name
			break
		}
	}
	if g.title == "" {
		g.title = ft
	}
	g.title = titleCase(g.title)
	for _, l := range lines {
		if reOrig.MatchString(l) {
			g.original = true
		}
	}
	// artist: a BY line that is not the arranger's credit
	for i, l := range lines {
		if i == titleIdx || reCredit.MatchString(l) {
			continue
		}
		if m := reBy.FindStringSubmatch(l); m != nil {
			a := strings.TrimSpace(reDate.ReplaceAllString(m[2], ""))
			if a != "" && norm(a) != "" {
				g.artist = a
				break
			}
		}
	}
	// else the line right after the title, if it looks like a name
	if g.artist == "" && titleIdx >= 0 && titleIdx+1 < len(lines) {
		l := lines[titleIdx+1]
		if !reCredit.MatchString(l) && !reDate.MatchString(l) && !reOrig.MatchString(l) &&
			len(strings.Fields(l)) <= 6 && !strings.HasSuffix(strings.ToUpper(l), " BY") {
			g.artist = l
		}
	}
	// title from the file name: the first plain line that names someone
	if g.artist == "" && titleIdx < 0 {
		for _, l := range lines {
			if reCredit.MatchString(l) || reOrig.MatchString(l) || strings.Contains(strings.ToUpper(l), " BY") {
				continue
			}
			a := strings.TrimSpace(reDate.ReplaceAllString(l, ""))
			n := len(strings.Fields(a))
			if n >= 1 && n <= 6 && len(norm(a)) >= 3 && reLetters.MatchString(a) {
				g.artist = a
				break
			}
		}
	}
	g.artist = titleCase(cleanArtist(strings.Trim(g.artist, " .,:-"), arranger))
	return g
}

// ---------------------------------------------------------------- folders

var partExt = map[string]int{".mus": 1, ".str": 2, ".sa3": 3, ".sa4": 4, ".sa5": 5, ".sa6": 6, ".sa7": 7, ".sa8": 8}

type songFiles struct {
	base  string
	files map[string]string // lower ext -> real file name
	sizes map[string]int64
	mtime map[string]int64
}

// listSongs groups the files in one folder by song name.
func listSongs(dir string) (map[string]*songFiles, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	songs := map[string]*songFiles{}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if _, ok := partExt[ext]; !ok && ext != ".wds" && ext != ".pic" && ext != ".sax" {
			continue
		}
		base := name[:len(name)-len(ext)]
		key := strings.ToLower(base)
		sf := songs[key]
		if sf == nil {
			sf = &songFiles{base: base, files: map[string]string{}, sizes: map[string]int64{}, mtime: map[string]int64{}}
			songs[key] = sf
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		sf.files[ext] = name
		sf.sizes[ext] = info.Size()
		sf.mtime[ext] = info.ModTime().Unix()
		if ext == ".mus" || ext == ".sax" {
			sf.base = base
		}
	}
	// keep only names that are songs
	for k, sf := range songs {
		if sf.files[".mus"] == "" && sf.files[".sax"] == "" {
			delete(songs, k)
		}
	}
	return songs, nil
}

// signature changes whenever any file of the song is added, removed or changed.
func (sf *songFiles) signature(kind string) string {
	var exts []string
	for e := range sf.files {
		if kind == "sax" && e != ".sax" {
			continue
		}
		if kind == "mus" && e == ".sax" {
			continue
		}
		exts = append(exts, e)
	}
	sort.Strings(exts)
	h := fnv.New64a()
	for _, e := range exts {
		fmt.Fprintf(h, "%s:%d:%d;", strings.ToLower(sf.files[e]), sf.sizes[e], sf.mtime[e])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func ticksToMSS(t int) string {
	s := t / ticksPerSecond
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func arrangerFor(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	var comps []string
	for _, p := range parts {
		if p != "" && p != "." {
			comps = append(comps, p)
		}
	}
	if len(comps) > 0 && strings.EqualFold(comps[0], "music") {
		comps = comps[1:]
	}
	if len(comps) == 0 {
		return ""
	}
	return cleanTag(strings.ReplaceAll(comps[0], "_", " "))
}

// buildRowMus catalogs a song kept as loose files.
func buildRowMus(dir, rel string, sf *songFiles, lengths *SongLengths) Row {
	r := newRow()
	r["FILE"] = sf.base
	r["SOURCE"] = "MUS"
	var problems []string
	mus, err := os.ReadFile(filepath.Join(dir, sf.files[".mus"]))
	if err != nil {
		r["STATUS"] = "cannot read: " + err.Error()
		return r
	}
	mi := parseMus(mus)
	problems = append(problems, mi.problems...)

	partFiles := []string{sf.files[".mus"]}
	n := 2
	for ; n <= 8; n++ {
		ext := ".str"
		if n > 2 {
			ext = fmt.Sprintf(".sa%d", n)
		}
		fn, ok := sf.files[ext]
		if !ok {
			break
		}
		pd, err := os.ReadFile(filepath.Join(dir, fn))
		if err == nil {
			for _, p := range parseMus(pd).problems {
				problems = append(problems, strings.ToUpper(ext[1:])+": "+p)
			}
		}
		partFiles = append(partFiles, fn)
	}
	var stray []string
	for e, pn := range partExt {
		if pn >= n && sf.files[e] != "" {
			stray = append(stray, e)
		}
	}
	if len(stray) > 0 {
		sort.Strings(stray)
		problems = append(problems, "parts after a gap ignored: "+strings.Join(stray, " "))
	}
	parts := len(partFiles)
	lyrics := sf.files[".wds"] != ""
	listed := append([]string{}, partFiles...)
	if lyrics {
		listed = append(listed, sf.files[".wds"])
	}
	if pf := sf.files[".pic"]; pf != "" {
		r["PIC"] = pf
		if t := picType(sf.sizes[".pic"]); t > 0 {
			r["PI"] = strconv.Itoa(t)
		} else {
			problems = append(problems, fmt.Sprintf("picture is not Koala or Doodle (%d bytes)", sf.sizes[".pic"]))
		}
	}
	fl := parts - 1
	if lyrics {
		fl |= 0x20
	}
	sum := md5.Sum(mus)
	r["PARTS"] = strconv.Itoa(parts)
	r["PART_FILES"] = strings.Join(listed, ";")
	r["FL"] = fmt.Sprintf("%02X", fl)
	r["VIDEO"] = "unknown"
	if lyrics {
		r["LYRICS"] = "Y"
	}
	r["MUS_MD5"] = hex.EncodeToString(sum[:])
	r["TEXT"] = strings.Join(mi.lines, " | ")
	g := guessSong(mi.lines, sf.base, arrangerFor(rel))
	r["Q_TITLE"] = cleanTag(g.title)
	r["Q_ARTIST"] = cleanTag(g.artist)
	r["TI"] = r["Q_TITLE"]
	r["AN"] = arrangerFor(rel)
	if g.original {
		r["MATCH"] = MatchOriginal
		r["CO"] = r["AN"]
	} else {
		r["MATCH"] = MatchPending
	}
	if lengths != nil {
		if t, ok := lengths.lookup(r["MUS_MD5"], filepath.ToSlash(filepath.Join(rel, sf.files[".mus"]))); ok {
			r["LN"] = strconv.Itoa(t)
			r["LENGTH"] = ticksToMSS(t)
		}
	}
	r["SIG"] = sf.signature("mus")
	if len(problems) == 0 {
		r["STATUS"] = "OK"
	} else {
		r["STATUS"] = strings.Join(problems, "; ")
	}
	return r
}

func three(v []byte) (int, bool) {
	if len(v) != 3 {
		return 0, false
	}
	return int(v[0]) | int(v[1])<<8 | int(v[2])<<16, true
}

// buildRowSax catalogs a .SAX file; its tags are taken as they are.
func buildRowSax(dir, rel string, sf *songFiles, lengths *SongLengths) Row {
	r := newRow()
	r["FILE"] = sf.base
	r["SOURCE"] = "SAX"
	d, err := os.ReadFile(filepath.Join(dir, sf.files[".sax"]))
	if err != nil {
		r["STATUS"] = "cannot read: " + err.Error()
		return r
	}
	si := parseSax(d)
	problems := si.problems
	for _, t := range TagTypes {
		if v, ok := si.sections[t]; ok {
			r[t] = cleanTag(string(v))
		}
	}
	if v, ok := si.sections["WR"]; ok {
		r["WR"] = cleanTag(string(v))
	}
	var ps []int
	for n := range si.parts {
		ps = append(ps, n)
	}
	sort.Ints(ps)
	var pl []string
	for _, n := range ps {
		pl = append(pl, fmt.Sprintf("PT%d", n))
	}
	r["PARTS"] = strconv.Itoa(len(ps))
	r["PART_FILES"] = strings.Join(pl, ";")
	r["VIDEO"] = "unknown"
	if fl, ok := si.sections["FL"]; ok && len(fl) == 1 {
		r["FL"] = fmt.Sprintf("%02X", fl[0])
		switch (fl[0] >> 3) & 3 {
		case 1:
			r["VIDEO"] = "PAL"
		case 2:
			r["VIDEO"] = "NTSC"
		}
	}
	if _, ok := si.sections["WD"]; ok {
		r["LYRICS"] = "Y"
	}
	if v, ok := si.sections["MX"]; ok {
		var mx []string
		for _, b := range v {
			mx = append(mx, strconv.Itoa(int(b)))
		}
		r["MX"] = strings.Join(mx, ";")
	}
	if v := si.sections["PI"]; len(v) > 0 {
		r["PI"] = strconv.Itoa(int(v[0]))
		r["PIC"] = "(in .SAX)"
	}
	if v := si.sections["PU"]; len(v) > 0 {
		r["PU"] = strconv.Itoa(int(v[0]))
	}
	p1 := si.parts[1]
	var lines []string
	if len(p1) > 0 {
		sum := md5.Sum(p1)
		r["MUS_MD5"] = hex.EncodeToString(sum[:])
		lines = parseMus(p1).lines
		r["TEXT"] = strings.Join(lines, " | ")
	}
	if t, ok := three(si.sections["LN"]); ok {
		r["LN"] = strconv.Itoa(t)
		r["LENGTH"] = ticksToMSS(t)
	} else if lengths != nil && r["MUS_MD5"] != "" {
		if t, ok := lengths.lookup(r["MUS_MD5"], ""); ok {
			r["LN"] = strconv.Itoa(t)
			r["LENGTH"] = ticksToMSS(t)
		}
	}
	if t, ok := three(si.sections["ME"]); ok {
		r["ME"] = strconv.Itoa(t)
	}
	g := guessSong(lines, sf.base, arrangerFor(rel))
	if r["TI"] == "" {
		r["TI"] = cleanTag(g.title)
	}
	r["Q_TITLE"] = r["TI"]
	r["Q_ARTIST"] = r["AR"]
	if r["Q_ARTIST"] == "" {
		r["Q_ARTIST"] = cleanTag(g.artist)
	}
	if r["AN"] == "" {
		r["AN"] = arrangerFor(rel)
	}
	if r["AR"] != "" || r["AL"] != "" {
		r["MATCH"] = MatchManual // the .SAX already carries tags
	} else {
		r["MATCH"] = MatchPending
	}
	r["SIG"] = sf.signature("sax")
	if len(problems) == 0 {
		r["STATUS"] = "OK"
	} else {
		r["STATUS"] = strings.Join(problems, "; ")
	}
	return r
}

// ---------------------------------------------------------------- CSV

func readCSV(path string) ([]Row, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cr := csv.NewReader(f)
	cr.FieldsPerRecord = -1
	recs, err := cr.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 {
		return nil, nil
	}
	hdr := recs[0]
	if len(hdr) > 0 {
		hdr[0] = strings.TrimPrefix(hdr[0], "\ufeff")
	}
	var rows []Row
	for _, rec := range recs[1:] {
		r := newRow()
		for i, h := range hdr {
			if i < len(rec) {
				r[h] = rec[i]
			}
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func writeCSV(path string, cols []string, rows []Row) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	f.WriteString("\ufeff") // so Excel reads UTF-8
	cw := csv.NewWriter(f)
	cw.UseCRLF = true
	cw.Write(cols)
	for _, r := range rows {
		rec := make([]string, len(cols))
		for i, c := range cols {
			rec[i] = r[c]
		}
		cw.Write(rec)
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		f.Close()
		return err
	}
	f.Close()
	return os.Rename(tmp, path)
}

// ---------------------------------------------------------------- song lengths

type SongLengths struct {
	byMD5  map[string]int
	byPath map[string]int
}

var reSL = regexp.MustCompile(`^([0-9a-fA-F]{32})\s*=\s*(\d+):(\d+)(?:\.(\d+))?`)

func loadSongLengths(path string) *SongLengths {
	d, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	sl := &SongLengths{byMD5: map[string]int{}, byPath: map[string]int{}}
	last := ""
	for _, line := range strings.Split(string(d), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, ";") {
			last = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(line[1:]), "\\", "/"))
			continue
		}
		m := reSL.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		mm, _ := strconv.Atoi(m[2])
		ss, _ := strconv.Atoi(m[3])
		t := (mm*60 + ss) * ticksPerSecond
		if m[4] != "" {
			f, _ := strconv.ParseFloat("0."+m[4], 64)
			t += int(f*ticksPerSecond + 0.5)
		}
		sl.byMD5[strings.ToLower(m[1])] = t
		if last != "" {
			sl.byPath[last] = t
		}
	}
	return sl
}

func (sl *SongLengths) lookup(md5hex, rel string) (int, bool) {
	if t, ok := sl.byMD5[md5hex]; ok {
		return t, true
	}
	if rel == "" {
		return 0, false
	}
	p := "/" + strings.ToLower(strings.TrimLeft(rel, "/"))
	for k, v := range sl.byPath {
		if strings.HasSuffix(k, p) || strings.HasSuffix(p, k) {
			return v, true
		}
	}
	return 0, false
}

// findSongLengths looks for a Songlengths file in the archive's top folder
// or its DOCUMENTS folder.
func findSongLengths(root string) string {
	for _, d := range []string{root, filepath.Join(root, "DOCUMENTS"), filepath.Join(root, "Documents")} {
		ents, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), "songlengths") {
				return filepath.Join(d, e.Name())
			}
		}
	}
	return ""
}

func readFile(dir, name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(dir, name))
}
