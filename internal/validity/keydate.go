package validity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/ayashiro/ireland-news-collector/internal/store"
)

const (
	dateLayout    = "2006-01-02"
	rangeMarkers  = `[〜～~\-–]`
	dayNumberExpr = `(?:^|[^0-9])0?%d日|[0-9]/0?%d(?:[^0-9]|$)`
)

var asciiDigits = strings.NewReplacer(
	"０", "0", "１", "1", "２", "2", "３", "3", "４", "4",
	"５", "5", "６", "6", "７", "7", "８", "8", "９", "9", "／", "/",
)

// bound is one end of a key date.
type bound struct {
	value string    // stored form: "YYYY-MM-DD" or RFC 3339 UTC
	day   int       // day of the month in the display time zone
	from  time.Time // first instant covered
	until time.Time // instant at which the bound has passed
}

// ResolveKeyDate converts the raw keyDate object from Gemini into the date shown
// to readers and the instant at which it has passed. The instant is zero when the
// key date has no end.
//
// It returns nil without an error when the model reports no key date. It returns
// an error when the object is unusable, including when its date does not appear in
// text (the headline, lead and detail that readers see): a date the summary does
// not mention is most likely a guess, and showing no date is better than showing
// a wrong one.
func ResolveKeyDate(raw json.RawMessage, text string, loc *time.Location) (*store.KeyDate, time.Time, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, time.Time{}, nil
	}
	if loc == nil {
		loc = time.UTC
	}
	var in struct {
		Kind  string `json:"kind"`
		Start string `json:"start"`
		End   string `json:"end"`
	}
	if err := json.Unmarshal(trimmed, &in); err != nil {
		return nil, time.Time{}, fmt.Errorf("decode keyDate: %w", err)
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	start, hasStart := parseBound(in.Start, loc)
	end, hasEnd := parseBound(in.End, loc)
	text = asciiDigits.Replace(text)

	switch kind {
	case store.KeyDateEffective:
		if !hasStart || !mentionsDay(text, start.day, true) {
			return nil, time.Time{}, fmt.Errorf("keyDate %s: start %q is missing, invalid or not in the text", kind, in.Start)
		}
		return &store.KeyDate{Kind: kind, Start: start.value}, time.Time{}, nil
	case store.KeyDateDeadline, store.KeyDateClosure, store.KeyDateDisruption, store.KeyDateEvent, store.KeyDateAlert:
		if !hasEnd || !mentionsDay(text, end.day, false) {
			return nil, time.Time{}, fmt.Errorf("keyDate %s: end %q is missing, invalid or not in the text", kind, in.End)
		}
		if hasStart && !start.from.Before(end.until) {
			return nil, time.Time{}, fmt.Errorf("keyDate %s: start %q is not before end %q", kind, in.Start, in.End)
		}
		kd := &store.KeyDate{Kind: kind, End: end.value}
		// Only the last day matters for a deadline.
		if kind != store.KeyDateDeadline && hasStart && mentionsDay(text, start.day, true) {
			kd.Start = start.value
		}
		return kd, end.until, nil
	default:
		return nil, time.Time{}, fmt.Errorf("keyDate: unknown kind %q", in.Kind)
	}
}

func parseBound(s string, loc *time.Location) (bound, bool) {
	s = strings.TrimSpace(s)
	until, ok := parseValidUntil(s, loc)
	if !ok {
		return bound{}, false
	}
	if d, err := time.ParseInLocation(dateLayout, s, loc); err == nil {
		return bound{value: s, day: d.Day(), from: d.UTC(), until: until}, true
	}
	return bound{value: until.Format(time.RFC3339), day: until.In(loc).Day(), from: until, until: until}, true
}

// mentionsDay reports whether text names the day of the month, as in "29日" or
// "12/29". For a start, the first half of a range such as "25〜29日" also counts.
func mentionsDay(text string, day int, isStart bool) bool {
	expr := fmt.Sprintf(dayNumberExpr, day, day)
	if isStart {
		expr += fmt.Sprintf(`|(?:^|[^0-9])0?%d\s*%s`, day, rangeMarkers)
	}
	return regexp.MustCompile(expr).MatchString(text)
}
