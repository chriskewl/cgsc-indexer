package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func TestExportIndexes(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "CGSC")
	for _, p := range []string{"A/index.csv", "A/B/index.csv", "A/song.mus", "folders.csv", "C/folders.csv"} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0755)
		os.WriteFile(filepath.Join(root, p), []byte("x"), 0644)
	}
	dest, n, err := exportIndexes(root)
	if err != nil || n != 3 || filepath.Dir(dest) != dir {
		t.Fatal(dest, n, err)
	}
	zr, _ := zip.OpenReader(dest)
	defer zr.Close()
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	sort.Strings(names)
	want := []string{"CGSC/A/B/index.csv", "CGSC/A/index.csv", "CGSC/folders.csv"}
	if len(names) != 3 || names[0] != want[0] || names[1] != want[1] || names[2] != want[2] {
		t.Fatal(names)
	}
	if d2, _, _ := exportIndexes(root); d2 == dest {
		t.Fatal("second export should get a new name")
	}
}
