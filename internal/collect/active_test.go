package collect

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ayashiro/ireland-news-collector/internal/gemini"
	"github.com/ayashiro/ireland-news-collector/internal/store"
)

func day(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }

func activeFixture() []store.Edition {
	return []store.Edition{
		{EditionID: "2026-12-18-pm", Retired: []string{"2026-12-15-am/hidden"}, Items: []store.Item{
			{ID: "rail", URL: "https://rte.ie/rail", Headline: "鉄道の年末ダイヤ", Lead: "年末は変更あり。", ValidUntil: day(24)},
			{ID: "bus", URL: "https://rte.ie/bus", Headline: "バス減便", ValidUntil: day(28)},
			{ID: "over", URL: "https://rte.ie/over", Headline: "終了済み", ValidUntil: day(18)},
		}},
		{EditionID: "2026-12-15-am", Items: []store.Item{
			{ID: "rail", URL: "https://rte.ie/rail", Headline: "鉄道の旧記事", ValidUntil: day(30)},
			{ID: "bus2", Headline: "バスの減便", ValidUntil: day(27)},
			{ID: "hidden", URL: "https://rte.ie/hidden", Headline: "非表示", ValidUntil: day(30)},
		}},
	}
}

func TestActiveItemsGroupsCopiesAndSkipsHidden(t *testing.T) {
	got := activeItems(activeFixture(), morning, dublin)
	if len(got) != 3 {
		t.Fatalf("got %d items, want 3", len(got))
	}
	rail := got[0]
	if rail.Ref != "A1" || rail.Headline != "鉄道の年末ダイヤ" || !rail.lastEnd.Equal(day(30)) ||
		!reflect.DeepEqual(rail.copies, []string{"2026-12-18-pm/rail", "2026-12-15-am/rail"}) {
		t.Errorf("rail = %+v", rail)
	}
}

func TestActiveItemsUsesCurrentPeriodHeadlineAndLead(t *testing.T) {
	editions := []store.Edition{{
		EditionID: "2026-12-15-am",
		Items: []store.Item{{
			ID: "rail", URL: "https://rte.ie/rail",
			Headline: "第1期間", Lead: "すでに終了。", ValidUntil: day(17),
			FollowUps: []store.FollowUp{
				{Headline: "第2期間", Lead: "これも終了。", ValidUntil: day(18)},
				{Headline: "第3期間", Lead: "いま表示中。", ValidUntil: day(25)},
			},
		}},
	}}
	got := activeItems(editions, morning, dublin)
	if len(got) != 1 || got[0].Headline != "第3期間" || got[0].Lead != "いま表示中。" {
		t.Fatalf("got %+v, want current active follow-up summary", got)
	}
}

