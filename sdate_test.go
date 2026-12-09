package main

import "testing"

func TestSidDate(t *testing.T) {
	cases := map[string][]string{
		"1985-01":    {"SONG", "SID BY X", "JANUARY 1985"},
		"1985-01 ":   {"SONG", "JAN. '85"},
		"1985-01  ":  {"SONG", "SID BY X 01/85"},
		"1985-01   ": {"SONG", "1/1985"},
		"1986-10":    {"YOU AND I", "WRITTEN BY: FRANK MEYERS", "SID ARRANGED BY: DC STAR & CPR", "10-31-86"},
		"1987-03":    {"SAINT PATRICK'S DAY", "BY: M.J. BARRY", "SID BY: DC STAR & CPR", "MARCH 17, 1987"},
		"1987-09":    {"SONG", "SEPTEMEBER 1987"},
		"1987-10":    {"GATHERING OF THE GOBLINS", "6 VOICE SID BY DCSTAR&CPR", "HALLOWEEN 1987"},
		"1992-12":    {"FROSTY THE SNOWMAN", "SID ARRG BY DC STARR", "CHRISTMAS 1992"},
		"1991-04":    {"OA DCS", "AS 4/91 R"},
		"1989":       {"SONG", "(C) 1989 SOMEONE"},
		"":           {"PRELUDE IN A MAJOR", "OP. 28, NO. 7", "BY FREDERIC CHOPIN"},
	}
	for want, lines := range cases {
		if got := sidDate(lines, 0); got != trim(want) {
			t.Errorf("%v: %q, want %q", lines, got, trim(want))
		}
	}
	// the title line itself isn't read: "1999" is a song
	if got := sidDate([]string{"1999", "BY PRINCE", "MAY 1990"}, 0); got != "1990-05" {
		t.Error(got)
	}
	for in, want := range map[string]string{"03/1987": "1987-03", "March 1987": "1987-03", "3/87": "1987-03", "1987-3": "1987-03", "1987": "1987", "1987-03": "1987-03", "'87": "1987"} {
		if got, ok := normalizeSD(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	if _, ok := normalizeSD("soon"); ok {
		t.Error("soon isn't a date")
	}
}

func trim(s string) string {
	for len(s) > 0 && s[len(s)-1] == ' ' {
		s = s[:len(s)-1]
	}
	return s
}

func TestTitleFixes(t *testing.T) {
	for _, c := range []struct {
		lines       []string
		file, title string
		artist      string
	}{
		{[]string{"IT WOULD TAKE", "A STRONG, STRONG MAN", "RICK ASTLEY", "SID BY DC STAR & CPR"}, "It_would_take_a_Strong_Strong_Man", "It Would Take a Strong, Strong Man", "Rick Astley"},
		{[]string{"S U N D O W N", "GORDON LIGHTFOOT", "STEREO SID BY DC STARR"}, "Sundown", "Sundown", "Gordon Lightfoot"},
		{[]string{"THROWING IT ALL AWAY", "RECORDED BY: GENESIS", "SID ARR. BY: DC STAR & CPR"}, "Throwing_it_Away", "Throwing It All Away", "Genesis"},
		{[]string{"KISSING A FOOL", "GEORGE MICHAEL", "6 VOICE BY DC STAR & CPR"}, "Kissing_Fool_-alt-", "Kissing a Fool", "George Michael"},
		{[]string{"I STILL HAVEN'T FOUND WHAT I'M", "LOOKING FOR BY U2", "SID BY DC STAR & CPR"}, "I_Still_Havent_Found_What_Im_Looking_For", "I Still Haven't Found What I'm Looking For", "U2"},
		{[]string{"UNDER THE BOARDWALK", "BY THE DRIFTERS"}, "Under_the_Boardwalk_ExtWds", "Under the Boardwalk", "The Drifters"},
	} {
		g := guessSong(c.lines, c.file, "DC Star & CPR")
		if g.title != c.title || g.artist != c.artist {
			t.Errorf("%s: %q / %q, want %q / %q", c.file, g.title, g.artist, c.title, c.artist)
		}
	}
}

func TestMoreReading(t *testing.T) {
	if got := sidDate([]string{"RECITATIVO", "SID BY WELSEY NOLES 1993-11-12"}, 0); got != "1993-11" {
		t.Error(got)
	}
	g := guessSong([]string{"COLD, COLD HEART", "HANK WILLIAMS, 1951", "SID VERSION BY TOMB24"}, "Cold_Cold_Heart", "")
	if g.artist != "Hank Williams" {
		t.Error(g.artist)
	}
	g = guessSong([]string{"LET'S FACE THE MUSIC AND DANCE", "MUSIC & LYRICS IRVING BERLIN", "SID BY KEN ROBINSON"}, "Lets_Face_the_Music_and_Dance", "")
	if g.artist != "Irving Berlin" {
		t.Error(g.artist)
	}
}

func TestPerformerLines(t *testing.T) {
	for _, c := range []struct {
		lines        []string
		file, artist string
	}{
		{[]string{"AINT GOT NO HOME", "RECORDED BY", "CLARENCE \"FROGMAN\" HENRY", "2-26-61", "SID ARRANGED BY **FOXWIND"}, "Aint_Got_No_Home", "Clarence \"Frogman\" Henry"},
		{[]string{"ABC", "WORDS & MUSIC BY THE CORPORATION", "1970 HIT BY THE JACKSON 5", "SID DONE BY SAINT BOB1"}, "Abc", "The Jackson 5"},
		{[]string{"TITLE: BLUE MONDAY", "VOCAL: FATS DOMINO", "YEAR : 1957"}, "Blue_Monday", "Fats Domino"},
		{[]string{"G ROSEANNA", "RECORDED BY TOTO", "SID BY MUSIC MAN3"}, "Roseanna", "Toto"},
		{[]string{"2112", "AS PERFORMED BY ** RUSH", "MUSIC BY G.LEE A.LIFESON N.PEART"}, "2112", "Rush"},
		{[]string{"PETER GUNN", "COMP. BY: HENRY MANCINI", "SID ARR.: ROGER AMBILL '87"}, "Peter_Gunn", "Henry Mancini"},
	} {
		g := guessSong(c.lines, c.file, "")
		if g.artist != c.artist {
			t.Errorf("%s: %q, want %q (title %q)", c.file, g.artist, c.artist, g.title)
		}
	}
}

func TestClassicalCards(t *testing.T) {
	for _, c := range []struct {
		lines        []string
		file, artist string
	}{
		{[]string{"DE CAMPTOWN RACES", "SING THIS SONG, DOO-DAH, DOO-DAH", "STEPHEN COLLINS FOSTER", "1826-1864"}, "De_Camptown_Races", "Stephen Collins Foster"},
		{[]string{"WILLIAM TELL", "OVERTURE", "GIOACCHINO ANTONIO ROSSINI", "(1792-1868)"}, "William_Tell_Overture_Calm", "Gioacchino Antonio Rossini"},
		{[]string{"IENNA IFE", "OHANN TRAUSS, R.", "(1825-1899)"}, "Vienna_Life", "Ohann Trauss"},
		{[]string{"DEVOTED TO YOU", "JIM 9-90"}, "Devoted_to_You", ""},
		{[]string{"ESPANI CANI", "5-20-92"}, "Espani_Cani", ""},
	} {
		g := guessSong(c.lines, c.file, "Jim Brock")
		if g.artist != c.artist {
			t.Errorf("%s: %q, want %q", c.file, g.artist, c.artist)
		}
	}
}


// Two-digit years (.SAX spec): 20xx if that year has already come, otherwise
// 19xx. Allan Weseman's cards say "10/10/11": October 2011.
func TestTwoDigitYears(t *testing.T) {
	for in, want := range map[string]string{"JAN. '85": "1985-01", "1/99": "1999-01", "1/05": "2005-01",
		"10/10/11": "2011-10", "1/82": "1982-01", "(C) MAY '58": "1958-05", "MARCH 2005": "2005-03"} {
		if got := sidDate([]string{"A SONG", in}, 0); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// An SD before 1980 is used only when the card has no later date, and flagged.
func TestEarlySD(t *testing.T) {
	if got := sidDate([]string{"YESTERDAY", "SIDRANGED BY X  JUNE 1987", "(C) 1965 NORTHERN SONGS"}, 0); got != "1987-06" {
		t.Errorf("got %q, want the arrangement's 1987-06", got)
	}
	if got := sidDate([]string{"YESTERDAY", "(C) 1965 NORTHERN SONGS"}, 0); got != "1965" || !sdEarly(got) {
		t.Errorf("got %q (early %v), want 1965, flagged", got, sdEarly(got))
	}
	if sdEarly("1980-01") || !sdEarly("1979") {
		t.Error("1980 is the first year not flagged")
	}
}
