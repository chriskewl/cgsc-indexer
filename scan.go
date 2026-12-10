package main

import (
	"os"
	"time"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type FolderStatus struct {
	Folder   string `json:"folder"`   // relative path, "/" separated, "." for the top
	Songs    int    `json:"songs"`    // songs on disk
	Indexed  bool   `json:"indexed"`  // has an INDEX.CSV
	Changed  int    `json:"changed"`  // songs added, removed or changed since the last scan
	Matched  int    `json:"matched"`  // auto + manual + original
	Review   int    `json:"review"`   // review + none
	Pending  int    `json:"pending"`  // not looked up yet
	Stereo   int    `json:"stereo"`
	Lyrics   int    `json:"lyrics"`
	Pictures int    `json:"pictures"`
	Problems int    `json:"problems"`
}

func isMatched(m string) bool {
	return m == MatchAuto || m == MatchManual || m == MatchOriginal
}

// songFolders lists every folder under root that holds songs.
func songFolders(root string) []string {
	var out []string
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if p != root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		songs, err := listSongs(p)
		if err == nil && len(songs) > 0 {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out
}

func rowKey(r Row) string { return strings.ToLower(r["FILE"]) + "|" + r["SOURCE"] }

// songKinds returns the rows a song produces: one for a .SAX, one for loose files.
func songKinds(sf *songFiles) []string {
	var k []string
	if sf.files[".sax"] != "" {
		k = append(k, "sax")
	}
	if sf.files[".mus"] != "" {
		k = append(k, "mus")
	}
	return k
}

func kindSource(kind string) string { return strings.ToUpper(kind) }

// folderStatus compares the files on disk with the folder's INDEX.CSV.
func folderStatus(root, rel string) FolderStatus {
	dir := filepath.Join(root, filepath.FromSlash(rel))
	fs := FolderStatus{Folder: rel}
	songs, _ := listSongs(dir)
	old, err := readCSV(filepath.Join(dir, IndexName))
	fs.Indexed = err == nil
	oldBy := map[string]Row{}
	for _, r := range old {
		oldBy[rowKey(r)] = r
	}
	seen := map[string]bool{}
	for _, sf := range songs {
		for _, k := range songKinds(sf) {
			fs.Songs++
			key := strings.ToLower(sf.base) + "|" + kindSource(k)
			seen[key] = true
			o, ok := oldBy[key]
			if !ok || o["SIG"] != sf.signature(k) || o["IDX"] != RowVersion {
				fs.Changed++
			}
		}
	}
	for k := range oldBy {
		if !seen[k] {
			fs.Changed++ // removed
		}
	}
	for _, r := range old {
		countRow(&fs, r)
	}
	return fs
}

func countRow(fs *FolderStatus, r Row) {
	switch {
	case isMatched(r["MATCH"]):
		fs.Matched++
	case r["MATCH"] == MatchReview || r["MATCH"] == MatchNone:
		fs.Review++
	default:
		fs.Pending++
	}
	if n, _ := strconv.Atoi(r["PARTS"]); n >= 2 {
		fs.Stereo++
	}
	if r["LYRICS"] == "Y" {
		fs.Lyrics++
	}
	if r["PIC"] != "" {
		fs.Pictures++
	}
	if r["STATUS"] != "OK" {
		fs.Problems++
	}
}

type ScanResult struct {
	Added, Updated, Unchanged, Removed int
}

// keepFromOld carries a person's or MusicBrainz's work over to a rebuilt row
// when the song is still the same song.
func keepFromOld(old, nw Row) {
	sameMusic := old["MUS_MD5"] != "" && old["MUS_MD5"] == nw["MUS_MD5"]
	sameQuery := norm(old["Q_TITLE"]) == norm(nw["Q_TITLE"]) && norm(old["Q_ARTIST"]) == norm(nw["Q_ARTIST"])
	if old["MATCH"] == "" || old["MATCH"] == MatchPending {
		return
	}
	// an "original" the old, looser detection set by itself (no artist, composer =
	// arranger) and that the text doesn't back up: look it up like any other song
	autoOriginal := old["MATCH"] == MatchOriginal && old["AR"] == "" && old["CO"] == old["AN"] && nw["MATCH"] != MatchOriginal
	if autoOriginal {
		return
	}
	// a lookup that found only maybes (or nothing), made with search terms this version
	// reads differently: look it up again with the new ones
	if (old["MATCH"] == MatchReview || old["MATCH"] == MatchNone) && !sameQuery {
		return
	}
	byHand := old["MATCH"] == MatchManual || old["MATCH"] == MatchOriginal
	if !sameMusic && !sameQuery && !byHand {
		return // a different song now: look it up again (hand-set tags are always kept)
	}
	fromSax := nw["SOURCE"] == "SAX"
	for _, t := range TagTypes {
		if fromSax && nw[t] != "" {
			continue // tags inside a .SAX win
		}
		if old[t] != "" {
			nw[t] = old[t]
		}
	}
	for _, c := range []string{"MATCH", "MATCH_DATE", "VERIFIED", "MB_ID", "MB_TYPE", "MB_SCORE", "Q_TITLE", "Q_ARTIST"} {
		nw[c] = old[c]
	}
	if sameMusic && nw["LN"] == "" && old["LN"] != "" {
		nw["LN"], nw["LENGTH"] = old["LN"], old["LENGTH"]
	}
	if sameMusic && nw["ME"] == "" && old["ME"] != "" {
		nw["ME"] = old["ME"]
	}
}

// scanFolder (re)builds one folder's INDEX.CSV. Songs whose files have not
// changed keep their rows exactly as they were.
func scanFolder(root, rel string, lengths *SongLengths, force bool) (ScanResult, error) {
	var res ScanResult
	dir := filepath.Join(root, filepath.FromSlash(rel))
	songs, err := listSongs(dir)
	if err != nil {
		return res, err
	}
	idx := filepath.Join(dir, IndexName)
	old, _ := readCSV(idx)
	oldBy := map[string]Row{}
	for _, r := range old {
		oldBy[rowKey(r)] = r
	}
	var keys []string
	for k := range songs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var rows []Row
	seen := map[string]bool{}
	for _, k := range keys {
		sf := songs[k]
		for _, kind := range songKinds(sf) {
			key := strings.ToLower(sf.base) + "|" + kindSource(kind)
			seen[key] = true
			o, had := oldBy[key]
			if had && !force && o["SIG"] == sf.signature(kind) && o["IDX"] == RowVersion {
				rows = append(rows, o)
				res.Unchanged++
				continue
			}
			var r Row
			if kind == "sax" {
				r = buildRowSax(dir, rel, sf, lengths)
			} else {
				r = buildRowMus(dir, rel, sf, lengths)
			}
			if had {
				keepFromOld(o, r)
				// keep the album art someone chose, if that picture is still there
				if kind == "mus" && o["PIC"] != "" && o["PIC"] != r["PIC"] {
					setPictures(r, dir, sf.pics, o["PIC"])
				}
				// and the crop someone chose, while it's the same picture
				if kind == "mus" && o["CROP"] != "" && o["PIC"] == r["PIC"] {
					r["CROP"] = o["CROP"]
				}
				res.Updated++
			} else {
				res.Added++
			}
			rows = append(rows, r)
		}
	}
	for k := range oldBy {
		if !seen[k] {
			res.Removed++
		}
	}
	if res.Added == 0 && res.Updated == 0 && res.Removed == 0 {
		return res, nil // nothing changed: leave the file alone
	}
	backupIndex(root, rel)
	if len(rows) == 0 {
		os.Remove(idx)
		return res, nil
	}
	return res, writeCSV(idx, Columns, rows)
}

var folderCols = []string{"FOLDER", "CSV", "SONGS", "STEREO", "LYRICS", "PICTURES", "MATCHED", "REVIEW", "PENDING", "PROBLEMS"}

// writeFolders rebuilds FOLDERS.CSV from every INDEX.CSV in the archive.
func writeFolders(root string) error {
	var rows []Row
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.EqualFold(d.Name(), IndexName) {
			return nil
		}
		dir := filepath.Dir(p)
		rel, _ := filepath.Rel(root, dir)
		rel = filepath.ToSlash(rel)
		recs, err := readCSV(p)
		if err != nil {
			return nil
		}
		fs := FolderStatus{Folder: rel}
		for _, r := range recs {
			fs.Songs++
			countRow(&fs, r)
		}
		csvRel := IndexName
		if rel != "." {
			csvRel = rel + "/" + IndexName
		}
		rows = append(rows, Row{
			"FOLDER": rel, "CSV": csvRel, "SONGS": strconv.Itoa(fs.Songs), "STEREO": strconv.Itoa(fs.Stereo),
			"LYRICS": strconv.Itoa(fs.Lyrics), "PICTURES": strconv.Itoa(fs.Pictures), "MATCHED": strconv.Itoa(fs.Matched),
			"REVIEW": strconv.Itoa(fs.Review), "PENDING": strconv.Itoa(fs.Pending), "PROBLEMS": strconv.Itoa(fs.Problems),
		})
		return nil
	})
	sort.Slice(rows, func(i, j int) bool { return strings.ToLower(rows[i]["FOLDER"]) < strings.ToLower(rows[j]["FOLDER"]) })
	return writeCSV(filepath.Join(root, FoldersName), folderCols, rows)
}

