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
	reBareYear = regexp.MustCompile(`\b(19\d\d|20\d\d)\b`)
)

var holidayMonth = map[string]int{"HALLOWEEN": 10, "CHRISTMAS": 12, "XMAS": 12, "X-MAS": 12, "NEW YEAR": 1,
	"VALENTINE": 2, "EASTER": 4, "THANKSGIVING": 11, "INDEPENDENCE DAY": 7, "4TH OF JULY": 7, "ST PATRICK": 3}

// fullYear turns a card's year into four digits, per the .SAX spec: a
// two-digit year is 20xx if that year has already come, otherwise 19xx
// ("11" is 2011, "58" is 1958). ok false for a year that can't be a date
// here (before 1900, or still to come).
func fullYear(s string) (int, bool) {
	y, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	now := time.Now().Year()
	if len(s) == 2 {
		if 2000+y <= now {
			y += 2000
		} else {
			y += 1900
		}
	}
	return y, y >= 1900 && y <= now
}

// sdEarlyYear: an SD before this is filled in but flagged (.SAX spec): it is
// probably the original song's year, not the arrangement's.
const sdEarlyYear = 1980

// sdEarly says whether an SD is before 1980 (to be checked).
func sdEarly(sd string) bool {
	y, err := strconv.Atoi(strings.SplitN(sd, "-", 2)[0])
	return err == nil && y < sdEarlyYear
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
// else the last year on its own. A date from 1980 on wins over an earlier one
// (that's usually the original song's "(C) 1965"); an earlier one is used
// only when the card has nothing else, and is flagged (sdEarly).
func sidDate(lines []string, titleIdx int) string {
	var best, year, oldBest, oldYear string
	for i, l := range lines {
		if i == titleIdx {
			continue
		}
		if d := lineDate(l); d != "" {
			if sdEarly(d) {
				oldBest = d
			} else {
				best = d
			}
			continue
		}
		if reOpus.MatchString(l) {
			continue
		}
		for _, m := range reBareYear.FindAllString(l, -1) {
			if _, ok := fullYear(m); !ok {
				continue
			}
			if sdEarly(m) {
				oldYear = m
			} else {
				year = m
			}
		}
	}
	for _, d := range []string{best, year, oldBest, oldYear} {
		if d != "" {
			return d
		}
	}
	return ""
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
