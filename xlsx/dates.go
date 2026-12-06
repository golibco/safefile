package xlsx

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// dateKind says how a number in a cell style should be read.
type dateKind uint8

const (
	notDate  dateKind = iota
	dateOnly          // a date: 2006-01-02
	dateTime          // a date with a time: 2006-01-02 15:04:05, or 15:04:05 under one day
)

// builtinFormats are Excel's built-in number formats that show dates or
// times (ECMA-376 Part 1, 18.8.30, plus the East Asian locale formats).
var builtinFormats = map[int]dateKind{
	14: dateOnly, 15: dateOnly, 16: dateOnly, 17: dateOnly,
	18: dateTime, 19: dateTime, 20: dateTime, 21: dateTime, 22: dateTime,
	27: dateOnly, 28: dateOnly, 29: dateOnly, 30: dateOnly, 31: dateOnly,
	32: dateTime, 33: dateTime, 34: dateTime, 35: dateTime, 36: dateOnly,
	45: dateTime, 46: notDate /* [h]:mm:ss, a duration */, 47: dateTime,
	50: dateOnly, 51: dateOnly, 52: dateOnly, 53: dateOnly, 54: dateOnly,
	55: dateTime, 56: dateTime, 57: dateOnly, 58: dateOnly,
}

func dateStyles(ss *styleSheet) []dateKind {
	custom := map[int]dateKind{}
	for _, f := range ss.NumFmts {
		custom[f.ID] = formatKind(f.Code)
	}
	out := make([]dateKind, len(ss.Xfs))
	for i, xf := range ss.Xfs {
		if k, ok := custom[xf.NumFmtID]; ok {
			out[i] = k
		} else {
			out[i] = builtinFormats[xf.NumFmtID]
		}
	}
	return out
}

// formatKind reads a custom number format code such as "yyyy-mm-dd" or
// "0.00%". Quoted text, escaped characters and bracketed parts ([Red],
// [$-409]) are ignored. Elapsed-time formats ([h]:mm) are durations, not
// dates, and read as numbers.
func formatKind(code string) dateKind {
	section := code
	var b strings.Builder
	for i := 0; i < len(section); i++ {
		c := section[i]
		switch c {
		case ';':
			i = len(section) // only the first section (positive numbers) matters
		case '"':
			for i++; i < len(section) && section[i] != '"'; i++ {
			}
		case '\\', '_', '*':
			i++ // the next character is literal or padding
		case '[':
			end := strings.IndexByte(section[i:], ']')
			if end < 0 {
				return notDate
			}
			inner := strings.ToLower(section[i+1 : i+end])
			if strings.Trim(inner, "hms") == "" {
				return notDate // [h], [mm], [ss]: elapsed time
			}
			i += end
		default:
			b.WriteByte(c | 0x20) // lower-case ASCII letters
		}
	}
	f := b.String()
	if strings.Contains(f, "general") {
		return notDate
	}
	hasTime := strings.ContainsAny(f, "hs") || strings.Contains(f, "am/pm")
	switch {
	case hasTime:
		return dateTime
	case strings.ContainsAny(f, "ydm"):
		return dateOnly
	}
	return notDate
}

var (
	epoch1900 = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	epoch1904 = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
)

// maxSerial is 9999-12-31, the last date Excel can show.
const maxSerial = 2958465

// formatDate turns an Excel serial date into text, or returns ok false if
// the number is not a date Excel can show.
func formatDate(serial float64, kind dateKind, date1904 bool) (s string, ok bool) {
	if serial < 0 || serial >= maxSerial+1 || math.IsNaN(serial) {
		return "", false
	}
	secs := int64(math.Round(serial * 86400))
	if kind == dateTime && secs < 86400 && !date1904 {
		// A time of day with no date.
		return time.Unix(secs, 0).UTC().Format(time.TimeOnly), true
	}
	base := epoch1900
	if date1904 {
		base = epoch1904
	} else if serial < 61 {
		// Excel counts 1900-02-29, which did not exist, as day 60.
		base = base.AddDate(0, 0, 1)
	}
	t := base.Add(time.Duration(secs) * time.Second)
	if kind == dateOnly {
		return t.Format(time.DateOnly), true
	}
	return t.Format(time.DateTime), true
}

// formatNumber writes an Excel number the way Excel shows it in the
// General format: at most 15 significant digits, no exponent below 1e21.
func formatNumber(v string) (string, bool) {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", false
	}
	f, _ = strconv.ParseFloat(strconv.FormatFloat(f, 'g', 15, 64), 64)
	if math.Abs(f) >= 1e21 {
		return strconv.FormatFloat(f, 'g', -1, 64), true
	}
	return strconv.FormatFloat(f, 'f', -1, 64), true
}
