// Package validity parses and normalizes per-item validity end dates and bases.
package validity

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
)

// Validity basis values stored on each news item.
const (
	BasisStated    = "stated"
	BasisEstimated = "estimated"
	BasisDefault   = "default"
)

// DefaultTTL is used when Gemini returns no usable validUntil value.
const DefaultTTL = 24 * time.Hour

// MaxTTL caps how far in the future a validUntil timestamp may be set.
const MaxTTL = 90 * 24 * time.Hour

// Resolve converts raw JSON validUntil and validityBasis values from Gemini
// into a UTC expiry instant and normalized basis.
//
// Date-only values ("YYYY-MM-DD") cover that entire day in loc and expire at
// midnight at the start of the following day in loc (DST-aware), converted to
// UTC. Date-time values ("YYYY-MM-DDTHH:MM") use that instant in loc, converted
// to UTC. Missing, null, malformed, or wrong-typed validUntil values fall back
// to now+24h with basis "default". When validUntil is valid but validityBasis
// is missing or invalid, basis falls back to "estimated". Values beyond
// now+90d are capped at now+90d; past dates are preserved as-is.
func Resolve(rawUntil, rawBasis json.RawMessage, now time.Time, loc *time.Location) (time.Time, string) {
	if loc == nil {
		loc = time.UTC
	}
	nowUTC := now.UTC()

	untilStr, ok := parseJSONString(rawUntil)
	if !ok {
		return nowUTC.Add(DefaultTTL), BasisDefault
	}
	validUntil, ok := parseValidUntil(untilStr, loc)
	if !ok {
		return nowUTC.Add(DefaultTTL), BasisDefault
	}
	validUntil = Cap(validUntil, now)

	basis := BasisEstimated
	if basisStr, ok := parseJSONString(rawBasis); ok {
		switch strings.ToLower(basisStr) {
		case BasisStated:
			basis = BasisStated
		case BasisEstimated:
			basis = BasisEstimated
		}
	}
	return validUntil, basis
}

// Cap limits until to now+MaxTTL.
func Cap(until, now time.Time) time.Time {
	if maxUntil := now.UTC().Add(MaxTTL); until.After(maxUntil) {
		return maxUntil
	}
	return until
}

// ExpireAt returns the later of createdAt+defaultTTL and maxValidUntil+24h
// (when maxValidUntil is non-nil and non-zero).
func ExpireAt(createdAt time.Time, maxValidUntil *time.Time, defaultTTL time.Duration) time.Time {
	base := createdAt.UTC().Add(defaultTTL)
	if maxValidUntil != nil && !maxValidUntil.IsZero() {
		if afterValid := maxValidUntil.UTC().Add(24 * time.Hour); afterValid.After(base) {
			return afterValid
		}
	}
	return base
}

func parseJSONString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	return s, true
}

func parseValidUntil(s string, loc *time.Location) (time.Time, bool) {
	if d, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		nextMidnight := time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, loc)
		return nextMidnight.UTC(), true
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t.UTC(), true
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}
