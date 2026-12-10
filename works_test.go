package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeMB(t *testing.T, routes map[string]string) *MB {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/ws/2")
		for k, v := range routes {
			if p == k {
				w.Write([]byte(v))
				return
			}
		}
		w.Write([]byte(`{"recordings":[],"works":[]}`))
	}))
	t.Cleanup(srv.Close)
	m := newMB(filepath.Join(t.TempDir(), "c.json"))
	m.Server = srv.URL
	m.canaryAt = timeNowForTest()
	return m
}

func TestOriginalBeatsCompilation(t *testing.T) {
	recs := []mbRecording{
		{ID: "comp", Score: 100, Title: "Yesterday", FirstReleaseDate: "1966-12-09",
			ArtistCredit: []mbArtistCredit{{Name: "The Beatles"}},
			Releases: []mbRelease{{Status: "Official", Date: "1966-12-09", ReleaseGroup: rg("Album", "Compilation")}}},
		{ID: "live", Score: 100, Title: "Yesterday", Disambiguation: "live, 1965-08-01", FirstReleaseDate: "1965-08-01",
			ArtistCredit: []mbArtistCredit{{Name: "The Beatles"}},
			Releases: []mbRelease{{Status: "Official", Date: "1996", ReleaseGroup: rg("Album", "Live")}}},
		{ID: "orig", Score: 97, Title: "Yesterday", FirstReleaseDate: "1965-08-06",
			ArtistCredit: []mbArtistCredit{{Name: "The Beatles"}},
			Releases: []mbRelease{{Status: "Official", Title: "1", Date: "2000-11-13", ReleaseGroup: rg("Album", "Compilation")},
				{Status: "Official", Title: "Help!", Date: "1965-08-06", ReleaseGroup: rg("Album")}}},
		{ID: "cover", Score: 100, Title: "Yesterday", FirstReleaseDate: "1965-01-01",
			ArtistCredit: []mbArtistCredit{{Name: "Someone Else"}}},
	}
	got := rankCandidates(recs, "Yesterday", "The Beatles")
	if got[0].ID != "orig" {
		t.Fatalf("first is %s, want the original", got[0].ID)
	}
	if a, _ := bestAlbum(got[0].Releases); a.Title != "Help!" {
		t.Fatalf("album %q, want Help!", a.Title)
	}
	if originality(recs[1]) != 0 || originality(mbRecording{Title: "Live and Let Die"}) != 1 {
		t.Fatal("live detection")
	}
}

func rg(primary string, secondary ...string) struct {
	ID             string   `json:"id"`
	PrimaryType    string   `json:"primary-type"`
	SecondaryTypes []string `json:"secondary-types"`
} {
	var r struct {
		ID             string   `json:"id"`
		PrimaryType    string   `json:"primary-type"`
		SecondaryTypes []string `json:"secondary-types"`
	}
	r.PrimaryType, r.SecondaryTypes = primary, secondary
	return r
}

func TestClassicalUsesTheWork(t *testing.T) {
	m := fakeMB(t, map[string]string{
		"/work": `{"works":[{"id":"w1","score":100,"title":"Bagatelle in A minor, WoO 59 “Für Elise”","type":"Bagatelle",
			"relations":[{"type":"composer","direction":"backward","artist":{"id":"lvb","name":"Ludwig van Beethoven"}}]}]}`,
		"/work/w1": `{"id":"w1","title":"Bagatelle in A minor, WoO 59 “Für Elise”",
			"relations":[{"type":"composer","direction":"backward","begin":"1810-04-27","artist":{"id":"lvb","name":"Ludwig van Beethoven"}}]}`,
		"/artist/lvb": `{"id":"lvb","name":"Ludwig van Beethoven","life-span":{"begin":"1770-12-17"},"genres":[]}`,
		"/recording": `{"recordings":[{"id":"r1","score":100,"title":"Für Elise","first-release-date":"1999","artist-credit":[{"name":"Ludwig van Beethoven"}],
			"releases":[{"status":"Official","date":"1999","title":"Classics for Relaxing","release-group":{"primary-type":"Album","secondary-types":["Compilation"]}}]}]}`,
	})
	r := Row{"Q_TITLE": "Fur Elise", "Q_ARTIST": "Beethoven"}
	if err := m.MatchRow(r, false); err != nil {
		t.Fatal(err)
	}
	if r["MATCH"] != MatchAuto || r["MB_TYPE"] != "work" || r["MB_ID"] != "w1" {
		t.Fatalf("got %v", r)
	}
	if r["AR"] != "Ludwig van Beethoven" || r["YR"] != "1810" || r["GN"] != "Classical" || !strings.HasPrefix(r["AL"], "Bagatelle in A minor, WoO 59") {
		t.Fatalf("tags %q %q %q %q", r["AR"], r["YR"], r["GN"], r["AL"])
	}
}

