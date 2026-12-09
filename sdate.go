package main

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SD, the SID date (.SAX spec, "Dates"): when the arrangement came out, read
// from its title card: ISO 8601 YYYY-MM, or YYYY when only the year is known.

var monthNames = []string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}

var (
	// "MARCH 17, 1987", "JAN. '85", "SEPTEMEBER 1987", "DEC 1986"
	reMonthYear = regexp.MustCompile(`(?i)\b(JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC)[A-Z]*\.?,?\s*(?:(\d{1,2})(?:ST|ND|RD|TH)?,?\s+)?'?(\d{4}|\d{2})\b`)
	// "1993-11-12", "1993-11": already ISO
	reISODate = regexp.MustCompile(`\b(\d{4})-(\d{1,2})(?:-\d{1,2})?\b`)
	// "10-31-86", "03/17/1987": month, day, year (US order)
	reFullDate = regexp.MustCompile(`\b(\d{1,2})[/\-.](\d{1,2})[/\-.](\d{4}|\d{2})\b`)
	// "01/85", "1/1985", "11-92"
	reMonthNum = regexp.MustCompile(`\b(\d{1,2})[/\-](\d{4}|\d{2})\b`)
	// "HALLOWEEN 1987", "CHRISTMAS '92", "XMAS 1990"
	reHoliday = regexp.MustCompile(`(?i)\b(HALLOWEEN|CHRISTMAS|X-?MAS|NEW YEAR'?S?|VALENTINE'?S?|EASTER|THANKSGIVING|INDEPENDENCE DAY|4TH OF JULY|ST\.? PATRICK'?S?(?: DAY)?)\b[^0-9]{0,12}'?(\d{4}|\d{2})\b`)
	// a year on its own: "1989", "(C) 1989", "CHRISTMAS ALBUM 1991" is caught above
	reBareYear = regexp.MustCompile(`\b(198[5-9]|199\d|20[0-2]\d)\b`)
)

var holidayMonth = map[string]int{"HALLOWEEN": 10, "CHRISTMAS": 12, "XMAS": 12, "X-MAS": 12, "NEW YEAR": 1,
	"VALENTINE": 2, "EASTER": 4, "THANKSGIVING": 11, "INDEPENDENCE DAY": 7, "4TH OF JULY": 7, "ST PATRICK": 3}

// fullYear turns "87" into 1987 ("13" into 2013: the CGSC still grows) and
// checks the year is a Sidplayer song's: 1985 (Sidplayer's first year) on.
func fullYear(s string) (int, bool) {
	y, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	if len(s) == 2 { // the .SAX spec: 19xx, or 20xx when 19xx would be before 1985 (SIDs are still being made)
		if y >= 85 {
			y += 1900
		} else {
			y += 2000
		}
	}
	return y, y >= 1985 && y <= time.Now().Year()
}

func ym(y, m int) string {
	if m >= 1 && m <= 12 {
		return strconv.Itoa(y) + "-" + twoDigits(m)
	}
	return strconv.Itoa(y)
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// lineDate reads a date from one line of text: "" if it has none.
func lineDate(l string) string {
	u := strings.ToUpper(l)
	if m := reHoliday.FindStringSubmatch(u); m != nil {
		if y, ok := fullYear(m[2]); ok {
			k := strings.ReplaceAll(m[1], ".", "")
			for name, mo := range holidayMonth {
				if strings.HasPrefix(k, name) {
					return ym(y, mo)
				}
			}
		}
	}
	if m := reISODate.FindStringSubmatch(u); m != nil {
		mo, _ := strconv.Atoi(m[2])
		if y, ok := fullYear(m[1]); ok && mo >= 1 && mo <= 12 {
			return ym(y, mo)
		}
	}
	if m := reMonthYear.FindStringSubmatch(u); m != nil {
		if y, ok := fullYear(m[3]); ok {
			for i, n := range monthNames {
				if n == m[1] {
					return ym(y, i+1)
				}
			}
		}
	}
	if m := reFullDate.FindStringSubmatch(u); m != nil {
		mo, _ := strconv.Atoi(m[1])
		if y, ok := fullYear(m[3]); ok && mo >= 1 && mo <= 12 {
			return ym(y, mo)
		}
	}
	if m := reMonthNum.FindStringSubmatch(u); m != nil {
		mo, _ := strconv.Atoi(m[1])
		if y, ok := fullYear(m[2]); ok && mo >= 1 && mo <= 12 {
			return ym(y, mo)
		}
	}
	return ""
}

// sidDate reads the SID date from a title card's lines (skipping the title
// line itself, where a year can be the song's name, like "1999"): the last
// month-and-year date on the card (the arranger's date usually closes it),
// else the last year on its own.
func sidDate(lines []string, titleIdx int) string {
	best, year := "", ""
	for i, l := range lines {
		if i == titleIdx {
			continue
		}
		if d := lineDate(l); d != "" {
			best = d
			continue
		}
		if m := reBareYear.FindAllString(l, -1); len(m) > 0 && !reOpus.MatchString(l) {
			year = m[len(m)-1]
		}
	}
	if best != "" {
		return best
	}
	return year
}

var reOpus = regexp.MustCompile(`(?i)\b(OP(US)?\.?|NO\.?|BWV|K\.?|WOO)\s*\d`)

var reSD = regexp.MustCompile(`^\d{4}(-(0[1-9]|1[0-2]))?$`)

// normalizeSD turns what someone typed ("03/1987", "March 1987", "3/87",
// "1987-3", "1987") into YYYY-MM or YYYY; ok false if it isn't a date.
func normalizeSD(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || reSD.MatchString(s) {
		return s, true
	}
	if m := regexp.MustCompile(`^(\d{4})-(\d{1,2})$`).FindStringSubmatch(s); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		if mo >= 1 && mo <= 12 {
			return ym(y, mo), true
		}
	}
	if d := lineDate(s); d != "" {
		return d, true
	}
	if m := regexp.MustCompile(`^'?(\d{2}|\d{4})$`).FindStringSubmatch(s); m != nil {
		if y, ok := fullYear(m[1]); ok {
			return strconv.Itoa(y), true
		}
	}
	return s, false
}

var reRD = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$`)
