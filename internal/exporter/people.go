package exporter

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

type peopleSnap struct {
	total, hidden, named, unnamed, withBirthdate float64
	ok                                           bool
	assets                                       []labeledVal // per-person asset counts, top-N
}

type person struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	BirthDate *string `json:"birthDate"`
	IsHidden  bool    `json:"isHidden"`
}

type peoplePage struct {
	People      []person `json:"people"`
	HasNextPage bool     `json:"hasNextPage"`
	Total       float64  `json:"total"`
	Hidden      float64  `json:"hidden"`
}

var (
	// people
	dPeople          = groupPeople.desc("people", "Total number of people (including hidden).")
	dPeopleHidden    = groupPeople.desc("people_hidden", "Number of people marked hidden.")
	dPeopleNamed     = groupPeople.desc("people_named", "Number of named (identified) people.")
	dPeopleUnnamed   = groupPeople.desc("people_unnamed", "Number of unnamed people (detected but unlabelled).")
	dPeopleBirthdate = groupPeople.desc("people_with_birthdate", "Number of people with a birth date set.")
	dPersonAssets    = groupPeople.desc("person_assets", "Assets per person (top-N by asset count), leaving out hidden people.", "person_id", "person")
)

// peoplePages walks GET /people one page at a time. The first error is yielded
// and ends the walk, as does the last page or the caller breaking out.
func (p *poller) peoplePages(ctx context.Context) iter.Seq2[peoplePage, error] {
	return func(yield func(peoplePage, error) bool) {
		for page := 1; ; page++ {
			var pg peoplePage
			err := p.c.Get(ctx, "/people?withHidden=true&size=1000&page="+strconv.Itoa(page), &pg)
			if !yield(pg, err) || err != nil || !pg.HasNextPage || len(pg.People) == 0 {
				return
			}
		}
	}
}

// collectPeople fills the people counts and returns the full list so the
// slow-tier person breakdown can reuse it instead of paging /people again.
func (p *poller) collectPeople(ctx context.Context, s *snapshot) ([]person, error) {
	var all []person
	seen := map[string]bool{}
	for pg, err := range p.peoplePages(ctx) {
		if err != nil {
			return nil, err
		}
		if !s.people.ok {
			s.people.total, s.people.hidden = pg.Total, pg.Hidden
			s.people.ok = true
		}
		for _, pe := range pg.People {
			if !seen[pe.ID] { // the order can shift between two pages and list someone twice
				seen[pe.ID] = true
				all = append(all, pe)
			}
		}
	}
	var named, withBirthdate float64
	for _, pe := range all {
		if strings.TrimSpace(pe.Name) != "" {
			named++
		}
		if pe.BirthDate != nil {
			withBirthdate++
		}
	}
	s.people.named = named
	s.people.unnamed = s.people.total - named
	s.people.withBirthdate = withBirthdate
	return all, nil
}

// collectPersonStats keeps the people whose count came back and reports a lost one as a failure, so it is retried. One
// refused or gone, such as a person merged since the listing, is no failure unless all of them are.
func (p *poller) collectPersonStats(ctx context.Context, people []person, s *snapshot) error {
	people = slices.DeleteFunc(slices.Clone(people), func(pe person) bool { return pe.IsHidden })
	// Cap to FanoutLimit, matching the bound fanout() enforces for cameras.
	people = people[:min(len(people), p.cfg.FanoutLimit)]
	var lost, refused atomic.Pointer[error]
	vals := parallel(people, p.cfg.FanoutConcurrency, func(pe person) (labeledVal, bool) {
		var st struct {
			Assets float64 `json:"assets"`
		}
		if err := p.c.Get(ctx, "/people/"+pe.ID+"/statistics", &st); err != nil {
			if isSoftStatus(err) {
				refused.Store(&err)
			} else {
				lost.Store(&err)
			}
			return labeledVal{}, false
		}
		name := pe.Name
		if name == "" {
			name = "(unnamed)"
		}
		return labeledVal{id: pe.ID, name: name, value: st.Assets}, true
	})
	missing := len(people) - len(vals)
	s.people.assets = topNLabeled(vals, p.cfg.TopN)
	if err := lost.Load(); err != nil {
		return fmt.Errorf("%d of %d people lack a count: %w", missing, len(people), *err)
	}
	if err := refused.Load(); err != nil && len(vals) == 0 {
		return *err
	}
	return nil
}

func emitPeople(ch chan<- prometheus.Metric, s *snapshot) {
	p := &s.people
	if p.ok {
		emit(ch, dPeople, p.total)
		emit(ch, dPeopleHidden, p.hidden)
		emit(ch, dPeopleNamed, p.named)
		emit(ch, dPeopleUnnamed, p.unnamed)
		emit(ch, dPeopleBirthdate, p.withBirthdate)
	}
	for _, pe := range p.assets {
		emit(ch, dPersonAssets, pe.value, pe.id, pe.name)
	}
}