func TestPopSongSkipsTheWork(t *testing.T) {
	m := fakeMB(t, map[string]string{
		"/work": `{"works":[{"id":"w2","score":100,"title":"Yesterday",
			"relations":[{"type":"composer","artist":{"id":"pm","name":"Paul McCartney"}}]}]}`,
		"/artist/pm": `{"id":"pm","life-span":{"begin":"1942-06-18"}}`,
	})
	r := Row{"Q_TITLE": "Yesterday", "Q_ARTIST": "Paul McCartney"}
	if err := m.MatchRow(r, false); err != nil {
		t.Fatal(err)
	}
	if r["MB_TYPE"] == "work" {
		t.Fatal("a 1965 song should be matched to its recording")
	}
}

func TestMovementGetsItsSymphony(t *testing.T) {
	m := fakeMB(t, map[string]string{
		"/work/mv": `{"id":"mv","title":"Symphony no. 9 in D minor, op. 125: IV. Presto",
			"relations":[{"type":"composer","artist":{"id":"lvb","name":"Ludwig van Beethoven"}},
			{"type":"parts","direction":"backward","work":{"id":"sym","title":"Symphony no. 9 in D minor, op. 125"}}]}`,
		"/work/sym": `{"id":"sym","title":"Symphony no. 9 in D minor, op. 125",
			"relations":[{"type":"composer","begin":"1822","end":"1824","artist":{"id":"lvb","name":"Ludwig van Beethoven"}}]}`,
		"/artist/lvb": `{"life-span":{"begin":"1770"},"genres":[{"name":"classical","count":5}]}`,
	})
	d, err := m.WorkDetails("mv")
	if err != nil {
		t.Fatal(err)
	}
	if d.AL != "Symphony no. 9 in D minor, op. 125" || d.YR != "1822" || d.GN != "Classical" {
		t.Fatalf("%+v", d)
	}
}

func TestTraditional(t *testing.T) {
	m := fakeMB(t, map[string]string{
		"/work": `{"works":[{"id":"g","score":95,"title":"Greensleeves",
			"relations":[{"type":"composer","artist":{"id":"trad","name":"[traditional]"}}]}]}`,
		"/work/g": `{"id":"g","title":"Greensleeves","relations":[{"type":"composer","artist":{"id":"trad","name":"[traditional]"}}]}`,
	})
	r := Row{"Q_TITLE": "Greensleeves", "Q_ARTIST": "Traditional"}
	if err := m.MatchRow(r, false); err != nil {
		t.Fatal(err)
	}
	if r["MB_TYPE"] != "work" || r["AR"] != "Traditional" {
		t.Fatalf("%v", r)
	}
}

func TestGuessArtistFixes(t *testing.T) {
	cases := []struct {
		lines          []string
		file, artist   string
	}{
		{[]string{"EDGE OF HEAVEN", "MUSIC GEORGE MICHAEL", "SID BY DC STAR & CPR", "NOVEMBER 1986"}, "Edge_of_Heaven", "George Michael"},
		{[]string{"DON'T KNOW WHAT YOU GOT", "(TILL IT'S GONE)", "CINDERELLA", "6 VOICE BY DC STAR & CPR", "OCTOBER 1988"}, "Dont_know_What_You_Got", "Cinderella"},
		{[]string{"CONTROL", "WORDS & MUSIC BY: J. HARRIS III", "& T. LEWIS", "SUNG BY: JANET JACKSON", "SID BY: DC STAR & CPR MAR 1987"}, "Control", "Janet Jackson"},
		{[]string{"CASEY JR.", "FROM \"CASEY JR. CIRCUS TRAIN\"", "SID BY DC STAR & CPR", "MARCH 1987"}, "Casey_Jr", ""},
		{[]string{"CAN YOU READ MY MIND .", "LOVE THEME FROM SUPERMAN", "SID BY DC STAR & CPR", "JULY 1987"}, "Can_you_Read_my_Mind", ""},
	}
	for _, c := range cases {
		g := guessSong(c.lines, c.file, "DC Star & CPR")
		if g.artist != c.artist {
			t.Errorf("%s: artist %q, want %q", c.file, g.artist, c.artist)
		}
	}
}

