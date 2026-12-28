package collect

import (
	"fmt"
	"time"

	"github.com/ayashiro/ireland-news-collector/internal/store"
)

// activeItem is one topic readers can currently see. The prompt lists it under
// Ref so that the model can say which topics a new item replaces.
type activeItem struct {
	Ref      string
	Headline string
	Lead     string
	Until    string // last instant shown, in Dublin time
	URL      string
	copies   []string  // "editionId/itemId" of every stored copy
	lastEnd  time.Time // latest end among the copies
}

// itemKey identifies the same article across editions, as the dashboard does.
func itemKey(it store.Item) string {
	if it.URL != "" {
		return it.URL
	}
	return "id:" + it.ID
}

// activeItems lists the topics still valid at now. Copies of one article are
// grouped, because retiring only the newest copy would bring an older one back.
// editions must be ordered newest first.
func activeItems(editions []store.Edition, now time.Time, loc *time.Location) []*activeItem {
	retired := map[string]bool{}
	for _, e := range editions {
		for _, key := range e.Retired {
			retired[key] = true
		}
	}
	var out []*activeItem
	byKey := map[string]*activeItem{}
	for _, e := range editions {
		for _, it := range e.Items {
			copyKey := e.EditionID + "/" + it.ID
			end := it.LastValidUntil()
			if retired[copyKey] || !end.After(now) {
				continue
			}
			a := byKey[itemKey(it)]
			if a == nil {
				headline, lead := it.Headline, it.Lead
				if !it.ValidUntil.After(now) {
					for _, fu := range it.FollowUps {
						if fu.ValidUntil.After(now) {
							headline, lead = fu.Headline, fu.Lead
							break
						}
					}
				}
				a = &activeItem{
					Ref: fmt.Sprintf("A%d", len(out)+1), Headline: headline, Lead: lead,
					Until: end.In(loc).Format("2006-01-02 15:04"), URL: it.URL,
				}
				byKey[itemKey(it)] = a
				out = append(out, a)
			}
			a.copies = append(a.copies, copyKey)
			if end.After(a.lastEnd) {
				a.lastEnd = end
			}
		}
	}
	return out
}

// retirements returns the active topics to hide: those replaced by a stored item
// that is still active at now, those with the same article as such an item, and
// duplicates of another active topic that stays visible. Hiding always leaves one
// visible item about the topic, so a wrong answer from the model cannot remove a
// topic completely.
func retirements(active []*activeItem, items []store.Item, replaces map[string][]string, duplicates []rawDuplicate, now time.Time) []*activeItem {
	byRef := map[string]*activeItem{}
	for _, a := range active {
		byRef[a.Ref] = a
	}
	hidden := map[string]bool{}
	for _, it := range items {
		if !it.LastValidUntil().After(now) {
			continue
		}
		for _, ref := range replaces[it.ID] {
			hidden[ref] = true
		}
		for _, a := range active {
			if it.URL != "" && a.URL == it.URL {
				hidden[a.Ref] = true
			}
		}
	}
	kept := map[string]bool{}
	for _, d := range duplicates {
		if d.Ref == d.Keep || byRef[d.Ref] == nil || byRef[d.Keep] == nil || hidden[d.Keep] || kept[d.Ref] {
			continue
		}
		hidden[d.Ref] = true
		kept[d.Keep] = true
	}
	var out []*activeItem
	for _, a := range active {
		if hidden[a.Ref] {
			out = append(out, a)
		}
	}
	return out
}
