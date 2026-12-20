// Package edition defines edition IDs and the collection window.
package edition

import (
	"fmt"
	"time"
)

// DefaultWindow is used when there is no usable previous edition.
const DefaultWindow = 12 * time.Hour

// maxWindow caps how far back a window may start after a gap (e.g. failed runs).
const maxWindow = 24 * time.Hour

// ID returns the edition ID for t in loc: the local date plus "am" (00:00-11:59),
// "noon" (12:00-17:59), or "pm" (18:00-23:59).
// For example 2026-12-19 07:00 in Dublin becomes "2026-12-19-am".
func ID(t time.Time, loc *time.Location) string {
	local := t.In(loc)
	slot := "am"
	switch {
	case local.Hour() >= 18:
		slot = "pm"
	case local.Hour() >= 12:
		slot = "noon"
	}
	return fmt.Sprintf("%s-%s", local.Format("2006-01-02"), slot)
}

// Window returns the period the new edition covers. It starts where the previous
// edition ended, but never more than 24 hours back and never after now.
// prevEnd is the zero time when there is no previous edition.
func Window(now, prevEnd time.Time) (start, end time.Time) {
	end = now
	start = now.Add(-DefaultWindow)
	if !prevEnd.IsZero() && prevEnd.Before(now) {
		start = prevEnd
		if now.Sub(start) > maxWindow {
			start = now.Add(-maxWindow)
		}
	}
	return start, end
}
