package exporter

import (
	"net/http"
	"testing"
)

func TestCentroid(t *testing.T) {
	cases := []struct {
		name     string
		points   [][2]float64
		decimals int
		want     latlon
	}{
		{"one place", [][2]float64{{31.23, 121.47}}, 2, latlon{"31.23", "121.47"}},
		{"west of Greenwich", [][2]float64{{37.8, -122.4}, {40.7, -74}}, 1, latlon{"39.2", "-98.2"}},
		{"both sides of 180°", [][2]float64{{-17.6, 177.4}, {-16.8, -179.8}}, 1, latlon{"-17.2", "178.8"}},
		{"just below zero", [][2]float64{{-0.01, -0.04}}, 1, latlon{"0.0", "0.0"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var m centroid
			for _, p := range c.points {
				m.add(p[0], p[1])
			}
			if got := m.at(c.decimals); got != c.want {
				t.Errorf("centroid = %v, want %v", got, c.want)
			}
		})
	}
}

// Before Immich 1.133 isArchived=true returned the archive alone, which would pass for the whole map.
func TestMapAsksForTheArchiveFromImmich1133(t *testing.T) {
	for version, want := range map[string]float64{"1.132.3": 3, "1.133.0": 4, "4.0.0": 4, "": 3} {
		p, _ := testPoller(immichMock(t, true))
		p.version = version
		s := newSnapshot()
		if err := p.collectGeo(t.Context(), s); err != nil {
			t.Fatal(err)
		}
		if s.geo.geotagged.v != want {
			t.Errorf("Immich %q: %v geotagged, want %v", version, s.geo.geotagged.v, want)
		}
	}
}

func TestCollectGeoReportsLostPlaces(t *testing.T) {
	states := func(status int) http.Handler {
		mux := immichMux(true)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/search/suggestions" && r.URL.Query().Get("type") == "state" {
				http.Error(w, `{"message":"no"}`, status)
				return
			}
			mux.ServeHTTP(w, r)
		})
	}
	for status, fails := range map[int]bool{http.StatusInternalServerError: true, http.StatusForbidden: false} {
		p, _ := testPoller(serve(t, states(status)))
		s := newSnapshot()
		if err := p.collectGeo(t.Context(), s); (err != nil) != fails {
			t.Errorf("states answered %d: err = %v, want failed=%v", status, err, fails)
		}
		g := s.geo
		if g.states.ok || g.cities.v != 3 || g.countries.v != 2 || !g.geotagged.ok {
			t.Errorf("states answered %d: states %v, cities %v, countries %v, geotagged %v; want only the states absent",
				status, g.states, g.cities, g.countries, g.geotagged)
		}
	}
}