func TestRetirementsAlwaysKeepOneItemPerTopic(t *testing.T) {
	active := activeItems(activeFixture(), morning, dublin)
	cases := []struct {
		name       string
		items      []store.Item
		replaces   map[string][]string
		duplicates []rawDuplicate
		want       []string
	}{
		{name: "nothing"},
		{name: "replaced", items: []store.Item{{ID: "n", ValidUntil: day(25)}}, replaces: map[string][]string{"n": {"A2"}}, want: []string{"A2"}},
		{name: "replacing item was not stored", replaces: map[string][]string{"n": {"A2"}}},
		{name: "expired item cannot retire active topic", items: []store.Item{{ID: "n", URL: "https://rte.ie/rail", ValidUntil: day(18)}}, replaces: map[string][]string{"n": {"A2"}}},
		{name: "same article", items: []store.Item{{ID: "rail", URL: "https://rte.ie/rail", ValidUntil: day(25)}}, want: []string{"A1"}},
		{name: "duplicate", duplicates: []rawDuplicate{{"A3", "A2"}}, want: []string{"A3"}},
		{name: "mutual duplicates keep one", duplicates: []rawDuplicate{{"A3", "A2"}, {"A2", "A3"}}, want: []string{"A3"}},
		{name: "chain keeps the kept one", duplicates: []rawDuplicate{{"A3", "A2"}, {"A2", "A1"}}, want: []string{"A3"}},
		{name: "invalid refs", duplicates: []rawDuplicate{{"A2", "A2"}, {"A9", "A1"}, {"A1", "A9"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, a := range retirements(active, tc.items, tc.replaces, tc.duplicates, morning) {
				got = append(got, a.Ref)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRunDropsActiveURLOlderThanRecentUnlessReplaced(t *testing.T) {
	text := `{"items":[
	 {"priority":1,"category":"transport","source":"RTÉ","url":"https://rte.ie/rail","headline":"再掲のみ","lead":"12月24日まで変更。","detail":""},
	 {"priority":2,"category":"transport","source":"RTÉ","url":"https://rte.ie/bus","headline":"バス続報","lead":"12月29日まで減便延長。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-29"},"replaces":["A2"]}
	]}`
	gen := &fakeGen{results: []*gemini.Result{result(text, "https://rte.ie/rail", "https://rte.ie/bus")}}
	// recent is empty (active items are older than the 10-edition lookback).
	st := &fakeStore{active: activeFixture()}
	out, err := newCollector(t, gen, st, false).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Edition.Items) != 1 || out.Edition.Items[0].URL != "https://rte.ie/bus" {
		t.Fatalf("items = %+v, want only the replacing item", out.Edition.Items)
	}
	if want := []string{"2026-12-18-pm/bus"}; !reflect.DeepEqual(out.Edition.Retired, want) {
		t.Errorf("retired = %v, want %v", out.Edition.Retired, want)
	}
}

func TestRunPromotesUnendedFollowUpAndCapsFollowUps(t *testing.T) {
	text := `{"items":[
	 {"priority":1,"category":"transport","source":"RTÉ","url":"https://rte.ie/multi","headline":"終了した運休","lead":"12月18日まで運休。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-18"},
	  "followUps":[
	   {"headline":"第1続報","lead":"12月20日まで減便。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-20"}},
	   {"headline":"第2続報","lead":"12月21日まで減便。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-21"}},
	   {"headline":"第3続報","lead":"12月22日まで減便。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-22"}},
	   {"headline":"第4続報","lead":"12月23日まで減便。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-23"}},
	   {"headline":"上限超過","lead":"12月24日まで減便。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-24"}}
	  ]},
	 {"priority":2,"category":"transport","source":"RTÉ","url":"","headline":"終了1","lead":"12月17日まで運休。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-17"},
	  "followUps":[
	   {"headline":"終了2","lead":"12月18日まで運休。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-18"}},
	   {"headline":"最終期間","lead":"12月25日まで運休。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-25"}}
	  ]},
	 {"priority":3,"category":"transport","source":"RTÉ","url":"","headline":"最終期間","lead":"同じ見出しの重複。","detail":""}
	]}`
	gen := &fakeGen{results: []*gemini.Result{result(text, "https://rte.ie/multi")}}
	out, err := newCollector(t, gen, &fakeStore{}, true).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Edition.Items) != 2 {
		t.Fatalf("items = %+v, want 2 (duplicate headline after promotion dropped)", out.Edition.Items)
	}
	first := out.Edition.Items[0]
	if first.Headline != "第1続報" || !first.ValidUntil.Equal(day(21)) || len(first.FollowUps) != maxFollowUps {
		t.Errorf("first = %+v, want promoted headline and %d follow-ups", first, maxFollowUps)
	}
	if first.FollowUps[2].Headline != "第4続報" {
		t.Errorf("last kept follow-up = %+v, want 第4続報", first.FollowUps[2])
	}
	second := out.Edition.Items[1]
	if second.Headline != "最終期間" || len(second.FollowUps) != 0 {
		t.Errorf("second = %+v, want promoted final period with no remaining follow-ups", second)
	}
}

func TestRunReplacesActiveItemAndStoresFollowUps(t *testing.T) {
	text := `{"items":[{"priority":1,"category":"transport","source":"RTÉ","url":"https://rte.ie/rail","headline":"鉄道が全便運休","lead":"12月25日〜26日は全便運休。","detail":"","keyDate":{"kind":"disruption","start":"2026-12-25","end":"2026-12-26"},"replaces":["A1","A9"],
	 "followUps":[
	  {"headline":"大晦日の特別ダイヤ","lead":"12月31日〜1月1日は特別ダイヤ。","detail":"","keyDate":{"kind":"disruption","start":"2026-12-31","end":"2027-01-01"}},
	  {"headline":"順番が逆","lead":"12月28日まで。","detail":"","keyDate":{"kind":"disruption","end":"2026-12-28"}},
	  {"headline":"日付なし","lead":"未定。","detail":"","keyDate":null}
	 ]}],"duplicates":[{"ref":"A3","keep":"A2"}]}`
	gen := &fakeGen{results: []*gemini.Result{result(text, "https://rte.ie/rail")}}
	// The URL was published before: only "replaces" lets it through.
	st := &fakeStore{active: activeFixture(), recent: activeFixture()[:1]}
	out, err := newCollector(t, gen, st, false).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gen.prompts[0], "- A1 [2026-12-24 00:00 まで表示] 鉄道の年末ダイヤ: 年末は変更あり。") {
		t.Errorf("prompt must list active items:\n%s", gen.prompts[0])
	}
	e := out.Edition
	if len(e.Items) != 1 || len(e.Items[0].FollowUps) != 1 {
		t.Fatalf("items = %+v", e.Items)
	}
	it, newYear := e.Items[0], time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	if !it.ValidUntil.Equal(day(27)) || !it.FollowUps[0].ValidUntil.Equal(newYear) {
		t.Errorf("ends = %v, %v", it.ValidUntil, it.FollowUps[0].ValidUntil)
	}
	want := []string{"2026-12-18-pm/rail", "2026-12-15-am/rail", "2026-12-15-am/bus2"}
	if !reflect.DeepEqual(e.Retired, want) {
		t.Errorf("retired = %v, want %v", e.Retired, want)
	}
	if !e.MaxValidUntil.Equal(newYear) {
		t.Errorf("maxValidUntil = %v, want %v", e.MaxValidUntil, newYear)
	}
}

func TestRunKeepsEditionLoadedWhileItHidesItems(t *testing.T) {
	gen := &fakeGen{results: []*gemini.Result{result(`{"items":[],"duplicates":[{"ref":"A1","keep":"A2"}]}`)}}
	out, err := newCollector(t, gen, &fakeStore{active: activeFixture()}, true).Run(context.Background(), morning)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.Edition.MaxValidUntil; got == nil || !got.Equal(day(30)) {
		t.Errorf("maxValidUntil = %v, want the end of the hidden item", got)
	}
}

func TestRunFailsWhenActiveEditionsCannotBeRead(t *testing.T) {
	gen := &fakeGen{}
	st := &fakeStore{activeErr: errors.New("503")}
	if _, err := newCollector(t, gen, st, false).Run(context.Background(), morning); err == nil || gen.calls != 0 {
		t.Errorf("want an error before calling the model, got %v, calls=%d", err, gen.calls)
	}
}
