package main

import (
	"time"
	"crypto/md5"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const ticksPerSecond = 60

var Columns = []string{
	"FILE", "SOURCE", "PARTS", "PART_FILES", "FL", "VIDEO", "LYRICS",
	"TK", "TI", "AR", "AL", "YR", "RD", "SD", "GN", "BP", "CO", "LY", "AN", "SY",
	"LN", "ME", "LENGTH", "MX", "PI", "CROP", "PIC", "PIC_ALT", "PU", "WR",
	"MUS_MD5", "TEXT", "Q_TITLE", "Q_ARTIST", "MATCH", "MATCH_DATE", "VERIFIED", "MB_ID", "MB_TYPE", "MB_SCORE",
	"SIG", "STATUS", "IDX",
}

// RowVersion goes up whenever a newer cgsc-indexer reads songs better (new
// columns, lengths...). A row with an older IDX is rebuilt on the next scan,
// keeping its matches and typed tags, even if the song's files are unchanged.
const RowVersion = "15"

var TagTypes = []string{"TK", "TI", "AR", "AL", "YR", "RD", "SD", "GN", "BP", "CO", "LY", "AN", "SY"}

// MATCH values
const (
	MatchPending  = "pending"  // not looked up yet
	MatchAuto     = "auto"     // MusicBrainz match accepted automatically
	MatchReview   = "review"   // possible matches found; needs a person
	MatchNone     = "none"     // MusicBrainz found nothing
	MatchManual   = "manual"   // set by hand in the review screen
	MatchOriginal = "original" // original composition; no lookup
)

const IndexName = "index.csv"
const FoldersName = "folders.csv"

type Row map[string]string

func newRow() Row {
	r := Row{}
	for _, c := range Columns {
		r[c] = ""
	}
	return r
}

// ---------------------------------------------------------------- .MUS

type musInfo struct {
	lines    []string
	problems []string
}

func parseMus(d []byte) musInfo {
	var mi musInfo
	if len(d) < 8 {
		mi.problems = append(mi.problems, "too short")
		return mi
	}
	v := [3]int{}
	sum := 0
	for i := 0; i < 3; i++ {
		v[i] = int(d[2+i*2]) | int(d[3+i*2])<<8
		sum += v[i]
	}
	end := 8 + sum
	if end > len(d) {
		mi.problems = append(mi.problems, "voice lengths run past end of file")
		return mi
	}
	pos := 8
	for i := 0; i < 3; i++ {
		if v[i] < 2 || d[pos+v[i]-2] != 0x01 || d[pos+v[i]-1] != 0x4F {
			mi.problems = append(mi.problems, fmt.Sprintf("voice %d does not end in HLT", i+1))
		}
		pos += v[i]
	}
	mi.lines = petsciiLines(d[end:])
	return mi
}

// ---------------------------------------------------------------- .SAX

type saxInfo struct {
	sections map[string][]byte
	parts    map[int][]byte
	problems []string
}

func parseSax(d []byte) saxInfo {
	si := saxInfo{sections: map[string][]byte{}, parts: map[int][]byte{}}
	if len(d) < 6 || string(d[:3]) != "SAX" {
		si.problems = append(si.problems, "not a .SAX file")
		return si
	}
	if d[4] > 1 {
		si.problems = append(si.problems, fmt.Sprintf("needs reader version %d", d[4]))
	}
	pos := int(d[5])
	ended := false
	for pos+4 <= len(d) {
		typ := string(d[pos : pos+2])
		ln := int(d[pos+2]) | int(d[pos+3])<<8
		endv := pos + 4 + ln
		if endv > len(d) {
			si.problems = append(si.problems, "section "+typ+" cut short")
			endv = len(d)
		}
		val := d[pos+4 : endv]
		pos = endv
		if typ == "EN" {
			ended = true
			break
		}
		if typ == "PT" {
			if len(val) > 0 && val[0] >= 1 && val[0] <= 8 {
				if _, ok := si.parts[int(val[0])]; !ok {
					si.parts[int(val[0])] = val[1:]
				}
			}
			continue
		}
		if _, ok := si.sections[typ]; !ok {
			si.sections[typ] = val
		}
	}
	if !ended {
		si.problems = append(si.problems, "no EN section (file cut short)")
	}
	if _, ok := si.parts[1]; !ok {
		si.problems = append(si.problems, "no part 1")
	}
	return si
}

// ---------------------------------------------------------------- song text

var (
	reCredit  = regexp.MustCompile(`(?i)\b(SID|VOICE|VOICES|ARR|ARRG|ARRANGED|ARRANGEMENT|WDS|WORDS BY|LYRICS BY|STEREO|SIDRANGED|PROGRAM\w*|ENTERED|SIDPLAYER|COMMODORE|FIRST ATTEMPT|SID\w*(IZED|ISED|DED)|SIDTHESIZED|SYNTHESIZED|TRANSCRIBED|CODED|KEYED|TYPED|COURTES\w*|ENSID|MODIFIED|REQUESTED|DONE ON)\b|DC STAR`)
	reDate    = regexp.MustCompile(`(?i)\b(JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|SEPT|OCT|NOV|DEC)[A-Z]*\.?\s+'?(19|20)?\d\d\b|\b\d{1,2}/(\d{1,2}/)?\d{2,4}\b|^\s*(19|20)\d\d\s*$`)
	rePartSfx = regexp.MustCompile(`_[A-D]$`)
	reOrig    = regexp.MustCompile(`(?i)\bORIGINAL\b`)
	// an original song says so plainly: "AN ORIGINAL COMPOSITION (BY)", "AN ORIGINAL SID BY",
	// "AN ORIGINAL BY", or a line of just "(AN) ORIGINAL"; not "IN THE ORIGINAL KEY",
	// "ORIGINAL SCORE BY BIZET", or "ORIGINAL (SID) BY" / "6 VOICE ORIGINAL BY" / "REMIX &
	// ORIGINAL BY", which mean the first SID version of an existing song
	reOrigSong = regexp.MustCompile(`(?i)^\W*(AN |YET ANOTHER |ANOTHER |A [A-Z0-9'.\- ]{1,30} )?ORIGINAL\W*$|\bORIGINAL (SID |MUSIC )?(COMPOSITION|SONG|TUNE|PIECE)\b|\b(AN|ANOTHER) ORIGINAL SID\b|\bAN ORIGINAL BY\b`)
	reByName   = regexp.MustCompile(`(?i)\bBY\b[\s:*>]*(.*)$`)
	reBy      = regexp.MustCompile(`(?i)^[.\s]*(WRITTEN |PERFORMED |COMPOSED |MUSIC |AS PERFORMED )?BY[\s:\-]+(.+)$`)
	reLetters = regexp.MustCompile(`[A-Za-z]{2}`)
	// who sings or plays it: "SUNG BY: JANET JACKSON", "AS RECORDED BY", "PERFORMED BY"
	reSungBy = regexp.MustCompile(`(?i)\b(?:(?:AS |ORIGINALLY )?(?:SUNG|PERFORMED|RECORDED|MADE FAMOUS|POPULARIZED)|HIT|SONG) BY\b[\s:*\-]*(.*)$|^\W*VOCALS?\b[\s:\-]+(.+)$`)
	// what some cards put before a title or a name: "TITLE:", "BY ", "COMP. BY:"
	reLeadWord = regexp.MustCompile(`(?i)^\W*(TITLE|SONG|ARTIST|VOCALS?|BY|COMP|COMPOSED|COMPOSER|WRITTEN)\b\.?(\s+BY)?\s*[:\-]?\s*`)
	// a line under the title that isn't who made the song: a subtitle in brackets
	// or quotes, "FROM ...", a "THEME FROM ..." note
	reNotArtist = regexp.MustCompile(`(?i)^\W*(\(|\[|"|'|FROM\b|THEME\b|LOVE THEME\b|MAIN THEME\b|SONG FROM\b|TITLE SONG\b)|\bTHEME FROM\b`)
	// "MUSIC GEORGE MICHAEL", "MUSIC: LIONEL RICHIE": the word before the name
	reMusicLead = regexp.MustCompile(`(?i)^\W*((MUSIC|LYRICS?|WORDS|WDS)\b\s*(&|AND|/)?\s*)+[\s:\-]*`)
	// "HANK WILLIAMS, 1951", "ANTONIO VIVALDI (1675-1741)": years after a name
	// a line under a title that describes the piece, not who made it
	reSubtitle = regexp.MustCompile(`(?i)\b(OVERTURE|ALLEGRO|ADAGIO|ANDANTE|LARGO|PRESTO|MODERATO|VIVACE|MOVEMENT|MVMT|SUITE|SYMPHONY|CONCERTO|SONATA|QUINTET|QUARTET|TRIO|WALTZ|MARCH|POLKA|DANCE|FOLK|SONG|THEME|ACT|OPUS|OP\.|NO\.|MAJOR|MINOR|BALLET|OPERA|CANTATA|PRELUDE|FUGUE|PART|MEDLEY|SING|HYMN|CAROL)\b`)
	reTitleLead  = regexp.MustCompile(`(?i)^\W*TITLE\s*:\s*`)
	reParenYears = regexp.MustCompile(`\s*\([^)]*\d{4}[^)]*\)`)
	reYearTail = regexp.MustCompile(`[,\s]*\(?\b(1[5-9]|20)\d\d(\s*-\s*(1[5-9]|20)\d\d)?\b\)?\s*$`)
	reFileTag = regexp.MustCompile(`\s*\([^)]*\)\s*`)
)

type songGuess struct {
	title, artist string
	titleLine     int    // which line of the text holds the title (-1: none)
	byLine        string // an artist named on the title's own second line
	original      bool
	origBy        string // an original's writer, when its text names one
}

// reFileMark finds what file names add to a title: "-Alt-", "_Remix",
// "_ExtWds", "_Stereo".
var (
	reLyricTail = regexp.MustCompile(`^(.*?)[,;]?\s*(LYRICS?|WORDS)$`)
	reDedication = regexp.MustCompile(`(?i)^\W*(FOR|TO|DEDICATED TO|IN MEMORY OF)\s+[A-Z]`)
	reNoOne     = regexp.MustCompile(`(?i)^\W*(AUTHORS?|COMPOSERS?|ARTISTS?)?\W*(UNKNOWN|ANONYMOUS)\W*$`)
)

var (
	// the years someone lived, on a line of their own: "(1840-1893)", "1816-1871", "(1904-)"
	reLifeYears = regexp.MustCompile(`^\s*\(?\s*1[2-9]\d\d\s*-\s*((1[2-9]|20)\d\d)?\s*\)?\s*$`)
	// a name with them: "FREDERIC CHOPIN (1810-1849)"
	reNameLife = regexp.MustCompile(`^\s*([A-Za-z][A-Za-z .,'-]{3,40}?)\s*\(\s*1[2-9]\d\d\s*-\s*((1[2-9]|20)\d\d)?\s*\)`)
	reLeadBy   = regexp.MustCompile(`(?i)^BY\s+`)
)

// a part number and what follows it: "Pt3 Larghetto", "Part 2", "-- Part 2", "(2)"
var rePartOf = regexp.MustCompile(`(?i)[\s,-]*(\b(pt|part)\.?\s*\d+\b.*|\(\d\)\s*)$`)

var reInKey = regexp.MustCompile(`(?i)_in_[A-G]$`)

// words that carry a title on to the next line ("ALL THAT THRILLS MY SOUL" /
// "IS JESUS"): such a line is the rest of the title, not the artist
// ("FOR LORI" is a dedication, "AND RICKY VAN SHELTON" a duet partner, "WAS (NOT WAS)" a band: not these)
var contWords = map[string]bool{"IS": true, "ARE": true, "WERE": true, "LIKE": true, "OF": true,
	"IN": true, "ON": true, "WITH": true, "THAT": true} // not WHEN ("WHEN IN ROME"), WHO: bands

var reFileMark = regexp.MustCompile(`(?i)([_\-]+(alt|remix|rmx|ext ?wds|extwds|xwds|wds|stereo|mono)[_\-]*)+$`)

// remnantOf tells whether a line is the title again with letters missing:
// "IENNA IFE" under VIENNA LIFE, whose big first letters are graphics.
func remnantOf(line, title string) bool {
	l, t := norm(line), norm(title)
	if len(l) < 3 || len(t) == 0 || l == t || len(l) > len(t) {
		return l == t && l != ""
	}
	j := 0
	for i := 0; i < len(t) && j < len(l); i++ {
		if t[i] == l[j] {
			j++
		}
	}
	return j == len(l) && len(l)*10 >= len(t)*6
}

// letterSpaced tells a title written with its letters apart ("S U N D O W N").
func letterSpaced(l string) bool {
	f := strings.Fields(l)
	if len(f) < 4 {
		return false
	}
	one := 0
	for _, w := range f {
		if len(norm(w)) <= 1 {
			one++
		}
	}
	return one*10 >= len(f)*7
}

// wordsWithin tells whether a line is the file's title with at most two
// more words ("KISSING A FOOL" for Kissing_Fool), and no credit.
func wordsWithin(title, line string) bool {
	fw, lw := strings.Fields(strings.ToLower(title)), strings.Fields(strings.ToLower(line))
	if len(fw) < 2 || len(lw) <= len(fw) || len(lw)-len(fw) > 2 || reByName.MatchString(line) {
		return false
	}
	j := 0
	for _, w := range lw {
		if j < len(fw) && norm(w) == norm(fw[j]) {
			j++
		}
	}
	return j == len(fw)
}

func fileTitle(base string) string {
	t := reFileMark.ReplaceAllString(base, "")
	if !reInKey.MatchString(t) { // "Cannon_in_D" is in D, not part D
		t = rePartSfx.ReplaceAllString(t, "")
	}
	t = reFileTag.ReplaceAllString(t, " ")
	t = strings.ReplaceAll(t, "_", " ")
	return titleCase(strings.ToUpper(strings.TrimSpace(t)))
}

// guessSong works out the title and artist to search for from the song's
// description text and file name.
// cleanArtist drops the arranger's own signature ("DC", "DCS", "DCSTARR")
// and stray single letters left over from text laid out in columns.
func cleanArtist(a, arranger string) string {
	if !strings.Contains(a, " ") && strings.Count(a, "-") >= 2 {
		a = strings.ReplaceAll(a, "-", " ")
	}
	arr := norm(arranger)
	var keep []string
	for _, w := range strings.Fields(a) {
		n := norm(w)
		if n == "" {
			continue
		}
		if arr != "" && ((len(n) <= 3 && strings.HasPrefix(arr, n)) || (len(n) >= 6 && len(arr) >= 6 && n[:6] == arr[:6])) {
			continue
		}
		if len(n) == 1 && !strings.EqualFold(w, "a") && !strings.EqualFold(w, "&") && !(n[0] >= '0' && n[0] <= '9') {
			continue
		}
		keep = append(keep, w)
	}
	out := strings.Trim(strings.Join(keep, " "), " .,:-&")
	if len(norm(out)) < 2 {
		return ""
	}
	return out
}

func guessSong(lines []string, base, arranger string) songGuess {
	g := songGuess{}
	ft := fileTitle(base)
	fn := norm(ft)
	an := norm(arranger)
	// a credit line: the usual words, or the arranger's own name with his town
	credit := func(l string) bool {
		return reCredit.MatchString(l) || (len(an) >= 6 && strings.Contains(norm(l), an))
	}
	titleIdx, titleEnd := -1, -1
	for i, l := range lines {
		// "G ROSEANNA": a letter left over from a graphic before the title
		if f := strings.Fields(l); len(f) > 1 && len(f[0]) == 1 && norm(strings.Join(f[1:], " ")) == fn {
			l = strings.Join(f[1:], " ")
		}
		ln := norm(l)
		if ln == "" || credit(l) {
			continue
		}
		if ln == fn {
			titleIdx, titleEnd = i, i
			if !letterSpaced(l) {
				g.title = l // same words as the file name, with the punctuation back
			}
			break
		}
		// a title split over two lines: "IT WOULD TAKE" / "A STRONG, STRONG MAN";
		// also "O THE BLOOD WILL NEVER" / "LOSE IT'S POWER" for
		// Blood_will_Never_lose_its_Power (a graphic letter, and a "THE" the
		// file name leaves out)
		l2 := l
		if f := strings.Fields(l2); len(f) > 1 && len(f[0]) == 1 && !strings.EqualFold(f[0], "A") && !strings.EqualFold(f[0], "I") {
			f = f[1:]
			// "B DIRTY DIANA B": a graphic letter at each end
			if n := len(f); n > 1 && len(f[n-1]) == 1 && !strings.EqualFold(f[n-1], "A") && !strings.EqualFold(f[n-1], "I") {
				f = f[:n-1]
			}
			l2 = strings.Join(f, " ")
		}
		ln2 := norm(l2)
		if f := strings.Fields(l2); len(f) > 1 && strings.EqualFold(f[0], "THE") && !strings.HasPrefix(fn, "the") && strings.HasPrefix(fn, norm(strings.Join(f[1:], " "))) {
			ln2 = norm(strings.Join(f[1:], " "))
		}
		if len(ln2) >= 3 && strings.HasPrefix(fn, ln2) && i+1 < len(lines) {
			rest, nl := fn[len(ln2):], lines[i+1]
			if nn := norm(nl); rest != "" && strings.HasPrefix(nn, rest) {
				titleIdx, titleEnd = i, i+1
				l = l2
				if letterSpaced(l) || letterSpaced(nl) {
					// "P A S A D E N A": keep the file name's spelling
				} else if nn == rest {
					g.title = l + " " + nl
				} else if m := reByName.FindStringSubmatch(nl); m != nil {
					// "LOOKING FOR BY U2": the line goes on to name the artist
					g.byLine = m[1]
					var got string
					for _, w := range strings.Fields(nl) {
						if norm(got) == rest {
							break
						}
						got += " " + w
					}
					if norm(got) == rest {
						g.title = l + got
					}
				}
				break
			}
		}
		// the title with a word or two the file name leaves out:
		// "THROWING IT ALL AWAY" for Throwing_it_Away
		if wordsWithin(ft, l2) {
			titleIdx, titleEnd = i, i
			g.title = l2
			break
		}
		if (len(fn) >= 5 && strings.Contains(ln, fn) && len(ln) <= len(fn)*3) ||
			(len(ln) >= 6 && strings.Contains(fn, ln) && len(ln)*10 >= len(fn)*6) {
			titleIdx, titleEnd = i, i // the title line, but with extra words: keep the file name
			// "THE CANNON IN D BY PACHELBEL": the line goes on to name the writer
			if m := reByName.FindStringSubmatch(l); m != nil && strings.Contains(norm(strings.SplitN(strings.ToUpper(l), " BY", 2)[0]), fn) {
				g.byLine = strings.TrimSpace(m[1])
			}
			break
		}
	}
	g.titleLine = titleIdx
	if g.title == "" {
		g.title = ft
	}
	// the title carried on to the next line: "ALL THAT THRILLS MY SOUL" / "IS JESUS"
	if titleIdx >= 0 && titleEnd+1 < len(lines) {
		nl := strings.TrimSpace(lines[titleEnd+1])
		f := strings.Fields(strings.ToUpper(nl))
		if len(f) >= 2 && len(f) <= 4 && contWords[f[0]] && !credit(nl) && lineDate(nl) == "" &&
			!strings.Contains(" "+strings.ToUpper(nl)+" ", " BY ") && !strings.Contains(strings.ToUpper(nl), "WISH") &&
			!strings.Contains(norm(g.title), norm(nl)) {
			if g.title == ft && !strings.Contains(fn, norm(nl)) {
				g.title = strings.ToUpper(ft) + " " + nl
			} else if g.title != ft {
				g.title += " " + nl
			}
			titleEnd++
		}
	}
	g.title = titleCase(undecorate(reTitleLead.ReplaceAllString(g.title, "")))
	for i, l := range lines {
		if !reOrigSong.MatchString(l) {
			continue
		}
		g.original = true
		// who wrote it: "...BY NAME", "...BY" / "NAME", "FROM THE MAD MIND OF" / "NAME"
		if m := reByName.FindStringSubmatch(l); m != nil {
			g.origBy = tidyName(lines, i, m[1], arranger)
		} else if i+1 < len(lines) {
			nl := strings.ToUpper(strings.TrimSpace(lines[i+1]))
			if m := reByName.FindStringSubmatch(lines[i+1]); m != nil && strings.HasPrefix(nl, "BY") {
				g.origBy = tidyName(lines, i+1, m[1], arranger)
			} else if strings.HasSuffix(nl, " OF") || strings.HasSuffix(nl, " BY") || strings.HasSuffix(nl, "BY:") {
				g.origBy = tidyName(lines, i+1, "", arranger)
			}
		}
		break
	}
	// artist: whoever sings or plays it, when the text says ("SUNG BY")
	for i, l := range lines {
		m := reSungBy.FindStringSubmatch(l)
		if m == nil || credit(strings.SplitN(strings.ToUpper(l), " BY", 2)[0]) {
			continue
		}
		a := m[1] + m[2]
		if strings.TrimSpace(a) == "" && i+1 < len(lines) && !credit(lines[i+1]) {
			a = lines[i+1] // "RECORDED BY" / "CLARENCE "FROGMAN" HENRY"
		}
		if a = strings.TrimSpace(reDate.ReplaceAllString(a, "")); norm(a) != "" {
			g.artist = a
			break
		}
	}
	// else a composer's name over (or beside) the years he lived:
	// "GIUSEPPE VERDI" / "(1813-1901)", "FREDERIC CHOPIN (1810-1849)"
	for i, l := range lines {
		if g.artist != "" || (titleIdx >= 0 && i <= titleEnd) {
			continue
		}
		if reLifeYears.MatchString(l) {
			if i-1 > titleEnd && !credit(lines[i-1]) && !reLifeYears.MatchString(lines[i-1]) && lineDate(lines[i-1]) == "" {
				g.artist = reLeadBy.ReplaceAllString(strings.TrimSpace(lines[i-1]), "")
			}
		} else if m := reNameLife.FindStringSubmatch(l); m != nil && !credit(l) {
			g.artist = reLeadBy.ReplaceAllString(strings.TrimSpace(m[1]), "")
		}
	}
	// else a BY line that is not the arranger's credit
	for i, l := range lines {
		if g.artist != "" {
			break
		}
		if (titleIdx >= 0 && i >= titleIdx && i <= titleEnd) || credit(l) {
			continue
		}
		if m := reBy.FindStringSubmatch(l); m != nil {
			a := strings.TrimSpace(reDate.ReplaceAllString(m[2], ""))
			if a != "" && norm(a) != "" {
				g.artist = a
				break
			}
		}
	}
	// else the line right after the title (or after a subtitle under it), if
	// it looks like a name
	if g.artist == "" && g.byLine != "" {
		g.artist = g.byLine
	}
	for j := titleEnd + 1; g.artist == "" && titleIdx >= 0 && j < len(lines) && j <= titleEnd+3; j++ {
		l := lines[j]
		if reNotArtist.MatchString(l) || reSubtitle.MatchString(l) || lineDate(l) != "" || remnantOf(l, g.title) ||
			reDedication.MatchString(l) { // "FOR LORI": a dedication

			continue // "(TILL IT'S GONE)", "FROM BEETLEJUICE", "OVERTURE", a date: look at the next line
		}
		if m := reByName.FindStringSubmatch(l); m != nil && !credit(l) && strings.TrimSpace(m[1]) != "" {
			g.artist = m[1] // "RAGTIME TUNE BY JOSEPH LAMB"
			// "MAURICE YVAIN, LYRIC BY CHANNING": the composer comes first
			pre := strings.TrimSpace(strings.SplitN(strings.ToUpper(l), " BY", 2)[0])
			if mm := reLyricTail.FindStringSubmatch(pre); mm != nil && norm(mm[1]) != "" {
				g.artist = mm[1]
			}
		} else if !credit(l) && !reDate.MatchString(l) && !reOrig.MatchString(l) &&
			len(strings.Fields(l)) <= 6 && !strings.HasSuffix(strings.ToUpper(l), " BY") {
			g.artist = l
		}
		break
	}
	// title from the file name: the first plain line that names someone
	if g.artist == "" && titleIdx < 0 {
		for _, l := range lines {
			if credit(l) || reOrig.MatchString(l) || strings.Contains(strings.ToUpper(l), " BY") ||
				(len(norm(l)) >= 3 && strings.Contains(fn, norm(l))) || reSubtitle.MatchString(l) || remnantOf(l, ft) {
				continue // part of the title, a description, or the title missing its big letters
			}
			a := strings.TrimSpace(reDate.ReplaceAllString(l, ""))
			n := len(strings.Fields(a))
			if n >= 1 && n <= 6 && len(norm(a)) >= 3 && reLetters.MatchString(a) {
				g.artist = a
				break
			}
		}
	}
	if reNoOne.MatchString(g.artist) {
		g.artist = "" // "AUTHORS: UNKNOWN"
	}
	if lineDate(g.artist) != "" || !strings.ContainsAny(strings.ToUpper(g.artist), "ABCDEFGHIJKLMNOPQRSTUVWXYZ") || remnantOf(g.artist, g.title) {
		g.artist = "" // a date, or the title again with its big first letters drawn as graphics
	}
	g.artist = reLeadWord.ReplaceAllString(g.artist, "")
	g.artist = reMusicLead.ReplaceAllString(g.artist, "")
	g.artist = reParenYears.ReplaceAllString(g.artist, "")
	g.artist = reYearTail.ReplaceAllString(g.artist, "")
	g.artist = titleCase(cleanArtist(strings.Trim(g.artist, " .,:-"), arranger))
	return g
}

// ---------------------------------------------------------------- credits

var (
	// who made the .WDS lyrics file: "SID & WDS BY", ".WDS FILE ADDED BY",
	// "EXTENDED WDS BY", "WORDS ADDED BY", "LYRICS SYNCED BY"...
	reWdsMaker = regexp.MustCompile(`(?i)(\.WDS|\b(E?X|EXT|EXTENDED|XTENDED)\.? (WDS|WORDS)|\bSID ?(&|AND|/) ?(EXT\.? |EXTENDED )?(WDS|WORDS)|\bMUS ?& ?\.?WDS|\bWDS FILE|\bWORDS ADDED|\bWORDS & TEXT ARR|\b(LYRICS|WORDS|WDS) (ADDED|SYNCED|SYNCHED|TIMED|ENTERED|TYPED))[^A-Z]*(.*?)\bBY\b[\s:]*(.*)$`)
	// inside a .WDS, "WDS BY" names whoever made the file
	reWdsBy = regexp.MustCompile(`(?i)^\W*(.*\b)?WDS BY\b[\s:]*(.*)$`)
	// the original song's writers
	reWordsMusic = regexp.MustCompile(`(?i)^\W*(WORDS|WDS|LYRICS?|SONG) ?(AND|&|/) ?(MUSIC|MUS|WORDS)( ARR\.?)? BY\b[\s:]*(.*)$|^\W*MUSIC ?(AND|&|/) ?(WORDS|WDS|LYRICS) BY\b[\s:]*(.*)$`)
	reWordsBy    = regexp.MustCompile(`(?i)^\W*(ENG(LISH|\.)? )?(WORDS|WDS|LYRICS?) BY\b[\s:]*(.*?)(,? MUSIC BY\b[\s:]*(.*))?$`)
	reMusicBy    = regexp.MustCompile(`(?i)^\W*MUSIC BY\b[\s:]*(.*)$`)
)

// tidyName tidies a name found after "BY" on line i (or, when the line ends
// there, on the next line); "" if it isn't a usable name.
func tidyName(lines []string, i int, s, arranger string) string {
	s = strings.Trim(strings.TrimSpace(reDate.ReplaceAllString(s, "")), " .,:;-<>\"'")
	if s == "" && i+1 < len(lines) && !reCredit.MatchString(lines[i+1]) && !reDate.MatchString(lines[i+1]) {
		s = strings.Trim(strings.TrimSpace(lines[i+1]), " .,:;-<>\"'")
	}
	// a name cut off by the end of the line: drop the dangling "and" / "&"
	for _, tail := range []string{" AND", " &", ","} {
		if strings.HasSuffix(strings.ToUpper(s), tail) {
			s = strings.TrimSpace(s[:len(s)-len(tail)])
		}
	}
	if s == "" || strings.Contains(strings.ToUpper(" "+s+" "), " BY ") || len(norm(s)) < 3 {
		return ""
	}
	// garbage left by graphics: mostly one- and two-letter bits, or "a.k.a"
	words := strings.Fields(s)
	short := 0
	for _, w := range words {
		if len(norm(w)) <= 2 {
			short++
		}
	}
	if short*2 > len(words) || strings.EqualFold(strings.Trim(s, "."), "a.k.a") {
		return ""
	}
	// the arranger's own name (or what graphics left of it, or a team
	// spelling like DCSTARNCPR) comes back as the arranger is written
	if an, ns := norm(arranger), norm(s); an != "" &&
		(ns == an || strings.HasPrefix(an, ns) || strings.HasPrefix(ns, an) ||
			(len(ns) >= 4 && strings.HasSuffix(an, ns)) || similar(ns, an) >= 0.75) {
		return arranger
	}
	if strings.ToLower(s) == s {
		s = strings.ToUpper(s) // lower case on the C64 screen: title-case it too
	}
	return titleCase(s)
}

// songCredits reads who wrote the original song (lyricist, composer) and who
// made the .WDS (syncedBy) from the song's text. A credit whose name is on the
// next line ("WORDS AND MUSIC BY" / "GRAHAM NASH") is followed there.
func songCredits(lines []string, arranger string) (lyricist, composer, syncedBy string) {
	name := func(i int, s string) string { return tidyName(lines, i, s, arranger) }
	for i, l := range lines {
		if m := reWdsMaker.FindStringSubmatch(l); m != nil && syncedBy == "" {
			syncedBy = name(i, m[len(m)-1])
			continue
		}
		if m := reWordsMusic.FindStringSubmatch(l); m != nil {
			n := m[5]
			if n == "" {
				n = m[8]
			}
			if who := name(i, n); who != "" {
				if lyricist == "" {
					lyricist = who
				}
				if composer == "" {
					composer = who
				}
			}
			continue
		}
		if m := reWordsBy.FindStringSubmatch(l); m != nil {
			if who := name(i, m[4]); who != "" && lyricist == "" {
				lyricist = who
			}
			if m[6] != "" && composer == "" {
				composer = name(i, m[6])
			}
			continue
		}
		if m := reMusicBy.FindStringSubmatch(l); m != nil && composer == "" {
			composer = name(i, m[1])
		}
	}
	return lyricist, composer, syncedBy
}

// wdsCredits reads the credits a .WDS lyrics file carries: who made it
// ("EXTENDED WORDS BY CPR", "WDS BY JON RAFALAK") and, sometimes, the original
// lyricist ("LYRICS BY RUTH WRIGHT").
// wdsLines reads a .WDS's text: $00 ends a line like $0D does (it doesn't
// end the text, as in a .MUS title card).
func wdsLines(wds []byte) []string {
	text := make([]byte, len(wds))
	for i, b := range wds {
		if b == 0x00 {
			b = 0x0D
		}
		text[i] = b
	}
	return petsciiLines(text)
}

func wdsCredits(wds []byte, arranger string) (lyricist, syncedBy string) {
	lines := wdsLines(wds)
	ly, _, sy := songCredits(lines, arranger)
	if sy == "" {
		for i, l := range lines {
			if m := reWdsBy.FindStringSubmatch(l); m != nil {
				if strings.Contains(strings.ToUpper(m[1]), "MUS") {
					continue // "WDS & MUS BY": the songwriter
				}
				_, _, sy = songCredits([]string{"SID & WDS BY " + m[2], next(lines, i)}, arranger)
				if sy != "" {
					break
				}
			}
		}
	}
	// "WORDS BY CPR" in the arranger's own lyrics file is the file's maker
	if sy == "" && ly != "" && norm(ly) != "" && strings.Contains(norm(arranger), norm(ly)) {
		sy, ly = ly, ""
	}
	return ly, sy
}

func next(lines []string, i int) string {
	if i+1 < len(lines) {
		return lines[i+1]
	}
	return ""
}

// ---------------------------------------------------------------- folders

var partExt = map[string]int{".mus": 1, ".str": 2, ".sa3": 3, ".sa4": 4, ".sa5": 5, ".sa6": 6, ".sa7": 7, ".sa8": 8}

type songFiles struct {
	base  string
	files map[string]string // lower ext -> real file name
	sizes map[string]int64
	mtime map[string]int64
	pics  []picFile // pictures for this song (.pic, .pgg, .pjj), _alt ones included
}

type picFile struct {
	name  string
	size  int64
	mtime int64
	alt   bool // NAME_alt.pic, NAME_alt2.pgg...
}

var picExts = map[string]int{".pic": 0, ".pgg": 1, ".pjj": 2} // order of preference

var reAltSfx = regexp.MustCompile(`(?i)_alt\d*$`)

// listSongs groups the files in one folder by song name. Pictures pair with
// their song by name, with or without an _alt suffix; a picture whose name is
// a little off (cut short, a stray underscore or space, other letter case)
// still pairs when exactly one song fits.
func listSongs(dir string) (map[string]*songFiles, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	songs := map[string]*songFiles{}
	var loose []picFile
	var looseBase []string
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		_, isPart := partExt[ext]
		_, isPic := picExts[ext]
		if !isPart && !isPic && ext != ".wds" && ext != ".sax" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		base := name[:len(name)-len(ext)]
		if isPic {
			pf := picFile{name: name, size: info.Size(), mtime: info.ModTime().Unix()}
			b := reAltSfx.ReplaceAllString(base, "")
			pf.alt = b != base
			loose = append(loose, pf)
			looseBase = append(looseBase, b)
			continue
		}
		key := strings.ToLower(base)
		sf := songs[key]
		if sf == nil {
			sf = &songFiles{base: base, files: map[string]string{}, sizes: map[string]int64{}, mtime: map[string]int64{}}
			songs[key] = sf
		}
		sf.files[ext] = name
		sf.sizes[ext] = info.Size()
		sf.mtime[ext] = info.ModTime().Unix()
		if ext == ".mus" || ext == ".sax" {
			sf.base = base
		}
	}
	// keep only names that are songs
	for k, sf := range songs {
		if sf.files[".mus"] == "" && sf.files[".sax"] == "" {
			delete(songs, k)
		}
	}
	// pair the pictures
	for i, pf := range loose {
		b := looseBase[i]
		if sf, ok := songs[strings.ToLower(b)]; ok {
			sf.pics = append(sf.pics, pf)
			continue
		}
		nb := norm(b)
		var hit *songFiles
		hits := 0
		for _, sf := range songs {
			ns := norm(sf.base)
			if ns == nb || (len(nb) >= 8 && strings.HasPrefix(ns, nb)) {
				hit = sf
				hits++
			}
		}
		if hits == 1 {
			hit.pics = append(hit.pics, pf)
			continue
		}
		// a song split into parts (NAME_A, NAME_B...) shares one picture
		for _, sf := range songs {
			if rePartSfx.MatchString(sf.base) && norm(rePartSfx.ReplaceAllString(sf.base, "")) == nb {
				sf.pics = append(sf.pics, pf)
			}
		}
	}
	for _, sf := range songs {
		sort.Slice(sf.pics, func(i, j int) bool {
			a, b := sf.pics[i], sf.pics[j]
			if a.alt != b.alt {
				return !a.alt
			}
			ea, eb := picExts[strings.ToLower(filepath.Ext(a.name))], picExts[strings.ToLower(filepath.Ext(b.name))]
			if ea != eb {
				return ea < eb
			}
			return strings.ToLower(a.name) < strings.ToLower(b.name)
		})
	}
	return songs, nil
}

