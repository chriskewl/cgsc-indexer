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
	dest, n, err := exportIndexes(root, nil)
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
	if d2, _, _ := exportIndexes(root, nil); d2 == dest {
		t.Fatal("second export should get a new name")
	}
}

func TestImportReconcile(t *testing.T) {
	dir := t.TempDir()
	mine := filepath.Join(dir, "mine", "CGSC")
	os.MkdirAll(filepath.Join(mine, "A"), 0755)
	row := func(file, match, ar, al, md5 string) Row {
		return Row{"FILE": file, "SOURCE": "MUS", "MATCH": match, "AR": ar, "AL": al, "MUS_MD5": md5, "SIG": "s-" + file}
	}
	hand := row("Hand", "manual", "Mine", "Album", "1")
	hand["VERIFIED"] = "Y"
	writeCSV(filepath.Join(mine, "A", IndexName), Columns, []Row{
		hand, row("Pend", "pending", "", "", "2"), row("Auto", "auto", "Mine", "", "3"),
		row("Diff", "pending", "", "", "4"),
	})
	theirs := filepath.Join(dir, "theirs", "CGSC")
	os.MkdirAll(filepath.Join(theirs, "A"), 0755)
	os.MkdirAll(filepath.Join(theirs, "Elsewhere"), 0755)
	writeCSV(filepath.Join(theirs, "A", IndexName), Columns, []Row{
		row("Hand", "manual", "Theirs", "Album", "1"), row("Pend", "auto", "Theirs", "X", "2"), row("Auto", "manual", "Theirs", "Their Album", "3"),
		row("Diff", "manual", "Theirs", "", "X"), row("Gone", "manual", "Theirs", "", "9"),
	})
	writeCSV(filepath.Join(theirs, "Elsewhere", IndexName), Columns, []Row{row("E", "manual", "T", "", "1")})
	zipPath, _, err := exportIndexes(theirs, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(zipPath)
	s, err := analyzeImport(mine, data, "")
	if err != nil {
		t.Fatal(err)
	}
	// Pend: all fills. Auto: AR and MATCH conflict, AL fills. Hand: verified, AR conflicts.
	if s.Different != 1 || s.NotHere != 1 || len(s.Missing) != 1 || len(s.Conflicts) != 2 || s.FillSongs != 2 {
		t.Fatalf("%+v", s)
	}
	dec := map[string]Decision{}
	for _, c := range s.Conflicts {
		if c.File == "Auto" {
			dec[c.Key] = Decision{Mode: "theirs"}
		}
	}
	if _, err := s.apply(mine, dec, func(string) error { return nil }, "", ""); err != nil {
		t.Fatal(err)
	}
	rows, _ := readCSV(filepath.Join(mine, "A", IndexName))
	got := map[string]string{}
	for _, r := range rows {
		got[r["FILE"]] = r["MATCH"] + "/" + r["AR"] + "/" + r["AL"]
	}
	want := map[string]string{"Hand": "manual/Mine/Album", "Pend": "auto/Theirs/X", "Auto": "manual/Theirs/Their Album", "Diff": "pending//"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s, want %s", k, got[k], v)
		}
	}
}

// A contributor who only timed BPMs: only BP comes in, nothing else is touched,
// and a value the curator changed after their baseline shows as stale.
func TestChangesThreeWay(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "CGSC")
	os.MkdirAll(filepath.Join(root, "A"), 0755)
	base := []Row{{"FILE": "S1", "SOURCE": "MUS", "MATCH": "manual", "AL": "Old Album", "MUS_MD5": "1"},
		{"FILE": "S2", "SOURCE": "MUS", "MATCH": "auto", "BP": "120", "MUS_MD5": "2"}}
	writeCSV(filepath.Join(root, "A", IndexName), Columns, base)
	pub, _, _ := exportIndexes(root, &catalogInfo{Version: "v1", Published: true})
	baseline, _ := os.ReadFile(pub)
	// the contributor times BPMs
	rows, _ := readCSV(filepath.Join(root, "A", IndexName))
	rows[0]["BP"], rows[1]["BP"] = "98", "124"
	writeCSV(filepath.Join(root, "A", IndexName), Columns, rows)
	chg, songs, fields, err := exportChanges(root, baseline, "v1", "Bob")
	if err != nil || songs != 2 || fields != 2 {
		t.Fatal(chg, songs, fields, err)
	}
	data, _ := os.ReadFile(chg)
	// meanwhile the curator's catalog: a new album for S1, S2's BPM set to 126
	cur := []Row{{"FILE": "S1", "SOURCE": "MUS", "MATCH": "manual", "AL": "New Album", "MUS_MD5": "1"},
		{"FILE": "S2", "SOURCE": "MUS", "MATCH": "auto", "BP": "126", "MUS_MD5": "2"}}
	writeCSV(filepath.Join(root, "A", IndexName), Columns, cur)
	s, err := analyzeImport(root, data, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Kind != "changes" || s.From != "Bob" || s.Fills != 1 || len(s.Conflicts) != 1 || !s.Conflicts[0].Fields[0].Stale {
		t.Fatalf("%+v %+v", s, s.Conflicts)
	}
	s.apply(root, map[string]Decision{}, func(string) error { return nil }, "", "")
	rows, _ = readCSV(filepath.Join(root, "A", IndexName))
	if rows[0]["AL"] != "New Album" || rows[0]["BP"] != "98" || rows[1]["BP"] != "126" {
		t.Fatalf("%v / %v", rows[0], rows[1])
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
