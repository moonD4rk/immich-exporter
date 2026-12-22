package exporter

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/moond4rk/immich-exporter/internal/immich"
)

// cityKey identifies a city within a country; city names repeat across
// countries, so the pair is the aggregation unit.
type cityKey struct {
	city, country string
}

type latlon struct {
	lat, lon string
}

type geoSnap struct {
	cities, states, countries, geotagged opt
	byCountry                            map[string]float64 // country -> count
	countryCentroids                     map[string]latlon  // centroid of the country's own assets
	byCity                               map[cityKey]float64
	cityCentroids                        map[cityKey]latlon
}

var (
	// geo
	dCities          = groupPlaces.desc("places_cities", "Number of distinct cities with assets.")
	dStates          = groupPlaces.desc("places_states", "Number of distinct states/provinces with assets.")
	dCountries       = groupPlaces.desc("places_countries", "Number of distinct countries with assets.")
	dGeotagged       = groupPlaces.desc("assets_geotagged", "Geotagged assets among those immich_assets_visible counts.")
	dAssetsByCountry = groupPlaces.desc("assets_by_country", "Geotagged assets per country. lat/lon = centroid of the country's own assets for a coords-mode geomap (no country-name mapping needed; works for every country).", "country", "lat", "lon")
	dAssetsByCity    = groupPlaces.desc("assets_by_city", "Geotagged assets per city. lat/lon = centroid of the city's own assets for a coords-mode geomap.", "city", "country", "lat", "lon")
)

// centroid averages positions; longitudes average as angles, or a place on both sides of 180° would land off Africa.
type centroid struct{ lat, sin, cos, n float64 }

func (c *centroid) add(lat, lon float64) {
	sin, cos := math.Sincos(lon * math.Pi / 180)
	c.lat, c.sin, c.cos, c.n = c.lat+lat, c.sin+sin, c.cos+cos, c.n+1
}

func (c *centroid) at(decimals int) latlon {
	return latlon{lat: degrees(c.lat/c.n, decimals), lon: degrees(math.Atan2(c.sin, c.cos)*180/math.Pi, decimals)}
}

// degrees rounds a coordinate to a label, with one spelling for zero: "-0.0" would be a second series.
func degrees(v float64, decimals int) string {
	s := strconv.FormatFloat(v, 'f', decimals, 64)
	if strings.Trim(s, "-0.") == "" {
		return strings.TrimPrefix(s, "-")
	}
	return s
}

// collectPlaces counts the distinct places; one that fails doesn't stop the rest, and one the key may not read is absent.
func (p *poller) collectPlaces(ctx context.Context, g *geoSnap) error {
	var failed error
	for typ, v := range map[string]*opt{"city": &g.cities, "state": &g.states, "country": &g.countries} {
		names, err := p.c.Suggest(ctx, typ)
		switch {
		case err == nil:
			*v = set(float64(len(names)))
		case !isSoftStatus(err):
			failed = errors.Join(failed, fmt.Errorf("%s: %w", typ, err))
		}
	}
	return failed
}

func (p *poller) collectGeo(ctx context.Context, s *snapshot) error {
	g := &s.geo
	placesErr := p.collectPlaces(ctx, g)
	// One /map/markers call yields the geotagged total, the per-country and
	// per-city splits, and each group's asset centroid (mean lat/lon) for a
	// coords-mode geomap — no place-name → ISO mapping required.
	type marker struct {
		City    string  `json:"city"`
		Country string  `json:"country"`
		Lat     float64 `json:"lat"`
		Lon     float64 `json:"lon"`
	}
	markers := "/map/markers"
	if atLeast(p.version, 1, 133) {
		markers += "?isArchived=true" // adds the archive to the timeline; before 1.133 it meant the archive alone
	}
	var geotagged float64
	byCountry, byCity := map[string]float64{}, map[cityKey]float64{}
	countryAgg, cityAgg := map[string]*centroid{}, map[cityKey]*centroid{}
	err := immich.Each(ctx, p.c, markers, func(m marker) {
		geotagged++
		country := strings.TrimSpace(m.Country)
		if country == "" {
			country = "unknown"
		}
		city := strings.TrimSpace(m.City)
		if city == "" {
			city = "unknown"
		}
		ck := cityKey{city: city, country: country}
		byCountry[country]++
		byCity[ck]++
		if country != "unknown" {
			a := countryAgg[country]
			if a == nil {
				a = &centroid{}
				countryAgg[country] = a
			}
			a.add(m.Lat, m.Lon)
		}
		if city != "unknown" {
			a := cityAgg[ck]
			if a == nil {
				a = &centroid{}
				cityAgg[ck] = a
			}
			a.add(m.Lat, m.Lon)
		}
	})
	if err != nil {
		return errors.Join(err, placesErr) // a listing cut short must not pass for the whole library
	}
	g.geotagged, g.byCountry, g.byCity = set(geotagged), byCountry, byCity
	for country, a := range countryAgg {
		// Round to ~11 km so the centroid label stays stable as assets are added.
		g.countryCentroids[country] = a.at(1)
	}
	for ck, a := range cityAgg {
		// ~1.1 km: city clusters are tight, so finer rounding stays stable while
		// keeping the marker inside the city.
		g.cityCentroids[ck] = a.at(2)
	}
	foldCities(g, p.cfg.CityLimit)
	return placesErr
}

// foldCities keeps the n cities with the most assets and sums the rest into one
// "other" city without coordinates, bounding immich_assets_by_city for libraries
// that span thousands of places. n <= 0 keeps every city.
func foldCities(g *geoSnap, n int) {
	if n <= 0 || len(g.byCity) <= n {
		return
	}
	keys := slices.Collect(maps.Keys(g.byCity))
	slices.SortFunc(keys, func(a, b cityKey) int {
		return cmp.Or(cmp.Compare(g.byCity[b], g.byCity[a]), cmp.Compare(a.country, b.country), cmp.Compare(a.city, b.city))
	})
	other := cityKey{city: "other"}
	for _, k := range keys[n:] {
		g.byCity[other] += g.byCity[k]
		delete(g.byCity, k)
		delete(g.cityCentroids, k)
	}
}

func emitGeo(ch chan<- prometheus.Metric, s *snapshot) {
	g := &s.geo
	emitOpt(ch, dCities, g.cities)
	emitOpt(ch, dStates, g.states)
	emitOpt(ch, dCountries, g.countries)
	emitOpt(ch, dGeotagged, g.geotagged)
	for k, v := range g.byCountry {
		c := g.countryCentroids[k]
		emit(ch, dAssetsByCountry, v, k, c.lat, c.lon)
	}
	for k, v := range g.byCity {
		c := g.cityCentroids[k]
		emit(ch, dAssetsByCity, v, k.city, k.country, c.lat, c.lon)
	}
}
