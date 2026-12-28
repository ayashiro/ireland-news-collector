package collect

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ayashiro/ireland-news-collector/internal/gemini"
	"github.com/ayashiro/ireland-news-collector/internal/store"
)

type fakeGen struct {
	results []*gemini.Result
	errs    []error
	prompts []string
	calls   int
}

func (f *fakeGen) Generate(_ context.Context, prompt string) (*gemini.Result, error) {
	i := f.calls
	f.calls++
	f.prompts = append(f.prompts, prompt)
	var r *gemini.Result
	var err error
	if i < len(f.results) {
		r = f.results[i]
	}
	if i < len(f.errs) {
		err = f.errs[i]
	}
	return r, err
}

func (f *fakeGen) ResolveRedirect(_ context.Context, raw string) string {
	if gemini.IsGroundingRedirect(raw) {
		return "https://www.rte.ie/news/resolved/"
	}
	return raw
}

type fakeStore struct {
	existing  map[string]bool
	recent    []store.Edition
	active    []store.Edition
	created   []store.Edition
	activeErr error
	createFn  func(store.Edition) error
}

func (s *fakeStore) EditionExists(_ context.Context, id string) (bool, error) {
	return s.existing[id], nil
}
func (s *fakeStore) RecentEditions(_ context.Context, n int) ([]store.Edition, error) {
	if len(s.recent) > n {
		return s.recent[:n], nil
	}
	return s.recent, nil
}
func (s *fakeStore) ActiveEditions(context.Context, time.Time) ([]store.Edition, error) {
	return s.active, s.activeErr
}
func (s *fakeStore) CreateEdition(_ context.Context, e store.Edition) error {
	if s.createFn != nil {
		if err := s.createFn(e); err != nil {
			return err
		}
	}
	s.created = append(s.created, e)
	return nil
}

var dublin, _ = time.LoadLocation("Europe/Dublin")

// 07:30 in Dublin on 2026-12-19 (UTC+0 in winter).
var morning = time.Date(2026, 12, 19, 7, 30, 0, 0, time.UTC)

