package validity

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ayashiro/ireland-news-collector/internal/store"
)

func TestResolveKeyDate(t *testing.T) {
	dublin, err := time.LoadLocation("Europe/Dublin")
	if err != nil {
		t.Fatal(err)
	}
	const bankText = "銀行窓口が休業\n主要銀行の窓口は12月25日〜29日に休業します。\nATMは使えます。"
	cases := []struct {
		name    string
		raw     string
		text    string
		want    *store.KeyDate
		wantEnd time.Time
		wantErr bool
	}{
		{name: "missing", raw: ``, text: bankText},
		{name: "null", raw: `null`, text: bankText},
		{
			name: "closure period", raw: `{"kind":"closure","start":"2026-12-25","end":"2026-12-29"}`, text: bankText,
			want:    &store.KeyDate{Kind: "closure", Start: "2026-12-25", End: "2026-12-29"},
			wantEnd: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC),
		},
		{name: "reported bug: end not in the text", raw: `{"kind":"deadline","end":"2027-01-01"}`, text: bankText, wantErr: true},
		{
			name: "short range", raw: `{"kind":"closure","start":"2026-12-25","end":"2026-12-29"}`, text: "２５〜２９日休業",
			want:    &store.KeyDate{Kind: "closure", Start: "2026-12-25", End: "2026-12-29"},
			wantEnd: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "start not in the text is left out", raw: `{"kind":"event","start":"2026-12-20","end":"2026-12-29"}`, text: "12/29まで開催",
			want:    &store.KeyDate{Kind: "event", End: "2026-12-29"},
			wantEnd: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "deadline ignores start", raw: `{"kind":"Deadline","start":"2026-12-25","end":"2027-01-01"}`, text: "12月25日から1月1日まで受付",
			want:    &store.KeyDate{Kind: "deadline", End: "2027-01-01"},
			wantEnd: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "alert with time in summer", raw: `{"kind":"alert","start":"2026-07-02T06:00","end":"2026-07-02T18:30"}`, text: "7月2日18時30分まで",
			want:    &store.KeyDate{Kind: "alert", Start: "2026-07-02T05:00:00Z", End: "2026-07-02T17:30:00Z"},
			wantEnd: time.Date(2026, 7, 2, 17, 30, 0, 0, time.UTC),
		},
		{
			name: "single day", raw: `{"kind":"event","start":"2026-12-31","end":"2026-12-31"}`, text: "12月31日に開催",
			want:    &store.KeyDate{Kind: "event", Start: "2026-12-31", End: "2026-12-31"},
			wantEnd: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "effective has no end", raw: `{"kind":"effective","start":"2027-01-01"}`, text: "1月1日から値上げ",
			want: &store.KeyDate{Kind: "effective", Start: "2027-01-01"},
		},
		{name: "effective without start", raw: `{"kind":"effective","end":"2027-01-01"}`, text: "1月1日", wantErr: true},
		{name: "11日 does not count as 1日", raw: `{"kind":"deadline","end":"2027-01-01"}`, text: "1月11日まで", wantErr: true},
		{name: "start after end", raw: `{"kind":"closure","start":"2026-12-30","end":"2026-12-29"}`, text: bankText, wantErr: true},
		{name: "unknown kind", raw: `{"kind":"other","end":"2026-12-29"}`, text: bankText, wantErr: true},
		{name: "wrong type", raw: `"2026-12-29"`, text: bankText, wantErr: true},
		{name: "impossible date", raw: `{"kind":"closure","end":"2026-02-30"}`, text: bankText, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, end, err := ResolveKeyDate(json.RawMessage(tc.raw), tc.text, dublin)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("key date = %+v, want %+v", got, tc.want)
			}
			if !end.Equal(tc.wantEnd) {
				t.Errorf("end = %v, want %v", end, tc.wantEnd)
			}
		})
	}
}

func TestResolveKeyDateNilLocationUsesUTC(t *testing.T) {
	_, end, err := ResolveKeyDate(json.RawMessage(`{"kind":"closure","end":"2026-07-29"}`), "7月29日まで", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 7, 30, 0, 0, 0, 0, time.UTC); !end.Equal(want) {
		t.Errorf("end = %v, want %v", end, want)
	}
}
