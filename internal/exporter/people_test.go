package exporter

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/moond4rk/immich-exporter/internal/immich"
)

func TestCollectPersonStats(t *testing.T) {
	people := []person{{ID: "p1", Name: "Alice"}, {ID: "p2", Name: "Bob"}, {ID: "p3", Name: "Stranger", IsHidden: true}}
	alice, bob := labeledVal{"p1", "Alice", 10}, labeledVal{"p2", "Bob", 10}
	cases := []struct {
		name    string
		status  int
		paths   []string
		want    []labeledVal
		wantErr bool
	}{
		{name: "hidden people left out", want: []labeledVal{alice, bob}},
		{"a lost count", http.StatusBadGateway, []string{"/people/p2/statistics"}, []labeledVal{alice}, true},
		{"a person gone since the listing", http.StatusNotFound, []string{"/people/p2/statistics"}, []labeledVal{alice}, false},
		{"every count refused", http.StatusForbidden, []string{"/people/p1/statistics", "/people/p2/statistics"}, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, _ := testPoller(serve(t, refuse(immichMux(true), c.status, c.paths...)))
			s := newSnapshot()
			err := p.collectPersonStats(t.Context(), people, s)
			if (err != nil) != c.wantErr || (err != nil && !immich.StatusIs(err, c.status)) {
				t.Errorf("err = %v, want an error: %v", err, c.wantErr)
			}
			if !slices.Equal(s.people.assets, c.want) {
				t.Errorf("assets = %+v, want %+v", s.people.assets, c.want)
			}
		})
	}
	if len(people) != 3 || people[2].Name != "Stranger" {
		t.Error("the caller's list was changed")
	}
}

// People are paged in an order that shifts as assets come in, so the next page can repeat someone from the last one.
func TestCollectPeopleListsEachPersonOnce(t *testing.T) {
	p, _ := testPoller(serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages := map[string]string{
			"1": `{"total": 3, "hidden": 0, "hasNextPage": true, "people": [{"id": "p1", "name": "Alice"}, {"id": "p2", "name": "Bob"}]}`,
			"2": `{"total": 3, "hidden": 0, "hasNextPage": false, "people": [{"id": "p2", "name": "Bob"}, {"id": "p3", "name": ""}]}`,
		}
		_, _ = fmt.Fprint(w, pages[r.URL.Query().Get("page")])
	})))
	s := newSnapshot()
	people, err := p.collectPeople(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	if want := []person{{ID: "p1", Name: "Alice"}, {ID: "p2", Name: "Bob"}, {ID: "p3"}}; !slices.Equal(people, want) {
		t.Errorf("people = %+v, want %+v", people, want)
	}
	if s.people.named != 2 || s.people.unnamed != 1 {
		t.Errorf("named = %v, unnamed = %v; want 2 and 1", s.people.named, s.people.unnamed)
	}
}
