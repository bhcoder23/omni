package parser

import (
	"strconv"
	"strings"
	"time"
)

// Calcite accepts non-padded components and a date-only TIMESTAMP.
// time.Parse would require fixed widths and a four-digit year.
func validDateTime(kind, value string) bool {
	if kind != "TIME" {
		date, clock, hasClock := strings.Cut(value, " ")
		year, month, day, ok := components(date, "-")
		if !ok || year == 0 || year > 999999 || month < 1 || month > 12 || day < 1 || day > 31 {
			return false
		}
		if time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC).Day() != day {
			return false
		}
		if !hasClock {
			return true
		}
		if kind == "DATE" {
			return false
		}
		value = clock
	}
	clock, fraction, _ := strings.Cut(value, ".")
	h, m, s, ok := components(clock, ":")
	return ok && h < 24 && m < 60 && s < 60 && strings.Trim(fraction, "0123456789") == ""
}

func components(value, sep string) (int, int, int, bool) {
	var parts [3]int
	for i := range parts {
		raw, rest, more := strings.Cut(value, sep)
		if more != (i < 2) || raw == "" || raw[0] == '+' || raw[0] == '-' {
			return 0, 0, 0, false
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, 0, 0, false
		}
		parts[i] = n
		value = rest
	}
	return parts[0], parts[1], parts[2], true
}

func (p *parser) stringConstant(binary bool) error {
	for p.cur().kind == 's' {
		t := p.cur().text
		if binary && strings.Trim(t[1:len(t)-1], "0123456789abcdefABCDEF") != "" {
			return p.err("invalid binary string")
		}
		p.i++
	}
	return nil
}