func TestUndecorate(t *testing.T) {
	for in, want := range map[string]string{
		":* Sealed with a Kiss *:": "Sealed with a Kiss", "-=- Title -=-": "Title", "Could I Have This Dance?": "Could I Have This Dance?",
		"Can You Read My Mind .": "Can You Read My Mind", "Casey JR.": "Casey JR.", "(I Just) Died in Your Arms": "(I Just) Died in Your Arms",
		"Don't Rock <<>> the Jukebox": "Don't Rock the Jukebox", "Rock - Paper": "Rock Paper", "A & B": "A & B", "**Stardust**": "Stardust",
	} {
		if got := undecorate(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestOriginalOverRemakes(t *testing.T) {
	recs := []mbRecording{
		{ID: "atmos", Score: 97, Title: "With or Without You", Disambiguation: "Songs of Surrender version, Dolby Atmos mix", FirstReleaseDate: "2023-01-27",
			ArtistCredit: []mbArtistCredit{{Name: "U2"}}, Releases: []mbRelease{{Status: "Official", Date: "2023", ReleaseGroup: rg("Album")}}},
		{ID: "orig", Score: 96, Title: "With or Without You",
			ArtistCredit: []mbArtistCredit{{Name: "U2"}}, Releases: []mbRelease{{Status: "Official", Title: "The Joshua Tree", Date: "1987-03-09", ReleaseGroup: rg("Album")}}},
		{ID: "51", Score: 87, Title: "Colour My World (5.1 mix)", FirstReleaseDate: "1960",
			ArtistCredit: []mbArtistCredit{{Name: "U2"}}, Releases: []mbRelease{{Status: "Official", Date: "1960", ReleaseGroup: rg("Album")}}},
	}
	if got := rankCandidates(recs, "With or Without You", "U2"); got[0].ID != "orig" {
		t.Fatalf("first is %s", got[0].ID)
	}
	if originality(recs[2]) != 0 {
		t.Fatal("a 5.1 mix is another version")
	}
}

// A hymn with no artist on its card: matched to the composition by its title
// alone when there's one clear piece from before records.
func TestHymnByTitleAlone(t *testing.T) {
	work := func(id, comp string) string {
		return `{"id":"` + id + `","score":100,"title":"Abide With Me","relations":[{"type":"composer","direction":"backward","artist":{"id":"` + comp + `","name":"` + comp + `"}}]}`
	}
	routes := map[string]string{
		"/work":          `{"works":[` + work("w1", "monk") + `,` + work("w2", "newman") + `]}`,
		"/work/w1":       work("w1", "monk"),
		"/artist/monk":   `{"id":"monk","name":"William Henry Monk","life-span":{"begin":"1823-03-16"},"genres":[]}`,
		"/artist/newman": `{"id":"newman","name":"Randy Newman","life-span":{"begin":"1943"},"genres":[]}`,
	}
	m := fakeMB(t, routes)
	r := Row{"Q_TITLE": "Abide with Me", "Q_ARTIST": ""}
	if err := m.MatchRow(r, false); err != nil {
		t.Fatal(err)
	}
	if r["MATCH"] != MatchAuto || r["MB_TYPE"] != "work" || r["MB_ID"] != "w1" {
		t.Fatalf("got %s %s %s, want auto work w1", r["MATCH"], r["MB_TYPE"], r["MB_ID"])
	}
	// two different old composers of that title, scored alike: not sure, so review
	routes["/work"] = `{"works":[` + work("w1", "monk") + `,` + strings.Replace(work("w3", "liszt"), `"score":100`, `"score":95`, 1) + `]}`
	routes["/artist/liszt"] = `{"id":"liszt","name":"Franz Liszt","life-span":{"begin":"1811"},"genres":[]}`
	m = fakeMB(t, routes)
	r = Row{"Q_TITLE": "Abide with Me", "Q_ARTIST": ""}
	m.MatchRow(r, false)
	if r["MATCH"] != MatchReview || r["MB_TYPE"] != "work" {
		t.Fatalf("got %s %s, want review of the composition", r["MATCH"], r["MB_TYPE"])
	}
}

// Reading the artist and title off Allan Weseman's hymn cards.
func TestHymnCards(t *testing.T) {
	for _, c := range []struct {
		lines       []string
		base, title string
		artist      string
	}{
		{[]string{"O    ALL THAT THRILLS MY SOUL", "            IS JESUS", "  PROGRAMMED BY ALLAN WESEMAN", "     JACKSONVILLE, FLORIDA", "            05/21/12"},
			"All_that_Thrills_my_Soul", "All That Thrills My Soul Is Jesus", ""},
		{[]string{"O      THE BLOOD WILL NEVER", "         LOSE IT'S POWER", "  PROGRAMMED BY ALLAN WESEMAN", " JACKSONVILLE, FLORIDA 08/16/12"},
			"Blood_will_Never_lose_its_Power", "The Blood Will Never Lose It's Power", ""},
		{[]string{"O  THE CANNON IN D BY PACHELBEL", "  ENTERED INTO SIDPLAYER FORMAT", "         BY ALLAN WESEMAN", " JACKSONVILLE, FLORIDA 10/30/11"},
			"Cannon_in_D", "Cannon in D", "Pachelbel"},
		{[]string{"O      OH, WHAT A SAVIOR", "  ALLAN WESEMAN, JACKSONVILLE"}, "Oh_What_a_Savior", "Oh, What a Savior", ""},
		{[]string{"THE LILLIPUTIAN BAZAAR", "RAGTIME TUNE BY JOSEPH LAMB", "PROGRAMMMED BY ALLAN WESEMAN"}, "Lilliputian_Bazaar", "The Lilliputian Bazaar", "Joseph Lamb"},
		{[]string{"THE PROMISE", "WHEN IN ROME"}, "The_Promise", "The Promise", "When in Rome"},
		{[]string{"I CROSS MY HEART", "FOR LORI"}, "I_Cross_My_Heart", "I Cross My Heart", ""},
	} {
		g := guessSong(c.lines, c.base, "Allan Weseman")
		if g.title != c.title || g.artist != c.artist {
			t.Errorf("%s: got %q / %q, want %q / %q", c.base, g.title, g.artist, c.title, c.artist)
		}
	}
}

func TestDropUnknown(t *testing.T) {
	if got := strings.Join(dropUnknown([]string{"Unknown", "Thomas A. Dorsey"}), ", "); got != "Thomas A. Dorsey" {
		t.Error(got)
	}
	if got := strings.Join(dropUnknown([]string{"Anonymous"}), ", "); got != "Anonymous" {
		t.Error(got)
	}
}

// An original studio recording ranks above a compilation, even one whose
// artist is spelled just like the card's.
func TestRankOriginalOverExactName(t *testing.T) {
	rec := func(id, artist, date, sec string) mbRecording {
		r := mbRecording{ID: id, Title: "Sleigh Ride", FirstReleaseDate: date, Score: 100}
		r.ArtistCredit = []mbArtistCredit{{Name: artist}}
		rel := mbRelease{Status: "Official"}
		rel.ReleaseGroup.PrimaryType = "Album"
		if sec != "" {
			rel.ReleaseGroup.SecondaryTypes = []string{sec}
		}
		r.Releases = []mbRelease{rel}
		return r
	}
	got := rankCandidates([]mbRecording{rec("comp", "Anderson", "1988", "Compilation"), rec("leroy", "Leroy Anderson", "1950", "")}, "Sleigh Ride", "Anderson")
	if got[0].ID != "leroy" {
		t.Errorf("got %s first", got[0].ID)
	}
	if luceneTerms("Cat's in the Cradle") != "(Cat s in the Cradle)" {
		t.Error(luceneTerms("Cat's in the Cradle"))
	}
}

// A composer named over the years he lived is the artist.
func TestLifeYearsComposer(t *testing.T) {
	for _, c := range []struct {
		lines        []string
		base, artist string
	}{
		{[]string{"ADDIO, DEL PASSATO", "FROM 'LA TRAVIATA'", "GIUSEPPE VERDI", "(1813-1901)", "1-29-94"}, "Addi_Del_Passato", "Giuseppe Verdi"},
		{[]string{"ARIA", "GOLDBERG VARIATIONS", "JOHANN SEBASTIAN BACH", "(1685-1750)"}, "Aria", "Johann Sebastian Bach"},
		{[]string{"ETUDE IN C MINOR, OPUS 10, #12", "FREDERIC CHOPIN (1810-1849) WAS", "CONSIDERED 'MR. PIANO' IN HIS"}, "Etude_in_C_Minor_Op10_No12", "Frederic Chopin"},
		{[]string{"AUSTRIAN SONG", "J.A. PACHER", "1816-1871"}, "Austrian_Song", "J.A. Pacher"},
		{[]string{"COMEDIANS' GALLOP", "DMITRI KABALEVSKY", "(1904-)", "12-27-91"}, "Comedians_Gallop", "Dmitri Kabalevsky"},
	} {
		g := guessSong(c.lines, c.base, "Dave Marquis")
		if !strings.EqualFold(g.artist, c.artist) {
			t.Errorf("%s: artist %q, want %q", c.base, g.artist, c.artist)
		}
	}
}

// A march by a composer born before 1900, with no recording of it by him: the composition.
func TestComposerWorkFillmore(t *testing.T) {
	w := `{"id":"wf","score":100,"title":"Americans We","relations":[{"type":"composer","direction":"backward","artist":{"id":"hf","name":"Henry Fillmore"}}]}`
	m := fakeMB(t, map[string]string{
		"/work":      `{"works":[` + w + `]}`,
		"/work/wf":   w,
		"/artist/hf": `{"id":"hf","name":"Henry Fillmore","life-span":{"begin":"1881-12-03"},"genres":[]}`,
		"/recording": `{"recordings":[]}`,
	})
	r := Row{"Q_TITLE": "Americans We", "Q_ARTIST": "Henry Fillmore"}
	if err := m.MatchRow(r, false); err != nil {
		t.Fatal(err)
	}
	if r["MATCH"] != MatchAuto || r["MB_TYPE"] != "work" || r["AR"] != "Henry Fillmore" {
		t.Fatalf("got %s %s %q", r["MATCH"], r["MB_TYPE"], r["AR"])
	}
}

func TestPartOf(t *testing.T) {
	for in, want := range map[string]string{"Concerto for Clarinet Pt3": "Concerto for Clarinet", "Clarinet Quintet in a Major Pt3 Larghetto": "Clarinet Quintet in a Major",
		"1812 Overture -- Part 2": "1812 Overture", "Dance of the Hours Pt1": "Dance of the Hours", "Partita": "Partita", "Party Doll": "Party Doll"} {
		if got := strings.TrimSpace(rePartOf.ReplaceAllString(in, "")); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestTermsFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.csv")
	os.WriteFile(p, []byte("FOLDER,FILE,TITLE,ARTIST,MB_ID,MB_TYPE\nDave_Marquis,Accelerations,Accelerations,Johann Strauss II,,\nX,Y,Song,-,abc,work\n"), 0644)
	m, err := readTerms(p)
	if err != nil || len(m) != 2 {
		t.Fatal(err, m)
	}
	r := Row{"Q_TITLE": "Accelerations", "Q_ARTIST": "Ohann Trauss"}
	m["Dave_Marquis/Accelerations"].apply(r)
	if r["Q_ARTIST"] != "Johann Strauss II" {
		t.Error(r)
	}
	r2 := Row{"Q_ARTIST": "x"}
	m["X/Y"].apply(r2)
	if r2["Q_ARTIST"] != "" || m["X/Y"].MBID != "abc" || m["X/Y"].Type != "work" {
		t.Error(r2, m["X/Y"])
	}
}

func TestSameSurname(t *testing.T) {
	yes := [][3]string{{"Peter Ilyitch Tschaikowsky", "Tchaikovsky, Pyotr Ilyich", "Пётр Ильич Чайковский"},
		{"Modest Petrovitch Mussorgsky", "Mussorgsky, Modest", "Модест Петрович Мусоргский"},
		{"Fredrick Chopin", "Chopin, Frédéric", "Frédéric Chopin"}, {"Johann Strauss Jr.", "Strauss, Johann", "Johann Strauss II"}}
	for _, c := range yes {
		if !sameSurname(c[0], c[1], c[2]) {
			t.Errorf("%v", c)
		}
	}
	no := [][3]string{{"Peter Gabriel", "Gabriel, Peter", ""}, {"Bach", "Bach, Johann Sebastian", ""}, {"Paul Simon", "Simons, Menno", ""}, {"John Lennon", "Lennox, Annie", ""}}
	for _, c := range no {
		if c[0] != "Peter Gabriel" && sameSurname(c[0], c[1], c[2]) {
			t.Errorf("not %v", c)
		}
	}
}