// signature changes whenever any file of the song is added, removed or changed.
func (sf *songFiles) signature(kind string) string {
	var exts []string
	for e := range sf.files {
		if kind == "sax" && e != ".sax" {
			continue
		}
		if kind == "mus" && e == ".sax" {
			continue
		}
		exts = append(exts, e)
	}
	sort.Strings(exts)
	h := fnv.New64a()
	for _, e := range exts {
		fmt.Fprintf(h, "%s:%d:%d;", strings.ToLower(sf.files[e]), sf.sizes[e], sf.mtime[e])
	}
	if kind == "mus" {
		for _, p := range sf.pics {
			fmt.Fprintf(h, "%s:%d:%d;", strings.ToLower(p.name), p.size, p.mtime)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func ticksToMSS(t int) string {
	s := t / ticksPerSecond
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func arrangerFor(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	var comps []string
	for _, p := range parts {
		if p != "" && p != "." {
			comps = append(comps, p)
		}
	}
	if len(comps) > 0 && strings.EqualFold(comps[0], "music") {
		comps = comps[1:]
	}
	if len(comps) == 0 {
		return ""
	}
	return cleanTag(strings.ReplaceAll(comps[0], "_", " "))
}

// buildRowMus catalogs a song kept as loose files.
func buildRowMus(dir, rel string, sf *songFiles, lengths *SongLengths) Row {
	r := newRow()
	r["FILE"] = sf.base
	r["SOURCE"] = "MUS"
	var problems []string
	mus, err := os.ReadFile(filepath.Join(dir, sf.files[".mus"]))
	if err != nil {
		r["STATUS"] = "cannot read: " + err.Error()
		return r
	}
	mi := parseMus(mus)
	problems = append(problems, mi.problems...)

	partFiles := []string{sf.files[".mus"]}
	parts := []part{{1, mus}}
	n := 2
	for ; n <= 8; n++ {
		ext := ".str"
		if n > 2 {
			ext = fmt.Sprintf(".sa%d", n)
		}
		fn, ok := sf.files[ext]
		if !ok {
			break
		}
		pd, err := os.ReadFile(filepath.Join(dir, fn))
		if err == nil {
			parts = append(parts, part{n, pd})
			for _, p := range parseMus(pd).problems {
				problems = append(problems, strings.ToUpper(ext[1:])+": "+p)
			}
		}
		partFiles = append(partFiles, fn)
	}
	var stray []string
	for e, pn := range partExt {
		if pn >= n && sf.files[e] != "" {
			stray = append(stray, e)
		}
	}
	if len(stray) > 0 {
		sort.Strings(stray)
		problems = append(problems, "parts after a gap ignored: "+strings.Join(stray, " "))
	}
	nparts := len(partFiles)
	lyrics := sf.files[".wds"] != ""
	listed := append([]string{}, partFiles...)
	if lyrics {
		listed = append(listed, sf.files[".wds"])
	}
	problems = append(problems, setPictures(r, dir, sf.pics, "")...)
	fl := nparts - 1
	if lyrics {
		fl |= 0x20
	}
	sum := md5.Sum(mus)
	r["PARTS"] = strconv.Itoa(nparts)
	r["PART_FILES"] = strings.Join(listed, ";")
	r["FL"] = fmt.Sprintf("%02X", fl)
	r["VIDEO"] = "unknown"
	if lyrics {
		r["LYRICS"] = "Y"
	}
	r["MUS_MD5"] = hex.EncodeToString(sum[:])
	r["TEXT"] = strings.Join(mi.lines, " | ")
	g := guessSong(mi.lines, sf.base, arrangerFor(rel))
	r["Q_TITLE"] = cleanTag(g.title)
	r["Q_ARTIST"] = cleanTag(g.artist)
	r["TI"] = r["Q_TITLE"]
	// one part of a long piece: look up the piece ("Concerto for Clarinet Pt3")
	if t := strings.TrimSpace(rePartOf.ReplaceAllString(r["Q_TITLE"], "")); len(t) >= 4 {
		r["Q_TITLE"] = t
	}
	r["AN"] = arrangerFor(rel)
	ly, co, sy := songCredits(mi.lines, r["AN"])
	r["LY"], r["CO"] = cleanTag(ly), cleanTag(co)
	if lyrics {
		// whoever made the .WDS: named on the title card, else in the .WDS
		// itself, else the arranger, who usually did it
		if wds, err := os.ReadFile(filepath.Join(dir, sf.files[".wds"])); err == nil {
			wly, wsy := wdsCredits(wds, r["AN"])
			if sy == "" {
				sy = wsy
			}
			if r["LY"] == "" {
				r["LY"] = cleanTag(wly)
			}
		}
		if sy == "" {
			sy = r["AN"]
		}
		r["SY"] = cleanTag(sy)
	}
	// SD: the card's date, else the .WDS's (lyrics were often added later)
	r["SD"] = sidDate(mi.lines, g.titleLine)
	if r["SD"] == "" && lyrics {
		if wds, err := os.ReadFile(filepath.Join(dir, sf.files[".wds"])); err == nil {
			r["SD"] = sidDate(wdsLines(wds), -1)
		}
	}
	if g.original {
		// an original: whoever SIDranged it wrote and performed it, unless the
		// text names someone else
		r["MATCH"] = MatchOriginal
		if r["AR"] == "" {
			r["AR"] = cleanTag(g.origBy)
		}
		if r["AR"] == "" {
			r["AR"] = r["AN"]
		}
		if r["CO"] == "" {
			r["CO"] = r["AR"]
		}
	} else {
		r["MATCH"] = MatchPending
	}
	setTiming(r, parts)
	if r["LN"] == "" && r["LENGTH"] == "" && lengths != nil {
		if t, ok := lengths.lookup(r["MUS_MD5"], filepath.ToSlash(filepath.Join(rel, sf.files[".mus"]))); ok {
			r["LN"] = strconv.Itoa(t)
			r["LENGTH"] = ticksToMSS(t)
		}
	}
	r["SIG"] = sf.signature("mus")
	r["IDX"] = RowVersion
	if len(problems) == 0 {
		r["STATUS"] = "OK"
	} else {
		r["STATUS"] = strings.Join(problems, "; ")
	}
	return r
}

func three(v []byte) (int, bool) {
	if len(v) != 3 {
		return 0, false
	}
	return int(v[0]) | int(v[1])<<8 | int(v[2])<<16, true
}

// buildRowSax catalogs a .SAX file; its tags are taken as they are.
func buildRowSax(dir, rel string, sf *songFiles, lengths *SongLengths) Row {
	r := newRow()
	r["FILE"] = sf.base
	r["SOURCE"] = "SAX"
	d, err := os.ReadFile(filepath.Join(dir, sf.files[".sax"]))
	if err != nil {
		r["STATUS"] = "cannot read: " + err.Error()
		return r
	}
	si := parseSax(d)
	problems := si.problems
	for _, t := range TagTypes {
		if v, ok := si.sections[t]; ok {
			r[t] = cleanTag(string(v))
		}
	}
	if v, ok := si.sections["WR"]; ok {
		r["WR"] = cleanTag(string(v))
	}
	var ps []int
	for n := range si.parts {
		ps = append(ps, n)
	}
	sort.Ints(ps)
	var pl []string
	for _, n := range ps {
		pl = append(pl, fmt.Sprintf("PT%d", n))
	}
	r["PARTS"] = strconv.Itoa(len(ps))
	_ = pl
	r["PART_FILES"] = sf.files[".sax"] // the .SAX holds every part; players read it whole
	r["VIDEO"] = "unknown"
	if fl, ok := si.sections["FL"]; ok && len(fl) == 1 {
		r["FL"] = fmt.Sprintf("%02X", fl[0])
		switch (fl[0] >> 3) & 3 {
		case 1:
			r["VIDEO"] = "PAL"
		case 2:
			r["VIDEO"] = "NTSC"
		}
	}
	if _, ok := si.sections["WD"]; ok {
		r["LYRICS"] = "Y"
	}
	if v, ok := si.sections["MX"]; ok {
		var mx []string
		for _, b := range v {
			mx = append(mx, strconv.Itoa(int(b)))
		}
		r["MX"] = strings.Join(mx, ";")
	}
	if v := si.sections["PI"]; len(v) > 0 {
		r["PI"] = strconv.Itoa(int(v[0]))
		// PIC stays blank: the picture is inside the .SAX, not a file of its own
		if len(v) > 1 {
			r["CROP"] = strconv.Itoa(int(v[1])) // the crop byte follows the type
		}
	}
	if v := si.sections["PU"]; len(v) > 0 {
		r["PU"] = strconv.Itoa(int(v[0]))
	}
	p1 := si.parts[1]
	var lines []string
	if len(p1) > 0 {
		sum := md5.Sum(p1)
		r["MUS_MD5"] = hex.EncodeToString(sum[:])
		lines = parseMus(p1).lines
		r["TEXT"] = strings.Join(lines, " | ")
	}
	if t, ok := three(si.sections["LN"]); ok {
		r["LN"] = strconv.Itoa(t)
		r["LENGTH"] = ticksToMSS(t)
	} else if lengths != nil && r["MUS_MD5"] != "" {
		if t, ok := lengths.lookup(r["MUS_MD5"], ""); ok {
			r["LN"] = strconv.Itoa(t)
			r["LENGTH"] = ticksToMSS(t)
		}
	}
	if t, ok := three(si.sections["ME"]); ok {
		r["ME"] = strconv.Itoa(t)
	}
	if r["LN"] == "" || r["ME"] == "" {
		var ps []part
		for n := 1; n <= 8; n++ {
			if p, ok := si.parts[n]; ok {
				ps = append(ps, part{n, p})
			}
		}
		t := newRow()
		setTiming(t, ps)
		if r["LN"] == "" {
			r["LN"], r["LENGTH"] = t["LN"], t["LENGTH"]
		}
		if r["ME"] == "" {
			r["ME"] = t["ME"]
		}
	}
	g := guessSong(lines, sf.base, arrangerFor(rel))
	if r["TI"] == "" {
		r["TI"] = cleanTag(g.title)
	}
	if v, ok := normalizeSD(r["SD"]); ok {
		r["SD"] = v // the .SAX's own, in the spec's form
	}
	if r["SD"] == "" {
		r["SD"] = sidDate(lines, g.titleLine)
	}
	r["Q_TITLE"] = r["TI"]
	r["Q_ARTIST"] = r["AR"]
	if r["Q_ARTIST"] == "" {
		r["Q_ARTIST"] = cleanTag(g.artist)
	}
	if r["AN"] == "" {
		r["AN"] = arrangerFor(rel)
	}
	if r["SY"] == "" && r["LYRICS"] == "Y" {
		if _, _, sy := songCredits(lines, r["AN"]); sy != "" {
			r["SY"] = cleanTag(sy)
		} else {
			r["SY"] = r["AN"]
		}
	}
	if r["AR"] != "" || r["AL"] != "" {
		r["MATCH"] = MatchManual // the .SAX already carries tags
	} else {
		r["MATCH"] = MatchPending
	}
	r["SIG"] = sf.signature("sax")
	r["IDX"] = RowVersion
	if len(problems) == 0 {
		r["STATUS"] = "OK"
	} else {
		r["STATUS"] = strings.Join(problems, "; ")
	}
	return r
}

// ---------------------------------------------------------------- CSV

func readCSV(path string) ([]Row, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cr := csv.NewReader(f)
	cr.FieldsPerRecord = -1
	recs, err := cr.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 {
		return nil, nil
	}
	hdr := recs[0]
	if len(hdr) > 0 {
		hdr[0] = strings.TrimPrefix(hdr[0], "\ufeff")
	}
	var rows []Row
	for _, rec := range recs[1:] {
		r := newRow()
		for i, h := range hdr {
			if i < len(rec) {
				r[h] = rec[i]
			}
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func writeCSV(path string, cols []string, rows []Row) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	f.WriteString("\ufeff") // so Excel reads UTF-8
	cw := csv.NewWriter(f)
	cw.UseCRLF = true
	cw.Write(cols)
	for _, r := range rows {
		rec := make([]string, len(cols))
		for i, c := range cols {
			rec[i] = r[c]
		}
		cw.Write(rec)
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		f.Close()
		return err
	}
	f.Close()
	return os.Rename(tmp, path)
}

// ---------------------------------------------------------------- song lengths

type SongLengths struct {
	byMD5  map[string]int
	byPath map[string]int
}

var reSL = regexp.MustCompile(`^([0-9a-fA-F]{32})\s*=\s*(\d+):(\d+)(?:\.(\d+))?`)

func loadSongLengths(path string) *SongLengths {
	d, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	sl := &SongLengths{byMD5: map[string]int{}, byPath: map[string]int{}}
	last := ""
	for _, line := range strings.Split(string(d), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, ";") {
			last = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(line[1:]), "\\", "/"))
			continue
		}
		m := reSL.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		mm, _ := strconv.Atoi(m[2])
		ss, _ := strconv.Atoi(m[3])
		t := (mm*60 + ss) * ticksPerSecond
		if m[4] != "" {
			f, _ := strconv.ParseFloat("0."+m[4], 64)
			t += int(f*ticksPerSecond + 0.5)
		}
		sl.byMD5[strings.ToLower(m[1])] = t
		if last != "" {
			sl.byPath[last] = t
		}
	}
	return sl
}

func (sl *SongLengths) lookup(md5hex, rel string) (int, bool) {
	if t, ok := sl.byMD5[md5hex]; ok {
		return t, true
	}
	if rel == "" {
		return 0, false
	}
	p := "/" + strings.ToLower(strings.TrimLeft(rel, "/"))
	for k, v := range sl.byPath {
		if strings.HasSuffix(k, p) || strings.HasSuffix(p, k) {
			return v, true
		}
	}
	return 0, false
}

// findSongLengths looks for a Songlengths file in the archive's top folder
// or its DOCUMENTS folder.
func findSongLengths(root string) string {
	for _, d := range []string{root, filepath.Join(root, "DOCUMENTS"), filepath.Join(root, "Documents")} {
		ents, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), "songlengths") {
				return filepath.Join(d, e.Name())
			}
		}
	}
	return ""
}

