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

func TestImportIndexes(t *testing.T) {
	dir := t.TempDir()
	mine := filepath.Join(dir, "mine", "CGSC")
	os.MkdirAll(filepath.Join(mine, "A"), 0755)
	os.MkdirAll(filepath.Join(mine, "Unscanned"), 0755)
	row := func(file, match, ar, md5 string) Row {
		return Row{"FILE": file, "SOURCE": "MUS", "MATCH": match, "AR": ar, "MUS_MD5": md5, "SIG": "s-" + file}
	}
	writeCSV(filepath.Join(mine, "A", IndexName), Columns, []Row{
		row("Hand", "manual", "Mine", "1"), row("Pend", "pending", "", "2"), row("Auto", "auto", "Mine", "3"),
		row("Diff", "pending", "", "4"), row("Rev", "review", "", "5"),
	})
	theirs := filepath.Join(dir, "theirs", "CGSC")
	os.MkdirAll(filepath.Join(theirs, "A"), 0755)
	os.MkdirAll(filepath.Join(theirs, "Elsewhere"), 0755)
	writeCSV(filepath.Join(theirs, "A", IndexName), Columns, []Row{
		row("Hand", "auto", "Theirs", "1"), row("Pend", "auto", "Theirs", "2"), row("Auto", "manual", "Theirs", "3"),
		row("Diff", "manual", "Theirs", "X"), row("Rev", "none", "", "5"), row("Gone", "manual", "Theirs", "9"),
	})
	writeCSV(filepath.Join(theirs, "Elsewhere", IndexName), Columns, []Row{row("E", "manual", "T", "1")})
	zipPath, _, err := exportIndexes(theirs)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(zipPath)
	noScan := func(string) error { return nil }
	rep, err := importIndexes(mine, data, false, noScan)
	if err != nil || rep.Taken != 2 || rep.Kept != 2 || rep.Different != 1 || rep.NotHere != 1 || len(rep.Missing) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, err := importIndexes(mine, data, true, noScan); err != nil {
		t.Fatal(err)
	}
	rows, _ := readCSV(filepath.Join(mine, "A", IndexName))
	got := map[string]string{}
	for _, r := range rows {
		got[r["FILE"]] = r["MATCH"] + "/" + r["AR"]
	}
	want := map[string]string{"Hand": "manual/Mine", "Pend": "auto/Theirs", "Auto": "manual/Theirs", "Diff": "pending/", "Rev": "review/"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s, want %s", k, got[k], v)
		}
	}
}

func TestBetterMatch(t *testing.T) {
	old := Row{"MATCH": "auto", "MB_ID": "a", "YR": "1987"}
	for _, c := range []struct {
		nw   Row
		want bool
	}{
		{Row{"MATCH": "auto", "MB_ID": "b", "YR": "1991"}, false}, // a live album later: keep
		{Row{"MATCH": "auto", "MB_ID": "b", "YR": "1987"}, false},
		{Row{"MATCH": "auto", "MB_ID": "b", "YR": "1986"}, true},
		{Row{"MATCH": "auto", "MB_ID": "b", "YR": ""}, false},
		{Row{"MATCH": "review", "MB_ID": "b", "YR": "1970"}, false},
		{Row{"MATCH": "auto", "MB_ID": "w", "MB_TYPE": "work", "YR": "1810"}, true},
	} {
		if got := betterMatch(old, c.nw); got != c.want {
			t.Errorf("%v: %v", c.nw, got)
		}
	}
}
