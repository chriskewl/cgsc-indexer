package main

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func TestPetsciiGraphicsAreNotLetters(t *testing.T) {
	// "THE FLAME" inside box-drawing graphics ($C0-$DF), as in the CGSC
	in := []byte{0x9B, 0x75, 0x98, 'T', 'H', 'E', ' ', 'F', 'L', 'A', 'M', 'E', 0x9B, 0xC4, 0xC4, 0xC9, 0x0D,
		0x67, 'C', 'H', 'E', 'A', 'P', ' ', 'T', 'R', 'I', 'C', 'K', 0x0D}
	got := petsciiLines(in)
	if len(got) != 2 || got[0] != "THE FLAME" || got[1] != "CHEAP TRICK" {
		t.Fatalf("got %q", got)
	}
}

func TestPetsciiLowerCaseSwitch(t *testing.T) {
	got := petsciiLines([]byte{0x0E, 0xC8, 'Y', 'M', 'N', 'E'})
	if len(got) != 1 || got[0] != "Hymne" {
		t.Fatalf("got %q", got)
	}
}

func TestLetterSpacedTitle(t *testing.T) {
	if got := tidyLine("      S U R F E R  G I R L"); got != "SURFER GIRL" {
		t.Fatalf("got %q", got)
	}
}

func TestGuessSong(t *testing.T) {
	cases := []struct {
		lines             []string
		file, title, artist string
	}{
		{[]string{"CAN'T FIGHT THIS FEELING", "BY REO SPEEDWAGON", "SID BY DC STAR & CPR"}, "Cant_Fight_this_Feeling", "Can't Fight This Feeling", "Reo Speedwagon"},
		{[]string{"ALONE", "BY HEART", "SID BY DC STAR & CPR", "JULY 1987"}, "Alone_A", "Alone", "Heart"},
		{[]string{"DC STARR", "GLORIA ESTEFAN 9/90"}, "Cuts_Both_Ways", "Cuts Both Ways", "Gloria Estefan"},
		{[]string{"BUDDY HOLLY DCS", "T", "A", "R"}, "Everyday", "Everyday", "Buddy Holly"},
		{[]string{"STORY OF A ROMANCE", "ORIGINAL", "SID & WDS BY DC STARR"}, "Story_of_a_Romance", "Story of a Romance", ""},
	}
	for _, c := range cases {
		g := guessSong(c.lines, c.file, "DC Starr")
		if g.title != c.title || g.artist != c.artist {
			t.Errorf("%s: got %q / %q, want %q / %q", c.file, g.title, g.artist, c.title, c.artist)
		}
	}
	if !guessSong([]string{"STORY OF A ROMANCE", "ORIGINAL"}, "Story_of_a_Romance", "DC Starr").original {
		t.Error("ORIGINAL not noticed")
	}
}

func TestCleanTag(t *testing.T) {
	if got := cleanTag("Café_del {Mar}|~"); got != "Cafe del Mar" {
		t.Fatalf("got %q", got)
	}
	if len(cleanTag(strings.Repeat("A", 100))) != 64 {
		t.Fatal("tags are 64 bytes at most")
	}
}

// the spec's worked example: VAN HALEN.SAX
func TestParseSaxExample(t *testing.T) {
	mus := testMus("VAN HALEN")
	sec := func(typ string, v []byte) []byte {
		b := append([]byte(typ), 0, 0)
		binary.LittleEndian.PutUint16(b[2:], uint16(len(v)))
		return append(b, v...)
	}
	var f bytes.Buffer
	f.Write([]byte{'S', 'A', 'X', 1, 1, 6})
	f.Write(sec("FL", []byte{0x08}))
	f.Write(sec("TI", []byte("VAN HALEN")))
	f.Write(sec("WR", []byte("SAXTOOL 0.1")))
	f.Write(sec("PT", append([]byte{1}, mus...)))
	f.Write(sec("EN", nil))
	si := parseSax(f.Bytes())
	if len(si.problems) != 0 {
		t.Fatal(si.problems)
	}
	if string(si.sections["TI"]) != "VAN HALEN" || !bytes.Equal(si.parts[1], mus) || si.sections["FL"][0] != 8 {
		t.Fatal("sections read wrong")
	}
}

func testMus(text string) []byte {
	v := []byte{0x10, 0x20, 0x01, 0x4F}
	b := []byte{0x33, 0x10}
	for i := 0; i < 3; i++ {
		b = append(b, byte(len(v)), 0)
	}
	for i := 0; i < 3; i++ {
		b = append(b, v...)
	}
	return append(append(b, text...), 0)
}

func TestParseMusChecksVoices(t *testing.T) {
	if p := parseMus(testMus("OK")).problems; len(p) != 0 {
		t.Fatal(p)
	}
	bad := testMus("X")
	bad[8+4*3-1] = 0 // voice 3 no longer ends in HLT
	if p := parseMus(bad).problems; len(p) != 1 {
		t.Fatalf("got %v", p)
	}
}

