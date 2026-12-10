package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // TZ=America/Chicago works on a machine without zone files
)

// runCLI runs a job without the window, for batch work:
//
//	cgsc-indexer match -archive DIR [-server URL -keyfile FILE] [-work DIR]
//	                   [-scan] [-redo] [-auto] [-all] [folder ...]
//
// With no folders it takes every folder that has an index.csv (or, with
// -all, every folder). -work holds the backups, the saved answers and
// requests.log (default: the usual settings folder).
func runCLI(args []string) int {
	if len(args) > 0 && args[0] == "-bpm" { // cgsc-indexer match -bpm FILE.mus ...
		for _, f := range args[1:] {
			d, err := os.ReadFile(f)
			if err != nil {
				fmt.Println(f, err)
				continue
			}
			fmt.Printf("%4d  %s\n", songTempo([]part{{1, d}}), f)
		}
		return 0
	}
	if len(args) > 0 && args[0] == "-why" {
		return whyCLI(args[1:])
	}
	fs := flag.NewFlagSet("match", flag.ContinueOnError)
	archive := fs.String("archive", "", "the CGSC folder")
	server := fs.String("server", "", "your own MusicBrainz server (blank: MusicBrainz.org)")
	keyfile := fs.String("keyfile", "", "a file holding the server's access key")
	work := fs.String("work", "", "folder for backups, saved answers and requests.log")
	scan := fs.Bool("scan", false, "scan the folders first")
	propose := fs.String("propose", "", "don't change the index files: write what would change to this changes zip, for Import")
	noMatch := fs.Bool("nomatch", false, "only scan; don't look anything up")
	all := fs.Bool("all", false, "with no folders named: every folder of the archive, not only those with an index.csv")
	redo := fs.Bool("redo", false, "Retry Unmatched: look up review and none songs again")
	auto := fs.Bool("auto", false, "Redo Automatic Matches")
	terms := fs.String("terms", "", "a CSV of search terms chosen by hand (FOLDER,FILE,TITLE,ARTIST[,MB_ID,MB_TYPE]): those songs are looked up with them, or matched to MB_ID")
	since := fs.String("since", "", "skip songs whose MATCH_DATE is this or later (\"2026-12-09 05:00\"), to carry on a run")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *archive == "" {
		fmt.Fprintln(os.Stderr, "-archive is needed")
		return 2
	}
	dir := *work
	if dir == "" {
		cfg, _ := os.UserConfigDir()
		dir = filepath.Join(cfg, "cgsc-indexer")
	}
	os.MkdirAll(dir, 0755)
	backupRoot = filepath.Join(dir, "backups")
	a := &App{cfgDir: dir, mb: newMB(filepath.Join(dir, "musicbrainz-cache.json")), cli: true}
	a.settings.Archive = filepath.Clean(*archive)
	a.since = *since
	if *terms != "" {
		t, err := readTerms(*terms)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		a.terms = t
		a.logf("%d songs with search terms chosen by hand.", len(t))
	}
	if *propose != "" {
		a.propose = &proposals{by: "CGSC Indexer (MusicBrainz check)"}
	}
	a.mb.Notify = func(msg string) { a.logf("%s", msg) }
	if *server != "" {
		key := ""
		if *keyfile != "" {
			d, err := os.ReadFile(*keyfile)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			key = strings.TrimSpace(string(d))
		}
		a.mb.SetServer(*server, key)
		if took, found, err := a.mb.Test(*server, key); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		} else {
			a.logf("Connected to %s in %d ms (search finds Yesterday: %v).", serverName(wsBase(*server)), took.Milliseconds(), found > 0)
		}
	}
	folders := fs.Args()
	if len(folders) == 0 {
		filepath.WalkDir(a.settings.Archive, func(p string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if _, err := os.Stat(filepath.Join(p, IndexName)); err == nil || *all {
				if rel, err := filepath.Rel(a.settings.Archive, p); err == nil && rel != "." {
					folders = append(folders, filepath.ToSlash(rel))
				}
			}
			return nil
		})
		sort.Strings(folders)
	}
	ctx := context.Background()
	start := time.Now()
	if *scan {
		a.scanJob(folders, false)(ctx)
	}
	if !*noMatch {
		a.matchJob(folders, *redo, *auto)(ctx)
	}
	a.mb.save()
	if a.propose != nil {
		if p, err := a.propose.write(*propose); err != nil {
			fmt.Fprintln(os.Stderr, err)
		} else if p != "" {
			a.logf("Suggestions: %d changes in %d songs, in %s (open it with Import).", len(a.propose.lines), a.propose.songs, p)
		}
	}
	a.logf("Done in %s.", time.Since(start).Round(time.Second))
	return 0
}

// whyCLI shows how a search ranks: cgsc-indexer match -why SERVER KEYFILE TITLE [ARTIST]
func whyCLI(args []string) int {
	if len(args) < 3 {
		return 2
	}
	d, _ := os.ReadFile(args[1])
	m := newMB("")
	m.SetServer(args[0], strings.TrimSpace(string(d)))
	m.canaryAt = time.Now()
	artist := ""
	if len(args) > 3 {
		artist = args[3]
	}
	if t, ok := strings.CutPrefix(args[2], "work:"); ok { // the compositions instead
		works, err := m.searchWorks(t, artist, true)
		if err != nil {
			fmt.Println(err)
			return 1
		}
		for i, w := range works {
			if i >= 10 {
				break
			}
			comp, lyr := writers(w)
			var n []string
			for _, c := range append(comp, lyr...) {
				if c.Artist != nil {
					n = append(n, c.Type+"="+c.Artist.Name)
				}
			}
			fmt.Printf("%3d work %s | %s | %s | %s\n", w.Score, w.ID, w.Title, w.Disambiguation, strings.Join(n, "; "))
		}
		return 0
	}
	recs, err := m.searchOriginal(args[2], artist, true)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	for i, r := range recs {
		if i >= 12 {
			break
		}
		al, _ := bestAlbum(r.Releases)
		fmt.Printf("%3d %s t=%v a=%v org=%d %s | %s | %s | %s (%s)\n", r.Score, r.ID, titleMatches(args[2], r.Title),
			artistMatches(artist, creditName(r.ArtistCredit)), originality(r), r.FirstReleaseDate, r.Title, creditName(r.ArtistCredit), al.Title, r.Disambiguation)
	}
	return 0
}

// termFix is one line of a -terms file: better search terms for a song, or
// the recording or work it is.
type termFix struct {
	Title, Artist, MBID, Type string
}

// apply puts the chosen search terms on a row ("-" blanks the artist).
func (tf termFix) apply(r Row) {
	if tf.Title != "" {
		r["Q_TITLE"] = cleanTag(tf.Title)
	}
	switch tf.Artist {
	case "":
	case "-":
		r["Q_ARTIST"] = ""
	default:
		r["Q_ARTIST"] = cleanTag(tf.Artist)
	}
}

// readTerms reads a -terms CSV: FOLDER, FILE, TITLE, ARTIST and optionally
// MB_ID and MB_TYPE (recording or work), with a header line.
func readTerms(path string) (map[string]termFix, error) {
	rows, err := readCSV(path)
	if err != nil {
		return nil, err
	}
	out := map[string]termFix{}
	for _, r := range rows {
		if r["FOLDER"] == "" || r["FILE"] == "" {
			continue
		}
		out[r["FOLDER"]+"/"+r["FILE"]] = termFix{r["TITLE"], r["ARTIST"], strings.TrimSpace(r["MB_ID"]), strings.TrimSpace(r["MB_TYPE"])}
	}
	return out, nil
}
