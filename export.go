package main

import (
	"encoding/json"
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// exportIndexes packs every index.csv and the folders.csv into a zip beside
// the archive (CGSC -> CGSC_index_2026-12-08.zip), under the archive's own
// folder name with the folders as they are, so whoever gets it unzips it
// where their CGSC folder is and the files land in place (like CGSC_pics).
func exportIndexes(root string, cat *catalogInfo) (string, int, error) {
	root = filepath.Clean(root)
	base := filepath.Base(root)
	name := fmt.Sprintf("%s_index_%s", base, time.Now().Format("2006-01-02"))
	dest := filepath.Join(filepath.Dir(root), name+".zip")
	for i := 2; ; i++ {
		if _, err := os.Stat(dest); os.IsNotExist(err) {
			break
		}
		dest = filepath.Join(filepath.Dir(root), fmt.Sprintf("%s_%d.zip", name, i))
	}
	var files []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && (d.Name() == IndexName || (d.Name() == FoldersName && filepath.Dir(p) == root)) {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	if len(files) == 0 {
		return "", 0, fmt.Errorf("no index.csv files yet: scan some folders first")
	}
	tmp := dest + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return "", 0, err
	}
	zw := zip.NewWriter(f)
	if cat != nil { // a curator publishing: the catalog says what it is
		if w, err := zw.Create(base + "/catalog.json"); err == nil {
			j, _ := json.MarshalIndent(cat, "", "  ")
			w.Write(j)
		}
	}
	for _, p := range files {
		rel, _ := filepath.Rel(root, p)
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		h, _ := zip.FileInfoHeader(st)
		h.Name = base + "/" + filepath.ToSlash(rel)
		h.Method = zip.Deflate
		w, err := zw.CreateHeader(h)
		if err != nil {
			break
		}
		src, err := os.Open(p)
		if err != nil {
			continue
		}
		io.Copy(w, src)
		src.Close()
	}
	err = zw.Close()
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return "", 0, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return "", 0, err
	}
	return dest, len(files), nil
}

// explorerSelect opens Explorer with a file selected.
func explorerSelectArg(p string) string { return "/select," + strings.ReplaceAll(p, "/", `\`) }
