package store

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestKeyDateRoundTrip(t *testing.T) {
	base := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	in := Edition{EditionID: "2026-12-27-am", Items: []Item{
		{ID: "a", ValidUntil: base, KeyDate: &KeyDate{Kind: KeyDateClosure, Start: "2026-12-25", End: "2026-12-29"}},
		{ID: "b", ValidUntil: base},
	}}
	out, err := decodeEdition(encodeEdition(in))
	if err != nil {
		t.Fatal(err)
	}
	if got := out.Items[0].KeyDate; got == nil || *got != *in.Items[0].KeyDate {
		t.Errorf("key date = %+v", got)
	}
	if out.Items[1].KeyDate != nil {
		t.Errorf("want nil key date, got %+v", out.Items[1].KeyDate)
	}
	if !out.Items[1].LastValidUntil().Equal(base) {
		t.Errorf("last without follow-ups = %v, want %v", out.Items[1].LastValidUntil(), base)
	}

	nullVal := "NULL_VALUE"
	nullFields := map[string]value{"items": arrV([]value{mapV(map[string]value{"keyDate": {NullValue: &nullVal}})})}
	nullEd, err := decodeEdition(nullFields)
	if err != nil || nullEd.Items[0].KeyDate != nil {
		t.Errorf("null key date = %+v, err = %v", nullEd.Items[0].KeyDate, err)
	}
}

func TestDecodeRejectsNonMapKeyDate(t *testing.T) {
	f := map[string]value{"items": arrV([]value{mapV(map[string]value{"keyDate": strV("2026-12-29")})})}
	if _, err := decodeEdition(f); err == nil {
		t.Error("want an error for a keyDate that is not a map")
	}
}

func TestFollowUpsAndRetiredRoundTrip(t *testing.T) {
	first := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	end := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	in := Edition{Retired: []string{"2026-12-26-am/a"}, Items: []Item{{ID: "a", FollowUps: []FollowUp{
		{Headline: "h0", Lead: "l0", Detail: "d0", ValidUntil: first},
		{Headline: "h", Lead: "l", Detail: "d", ValidUntil: end, KeyDate: &KeyDate{Kind: KeyDateDisruption, End: "2027-01-01"}},
	}}}}
	out, err := decodeEdition(encodeEdition(in))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.Items[0].FollowUps, in.Items[0].FollowUps) || !reflect.DeepEqual(out.Retired, in.Retired) {
		t.Errorf("got %+v", out)
	}
	if !out.Items[0].LastValidUntil().Equal(end) {
		t.Errorf("last = %v", out.Items[0].LastValidUntil())
	}
	f := map[string]value{"items": arrV([]value{mapV(map[string]value{"followUps": arrV([]value{strV("x")})})})}
	if _, err := decodeEdition(f); err == nil {
		t.Error("want an error for a follow-up that is not a map")
	}
}

func TestActiveEditionsQueriesByEndAndSortsNewestFirst(t *testing.T) {
	status := http.StatusOK
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		query = string(b)
		w.WriteHeader(status)
		if _, err := io.WriteString(w, `[
		 {"document":{"name":"a","fields":{"editionId":{"stringValue":"old"},"createdAt":{"timestampValue":"2026-12-18T07:00:00Z"}}}},
		 {"document":{"name":"b","fields":{"editionId":{"stringValue":"new"},"createdAt":{"timestampValue":"2026-12-19T07:00:00Z"}}}}]`); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	f := NewFirestore("p", "d", WithFirestoreEndpoint(srv.URL), WithStaticToken("t"))
	now := time.Date(2026, 12, 19, 7, 30, 0, 0, time.UTC)
	got, err := f.ActiveEditions(context.Background(), now)
	if err != nil || len(got) != 2 || got[0].EditionID != "new" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if !strings.Contains(query, `"maxValidUntil"`) || !strings.Contains(query, "2026-12-19T07:30:00Z") {
		t.Errorf("query = %s", query)
	}
	status = http.StatusInternalServerError
	if _, err := f.ActiveEditions(context.Background(), now); err == nil {
		t.Error("want an error for status 500")
	}
}