func readFile(dir, name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(dir, name))
}

// setTiming fills LN, ME and LENGTH by playing the song silently with the
// SIDAmp engine. A song that never ends gets LENGTH "endless" and no LN/ME.
func setTiming(r Row, parts []part) {
	ln, me, endless := songTiming(parts)
	switch {
	case endless:
		r["LN"], r["ME"], r["LENGTH"] = "", "", "endless"
	case ln > 0:
		r["LN"], r["ME"], r["LENGTH"] = strconv.Itoa(ln), strconv.Itoa(me), ticksToMSS(ln)
	}
	if r["BP"] == "" { // a .SAX's own, or one typed by hand, stays
		if bpm := songTempo(parts); bpm > 0 {
			r["BP"] = strconv.Itoa(bpm)
		}
	}
}

// setPictures fills PIC (the album art), PIC_ALT (the song's other pictures)
// and PI (1 Koala, 2 Doodle) from the pictures that pair with the song.
// chosen, if it is one of them, stays the album art.
func setPictures(r Row, dir string, pics []picFile, chosen string) []string {
	var problems, ok []string
	kinds := map[string]int{}
	decoded := map[string][]byte{}
	for _, p := range pics {
		d, err := os.ReadFile(filepath.Join(dir, p.name))
		if err != nil {
			problems = append(problems, "can't read picture "+p.name)
			continue
		}
		kind, data, err := decodePicture(d, filepath.Ext(p.name))
		if err != nil {
			problems = append(problems, "picture "+p.name+": "+err.Error())
			continue
		}
		kinds[p.name] = kind
		decoded[p.name] = data
		ok = append(ok, p.name)
	}
	r["PIC"], r["PIC_ALT"], r["PI"], r["CROP"] = "", "", "", ""
	if len(ok) == 0 {
		return problems
	}
	main := ok[0]
	for _, n := range ok {
		if strings.EqualFold(n, chosen) {
			main = n
		}
	}
	var alts []string
	for _, n := range ok {
		if n != main {
			alts = append(alts, n)
		}
	}
	r["PIC"] = main
	r["PI"] = strconv.Itoa(kinds[main])
	r["CROP"] = strconv.Itoa(autoCrop(decoded[main]))
	r["PIC_ALT"] = strings.Join(alts, ";")
	return problems
}

// similar is 1 - edit distance / longer length: 1 for the same text.
func similar(a, b string) float64 {
	if a == b {
		return 1
	}
	la, lb := len(a), len(b)
	if la == 0 || lb == 0 {
		return 0
	}
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		for j := 1; j <= lb; j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev, cur = cur, prev
	}
	return 1 - float64(prev[lb])/float64(max(la, lb))
}

// matchDate is when a song's match was set (by a lookup or by hand), in the
// computer's local time, sortable as text.
func matchDate() string { return time.Now().Format("2006-01-02 15:04") }
