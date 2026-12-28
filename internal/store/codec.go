package store

import (
	"fmt"
	"strconv"
	"time"
)

// value is a Firestore REST Value. Only the kinds this package uses are listed.
type value struct {
	StringValue    *string     `json:"stringValue,omitempty"`
	IntegerValue   *string     `json:"integerValue,omitempty"` // int64 as a decimal string
	BooleanValue   *bool       `json:"booleanValue,omitempty"`
	TimestampValue *string     `json:"timestampValue,omitempty"` // RFC 3339
	ArrayValue     *arrayValue `json:"arrayValue,omitempty"`
	MapValue       *mapValue   `json:"mapValue,omitempty"`
	NullValue      *string     `json:"nullValue,omitempty"`
}

type arrayValue struct {
	Values []value `json:"values,omitempty"`
}

type mapValue struct {
	Fields map[string]value `json:"fields,omitempty"`
}

func strV(s string) value { return value{StringValue: &s} }
func intV(n int64) value  { s := strconv.FormatInt(n, 10); return value{IntegerValue: &s} }
func boolV(b bool) value  { return value{BooleanValue: &b} }
func timeV(t time.Time) value {
	s := t.UTC().Format(time.RFC3339Nano)
	return value{TimestampValue: &s}
}
func arrV(vs []value) value { return value{ArrayValue: &arrayValue{Values: vs}} }
func mapV(f map[string]value) value {
	return value{MapValue: &mapValue{Fields: f}}
}

func keyDateV(kd KeyDate) value {
	f := map[string]value{"kind": strV(kd.Kind)}
	if kd.Start != "" {
		f["start"] = strV(kd.Start)
	}
	if kd.End != "" {
		f["end"] = strV(kd.End)
	}
	return mapV(f)
}

func encodeEdition(e Edition) map[string]value {
	queries := make([]value, 0, len(e.SearchQueries))
	for _, q := range e.SearchQueries {
		queries = append(queries, strV(q))
	}
	items := make([]value, 0, len(e.Items))
	for _, it := range e.Items {
		f := map[string]value{
			"id":          strV(it.ID),
			"priority":    intV(it.Priority),
			"category":    strV(it.Category),
			"source":      strV(it.Source),
			"url":         strV(it.URL),
			"urlVerified": boolV(it.URLVerified),
			"headline":    strV(it.Headline),
			"lead":        strV(it.Lead),
			"detail":      strV(it.Detail),
		}
		if !it.ValidUntil.IsZero() {
			f["validUntil"] = timeV(it.ValidUntil)
		}
		if it.ValidityBasis != "" {
			f["validityBasis"] = strV(it.ValidityBasis)
		}
		if it.KeyDate != nil {
			f["keyDate"] = keyDateV(*it.KeyDate)
		}
		if len(it.FollowUps) > 0 {
			followUps := make([]value, 0, len(it.FollowUps))
			for _, fu := range it.FollowUps {
				m := map[string]value{
					"headline":   strV(fu.Headline),
					"lead":       strV(fu.Lead),
					"detail":     strV(fu.Detail),
					"validUntil": timeV(fu.ValidUntil),
				}
				if fu.KeyDate != nil {
					m["keyDate"] = keyDateV(*fu.KeyDate)
				}
				followUps = append(followUps, mapV(m))
			}
			f["followUps"] = arrV(followUps)
		}
		items = append(items, mapV(f))
	}
	edFields := map[string]value{
		"editionId":      strV(e.EditionID),
		"status":         strV(e.Status),
		"createdAt":      timeV(e.CreatedAt),
		"windowStart":    timeV(e.WindowStart),
		"windowEnd":      timeV(e.WindowEnd),
		"provider":       strV(e.Provider),
		"model":          strV(e.Model),
		"inputTokens":    intV(e.InputTokens),
		"outputTokens":   intV(e.OutputTokens),
		"thinkingTokens": intV(e.ThinkingTokens),
		"searchQueries":  arrV(queries),
		"attempts":       intV(e.Attempts),
		"items":          arrV(items),
		"expireAt":       timeV(e.ExpireAt),
	}
	if e.MaxValidUntil != nil && !e.MaxValidUntil.IsZero() {
		edFields["maxValidUntil"] = timeV(*e.MaxValidUntil)
	}
	if len(e.Retired) > 0 {
		retired := make([]value, 0, len(e.Retired))
		for _, key := range e.Retired {
			retired = append(retired, strV(key))
		}
		edFields["retired"] = arrV(retired)
	}
	return edFields
}