func newCollector(t *testing.T, gen Generator, st store.Store, dry bool) *Collector {
	t.Helper()
	c, err := New(gen, st, Options{
		Provider: "gemini", Model: "gemini-helium",
		PromptPath: "../../prompts/collector_ja.txt", Location: dublin,
		MaxItems: 8, LookbackEditions: 4, MaxAttempts: 3, DryRun: dry,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func result(text string, sources ...string) *gemini.Result {
	r := &gemini.Result{Text: text, Usage: gemini.Usage{InputTokens: 100, OutputTokens: 50, ThinkingTokens: 20},
		SearchQueries: []string{"ireland news"}}
	for _, s := range sources {
		r.Sources = append(r.Sources, gemini.Source{Title: "src", URI: s})
	}
	return r
}

func TestRunStoresVerifiedSortedItems(t *testing.T) {
	text := "```json\n" + `{"items":[
	 {"priority":3,"category":"event","source":"Irish Times","url":"https://www.irishtimes.com/a/?utm_source=x","headline":"週末イベント","lead":"ダブリンで冬祭り。","detail":"入場無料。"},
	 {"priority":1,"category":"weather_warning","source":"Met Éireann","url":"https://vertexaisearch.cloud.google.com/grounding-api-redirect/abc","headline":"強風警報","lead":"西部に黄色警報。","detail":"外出時は注意。"},
	 {"priority":2,"category":"transport","source":"RTÉ","url":"https://made-up.example/news","headline":"バス運休","lead":"一部路線が運休。","detail":"代替便あり。"},
	 {"priority":9,"category":"bogus","source":"","url":"","headline":"","lead":"見出しなし","detail":""}
	]}` + "\n```"
	gen := &fakeGen{results: []*gemini.Result{result(text, "https://irishtimes.com/a", "https://rte.ie/news/resolved")}}
	st := &fakeStore{}
	out, err := newCollector(t, gen, st, false).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Written || len(st.created) != 1 {
		t.Fatalf("expected one written edition, got %+v", out)
	}
	e := st.created[0]
	if e.EditionID != "2026-12-19-am" || e.Status != store.StatusReady || e.Attempts != 1 {
		t.Fatalf("unexpected edition header: %+v", e)
	}
	if len(e.Items) != 3 {
		t.Fatalf("want 3 items (one without headline dropped), got %d", len(e.Items))
	}
	if e.Items[0].Category != store.CategoryWeatherWarning || e.Items[0].URL != "https://rte.ie/news/resolved" || !e.Items[0].URLVerified {
		t.Errorf("first item should be the verified warning, got %+v", e.Items[0])
	}
	if e.Items[1].URL != "" || e.Items[1].URLVerified {
		t.Errorf("ungrounded URL must be dropped, got %+v", e.Items[1])
	}
	if e.Items[2].URL != "https://irishtimes.com/a" || !e.Items[2].URLVerified {
		t.Errorf("tracking params should be removed and URL verified, got %+v", e.Items[2])
	}
	if e.ThinkingTokens != 20 || e.InputTokens != 100 || e.ExpireAt.Sub(e.CreatedAt) != store.TTL {
		t.Errorf("usage or TTL wrong: %+v", e)
	}
	if !e.WindowEnd.Equal(morning) || !e.WindowStart.Equal(morning.Add(-12*time.Hour)) {
		t.Errorf("window wrong: %v - %v", e.WindowStart, e.WindowEnd)
	}
}

func TestRunSkipsExistingEditionWithoutCallingModel(t *testing.T) {
	gen := &fakeGen{}
	st := &fakeStore{existing: map[string]bool{"2026-12-19-am": true}}
	out, err := newCollector(t, gen, st, false).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Skipped || gen.calls != 0 {
		t.Fatalf("expected skip without model call, got %+v calls=%d", out, gen.calls)
	}
}

func TestRunDropsPreviouslyPublishedURLsAndUsesPreviousWindow(t *testing.T) {
	prevEnd := morning.Add(-11 * time.Hour)
	st := &fakeStore{recent: []store.Edition{{
		EditionID: "2026-12-18-pm", WindowEnd: prevEnd,
		Items: []store.Item{{Headline: "前回の記事", URL: "https://rte.ie/old"}},
	}}}
	text := `{"items":[
	 {"priority":1,"category":"living","source":"RTÉ","url":"https://www.rte.ie/old/","headline":"同じ記事","lead":"前回と同じ。","detail":""},
	 {"priority":2,"category":"living","source":"RTÉ","url":"https://rte.ie/new","headline":"新しい記事","lead":"新しい話題。","detail":""},
	 {"priority":2,"category":"living","source":"RTÉ","url":"https://rte.ie/new#top","headline":"重複","lead":"同じURL。","detail":""}
	]}`
	gen := &fakeGen{results: []*gemini.Result{result(text, "https://rte.ie/old", "https://rte.ie/new")}}
	if _, err := newCollector(t, gen, st, false).Run(context.Background(), morning); err != nil {
		t.Fatal(err)
	}
	e := st.created[0]
	if len(e.Items) != 1 || e.Items[0].URL != "https://rte.ie/new" {
		t.Fatalf("expected only the new article, got %+v", e.Items)
	}
	if !e.WindowStart.Equal(prevEnd) {
		t.Errorf("window should start at previous end, got %v", e.WindowStart)
	}
	if !strings.Contains(gen.prompts[0], "前回の記事 (https://rte.ie/old)") {
		t.Errorf("prompt should list previous items:\n%s", gen.prompts[0])
	}
}

func TestRunRetriesInvalidOutputAndSumsUsage(t *testing.T) {
	gen := &fakeGen{results: []*gemini.Result{
		result("申し訳ありません、JSONではありません"),
		result(`{"items":[]}`),
	}}
	st := &fakeStore{}
	out, err := newCollector(t, gen, st, false).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	if out.Edition.Status != store.StatusEmpty || out.Edition.Attempts != 2 || out.Edition.InputTokens != 200 {
		t.Fatalf("unexpected edition: %+v", out.Edition)
	}
}

func TestRunFailsAfterMaxAttempts(t *testing.T) {
	gen := &fakeGen{results: []*gemini.Result{result("x"), result("y"), result("z")}}
	st := &fakeStore{}
	if _, err := newCollector(t, gen, st, false).Run(context.Background(), morning); err == nil {
		t.Fatal("expected error")
	}
	if gen.calls != 3 || len(st.created) != 0 {
		t.Fatalf("calls=%d created=%d", gen.calls, len(st.created))
	}
}

func TestRunDoesNotRetryAPIErrors(t *testing.T) {
	gen := &fakeGen{errs: []error{errors.New("503")}}
	if _, err := newCollector(t, gen, &fakeStore{}, false).Run(context.Background(), morning); err == nil {
		t.Fatal("expected error")
	}
	if gen.calls != 1 {
		t.Fatalf("API errors must not be retried in-process, calls=%d", gen.calls)
	}
}

func TestRunDryRunDoesNotWrite(t *testing.T) {
	gen := &fakeGen{results: []*gemini.Result{result(`{"items":[]}`)}}
	st := &fakeStore{existing: map[string]bool{"2026-12-19-am": true}}
	out, err := newCollector(t, gen, st, true).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	if out.Written || len(st.created) != 0 || out.Edition == nil {
		t.Fatalf("dry run must build but not write: %+v", out)
	}
}

func TestRunTreatsConcurrentCreateAsSkip(t *testing.T) {
	gen := &fakeGen{results: []*gemini.Result{result(`{"items":[]}`)}}
	st := &fakeStore{createFn: func(store.Edition) error { return store.ErrAlreadyExists }}
	out, err := newCollector(t, gen, st, false).Run(context.Background(), morning)
	if err != nil || !out.Skipped {
		t.Fatalf("want skip, got %+v %v", out, err)
	}
}

func TestRunVerifiesResolvedGroundingRedirectWithoutMetadata(t *testing.T) {
	text := `{"items":[
	 {"priority":1,"category":"weather_warning","source":"Met Éireann","url":"https://vertexaisearch.cloud.google.com/grounding-api-redirect/abc","headline":"強風警報","lead":"西部に黄色警報。","detail":"外出時は注意。"},
	 {"priority":2,"category":"transport","source":"RTÉ","url":"https://made-up.example/news","headline":"バス運休","lead":"一部路線が運休。","detail":"代替便あり。"}
	]}`
	// Simulate Gemini omitting groundingMetadata (no Sources) while still returning a grounding redirect URL.
	gen := &fakeGen{results: []*gemini.Result{result(text)}}
	st := &fakeStore{}
	out, err := newCollector(t, gen, st, false).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	items := out.Edition.Items
	if len(items) != 2 {
		t.Fatalf("want 2 items, got %d", len(items))
	}
	if items[0].URL != "https://rte.ie/news/resolved" || !items[0].URLVerified {
		t.Errorf("resolved grounding redirect should be verified, got %+v", items[0])
	}
	if items[1].URL != "" || items[1].URLVerified {
		t.Errorf("ungrounded direct URL must still be dropped, got %+v", items[1])
	}
}

func TestParseResponse(t *testing.T) {
	cases := map[string]bool{
		`{"items":[]}`: true,
		`前置き {"items":[{"headline":"a{b}"}]} 後`: true,
		`{"foo":1}`:   false,
		`not json`:    false,
		`{"items": [`: false,
	}
	for in, ok := range cases {
		_, err := parseResponse(in)
		if (err == nil) != ok {
			t.Errorf("parseResponse(%q) err=%v, want ok=%v", in, err, ok)
		}
	}
}

func TestRunUsesThreeDaySearchPeriodAndKeepsStoredWindow(t *testing.T) {
	prevEnd := morning.Add(-6 * time.Hour)
	st := &fakeStore{recent: []store.Edition{{
		EditionID: "2026-12-18-pm", WindowEnd: prevEnd,
	}}}
	gen := &fakeGen{results: []*gemini.Result{result(`{"items":[]}`)}}
	if _, err := newCollector(t, gen, st, false).Run(context.Background(), morning); err != nil {
		t.Fatal(err)
	}
	wantSearch := "2026-12-16 07:30 から 2026-12-19 07:30"
	if !strings.Contains(gen.prompts[0], wantSearch) {
		t.Errorf("prompt should contain 3-day search period %q:\n%s", wantSearch, gen.prompts[0])
	}
	e := st.created[0]
	if !e.WindowStart.Equal(prevEnd) || !e.WindowEnd.Equal(morning) {
		t.Errorf("stored window must stay unchanged: got %v - %v, want %v - %v", e.WindowStart, e.WindowEnd, prevEnd, morning)
	}
}

func TestRunExemptsMetEireannFromPastURLCheck(t *testing.T) {
	st := &fakeStore{recent: []store.Edition{{
		EditionID: "2026-12-18-pm",
		WindowEnd: morning.Add(-11 * time.Hour),
		Items: []store.Item{
			{Headline: "前回の警報", URL: "https://met.ie/warnings-today.html"},
			{Headline: "前回の予報", URL: "https://data.met.ie/forecast"},
			{Headline: "別サイト", URL: "https://notmet.ie/news"},
		},
	}}}
	text := `{"items":[
	 {"priority":1,"category":"weather_warning","source":"Met Éireann","url":"https://www.met.ie/warnings-today.html","headline":"新しい強風警報","lead":"西部に新たな警報。","detail":"外出時は注意。"},
	 {"priority":1,"category":"weather_warning","source":"Met Éireann","url":"https://met.ie/warnings-today.html#dup","headline":"同一実行の重複","lead":"同じURLの重複。","detail":""},
	 {"priority":2,"category":"weather_warning","source":"Met Éireann","url":"https://data.met.ie/forecast","headline":"週末の天気","lead":"広く雨の見込み。","detail":"傘を用意。"},
	 {"priority":3,"category":"living","source":"NotMet","url":"https://notmet.ie/news","headline":"別サイトの再掲","lead":"前回と同じ記事。","detail":""}
	]}`
	gen := &fakeGen{results: []*gemini.Result{result(text,
		"https://met.ie/warnings-today.html",
		"https://data.met.ie/forecast",
		"https://notmet.ie/news",
	)}}
	if _, err := newCollector(t, gen, st, false).Run(context.Background(), morning); err != nil {
		t.Fatal(err)
	}
	items := st.created[0].Items
	if len(items) != 2 {
		t.Fatalf("want 2 Met Éireann items (past non-met dropped, same-run met dup dropped), got %d: %+v", len(items), items)
	}
	if items[0].URL != "https://met.ie/warnings-today.html" || items[1].URL != "https://data.met.ie/forecast" {
		t.Errorf("unexpected items: %+v", items)
	}
}

func TestRunValidityHandlingMaxValidUntilExpireAtAndLogging(t *testing.T) {
	text := `{"items":[
	 {"priority":1,"category":"transport","source":"RTÉ","url":"https://rte.ie/long","headline":"長期工事","lead":"2か月続く工事。","detail":"迂回あり。","validUntil":"2027-02-20","validityBasis":"stated"},
	 {"priority":2,"category":"living","source":"RTÉ","url":"https://rte.ie/past","headline":"過去日付","lead":"昨日までの案内。","detail":"補足。","validUntil":"2026-12-10","validityBasis":"estimated"},
	 {"priority":3,"category":"event","source":"RTÉ","url":"https://rte.ie/badtype","headline":"型違い","lead":"数値やnullが入る。","detail":"補足。","validUntil":12345,"validityBasis":null},
	 {"priority":4,"category":"other","source":"RTÉ","url":"https://rte.ie/badbasis","headline":"basis不正","lead":"日付は有効。","detail":"補足。","validUntil":"2026-12-25T15:00","validityBasis":999}
	]}`
	gen := &fakeGen{results: []*gemini.Result{result(text,
		"https://rte.ie/long", "https://rte.ie/past", "https://rte.ie/badtype", "https://rte.ie/badbasis",
	)}}
	st := &fakeStore{}
	var logBuf bytes.Buffer
	c, err := New(gen, st, Options{
		Provider: "gemini", Model: "gemini-helium",
		PromptPath: "../../prompts/collector_ja.txt", Location: dublin,
		MaxItems: 8, LookbackEditions: 10, MaxAttempts: 3, DryRun: false,
		Logger: slog.New(slog.NewTextHandler(&logBuf, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gen.prompts[0], "今日の日付（アイルランド時間）: 2026-12-19") {
		t.Errorf("prompt must include today's Dublin date:\n%s", gen.prompts[0])
	}
	e := out.Edition
	if e.Attempts != 1 {
		t.Fatalf("wrong-typed validity fields must not trigger retries, attempts=%d", e.Attempts)
	}
	if len(e.Items) != 4 {
		t.Fatalf("want 4 items (past date kept, wrong types fall back), got %d", len(e.Items))
	}

	wantLong := time.Date(2027, 2, 21, 0, 0, 0, 0, time.UTC)
	if !e.Items[0].ValidUntil.Equal(wantLong) || e.Items[0].ValidityBasis != "stated" {
		t.Errorf("item 0 validity = %v %q, want %v stated", e.Items[0].ValidUntil, e.Items[0].ValidityBasis, wantLong)
	}
	wantPast := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	if !e.Items[1].ValidUntil.Equal(wantPast) || e.Items[1].ValidityBasis != "estimated" {
		t.Errorf("item 1 past validity = %v %q, want %v estimated", e.Items[1].ValidUntil, e.Items[1].ValidityBasis, wantPast)
	}
	if !e.Items[2].ValidUntil.Equal(morning.Add(24*time.Hour)) || e.Items[2].ValidityBasis != "default" {
		t.Errorf("item 2 default validity = %v %q", e.Items[2].ValidUntil, e.Items[2].ValidityBasis)
	}
	wantBadBasis := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	if !e.Items[3].ValidUntil.Equal(wantBadBasis) || e.Items[3].ValidityBasis != "estimated" {
		t.Errorf("item 3 bad-basis validity = %v %q, want %v estimated", e.Items[3].ValidUntil, e.Items[3].ValidityBasis, wantBadBasis)
	}

	if e.MaxValidUntil == nil || !e.MaxValidUntil.Equal(wantLong) {
		t.Errorf("maxValidUntil = %v, want %v", e.MaxValidUntil, wantLong)
	}
	wantExpire := wantLong.Add(24 * time.Hour)
	if !e.ExpireAt.Equal(wantExpire) {
		t.Errorf("expireAt = %v, want %v", e.ExpireAt, wantExpire)
	}

	logs := logBuf.String()
	for _, want := range []string{"validityStated=1", "validityEstimated=2", "validityDefault=1"} {
		if !strings.Contains(logs, want) {
			t.Errorf("expected %q in logs:\n%s", want, logs)
		}
	}
}

func TestRunEmptyEditionOmitsMaxValidUntil(t *testing.T) {
	gen := &fakeGen{results: []*gemini.Result{result(`{"items":[]}`)}}
	st := &fakeStore{}
	out, err := newCollector(t, gen, st, false).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	if out.Edition.MaxValidUntil != nil {
		t.Errorf("empty edition must not set MaxValidUntil, got %v", out.Edition.MaxValidUntil)
	}
	if !out.Edition.ExpireAt.Equal(morning.Add(store.TTL)) {
		t.Errorf("empty edition expireAt = %v, want %v", out.Edition.ExpireAt, morning.Add(store.TTL))
	}
}

func TestRunKeyDateSetsValidUntilAndDropsUnmentionedDates(t *testing.T) {
	text := `{"items":[
	 {"priority":1,"category":"living","source":"RTÉ","url":"https://rte.ie/bank","headline":"銀行窓口が休業","lead":"窓口は12月25日〜29日に休業。","detail":"ATMは使えます。","keyDate":{"kind":"closure","start":"2026-12-25","end":"2026-12-29"},"validUntil":"2027-01-01","validityBasis":"estimated"},
	 {"priority":2,"category":"living","source":"RTÉ","url":"https://rte.ie/guess","headline":"銀行の営業時間","lead":"窓口は12月25日〜29日に休業。","detail":"ATMは使えます。","keyDate":{"kind":"deadline","end":"2027-01-01"},"validUntil":"2027-01-01","validityBasis":"estimated"}
	]}`
	gen := &fakeGen{results: []*gemini.Result{result(text, "https://rte.ie/bank", "https://rte.ie/guess")}}
	out, err := newCollector(t, gen, &fakeStore{}, true).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	bank, guess := out.Edition.Items[0], out.Edition.Items[1]
	if bank.KeyDate == nil || *bank.KeyDate != (store.KeyDate{Kind: "closure", Start: "2026-12-25", End: "2026-12-29"}) {
		t.Errorf("bank key date = %+v", bank.KeyDate)
	}
	if want := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC); !bank.ValidUntil.Equal(want) || bank.ValidityBasis != "stated" {
		t.Errorf("bank validity = %v %q, want %v stated", bank.ValidUntil, bank.ValidityBasis, want)
	}
	if guess.KeyDate != nil || guess.ValidityBasis != "estimated" {
		t.Errorf("guessed date must not be shown: %+v %q", guess.KeyDate, guess.ValidityBasis)
	}
}
