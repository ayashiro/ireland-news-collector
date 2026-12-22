package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func sampleEdition() Edition {
	t0 := time.Date(2026, 12, 19, 7, 30, 0, 0, time.UTC)
	return Edition{
		EditionID: "2026-12-19-am", Status: StatusReady, CreatedAt: t0,
		WindowStart: t0.Add(-12 * time.Hour), WindowEnd: t0,
		Provider: "gemini", Model: "gemini-helium",
		InputTokens: 1200, OutputTokens: 800, ThinkingTokens: 300, Attempts: 1,
		SearchQueries: []string{"ireland news", "met eireann warning"},
		Items: []Item{{ID: "abcd", Priority: 1, Category: CategoryWeatherWarning, Source: "Met Éireann",
			URL: "https://met.ie/warnings", URLVerified: true, Headline: "強風警報", Lead: "西部に黄色警報。", Detail: "外出注意。"}},
		ExpireAt: t0.Add(TTL),
	}
}

func TestCodecRoundTrip(t *testing.T) {
	e := sampleEdition()
	b, err := json.Marshal(encodeEdition(e))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"integerValue":"1200"`) || !strings.Contains(string(b), `"timestampValue":"2026-12-19T07:30:00Z"`) {
		t.Fatalf("unexpected wire format: %s", b)
	}
	var fields map[string]value
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	got, err := decodeEdition(fields)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, e) {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", got, e)
	}
}

func TestDecodeRejectsWrongType(t *testing.T) {
	n := "5"
	if _, err := decodeEdition(map[string]value{"status": {IntegerValue: &n}}); err == nil {
		t.Fatal("expected type error")
	}
}

func TestFirestoreREST(t *testing.T) {
	var created []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("missing token")
		}
		base := "/v1/projects/p/databases/ireland-news/documents"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base+"/editions/2026-12-19-am":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{}`)
		case r.Method == http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Path == base+":runQuery":
			b, _ := json.Marshal(encodeEdition(sampleEdition()))
			_, _ = io.WriteString(w, `[{"document":{"name":"x","fields":`+string(b)+`}},{"readTime":"2026-12-19T00:00:00Z"}]`)
		case r.URL.Path == base+"/editions" && r.URL.Query().Get("documentId") == "dup":
			w.WriteHeader(http.StatusConflict)
		case r.URL.Path == base+"/editions":
			created, _ = io.ReadAll(r.Body)
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	defer srv.Close()

	f := NewFirestore("p", "ireland-news", WithFirestoreEndpoint(srv.URL+"/v1"), WithStaticToken("tok"))
	ctx := context.Background()

	if ok, err := f.EditionExists(ctx, "2026-12-19-am"); err != nil || !ok {
		t.Errorf("exists: %v %v", ok, err)
	}
	if ok, err := f.EditionExists(ctx, "2026-12-19-pm"); err != nil || ok {
		t.Errorf("not exists: %v %v", ok, err)
	}
	rec, err := f.RecentEditions(ctx, 4)
	if err != nil || len(rec) != 1 || rec[0].Items[0].Headline != "強風警報" {
		t.Errorf("recent: %+v %v", rec, err)
	}
	if err := f.CreateEdition(ctx, sampleEdition()); err != nil || !strings.Contains(string(created), `"editionId"`) {
		t.Errorf("create: %v %s", err, created)
	}
	dup := sampleEdition()
	dup.EditionID = "dup"
	if err := f.CreateEdition(ctx, dup); !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("want ErrAlreadyExists, got %v", err)
	}
}

func TestCodecRoundTripWithValidity(t *testing.T) {
	e := sampleEdition()
	vu := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	e.Items[0].ValidUntil = vu
	e.Items[0].ValidityBasis = "stated"
	e.MaxValidUntil = &vu

	b, err := json.Marshal(encodeEdition(e))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"validUntil"`, `"validityBasis"`, `"maxValidUntil"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("missing %s in wire format: %s", want, b)
		}
	}
	var fields map[string]value
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	got, err := decodeEdition(fields)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, e) {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", got, e)
	}
}

func TestCodecOmitsMaxValidUntilWhenEmptyAndDecodesLegacyEdition(t *testing.T) {
	legacy := sampleEdition()
	legacy.Items = nil
	legacy.MaxValidUntil = nil
	b, err := json.Marshal(encodeEdition(legacy))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"maxValidUntil"`) {
		t.Fatalf("maxValidUntil must be omitted when empty: %s", b)
	}

	// Simulate an older stored edition without maxValidUntil, validUntil, or validityBasis.
	old := sampleEdition()
	oldFields := encodeEdition(old)
	delete(oldFields, "maxValidUntil")
	got, err := decodeEdition(oldFields)
	if err != nil {
		t.Fatalf("legacy edition decode failed: %v", err)
	}
	if got.MaxValidUntil != nil {
		t.Errorf("expected nil MaxValidUntil for legacy edition, got %v", got.MaxValidUntil)
	}
	if !got.Items[0].ValidUntil.IsZero() || got.Items[0].ValidityBasis != "" {
		t.Errorf("expected zero validity fields for legacy item, got %+v", got.Items[0])
	}
}
