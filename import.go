package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// ImportReport says what an import found, or did.
type ImportReport struct {
	Folders     int      `json:"folders"`     // folders in the zip that are in your collection too
	Missing     []string `json:"missing"`     // folders in the zip you don't have
	ToScan      int      `json:"toScan"`      // of yours, not scanned yet (scanned first on import)
	Taken       int      `json:"taken"`       // songs whose match comes from the zip
	Kept        int      `json:"kept"`        // songs where yours is as good or better
	Different   int      `json:"different"`   // the same file name, but different music: left alone
	NotHere     int      `json:"notHere"`     // songs in the zip that aren't in your folders
	TakenByHand int      `json:"takenByHand"` // of Taken, matched by hand (manual or original) there
}

// matchRank orders how much a match is worth: by hand beats automatic beats
// a maybe beats not looked up.
func matchRank(m string) int {
	switch m {
	case MatchManual, MatchOriginal:
		return 3
	case MatchAuto:
		return 2
	case MatchReview, MatchNone:
		return 1
	}
	return 0
}

// importCols are what an import takes from someone else's row: the tags and
// the match. Everything about the files (sizes, pictures found, lengths)
// stays as your own scan read it.
var importCols = append(append([]string{}, TagTypes...), "MATCH", "MATCH_DATE", "MB_ID", "MB_TYPE", "MB_SCORE", "Q_TITLE", "Q_ARTIST")

// importIndexes merges index.csv files from a zip made by Export Index Files
// into your collection. A song takes the other match only when it's worth
// more than yours (by hand > automatic > review/none > pending): yours by hand
// are never replaced, and nothing is taken for a song whose music differs.
// With apply false it only reports what it would do.
func importIndexes(root string, data []byte, apply bool, scan func(rel string) error) (ImportReport, error) {
	var rep ImportReport
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return rep, fmt.Errorf("that isn't a zip file")
	}
	type entry struct {
		rel  string
		file *zip.File
	}
	var entries []entry
	for _, f := range zr.File {
		name := path.Clean(strings.ReplaceAll(f.Name, `\`, "/"))
		if path.Base(name) != IndexName || strings.HasPrefix(name, "../") || strings.HasPrefix(name, "/") {
			continue
		}
		dir := path.Dir(name)
		// "CGSC/DC_Starr/index.csv": without the collection's own folder name
		// when that's a folder you have, else as it is ("DC_Starr/index.csv")
		i := strings.Index(dir, "/")
		rel := ""
		if i > 0 && isDir(filepath.Join(root, filepath.FromSlash(dir[i+1:]))) {
			rel = dir[i+1:]
		} else if dir != "." && isDir(filepath.Join(root, filepath.FromSlash(dir))) {
			rel = dir
		} else if i > 0 {
			rel = dir[i+1:] // a folder you don't have
		} else {
			rel = dir // a top folder you don't have
		}
		if _, err := safeRel(rel); err != nil {
			continue
		}
		entries = append(entries, entry{rel, f})
	}
	if len(entries) == 0 {
		return rep, fmt.Errorf("no index.csv files in that zip")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	for _, e := range entries {
		dir := filepath.Join(root, filepath.FromSlash(e.rel))
		if !isDir(dir) {
			rep.Missing = append(rep.Missing, e.rel)
			continue
		}
		rep.Folders++
		theirs, err := readZipCSV(e.file)
		if err != nil {
			continue
		}
		idx := filepath.Join(dir, IndexName)
		if _, err := os.Stat(idx); err != nil {
			rep.ToScan++
			if !apply {
				// not scanned yet: count what it would take, by file name alone
				for _, t := range theirs {
					if matchRank(t["MATCH"]) > 0 {
						rep.Taken++
						if matchRank(t["MATCH"]) == 3 {
							rep.TakenByHand++
						}
					}
				}
				continue
			}
			if err := scan(e.rel); err != nil {
				continue
			}
		}
		mine, err := readCSV(idx)
		if err != nil {
			continue
		}
		byFile := map[string]Row{}
		for _, t := range theirs {
			byFile[strings.ToLower(t["FILE"])+"|"+t["SOURCE"]] = t
		}
		seen := map[string]bool{}
		changed := false
		for _, m := range mine {
			k := strings.ToLower(m["FILE"]) + "|" + m["SOURCE"]
			t := byFile[k]
			if t == nil {
				continue
			}
			seen[k] = true
			if t["MUS_MD5"] != "" && m["MUS_MD5"] != "" && t["MUS_MD5"] != m["MUS_MD5"] {
				rep.Different++
				continue
			}
			if matchRank(t["MATCH"]) <= matchRank(m["MATCH"]) {
				rep.Kept++
				continue
			}
			rep.Taken++
			if matchRank(t["MATCH"]) == 3 {
				rep.TakenByHand++
			}
			if apply {
				for _, c := range importCols {
					m[c] = cleanTagCol(c, t[c])
				}
				if v, ok := normalizeSD(m["SD"]); ok {
					m["SD"] = v
				}
				if t["CROP"] != "" && t["PIC"] == m["PIC"] { // their chosen crop, for the same picture
					m["CROP"] = t["CROP"]
				}
				changed = true
			}
		}
		for k := range byFile {
			if !seen[k] {
				rep.NotHere++
			}
		}
		if apply && changed {
			backupIndex(root, e.rel)
			if err := writeCSV(idx, Columns, mine); err != nil {
				return rep, err
			}
		}
	}
	return rep, nil
}

// cleanTagCol keeps imported tags within the .SAX rules; other columns as given.
func cleanTagCol(c, v string) string {
	for _, t := range TagTypes {
		if t == c {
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

func readZipCSV(f *zip.File) ([]Row, error) {
	if f.UncompressedSize64 > 64<<20 {
		return nil, fmt.Errorf("too big")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	d, err := io.ReadAll(io.LimitReader(rc, 64<<20))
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
