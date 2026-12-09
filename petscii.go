package main

import (
	"unicode"
	"regexp"
	"strings"
)

// petsciiLines turns Sidplayer description text into plain lines.
// Sidplayer shows text in the upper case / graphics set unless the text
// switches with $0E (lower/upper case) or back with $8E. Graphics, colors
// and cursor codes become spaces or are dropped.
func petsciiLines(data []byte) []string {
	lower := false
	var lines []string
	var cur strings.Builder
	flush := func() {
		lines = append(lines, cur.String())
		cur.Reset()
	}
	for _, b := range data {
		switch {
		case b == 0x00:
			goto done
		case b == 0x0D || b == 0x8D:
			flush()
		case b == 0x0E:
			lower = true
		case b == 0x8E:
			lower = false
		case b >= 0x41 && b <= 0x5A:
			if lower {
				cur.WriteByte(b + 32)
			} else {
				cur.WriteByte(b)
			}
		case b >= 0x61 && b <= 0x7A, b >= 0xC1 && b <= 0xDA:
			if lower {
				cur.WriteByte((b & 0x1F) + 0x40)
			} else {
				cur.WriteByte(' ') // graphics in the upper case set
			}
		case b >= 0x20 && b <= 0x40, b == 0x5B, b == 0x5D:
			cur.WriteByte(b)
		case b == 0x5C: // pound sign
			cur.WriteByte(' ')
		case b >= 0xA0, b >= 0x5E && b <= 0x60, b >= 0x7B && b <= 0x7F:
			cur.WriteByte(' ')
		default:
			// colors, reverse on/off, cursor moves: dropped
		}
	}
done:
	if cur.Len() > 0 {
		flush()
	}
	var out []string
	for _, l := range lines {
		l = tidyLine(l)
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

var (
	reSpaces    = regexp.MustCompile(` {2,}`)
	reHasAlnum  = regexp.MustCompile(`[A-Za-z0-9]`)
	edgeAlways  = "-=*#+<>/_|~^"
	edgeIfRun   = ".,:;!"
	reSpacedOut = regexp.MustCompile(`^(\S )+\S$`)
)

// tidyLine removes border graphics, collapses spaces and turns
// letter-spaced titles ("S U R F E R  G I R L") back into words.
func tidyLine(s string) string {
	s = strings.TrimSpace(s)
	if !reHasAlnum.MatchString(s) {
		return ""
	}
	// letter-spaced words: single letters split by single spaces,
	// words split by two or more
	groups := regexp.MustCompile(` {2,}`).Split(s, -1)
	spaced := 0
	for _, g := range groups {
		if len(g) >= 3 && reSpacedOut.MatchString(g) {
			spaced++
		}
	}
	if spaced > 0 && spaced*2 >= len(groups) {
		for i, g := range groups {
			if reSpacedOut.MatchString(g) {
				groups[i] = strings.ReplaceAll(g, " ", "")
			}
		}
		s = strings.Join(groups, " ")
	}
	s = reSpaces.ReplaceAllString(s, " ")
	// trim border characters at both ends
	for {
		t := s
		t = strings.Trim(t, " "+edgeAlways)
		for _, c := range edgeIfRun {
			r := string(c) + string(c)
			for strings.HasPrefix(t, r) || strings.HasSuffix(t, r) {
				t = strings.Trim(t, string(c))
			}
		}
		t = strings.TrimSpace(t)
		if t == s {
			break
		}
		s = t
	}
	return s
}

// cleanTag keeps text inside the .SAX tag set (space, A-Z, a-z, 0-9 and
// punctuation except \ ^ _ ` { | } ~), 64 bytes at most.
func cleanTag(s string) string {
	s = foldAccents(s)
	var b strings.Builder
	for _, r := range s {
		if r >= 32 && r <= 126 && !strings.ContainsRune("\\^_`{|}~", r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	t := strings.TrimSpace(reSpaces.ReplaceAllString(b.String(), " "))
	if len(t) > 64 {
		t = strings.TrimSpace(t[:64])
	}
	return t
}

var accentMap = map[rune]string{
	'á': "a", 'à': "a", 'â': "a", 'ä': "a", 'ã': "a", 'å': "a", 'Á': "A", 'À': "A", 'Â': "A", 'Ä': "A", 'Ã': "A", 'Å': "A",
	'é': "e", 'è': "e", 'ê': "e", 'ë': "e", 'É': "E", 'È': "E", 'Ê': "E", 'Ë': "E",
	'í': "i", 'ì': "i", 'î': "i", 'ï': "i", 'Í': "I", 'Ì': "I", 'Î': "I", 'Ï': "I",
	'ó': "o", 'ò': "o", 'ô': "o", 'ö': "o", 'õ': "o", 'ø': "o", 'Ó': "O", 'Ò': "O", 'Ô': "O", 'Ö': "O", 'Õ': "O", 'Ø': "O",
	'ú': "u", 'ù': "u", 'û': "u", 'ü': "u", 'Ú': "U", 'Ù': "U", 'Û': "U", 'Ü': "U",
	'ñ': "n", 'Ñ': "N", 'ç': "c", 'Ç': "C", 'ý': "y", 'ÿ': "y", 'Ý': "Y", 'ß': "ss",
	'’': "'", '‘': "'", '“': "\"", '”': "\"", '–': "-", '—': "-", '…': "...",
}

func foldAccents(s string) string {
	var b strings.Builder
	for _, r := range s {
		if m, ok := accentMap[r]; ok {
			b.WriteString(m)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// norm reduces text to lower case letters and digits for comparing.
func norm(s string) string {
	s = strings.ToLower(foldAccents(s))
	s = strings.ReplaceAll(s, "&", "and")
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var smallWords = map[string]bool{"a": true, "an": true, "the": true, "of": true, "in": true, "on": true,
	"to": true, "and": true, "for": true, "at": true, "by": true, "vs": true, "vs.": true, "or": true, "from": true, "with": true}
var romanRe = regexp.MustCompile(`^(?i)(ii|iii|iv|vi|vii|viii|ix|xi|xii)$`)

// titleCase turns ALL CAPS text into Title Case; mixed case is kept.
func titleCase(s string) string {
	if strings.ToUpper(s) != s {
		return s
	}
	words := strings.Split(strings.ToLower(s), " ")
	for i, w := range words {
		core := strings.Trim(w, "'\"(),.!?:;-")
		if romanRe.MatchString(core) || (len(core) <= 3 && strings.Count(core, ".") >= 1 && len(core) >= 2) {
			words[i] = strings.ToUpper(w)
			continue
		}
		if i > 0 && i < len(words)-1 && smallWords[core] {
			continue
		}
		// short names without vowels are initials: CPR, DC, MTV
		if l := len(core); l >= 2 && l <= 4 && !strings.ContainsAny(core, "aeiouy") && strings.Trim(core, "abcdefghijklmnopqrstuvwxyz") == "" {
			words[i] = strings.ToUpper(w)
			continue
		}
		// capitalize the first letter
		rs := []rune(w)
		for j, r := range rs {
			if r >= 'a' && r <= 'z' {
				rs[j] = r - 32
				break
			}
			if r >= '0' && r <= '9' {
				break
			}
		}
		words[i] = string(rs)
	}
	out := []rune(strings.Join(words, " "))
	for i := 1; i < len(out); i++ {
		if out[i-1] == '-' && out[i] >= 'a' && out[i] <= 'z' {
			out[i] -= 32
		}
	}
	return string(out)
}

// undecorate drops the symbols some title cards put around a title
// (":* SEALED WITH A KISS *:", "-=- TITLE -=-"), keeping a closing ?, !, )
// or ] and an opening ( or [.
func undecorate(s string) string {
	keepEnd := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("?!)]'.", r)
	}
	keepStart := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("(['", r)
	}
	// symbols standing alone inside a title: "DON'T ROCK <<>> THE JUKEBOX"
	f := strings.Fields(s)
	kept := f[:0]
	for _, w := range f {
		if strings.IndexFunc(w, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '&' }) >= 0 {
			kept = append(kept, w)
		}
	}
	s = strings.Join(kept, " ")
	s = strings.TrimLeftFunc(s, func(r rune) bool { return !keepStart(r) })
	s = strings.TrimRightFunc(s, func(r rune) bool { return !keepEnd(r) })
	// a lone dot left over (":. TITLE .:") but not an initial ("JR.")
	if strings.HasSuffix(s, " .") {
		s = strings.TrimSpace(strings.TrimSuffix(s, "."))
	}
	return strings.TrimSpace(s)
}
