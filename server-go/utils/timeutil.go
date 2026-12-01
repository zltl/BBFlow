package utils

import (
	"strings"
	"time"
)

// ChinaLoc is China Standard Time (UTC+8).
var ChinaLoc = time.FixedZone("CST", 8*3600)

// NowCST returns the current time in China Standard Time (UTC+8).
func NowCST() time.Time {
	return time.Now().In(ChinaLoc)
}

// ToCST converts t to China Standard Time (UTC+8).
func ToCST(t time.Time) time.Time {
	return t.In(ChinaLoc)
}

// TodayCST returns today's date string in CST formatted as "2006-01-02".
func TodayCST() string {
	return NowCST().Format("2006-01-02")
}

// ParseMeasuredAt parses an incoming measuredAt timestamp string into ChinaLoc.
// Supports RFC3339 (with/without fractional seconds) and common local datetime formats.
// Falls back to NowCST() if raw is nil, empty, or unparseable.
func ParseMeasuredAt(raw *string) time.Time {
	if raw == nil {
		return NowCST()
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return NowCST()
	}

	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.In(ChinaLoc)
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.In(ChinaLoc)
	}

	localLayouts := []string{
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006/01/02 15:04:05",
		"2006/01/02 15:04",
	}
	for _, layout := range localLayouts {
		if t, err := time.ParseInLocation(layout, s, ChinaLoc); err == nil {
			return t.In(ChinaLoc)
		}
	}

	return NowCST()
}
