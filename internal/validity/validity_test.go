package validity

import (
	"encoding/json"
	"testing"
	"time"
)

func TestResolve(t *testing.T) {
	dublin, err := time.LoadLocation("Europe/Dublin")
	if err != nil {
		t.Fatal(err)
	}
	winterNow := time.Date(2026, 12, 19, 7, 30, 0, 0, time.UTC)
	summerNow := time.Date(2026, 7, 1, 7, 30, 0, 0, time.UTC)
	springDSTNow := time.Date(2026, 3, 28, 7, 30, 0, 0, time.UTC)
	autumnDSTNow := time.Date(2026, 10, 24, 7, 30, 0, 0, time.UTC)

	cases := []struct {
		name      string
		rawUntil  json.RawMessage
		rawBasis  json.RawMessage
		now       time.Time
		wantUntil time.Time
		wantBasis string
	}{
		{
			name:      "date only in winter",
			rawUntil:  json.RawMessage(`"2026-12-28"`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       winterNow,
			wantUntil: time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC),
			wantBasis: BasisStated,
		},
		{
			name:      "date with time in winter",
			rawUntil:  json.RawMessage(`"2026-12-28T18:30"`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       winterNow,
			wantUntil: time.Date(2026, 12, 28, 18, 30, 0, 0, time.UTC),
			wantBasis: BasisStated,
		},
		{
			name:      "date with time in summer IST (UTC+1)",
			rawUntil:  json.RawMessage(`"2026-07-02T18:30"`),
			rawBasis:  json.RawMessage(`"estimated"`),
			now:       summerNow,
			wantUntil: time.Date(2026, 7, 2, 17, 30, 0, 0, time.UTC),
			wantBasis: BasisEstimated,
		},
		{
			name:      "spring DST transition day (next midnight is IST UTC+1)",
			rawUntil:  json.RawMessage(`"2026-03-29"`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       springDSTNow,
			wantUntil: time.Date(2026, 3, 29, 23, 0, 0, 0, time.UTC),
			wantBasis: BasisStated,
		},
		{
			name:      "day before spring DST (next midnight is GMT UTC+0)",
			rawUntil:  json.RawMessage(`"2026-03-28"`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       springDSTNow,
			wantUntil: time.Date(2026, 3, 29, 0, 0, 0, 0, time.UTC),
			wantBasis: BasisStated,
		},
		{
			name:      "autumn DST transition day (next midnight is GMT UTC+0)",
			rawUntil:  json.RawMessage(`"2026-10-25"`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       autumnDSTNow,
			wantUntil: time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC),
			wantBasis: BasisStated,
		},
		{
			name:      "day before autumn DST (next midnight is IST UTC+1)",
			rawUntil:  json.RawMessage(`"2026-10-24"`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       autumnDSTNow,
			wantUntil: time.Date(2026, 10, 24, 23, 0, 0, 0, time.UTC),
			wantBasis: BasisStated,
		},
		{
			name:      "missing validUntil",
			rawUntil:  nil,
			rawBasis:  json.RawMessage(`"stated"`),
			now:       winterNow,
			wantUntil: winterNow.Add(DefaultTTL),
			wantBasis: BasisDefault,
		},
		{
			name:      "invalid string",
			rawUntil:  json.RawMessage(`"next friday"`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       winterNow,
			wantUntil: winterNow.Add(DefaultTTL),
			wantBasis: BasisDefault,
		},
		{
			name:      "impossible calendar date",
			rawUntil:  json.RawMessage(`"2026-02-30"`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       winterNow,
			wantUntil: winterNow.Add(DefaultTTL),
			wantBasis: BasisDefault,
		},
		{
			name:      "number instead of string",
			rawUntil:  json.RawMessage(`20261228`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       winterNow,
			wantUntil: winterNow.Add(DefaultTTL),
			wantBasis: BasisDefault,
		},
		{
			name:      "null validUntil",
			rawUntil:  json.RawMessage(`null`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       winterNow,
			wantUntil: winterNow.Add(DefaultTTL),
			wantBasis: BasisDefault,
		},
		{
			name:      "valid date with invalid basis falls back to estimated",
			rawUntil:  json.RawMessage(`"2026-12-28"`),
			rawBasis:  json.RawMessage(`"unknown"`),
			now:       winterNow,
			wantUntil: time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC),
			wantBasis: BasisEstimated,
		},
		{
			name:      "valid date with number basis falls back to estimated",
			rawUntil:  json.RawMessage(`"2026-12-28"`),
			rawBasis:  json.RawMessage(`123`),
			now:       winterNow,
			wantUntil: time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC),
			wantBasis: BasisEstimated,
		},
		{
			name:      "valid date with null basis falls back to estimated",
			rawUntil:  json.RawMessage(`"2026-12-28"`),
			rawBasis:  json.RawMessage(`null`),
			now:       winterNow,
			wantUntil: time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC),
			wantBasis: BasisEstimated,
		},
		{
			name:      "past date is preserved as-is",
			rawUntil:  json.RawMessage(`"2026-12-10"`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       winterNow,
			wantUntil: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
			wantBasis: BasisStated,
		},
		{
			name:      "date beyond 90 days is capped at now+90d",
			rawUntil:  json.RawMessage(`"2027-06-01"`),
			rawBasis:  json.RawMessage(`"stated"`),
			now:       winterNow,
			wantUntil: winterNow.Add(MaxTTL),
			wantBasis: BasisStated,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotUntil, gotBasis := Resolve(tc.rawUntil, tc.rawBasis, tc.now, dublin)
			if !gotUntil.Equal(tc.wantUntil) || gotUntil.Location() != time.UTC {
				t.Errorf("validUntil = %v (%v), want %v (UTC)", gotUntil, gotUntil.Location(), tc.wantUntil)
			}
			if gotBasis != tc.wantBasis {
				t.Errorf("basis = %q, want %q", gotBasis, tc.wantBasis)
			}
		})
	}
}

func TestExpireAt(t *testing.T) {
	created := time.Date(2026, 12, 19, 7, 30, 0, 0, time.UTC)
	ttl := 30 * 24 * time.Hour

	if got := ExpireAt(created, nil, ttl); !got.Equal(created.Add(ttl)) {
		t.Errorf("nil maxValidUntil: got %v, want %v", got, created.Add(ttl))
	}

	short := created.Add(10 * 24 * time.Hour)
	if got := ExpireAt(created, &short, ttl); !got.Equal(created.Add(ttl)) {
		t.Errorf("short maxValidUntil: got %v, want %v", got, created.Add(ttl))
	}

	long := created.Add(60 * 24 * time.Hour)
	want := long.Add(24 * time.Hour)
	if got := ExpireAt(created, &long, ttl); !got.Equal(want) {
		t.Errorf("long maxValidUntil: got %v, want %v", got, want)
	}
}
