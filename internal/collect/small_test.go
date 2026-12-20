package collect

import (
	"testing"
	"time"

	"github.com/ayashiro/ireland-news-collector/internal/edition"
	"github.com/ayashiro/ireland-news-collector/internal/textlimit"
	"github.com/ayashiro/ireland-news-collector/internal/urlnorm"
)

func TestEditionID(t *testing.T) {
	cases := []struct {
		t    time.Time
		want string
	}{
		{time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC), "2026-12-19-am"},
		{time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC), "2026-12-19-noon"},
		{time.Date(2026, 12, 19, 19, 0, 0, 0, time.UTC), "2026-12-19-pm"},
		// Summer time: 11:30 UTC is 12:30 IST in Dublin.
		{time.Date(2026, 7, 1, 11, 30, 0, 0, time.UTC), "2026-07-01-noon"},
		// Summer time: 17:30 UTC is 18:30 IST in Dublin.
		{time.Date(2026, 7, 1, 17, 30, 0, 0, time.UTC), "2026-07-01-pm"},
		// 23:30 UTC on Jun 30 is 00:30 on Jul 1 in Dublin.
		{time.Date(2026, 6, 30, 23, 30, 0, 0, time.UTC), "2026-07-01-am"},
	}
	for _, c := range cases {
		if got := edition.ID(c.t, dublin); got != c.want {
			t.Errorf("ID(%v) = %s, want %s", c.t, got, c.want)
		}
	}
}

func TestWindow(t *testing.T) {
	now := time.Date(2026, 12, 19, 7, 30, 0, 0, time.UTC)
	if s, _ := edition.Window(now, time.Time{}); !s.Equal(now.Add(-12 * time.Hour)) {
		t.Errorf("no previous: got %v", s)
	}
	if s, _ := edition.Window(now, now.Add(-72*time.Hour)); !s.Equal(now.Add(-24 * time.Hour)) {
		t.Errorf("long gap should cap at 24h: got %v", s)
	}
	if s, _ := edition.Window(now, now.Add(time.Hour)); !s.Equal(now.Add(-12 * time.Hour)) {
		t.Errorf("future previous end should be ignored: got %v", s)
	}
}

func TestNormalize(t *testing.T) {
	cases := map[string]string{
		"https://www.RTE.ie/news/a/?utm_source=x&b=2&a=1#frag": "https://rte.ie/news/a?a=1&b=2",
		"http://example.com/":                "https://example.com",
		"https://example.com:443/x?fbclid=1": "https://example.com/x",
		"ftp://example.com/x":                "",
		"not a url":                          "",
	}
	for in, want := range cases {
		if got := urlnorm.Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
	if urlnorm.ItemID("https://a", "") == urlnorm.ItemID("", "https://a") {
		t.Error("URL and headline keys must not collide")
	}
	if len(urlnorm.ItemID("", "見出し")) != 16 {
		t.Error("ID must be 16 hex chars")
	}
}

func TestFit(t *testing.T) {
	s, cut := textlimit.Fit("  短い  見出し ", textlimit.Headline)
	if cut || s != "短い 見出し" {
		t.Errorf("got %q cut=%v", s, cut)
	}
	long := "あいうえおかきくけこさしすせそたちつてと"
	s, cut = textlimit.Fit(long, textlimit.Headline)
	if !cut || textlimit.Count(s) != textlimit.Headline || s[len(s)-len("…"):] != "…" {
		t.Errorf("got %q (%d) cut=%v", s, textlimit.Count(s), cut)
	}
	// A flag is 1 grapheme but 2 runes; the limit must hold for runes too.
	flags := "🇮🇪🇮🇪🇮🇪🇮🇪🇮🇪🇮🇪🇮🇪🇮🇪🇮🇪🇮🇪"
	s, _ = textlimit.Fit(flags, textlimit.Headline)
	if textlimit.Count(s) > textlimit.Headline {
		t.Errorf("flags exceed limit: %q (%d)", s, textlimit.Count(s))
	}
}