func decodeEdition(f map[string]value) (Edition, error) {
	var e Edition
	var err error
	d := decoder{f: f, err: &err}
	e.EditionID = d.str("editionId")
	e.Status = d.str("status")
	e.CreatedAt = d.time("createdAt")
	e.WindowStart = d.time("windowStart")
	e.WindowEnd = d.time("windowEnd")
	e.Provider = d.str("provider")
	e.Model = d.str("model")
	e.InputTokens = d.int("inputTokens")
	e.OutputTokens = d.int("outputTokens")
	e.ThinkingTokens = d.int("thinkingTokens")
	e.Attempts = d.int("attempts")
	e.ExpireAt = d.time("expireAt")
	if t := d.time("maxValidUntil"); !t.IsZero() {
		e.MaxValidUntil = &t
	}
	for _, v := range d.arr("searchQueries") {
		if v.StringValue != nil {
			e.SearchQueries = append(e.SearchQueries, *v.StringValue)
		}
	}
	for _, v := range d.arr("retired") {
		if v.StringValue != nil {
			e.Retired = append(e.Retired, *v.StringValue)
		}
	}
	for i, v := range d.arr("items") {
		if v.MapValue == nil {
			return e, fmt.Errorf("items[%d] is not a map", i)
		}
		id := decoder{f: v.MapValue.Fields, err: &err}
		e.Items = append(e.Items, Item{
			ID:            id.str("id"),
			Priority:      id.int("priority"),
			Category:      id.str("category"),
			Source:        id.str("source"),
			URL:           id.str("url"),
			URLVerified:   id.bool("urlVerified"),
			Headline:      id.str("headline"),
			Lead:          id.str("lead"),
			Detail:        id.str("detail"),
			ValidUntil:    id.time("validUntil"),
			ValidityBasis: id.str("validityBasis"),
			KeyDate:       id.keyDate("keyDate"),
			FollowUps:     id.followUps("followUps"),
		})
	}
	return e, err
}

// decoder reads typed fields and records the first type error.
type decoder struct {
	f   map[string]value
	err *error
}

func (d decoder) fail(key, want string) {
	if *d.err == nil {
		*d.err = fmt.Errorf("field %q is not a %s", key, want)
	}
}

func (d decoder) str(k string) string {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return ""
	}
	if v.StringValue == nil {
		d.fail(k, "string")
		return ""
	}
	return *v.StringValue
}

func (d decoder) int(k string) int64 {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return 0
	}
	if v.IntegerValue == nil {
		d.fail(k, "integer")
		return 0
	}
	n, err := strconv.ParseInt(*v.IntegerValue, 10, 64)
	if err != nil {
		d.fail(k, "integer")
	}
	return n
}

func (d decoder) bool(k string) bool {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return false
	}
	if v.BooleanValue == nil {
		d.fail(k, "boolean")
		return false
	}
	return *v.BooleanValue
}

func (d decoder) time(k string) time.Time {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return time.Time{}
	}
	if v.TimestampValue == nil {
		d.fail(k, "timestamp")
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, *v.TimestampValue)
	if err != nil {
		d.fail(k, "timestamp")
	}
	return t
}

func (d decoder) keyDate(k string) *KeyDate {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return nil
	}
	if v.MapValue == nil {
		d.fail(k, "map")
		return nil
	}
	kd := decoder{f: v.MapValue.Fields, err: d.err}
	return &KeyDate{Kind: kd.str("kind"), Start: kd.str("start"), End: kd.str("end")}
}

func (d decoder) followUps(k string) []FollowUp {
	var out []FollowUp
	for _, v := range d.arr(k) {
		if v.MapValue == nil {
			d.fail(k, "array of maps")
			return nil
		}
		fd := decoder{f: v.MapValue.Fields, err: d.err}
		out = append(out, FollowUp{
			Headline:   fd.str("headline"),
			Lead:       fd.str("lead"),
			Detail:     fd.str("detail"),
			ValidUntil: fd.time("validUntil"),
			KeyDate:    fd.keyDate("keyDate"),
		})
	}
	return out
}

func (d decoder) arr(k string) []value {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return nil
	}
	if v.ArrayValue == nil {
		d.fail(k, "array")
		return nil
	}
	return v.ArrayValue.Values
}