func TestDecodePicture(t *testing.T) {
	koala := make([]byte, koalaSize)
	koala[1] = 0x60
	doodle := make([]byte, doodleSize)
	doodle[1] = 0x5C
	padded := append(append([]byte{}, koala...), 0, 0) // a disk copy's padding
	// a packed Koala: load address, then 10,001 zero bytes as $FE,0,count runs
	packed := []byte{0x00, 0x60}
	for left := 10001; left > 0; left -= 256 {
		n := min(left, 256)
		packed = append(packed, 0xFE, 0, byte(n%256))
	}
	for _, c := range []struct {
		name string
		d    []byte
		ext  string
		kind int
	}{{"koala", koala, ".pic", 1}, {"doodle", doodle, ".pic", 2}, {"padded", padded, ".pic", 1}, {"packed", packed, ".pgg", 1}} {
		kind, out, err := decodePicture(c.d, c.ext)
		if err != nil || kind != c.kind {
			t.Fatalf("%s: kind %d, %v", c.name, kind, err)
		}
		if (kind == 1 && len(out) != koalaSize) || (kind == 2 && len(out) != doodleSize) {
			t.Fatalf("%s: %d bytes", c.name, len(out))
		}
	}
	if _, _, err := decodePicture(make([]byte, 5000), ".pic"); err == nil {
		t.Fatal("junk accepted")
	}
}

func TestEngineFrequencyTable(t *testing.T) {
	// A-4 is 440 Hz: register value * 1022727 / 2^24 should be close
	n := 4*12 + 9
	hz := float64(freqTab[n]) * 1022727 / (1 << 24)
	if hz < 437 || hz > 443 {
		t.Fatalf("A-4 = %.1f Hz", hz)
	}
}

func TestRenderEndsAndIsNotSilent(t *testing.T) {
	// one voice: WAV PUL, then a quarter note C-4, then HLT; other voices HLT
	v1 := []byte{0x01, 0x87, 0x10, 0x30 | 1, 0x01, 0x4F} // WAV PUL; quarter note (dur code 4), oct 4 (7-3), C; HLT
	h := []byte{0x01, 0x4F}
	mus := []byte{0x33, 0x10, byte(len(v1)), 0, 2, 0, 2, 0}
	mus = append(mus, v1...)
	mus = append(mus, h...)
	mus = append(mus, h...)
	wav := renderSong([]part{{1, mus}}, nil, false, 0)
	if len(wav) < 44 || string(wav[:4]) != "RIFF" {
		t.Fatal("not a WAV")
	}
	secs := float64(len(wav)-44) / 4 / playRate
	if secs < 0.3 || secs > 10 {
		t.Fatalf("song lasted %.2f s", secs)
	}
	var peak int16
	for i := 44; i+1 < len(wav); i += 2 {
		s := int16(binary.LittleEndian.Uint16(wav[i:]))
		if s > peak {
			peak = s
		}
	}
	if peak < 500 {
		t.Fatalf("silent: peak %d", peak)
	}
}

func TestSongCredits(t *testing.T) {
	cases := []struct {
		lines          []string
		ly, co, sy     string
	}{
		{[]string{"LONELY SKY", "WORDS & MUSIC BY CHRIS DE BURGH.", "SID VERSION BY CHUCK KNIGHTS"}, "Chris De Burgh", "Chris De Burgh", ""},
		{[]string{"JINGLE BELL ROCK", "WORDS BY JOE BEALE", "MUSIC BY JIM BOOTHE"}, "Joe Beale", "Jim Boothe", ""},
		{[]string{"EARTH ANGEL", "WORDS AND MUSIC BY", "DOOTSI WILLIAMS, GAYNELL HODGE"}, "Dootsi Williams, Gaynell Hodge", "Dootsi Williams, Gaynell Hodge", ""},
		{[]string{"WHY", "ANNIE LENNOX", "SID/EXT WDS BY DC STARR", "AUGUST 1992"}, "", "", "DC Starr"},
		{[]string{"X", "WORDS AND MUSIC BY: M HAWKER AND"}, "M Hawker", "M Hawker", ""},
	}
	for _, c := range cases {
		ly, co, sy := songCredits(c.lines, "DC Starr")
		if ly != c.ly || co != c.co || sy != c.sy {
			t.Errorf("%v: got %q / %q / %q", c.lines, ly, co, sy)
		}
	}
}

func TestOriginals(t *testing.T) {
	cases := []struct {
		lines []string
		orig  bool
		by    string
	}{
		{[]string{"STORY OF A ROMANCE", "ORIGINAL", "SID & WDS BY DC STARR"}, true, ""},
		{[]string{"MINUTE FUGUE IN E MINOR", "AN", "ORIGINAL COMPOSITION BY", "OCTAVIAN"}, true, "Octavian"},
		{[]string{"ALLEGRO 15", "AN ORIGINAL SID BY DAVE PIKE"}, true, "Dave Pike"},
		{[]string{"NON COMPOSITION MENTIS", "YET ANOTHER ORIGINAL", "FROM THE MAD MIND OF", "OCTAVIAN"}, true, "Octavian"},
		{[]string{"HABANERA", "MUSIC BY GEORGES BIZET", "IN THE ORIGINAL KEY"}, false, ""},
		{[]string{"DOCTOR WHO", "ORIGINAL BY OMEGA FACTOR", "REMIX BY MR CYNIC"}, false, ""},
		{[]string{"WHY", "ORIGINAL SID BY DC STARR"}, false, ""},
		{[]string{"X", "ORIGINAL MASTER COMPOSER"}, false, ""},
	}
	for _, c := range cases {
		g := guessSong(c.lines, "X", "Somebody Else")
		if g.original != c.orig || g.origBy != c.by {
			t.Errorf("%v: original %v by %q", c.lines, g.original, g.origBy)
		}
	}
}