// backupRoot, set at startup, is where index.csv files are copied before they
// change: <backupRoot>/<date>/<archive folder>/<folder>/index.csv, the first
// change of each day for each folder. Nothing a scan or an edit does can lose
// the work in an index.csv for good.
var backupRoot string

func backupIndex(root, rel string) {
	if backupRoot == "" {
		return
	}
	src := filepath.Join(root, filepath.FromSlash(rel), IndexName)
	d, err := os.ReadFile(src)
	if err != nil {
		return // nothing there yet
	}
	day := time.Now().Format("2006-01-02")
	dst := filepath.Join(backupRoot, day, sanitizeForPath(root), filepath.FromSlash(rel), IndexName)
	if _, err := os.Stat(dst); err == nil {
		return // already saved today
	}
	os.MkdirAll(filepath.Dir(dst), 0755)
	os.WriteFile(dst, d, 0644)
}

// sanitizeForPath turns an archive path like C:\Users\Chris\CGSC into one
// folder name, so backups of different archives don't mix.
func sanitizeForPath(p string) string {
	var b strings.Builder
	for _, r := range p {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

// updateRow changes one song's row in its folder's INDEX.CSV.
func updateRow(root, rel, file, source string, fn func(Row)) (Row, error) {
	idx := filepath.Join(root, filepath.FromSlash(rel), IndexName)
	rows, err := readCSV(idx)
	if err != nil {
		return nil, err
	}
	var hit Row
	for _, r := range rows {
		if strings.EqualFold(r["FILE"], file) && r["SOURCE"] == source {
			fn(r)
			hit = r
		}
	}
	if hit == nil {
		return nil, os.ErrNotExist
	}
	backupIndex(root, rel)
	return hit, writeCSV(idx, Columns, rows)
}
