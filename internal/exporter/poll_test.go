package exporter

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/moond4rk/immich-exporter/internal/immich"
)

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.MarshalWrite(w, v)
}

// searchStatsTotal returns a deterministic count for a StatisticsSearchDto body
// in either dialect, so per-filter breakdowns can be asserted.
func searchStatsTotal(m map[string]any) float64 {
	if f, ok := m["filter"].(map[string]any); ok {
		return filterTotal(f)
	}
	switch {
	case len(m) == 0:
		return 1051 // the 1050 visible assets and the hidden one
	case m["isFavorite"] == true:
		return 12
	case m["visibility"] == "archive":
		return 5
	case m["visibility"] == "hidden":
		return 1
	case m["isOffline"] == true:
		return 2
	case m["isMotion"] == true:
		return 30
	case m["isNotInAlbum"] == true:
		return 400
	case m["isEncoded"] == true:
		return 40
	}
	return fieldTotal(m)
}

// fieldTotal counts by the fields both dialects name alike, given as field -> value.
func fieldTotal(m map[string]any) float64 {
	switch {
	case m["type"] == "IMAGE":
		return 1000
	case m["type"] == "VIDEO":
		return 50
	case m["make"] == "Apple":
		return 800
	case m["make"] == "Sony":
		return 200
	case m["model"] != nil:
		return 700
	case m["lensModel"] != nil:
		return 100
	}
	if v, ok := m["rating"]; ok {
		if v == nil {
			return 990
		}
		f, _ := v.(float64)
		return f
	}
	return 0
}

// filterTotal answers StatisticsSearchDto.filter bodies the way Immich 3.2+ does: only what the filter excludes is
// left out, so a count of visible assets must name the visibilities and exclude the trash itself. Anything else gets
// -1, a total no assertion expects.
func filterTotal(f map[string]any) float64 {
	f = maps.Clone(f)
	vis, _ := f["visibility"].(map[string]any)
	trash, _ := f["trashedAt"].(map[string]any)
	untrashed := len(trash) == 1 && trash["eq"] == nil && f["trashedAt"] != nil
	delete(f, "visibility")
	delete(f, "trashedAt")
	if in, _ := vis["in"].([]any); !slices.Equal(in, []any{"timeline", "archive"}) {
		switch {
		case !untrashed || len(f) != 0:
			return -1
		case vis["eq"] == "archive":
			return 5
		case vis["eq"] == "hidden":
			return 1
		}
		return -1
	}
	if c, ok := f["isOffline"].(map[string]any); ok && c["eq"] == true && trash == nil {
		return 2 // offline assets sit in the trash
	}
	if !untrashed {
		return -1
	}
	return visibleTotal(f)
}

// visibleTotal counts among the 1050 visible assets, 6 of them without a recorded file size.
func visibleTotal(f map[string]any) float64 {
	if len(f) == 0 {
		return 1050
	}
	is := func(field string, v any) bool {
		c, ok := f[field].(map[string]any)
		return ok && c["eq"] == v
	}
	switch {
	case is("isFavorite", true):
		return 12
	case is("isMotion", true):
		return 30
	case is("hasAlbums", false):
		return 400
	case is("isEncoded", true):
		return 40
	case is("hasPeople", true):
		return 600
	}
	if c, ok := f["make"].(map[string]any); ok && len(c) == 1 {
		if _, ne := c["ne"]; ne && c["ne"] == nil {
			return 900
		}
	}
	if size, ok := f["fileSizeInBytes"].(map[string]any); ok {
		if gte, ok := size["gte"].(float64); ok && gte == 1<<30 {
			return 4
		}
		below, _ := size["lt"].(float64)
		return map[float64]float64{1 << 20: 100, 5 << 20: 700, 20 << 20: 950, 100 << 20: 1000, 1 << 30: 1040}[below]
	}
	flat := map[string]any{}
	for field, c := range f {
		c, ok := c.(map[string]any)
		if _, isEq := c["eq"]; !ok || !isEq || len(c) != 1 {
			return -1
		}
		flat[field] = c["eq"]
	}
	return fieldTotal(flat)
}

// mockReleaseCheck is when the mock server last checked for releases; the
// golden test pins the value.
var mockReleaseCheck = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)

func mockVersion(major, minor, patch int) map[string]any {
	return map[string]any{"major": major, "minor": minor, "patch": patch, "prerelease": nil}
}

func immichMock(t *testing.T, isAdmin bool) *httptest.Server {
	t.Helper()
	return serve(t, immichMux(isAdmin))
}

func serve(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

// refuse answers the given paths with the status, like a key scoped without their permissions.
func refuse(h http.Handler, status int, paths ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slices.Contains(paths, r.URL.Path) {
			http.Error(w, `{"message":"refused"}`, status)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func immichMux(isAdmin bool) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /server/ping", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]string{"res": "pong"})
	})
	mux.HandleFunc("GET /admin/maintenance/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"active": false, "action": "end"})
	})
	mux.HandleFunc("GET /users/me", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"isAdmin": isAdmin})
	})
	mux.HandleFunc("GET /server/version", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, mockVersion(4, 0, 0))
	})
	mux.HandleFunc("GET /server/about", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"version": "v4.0.0", "ffmpeg": "6.0", "licensed": true})
	})
	mux.HandleFunc("GET /server/version-check", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"releaseVersion": "v4.0.1", "checkedAt": mockReleaseCheck})
	})
	mux.HandleFunc("GET /server/version-history", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{
			{"id": "h2", "version": "4.0.0", "createdAt": "2026-10-20T10:30:00.000Z"},
			{"id": "h1", "version": "3.4.3", "createdAt": "2026-10-18T06:33:19.829Z"},
		})
	})
	mux.HandleFunc("GET /server/features", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"smartSearch": true, "facialRecognition": false})
	})
	mux.HandleFunc("GET /server/config", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"trashDays": 30, "userDeleteDelay": 7, "minFaces": 3, "isInitialized": true, "isOnboarded": true})
	})
	// The exporter falls back to /config and /jobs once a server drops, or a key may not read, the routes above and /queues.
	mux.HandleFunc("GET /config", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"trash": map[string]any{"enabled": true, "days": 30}})
	})
	mux.HandleFunc("GET /jobs", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"smartSearch": map[string]any{"jobCounts": map[string]any{"waiting": 12}}})
	})
	mux.HandleFunc("GET /server/storage", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"diskSizeRaw": 1000, "diskUseRaw": 400, "diskAvailableRaw": 600})
	})
	mux.HandleFunc("GET /server/statistics", func(w http.ResponseWriter, _ *http.Request) {
		if !isAdmin {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		writeJSON(w, map[string]any{
			"photos": 1000, "videos": 50, "usage": 12000, "usagePhotos": 9000, "usageVideos": 3000,
			"usageByUser": []map[string]any{{
				"userId": "u1", "userName": "admin", "photos": 1000, "videos": 50, "usage": 12000,
				"usagePhotos": 9000, "usageVideos": 3000, "quotaSizeInBytes": nil,
			}, {
				"userId": "u2", "userName": "bob", "photos": 10, "videos": 0, "usage": 900,
				"usagePhotos": 900, "usageVideos": 0, "quotaSizeInBytes": 1000,
			}},
		})
	})
	mux.HandleFunc("GET /admin/integrity/summary", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"checksum_mismatch": 0, "missing_file": 2, "untracked_file": 5})
	})
	mux.HandleFunc("GET /admin/database-backups", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"backups": []map[string]any{
			{"filename": "immich-db-backup-20261021T020000-v3.3.4-pg18.6.sql.gz", "filesize": 900, "timezone": "Asia/Shanghai"},
			{"filename": "immich-db-backup-20261022T020000-v3.3.4-pg18.6.sql.gz", "filesize": 1000, "timezone": "Asia/Shanghai"},
			{"filename": "uploaded-backup.sql.gz", "filesize": 50, "timezone": "Asia/Shanghai"},
		}})
	})
	// As Immich 4.0.1 answers: a backup that ran, a new one, one only restored from, and another server's.
	mux.HandleFunc("GET /futo-backups/repository", func(w http.ResponseWriter, _ *http.Request) {
		own := func(restoreOnly bool) map[string]any {
			return map[string]any{"paths": []string{"/data"}, "restoreOnly": restoreOnly}
		}
		writeJSON(w, map[string]any{"repositories": []map[string]any{
			{
				"id": "r1", "name": "Offsite", "worm": false, "siteCode": nil, "configuration": own(false), "metrics": map[string]any{"sizeBytes": 5000},
				"backupState": map[string]any{
					"state": "running", "since": "2026-10-23T03:16:00.000Z",
					"last": map[string]any{"jobId": "j1", "status": "complete", "at": "2026-10-22T03:18:00.500Z", "duration": 120500},
				},
			},
			{
				"id": "r2", "name": "Basement", "configuration": own(false), "metrics": map[string]any{"sizeBytes": 0},
				"backupState": map[string]any{"state": "never"},
			},
			{
				"id": "r3", "name": "Old server", "configuration": own(true), "metrics": map[string]any{"sizeBytes": 700},
				"backupState": map[string]any{"state": "never"},
			},
			{"id": "r4", "name": "Someone else's", "metrics": map[string]any{"sizeBytes": 900}},
		}})
	})
	mux.HandleFunc("GET /workflows", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{"enabled": true}, {"enabled": false}, {"enabled": true}})
	})
	mux.HandleFunc("GET /plugins", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{"name": "immich-core"}})
	})
	mux.HandleFunc("POST /search/statistics", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.UnmarshalRead(r.Body, &body)
		writeJSON(w, map[string]any{"total": searchStatsTotal(body)})
	})
	mux.HandleFunc("GET /assets/statistics", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"total": 3, "images": 2, "videos": 1})
	})
	mux.HandleFunc("GET /timeline/buckets", func(w http.ResponseWriter, r *http.Request) {
		// Guard: the exporter must keep sending size=MONTH (older servers require it).
		if r.URL.Query().Get("size") != "MONTH" {
			http.Error(w, "size is required", http.StatusBadRequest)
			return
		}
		writeJSON(w, []map[string]any{
			{"timeBucket": "2024-06-01", "count": 600},
			{"timeBucket": "2024-01-01", "count": 100},
			{"timeBucket": "2023-05-01", "count": 350},
		})
	})
	mux.HandleFunc("GET /search/suggestions", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("type") {
		case "camera-make":
			writeJSON(w, []string{"Apple", "Sony"})
		case "camera-model":
			writeJSON(w, []string{"iPhone 15 Pro", "A7 IV"})
		case "camera-lens-model":
			writeJSON(w, []string{"24mm"})
		case "city":
			writeJSON(w, []string{"Shanghai", "Tokyo", "Osaka"})
		case "state":
			writeJSON(w, []string{"Shanghai", "Tokyo"})
		case "country":
			writeJSON(w, []string{"China", "Japan"})
		default:
			writeJSON(w, []string{})
		}
	})
	mux.HandleFunc("GET /map/markers", func(w http.ResponseWriter, r *http.Request) {
		markers := []map[string]any{
			{"country": "China", "city": "Shanghai", "lat": 31.0, "lon": 121.0},
			{"country": "China", "city": "", "lat": 31.4, "lon": 121.6},
			{"country": "", "city": "", "lat": 0.0, "lon": 0.0},
		}
		if r.URL.Query().Get("isArchived") == "true" {
			markers = append(markers, map[string]any{"country": "Japan", "city": "Tokyo", "lat": 35.7, "lon": 139.7})
		}
		writeJSON(w, markers)
	})
	mux.HandleFunc("GET /people", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"people": []map[string]any{
				{"id": "p1", "name": "Alice"},
				{"id": "p2", "name": ""},
				{"id": "p3", "name": "Bob", "birthDate": "2000-01-01"},
				{"id": "p4", "name": "", "isHidden": true},
			},
			"total": 40, "hidden": 2, "hasNextPage": false,
		})
	})
	mux.HandleFunc("GET /people/{id}/statistics", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"assets": 10})
	})
	mux.HandleFunc("GET /admin/users", func(w http.ResponseWriter, r *http.Request) {
		users := []map[string]any{
			{"id": "u1", "name": "admin", "status": "active", "isAdmin": true, "quotaUsageInBytes": 12500},
			{"id": "u2", "name": "bob", "status": "active", "isAdmin": false, "quotaUsageInBytes": 950},
		}
		if r.URL.Query().Get("withDeleted") == "true" {
			users = append(users, map[string]any{"id": "u3", "name": "carol", "status": "deleted", "isAdmin": false, "quotaUsageInBytes": nil})
		}
		writeJSON(w, users)
	})
	mux.HandleFunc("GET /admin/users/{id}/statistics", func(w http.ResponseWriter, r *http.Request) {
		totals := map[string]map[string]float64{
			"isFavorite=true":    {"u1": 12, "u2": 1},
			"visibility=archive": {"u1": 5},
			"isTrashed=true":     {"u1": 3},
			"visibility=locked":  {"u1": 2, "u2": 1},
		}[r.URL.RawQuery]
		if totals == nil {
			http.Error(w, "unexpected statistics query "+r.URL.RawQuery, http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"total": totals[r.PathValue("id")]})
	})
	mux.HandleFunc("GET /queues", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{
			{
				"name":       "smartSearch",
				"isPaused":   false,
				"statistics": map[string]any{"active": 1, "waiting": 12, "failed": 0, "delayed": 0, "completed": 5, "paused": 0},
			},
			{
				"name":       "thumbnailGeneration",
				"isPaused":   true,
				"statistics": map[string]any{"active": 0, "waiting": 0, "failed": 2, "delayed": 0, "completed": 100, "paused": 0},
			},
		})
	})
	mux.HandleFunc("GET /albums", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{
			{"id": "a1", "albumName": "Trips", "shared": true, "assetCount": 500, "hasSharedLink": true, "isPinned": true},
			{"id": "a2", "albumName": "Family", "shared": false, "assetCount": 0, "hasSharedLink": false, "isPinned": false},
		})
	})
	mux.HandleFunc("GET /albums/statistics", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"owned": 2, "shared": 1, "notShared": 1})
	})
	mux.HandleFunc("GET /shared-links", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{
			{"type": "ALBUM", "expiresAt": nil, "password": nil},
			{"type": "INDIVIDUAL", "expiresAt": "2000-01-01T00:00:00.000Z", "password": "x"},
		})
	})
	mux.HandleFunc("GET /partners", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("direction") == "shared-with" {
			writeJSON(w, []map[string]any{{}})
		} else {
			writeJSON(w, []map[string]any{{}, {}})
		}
	})
	mux.HandleFunc("GET /tags", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{"parentId": nil}, {"parentId": "x"}})
	})
	mux.HandleFunc("GET /memories/statistics", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"total": 7})
	})
	mux.HandleFunc("GET /libraries", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{"id": "l1", "name": "External", "assetCount": 0}})
	})
	mux.HandleFunc("GET /libraries/{id}/statistics", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"photos": 4998, "videos": 2, "usage": 1000, "total": 5000})
	})
	mux.HandleFunc("GET /api-keys", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{}, {}})
	})
	mux.HandleFunc("GET /sessions", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{}})
	})
	mux.HandleFunc("GET /notifications", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{"level": "error", "readAt": nil}, {"level": "info", "readAt": "x"}})
	})
	mux.HandleFunc("GET /duplicates", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{"assets": []map[string]any{{}, {}}}})
	})
	mux.HandleFunc("GET /stacks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{"assets": []map[string]any{{}, {}, {}}}})
	})
	return mux
}

func testPoller(srv *httptest.Server) (*poller, *atomic.Pointer[snapshot]) {
	var snap atomic.Pointer[snapshot]
	var errs atomic.Int64
	p := &poller{
		c:    immich.New(srv.URL, "test", "immich-exporter/test", srv.Client()),
		snap: &snap, scrapeErrors: &errs,
		cfg: Config{
			Interval: time.Minute, BreakdownInterval: time.Minute,
			CollectCamera: true, CollectGeo: true, CollectRatings: true,
			CollectPeople: true, CollectHeavy: true,
			TopN: 25, FanoutLimit: 200, FanoutConcurrency: 4, CityLimit: 200,
		},
	}
	return p, &snap
}

func TestPollAdmin(t *testing.T) {
	srv := immichMock(t, true)
	p, snap := testPoller(srv)
	p.poll(context.Background())

	s := snap.Load()
	if s == nil {
		t.Fatal("nil snapshot")
	}
	eq := func(name string, got, want float64) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	eq("serverUp", s.health.serverUp, 1)
	eq("scrapeSuccess", s.health.scrapeSuccess, 1)
	eq("keyIsAdmin", s.health.keyIsAdmin.v, 1)
	eq("assets IMAGE", s.assets.byType["IMAGE"], 1000)
	eq("assets VIDEO", s.assets.byType["VIDEO"], 50)
	eq("serverUsageBytes", s.assets.serverUsageBytes.v, 12000)
	if len(s.users.perUser) != 2 || !s.users.perUser[0].quotaUnlimited || s.users.perUser[1].quotaBytes != 1000 {
		t.Errorf("perUser = %+v", s.users.perUser)
	}
	eq("visible", s.assets.visible.v, 1050)
	eq("favorite", s.assets.favorite.v, 12)
	eq("archived", s.assets.archived.v, 5)
	eq("hidden", s.assets.hidden.v, 1)
	eq("offline", s.assets.offline.v, 2)
	eq("trashed", s.assets.trashed.v, 3)
	eq("locked", s.assets.locked.v, 3)
	eq("motion", s.assets.motion.v, 30)
	eq("notInAlbum", s.assets.notInAlbum.v, 400)
	eq("encoded", s.assets.encoded.v, 40)
	eq("rating unrated", s.assets.byRating["unrated"], 990)
	eq("rating 5", s.assets.byRating["5"], 5)
	eq("year 2024", s.assets.byYear["2024"], 700)
	eq("cameraMakes", s.cameras.makes.v, 2)
	eq("byMake Apple", s.cameras.byMake["Apple"], 800)
	eq("byModel iPhone", s.cameras.byModel["iPhone 15 Pro"], 700)
	eq("geotagged", s.geo.geotagged.v, 4)
	eq("country China", s.geo.byCountry["China"], 2)
	eq("country unknown", s.geo.byCountry["unknown"], 1)
	eq("countries", s.geo.countries.v, 2)
	if c := s.geo.countryCentroids["China"]; c.lat != "31.2" || c.lon != "121.3" {
		t.Errorf("China centroid = %v, want [31.2 121.3]", c)
	}
	if _, ok := s.geo.countryCentroids["unknown"]; ok {
		t.Error("unknown country should have no centroid")
	}
	eq("city Shanghai", s.geo.byCity[cityKey{city: "Shanghai", country: "China"}], 1)
	eq("city unknown/China", s.geo.byCity[cityKey{city: "unknown", country: "China"}], 1)
	eq("city Tokyo", s.geo.byCity[cityKey{city: "Tokyo", country: "Japan"}], 1)
	eq("city unknown/unknown", s.geo.byCity[cityKey{city: "unknown", country: "unknown"}], 1)
	if c := s.geo.cityCentroids[cityKey{city: "Shanghai", country: "China"}]; c.lat != "31.00" || c.lon != "121.00" {
		t.Errorf("Shanghai centroid = %v, want [31.00 121.00]", c)
	}
	if _, ok := s.geo.cityCentroids[cityKey{city: "unknown", country: "China"}]; ok {
		t.Error("unknown city should have no centroid")
	}
	eq("people", s.people.total, 40)
	eq("peopleNamed", s.people.named, 2)
	eq("peopleWithBirthdate", s.people.withBirthdate, 1)
	if len(s.people.assets) != 3 {
		t.Errorf("personAssets len = %d, want 3", len(s.people.assets))
	}
	slices.SortFunc(s.users.assets, func(a, b userAssets) int { return cmp.Compare(a.id, b.id) })
	if want := []userAssets{{"u1", "admin", 12, 5, 3, 2}, {"u2", "bob", 1, 0, 0, 1}}; !slices.Equal(s.users.assets, want) {
		t.Errorf("user assets = %+v, want %+v", s.users.assets, want)
	}
	if want := []labeledVal{{"u1", "admin", 12500}, {"u2", "bob", 950}}; !slices.Equal(s.users.quotaUsage, want) {
		t.Errorf("quota usage = %+v, want %+v", s.users.quotaUsage, want)
	}
	eq("users active", s.users.byStatus["active"], 2)
	eq("users deleted", s.users.byStatus["deleted"], 1)
	eq("albums shared", s.albums.sharedCount, 1)
	eq("albums empty", s.albums.empty, 1)
	eq("albums pinned", s.albums.pinned.v, 1)
	eq("album max", s.albums.assetsMax, 500)
	eq("sharedLinks ALBUM", s.albums.sharedLinks.byType["ALBUM"], 1)
	eq("sharedLinks expired", s.albums.sharedLinks.expired, 1)
	eq("partners incoming", s.albums.partners["incoming"], 1)
	eq("partners outgoing", s.albums.partners["outgoing"], 2)
	eq("tags", s.content.tags, 2)
	eq("tagsRoot", s.content.tagsRoot, 1)
	eq("memories", s.content.memories.v, 7)
	eq("duplicateSets", s.content.duplicateSets, 1)
	eq("duplicateAssets", s.content.duplicateAssets, 2)
	eq("stacks", s.content.stacks, 1)
	eq("stackedAssets", s.content.stackedAssets, 3)
	eq("libraries", s.content.libraries.v, 1)
	eq("storage size", s.server.storageSizeBytes.v, 1000)
	eq("serverLicensed", s.server.licensed.v, 1)
	eq("updateAvail", s.server.updateAvail, 1)
	if s.server.about.version != "v4.0.0" || s.server.latestVersion != "v4.0.1" {
		t.Errorf("version = %q, latest = %q", s.server.about.version, s.server.latestVersion)
	}
	eq("maintenance", s.server.maintenance.v, 0)
	eq("versionInstalled", s.server.versionInstalledUnix.v, float64(time.Date(2026, 10, 20, 10, 30, 0, 0, time.UTC).Unix()))
	if !s.server.versionCheckedUnix.ok {
		t.Error("versionChecked should be set from checkedAt")
	}
	eq("integrity missing_file", s.ops.integrity["missing_file"], 2)
	eq("integrity untracked_file", s.ops.integrity["untracked_file"], 5)
	eq("backups", s.ops.backups, 3)
	eq("backupsBytes", s.ops.backupsBytes, 1950)
	shanghai := time.FixedZone("CST", 8*60*60)
	eq("lastBackup", s.ops.lastBackupUnix.v, float64(time.Date(2026, 10, 22, 2, 0, 0, 0, shanghai).Unix()))
	eq("lastBackupBytes", s.ops.lastBackupBytes.v, 1000)
	eq("withPeople", s.metadata.withPeople.v, 600)
	eq("withCamera", s.metadata.withCamera.v, 900)
	if want := map[string]float64{
		"0-1MiB": 100, "1-5MiB": 600, "5-20MiB": 250, "20-100MiB": 50, "100MiB-1GiB": 40, "1GiB+": 4, "unknown": 6,
	}; !maps.Equal(s.metadata.bySize, want) {
		t.Errorf("bySize = %v, want %v", s.metadata.bySize, want)
	}
	eq("user photo bytes", s.users.perUser[0].photoBytes.v, 9000)
	eq("library usage", s.content.perLibraryBytes[0].value, 1000)
	eq("workflows enabled", s.content.workflows["true"], 2)
	eq("workflows disabled", s.content.workflows["false"], 1)
	eq("plugins", s.content.plugins.v, 1)
	for name, st := range s.health.collectors {
		if !st.ok {
			t.Errorf("collector %s failed", name)
		}
	}
	for _, name := range []string{
		"users/me", "jobs", "geo", "cameras", "duplicates", "libraries", "assets/metadata", "people/statistics",
		"admin/users/statistics", "futo-backups",
	} {
		if _, ok := s.health.collectors[name]; !ok {
			t.Errorf("collector %s missing from %v", name, slices.Collect(maps.Keys(s.health.collectors)))
		}
	}
	jobFound := map[string]float64{}
	for _, jq := range s.jobs.queues {
		jobFound[jq.queue+"/"+jq.state] = jq.count
	}
	eq("smartSearch waiting", jobFound["smartSearch/waiting"], 12)
	eq("smartSearch completed", jobFound["smartSearch/completed"], 5)
	eq("thumbnailGeneration failed", jobFound["thumbnailGeneration/failed"], 2)
	// comma-ok, not bare ==0: a missing key also reads 0 and would hide a dropped series.
	if v, ok := s.jobs.paused["smartSearch"]; !ok || v != 0 {
		t.Errorf("jobQueuePaused[smartSearch] = %v (present=%v), want 0 present", v, ok)
	}
	eq("thumbnailGeneration paused", s.jobs.paused["thumbnailGeneration"], 1)

	// End-to-end: the real poll output must emit through the collector cleanly.
	reg := prometheus.NewRegistry()
	reg.MustRegister(&collector{snap: snap, scrapeErrors: p.scrapeErrors, version: "t", goVersion: "go1"})
	if _, err := reg.Gather(); err != nil {
		t.Fatalf("gather poll snapshot: %v", err)
	}
}

func TestPollNonAdminFallback(t *testing.T) {
	srv := immichMock(t, false)
	p, snap := testPoller(srv)
	p.poll(context.Background())

	s := snap.Load()
	if s == nil {
		t.Fatal("nil snapshot")
	}
	if k := s.health.keyIsAdmin; !k.ok || k.v != 0 {
		t.Errorf("keyIsAdmin = %v (present=%v), want 0", k.v, k.ok)
	}
	// Asset counts come from the owner-scoped search/statistics fallback.
	if s.assets.byType["IMAGE"] != 1000 || s.assets.byType["VIDEO"] != 50 {
		t.Errorf("fallback assets = %+v", s.assets)
	}
	// Admin-only sections must be absent.
	if s.users.ok {
		t.Error("hasUsers should be false for non-admin key")
	}
	if len(s.jobs.queues) != 0 {
		t.Errorf("jobQueues should be empty for non-admin, got %d", len(s.jobs.queues))
	}
	if len(s.users.perUser) != 0 || len(s.users.assets) != 0 || s.assets.locked.ok {
		t.Errorf("per-user stats should be absent for non-admin, got %d, %d, locked present=%v",
			len(s.users.perUser), len(s.users.assets), s.assets.locked.ok)
	}
	if s.health.scrapeSuccess != 1 {
		t.Errorf("scrapeSuccess = %v, want 1 (non-admin is not an error)", s.health.scrapeSuccess)
	}
}

// Only a fresh check may report a release: one older than the running server
// (seen live: v2.5.6 while running v3.3.3, the check disabled since March) or a
// checkedAt over a week old says nothing about what is available now.
func TestCollectVersionCheck(t *testing.T) {
	fresh := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	stale := time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	cases := []struct {
		name, running, release, checkedAt string
		want                              float64
		latest                            bool // whether the release is reported at all
	}{
		{"newer release", "v3.0.1", "v3.1.0", fresh, 1, true},
		{"same version", "v3.1.0", "v3.1.0", fresh, 0, true},
		{"older release (check predates upgrade)", "v3.3.3", "v2.5.6", fresh, 0, false},
		{"stale check", "v3.0.1", "v3.1.0", stale, 0, false},
		{"no checkedAt (older server)", "v3.0.1", "v3.1.0", "", 1, true},
		{"numeric not lexicographic", "v3.9.0", "v3.10.0", fresh, 1, true},
		{"newer prerelease upstream", "v3.1.0", "v3.2.0-rc.1", fresh, 1, true},
		{"stable supersedes running prerelease", "v3.2.0-rc.1", "v3.2.0", fresh, 1, true},
		{"same prerelease", "v3.2.0-rc.1", "v3.2.0-rc.1", fresh, 0, true},
		{"prerelease of running stable", "v3.2.0", "v3.2.0-rc.1", fresh, 0, true},
		{"build metadata ignored", "v3.2.0+abc", "v3.2.0", fresh, 0, true},
		{"unparseable release", "v3.1.0", "nightly", fresh, 0, true},
		{"unknown running version", "", "v3.1.0", fresh, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /server/version-check", func(w http.ResponseWriter, _ *http.Request) {
				body := map[string]any{"releaseVersion": tc.release}
				if tc.checkedAt != "" {
					body["checkedAt"] = tc.checkedAt
				}
				writeJSON(w, body)
			})
			p, _ := testPoller(serve(t, mux))
			p.version = tc.running
			s := newSnapshot()
			if err := p.collectVersionCheck(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			if s.server.updateAvail != tc.want {
				t.Errorf("updateAvail = %v, want %v", s.server.updateAvail, tc.want)
			}
			if got := s.server.latestVersion != ""; got != tc.latest {
				t.Errorf("latestVersion = %q, want reported=%v", s.server.latestVersion, tc.latest)
			}
			if s.server.versionCheckedUnix.ok != (tc.checkedAt != "") {
				t.Errorf("versionChecked present = %v, want %v", s.server.versionCheckedUnix.ok, tc.checkedAt != "")
			}
		})
	}
}

// A key scoped without a permission must not keep immich_exporter_up at 0; the
// refused collectors report 0 in immich_exporter_collector_success instead.
func TestPollRefusedPermissionIsNotAFailure(t *testing.T) {
	srv := serve(t, refuse(immichMux(true), http.StatusForbidden, "/albums", "/queues", "/jobs", "/people", "/admin/integrity/summary"))
	p, snap := testPoller(srv)
	p.poll(context.Background())
	s := snap.Load()
	if s.health.scrapeSuccess != 1 {
		t.Errorf("scrapeSuccess = %v, want 1", s.health.scrapeSuccess)
	}
	if n := p.scrapeErrors.Load(); n != 0 {
		t.Errorf("scrapeErrors = %d, want 0 for refusals", n)
	}
	for _, name := range []string{"albums", "jobs", "people", "integrity"} {
		if st, ok := s.health.collectors[name]; !ok || st.ok {
			t.Errorf("collector %s = %+v (present=%v), want failed", name, st, ok)
		}
	}
	if st := s.health.collectors["tags"]; !st.ok {
		t.Error("an unrelated collector should still succeed")
	}
}

// A 401 on users/me means the key itself is bad, so the poll fails and stops
// instead of logging the same rejection once per collector.
func TestPollInvalidKeyFails(t *testing.T) {
	var after atomic.Int32
	mux := immichMux(true)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/server/ping", "/admin/maintenance/status":
			mux.ServeHTTP(w, r)
		case "/users/me":
			http.Error(w, `{"message":"Invalid API key"}`, http.StatusUnauthorized)
		default:
			after.Add(1)
			mux.ServeHTTP(w, r)
		}
	})
	p, snap := testPoller(serve(t, h))
	p.poll(context.Background())
	if s := snap.Load(); s.health.scrapeSuccess != 0 {
		t.Error("a 401 on users/me must fail the poll")
	}
	if n := after.Load(); n != 0 {
		t.Errorf("%d API calls after the key was rejected, want 0", n)
	}
}

func TestPollMaintenanceSkipsTheRest(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/maintenance/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"active": true, "action": "restore_database"})
	})
	var other atomic.Int32
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		other.Add(1)
		http.Error(w, "maintenance", http.StatusServiceUnavailable)
	})
	p, snap := testPoller(serve(t, mux))
	p.poll(context.Background())
	s := snap.Load()
	if s.server.maintenance.v != 1 || s.health.scrapeSuccess != 1 {
		t.Errorf("maintenance = %v, scrapeSuccess = %v; want 1, 1", s.server.maintenance.v, s.health.scrapeSuccess)
	}
	// Only /server/ping may be called besides the status itself.
	if n := other.Load(); n > 1 {
		t.Errorf("%d other API calls during maintenance, want at most the ping", n)
	}
}

// An Immich that is down fails every call alike, so the poll stops at the ping: one error, not one per collector.
func TestPollStopsWhenImmichIsDown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	p, snap := testPoller(srv)
	srv.Close()
	p.poll(context.Background())
	s := snap.Load()
	if s.health.serverUp != 0 || s.health.scrapeSuccess != 0 {
		t.Errorf("serverUp = %v, scrapeSuccess = %v; want 0, 0", s.health.serverUp, s.health.scrapeSuccess)
	}
	if n := p.scrapeErrors.Load(); n != 1 {
		t.Errorf("scrapeErrors = %d, want 1", n)
	}
	if len(s.health.collectors) != 0 {
		t.Errorf("collectors ran against a dead server: %v", slices.Collect(maps.Keys(s.health.collectors)))
	}
	if s.health.keyIsAdmin.ok || s.server.licensed.ok {
		t.Error("what the poll never learned must stay absent, not read as not admin and unlicensed")
	}
}

// A base URL without /api answers 404 to everything. That must fail the poll, not pass as a key without permissions.
func TestPollFailsWhenPingIsNotAnswered(t *testing.T) {
	var calls atomic.Int32
	p, snap := testPoller(serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	})))
	p.poll(context.Background())
	if s := snap.Load(); s.health.scrapeSuccess != 0 || s.health.serverUp != 0 {
		t.Errorf("scrapeSuccess = %v, serverUp = %v; want 0, 0", s.health.scrapeSuccess, s.health.serverUp)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("%d API calls, want the ping and the maintenance status", n)
	}
}

// failing answers path with a 500 for its first n calls and counts every call.
func failing(h http.Handler, path string, n int32, calls *atomic.Int32) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == path && calls.Add(1) <= n {
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// A slow-tier collector that fails gets one retry on the next poll: a blip must not blank its metrics for the whole
// interval, and a listing that always fails must not be fetched on every poll.
func TestFailedBreakdownRetriesOnce(t *testing.T) {
	var duplicates, stacks, markers atomic.Int32
	h := failing(immichMux(true), "/duplicates", 1, &duplicates)
	h = failing(h, "/stacks", 1000, &stacks)
	h = failing(h, "/map/markers", 0, &markers)
	p, snap := testPoller(serve(t, h))
	p.cfg.BreakdownInterval = time.Hour

	p.poll(context.Background())
	if s := snap.Load(); s.content.duplicatesOK || s.content.stacksOK || s.geo.geotagged.v != 4 {
		t.Fatalf("first poll: duplicatesOK=%v stacksOK=%v geotagged=%v; want both failed and 4 geotagged",
			s.content.duplicatesOK, s.content.stacksOK, s.geo.geotagged.v)
	}
	p.poll(context.Background())
	s := snap.Load()
	if !s.content.duplicatesOK || s.content.duplicateSets != 1 || !s.health.collectors["duplicates"].ok {
		t.Errorf("duplicates not recovered by the retry: %+v, %+v", s.content, s.health.collectors["duplicates"])
	}
	if s.content.stacksOK || s.health.collectors["stacks"].ok {
		t.Error("stacks still fail and must stay absent")
	}
	p.poll(context.Background())
	for name, got := range map[string]int32{"/duplicates": duplicates.Load(), "/stacks": stacks.Load(), "/map/markers": markers.Load()} {
		if want := map[string]int32{"/duplicates": 2, "/stacks": 2, "/map/markers": 1}[name]; got != want {
			t.Errorf("%s fetched %d times in three polls, want %d", name, got, want)
		}
	}
	if s := snap.Load(); !s.content.duplicatesOK || s.geo.geotagged.v != 4 {
		t.Error("recovered and healthy sections must keep carrying forward")
	}
}

// A refusal is not a blip: a key without the permission gets the same answer a poll later.
func TestRefusedBreakdownIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	mux := immichMux(true)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/duplicates" {
			calls.Add(1)
			http.Error(w, `{"message":"refused"}`, http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
	p, _ := testPoller(serve(t, h))
	p.cfg.BreakdownInterval = time.Hour
	p.poll(context.Background())
	p.poll(context.Background())
	if n := calls.Load(); n != 1 {
		t.Errorf("/duplicates fetched %d times, want 1", n)
	}
}

// brokenPath answers the path named last with a 500, and every other call normally.
type brokenPath struct {
	path atomic.Value
	next http.Handler
}

func (b *brokenPath) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == b.path.Load() {
		http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
		return
	}
	b.next.ServeHTTP(w, r)
}

// A poll that can't read the version or the key's role must count what the polls around it count: the other search
// dialect or the owner's assets alone would show as a jump in the library.
func TestPollKeepsWhatItKnowsOfTheServer(t *testing.T) {
	for path, name := range map[string]string{"/server/version": "server/version", "/users/me": "users/me"} {
		t.Run(name, func(t *testing.T) {
			b := &brokenPath{next: immichMux(true)}
			b.path.Store("")
			p, snap := testPoller(serve(t, b))
			p.cfg.BreakdownInterval = time.Hour
			p.poll(t.Context())
			before := snap.Load()
			b.path.Store(path)
			p.poll(t.Context())
			after := snap.Load()

			if after.health.scrapeSuccess != 0 || after.health.collectors[name].ok {
				t.Errorf("the failed %s must fail the poll", path)
			}
			if !maps.Equal(after.assets.byType, before.assets.byType) || after.assets.serverUsageBytes != before.assets.serverUsageBytes ||
				after.assets.visible != before.assets.visible || after.server.updateAvail != 1 {
				t.Errorf("assets changed: %+v, before %+v", after.assets, before.assets)
			}
			if len(after.jobs.queues) == 0 || len(after.users.assets) == 0 || !after.metadata.withCamera.ok || !after.ops.futoOK {
				t.Error("collectors that depend on the version or the role were dropped")
			}
		})
	}
}

// Until the exporter knows the version and the role it leaves some breakdowns out; they must not wait for the next refresh.
func TestBreakdownsJoinOnceTheServerIsKnown(t *testing.T) {
	for path, names := range map[string][]string{
		"/server/version": {"assets/metadata", "futo-backups"},
		"/users/me":       {"admin/users/statistics", "futo-backups"},
	} {
		b := &brokenPath{next: immichMux(true)}
		b.path.Store(path)
		p, snap := testPoller(serve(t, b))
		p.cfg.BreakdownInterval = time.Hour
		p.poll(t.Context())
		for _, name := range names {
			if _, ran := snap.Load().health.collectors[name]; ran {
				t.Errorf("%s ran before %s was answered", name, path)
			}
		}
		b.path.Store("")
		p.poll(t.Context())
		for _, name := range names {
			if !snap.Load().health.collectors[name].ok {
				t.Errorf("%s did not join on the poll after %s was answered", name, path)
			}
		}
	}
}

func TestCollectVersion(t *testing.T) {
	rc := mockVersion(4, 1, 0)
	rc["prerelease"] = 2
	for want, body := range map[string]map[string]any{"4.0.1": mockVersion(4, 0, 1), "4.1.0-rc.2": rc, "1.132.3": {"major": 1, "minor": 132, "patch": 3}} {
		p, _ := testPoller(serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, body) })))
		if err := p.collectVersion(t.Context(), newSnapshot()); err != nil || p.version != want {
			t.Errorf("version = %q, %v; want %q", p.version, err, want)
		}
	}
}

func TestAtLeast(t *testing.T) {
	for version, want := range map[string]bool{
		"4.0.0": true, "v4.0.1": true, "10.0.0": true, "4.0.0-rc.1": true, "3.99.9": false, "1.133.0": false, "": false, "nightly": false,
	} {
		if got := atLeast(version, 4, 0); got != want {
			t.Errorf("atLeast(%q, 4, 0) = %v, want %v", version, got, want)
		}
	}
}

// Immich 3.4 reports FUTO Backups as a switch and Immich 4 has it always on, without a flag to say so.
func TestBackupsFeature(t *testing.T) {
	cases := []struct {
		version  string
		features map[string]any // nil for a server without the route
		want     opt
	}{
		{"3.3.5", map[string]any{"trash": true}, opt{}},
		{"3.4.3", map[string]any{"backups": false}, set(0)},
		{"4.0.0", map[string]any{"trash": true}, set(1)},
		{"4.0.0", nil, set(1)},
		{"5.0.0", map[string]any{"backups": false}, set(0)},
	}
	for _, c := range cases {
		p, _ := testPoller(serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/config":
				writeJSON(w, map[string]any{})
			case c.features == nil:
				http.NotFound(w, r)
			default:
				writeJSON(w, c.features)
			}
		})))
		p.version = c.version
		s := newSnapshot()
		if err := p.collectFeatures(t.Context(), s); err != nil {
			t.Fatal(err)
		}
		v, ok := s.server.features["backups"]
		if (opt{v, ok}) != c.want {
			t.Errorf("Immich %s, features %v: backups = %v (present=%v), want %v", c.version, c.features, v, ok, c.want)
		}
	}
}

// The limit holds until the library shrinks or the setting changes, so a line per refresh would say nothing new.
func TestSkippedBreakdownIsLoggedOnce(t *testing.T) {
	var out bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(logger)
	p := &poller{cfg: Config{FanoutLimit: 2}}
	for _, n := range []int{3, 4, 2, 3} {
		if got := p.skipped("cameras/model", n); got != (n > 2) {
			t.Errorf("skipped(%d) = %v", n, got)
		}
	}
	if n := bytes.Count(out.Bytes(), []byte("breakdown left out")); n != 2 {
		t.Errorf("logged %d times, want once for each time it went over the limit:\n%s", n, out.String())
	}
}

// A camera breakdown short of one count is a failure to retry, not a success: the makes that answered stay meanwhile.
func TestCameraBreakdownShortOfACountIsRetried(t *testing.T) {
	var sony atomic.Int32
	mux := immichMux(true)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search/statistics" {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if bytes.Contains(raw, []byte(`"Sony"`)) && sony.Add(1) == 1 {
				http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
	p, snap := testPoller(serve(t, h))
	p.cfg.BreakdownInterval = time.Hour

	p.poll(context.Background())
	s := snap.Load()
	if st := s.health.collectors["cameras"]; st.ok || st.refused {
		t.Errorf("cameras with a lost count: %+v, want a failure that is not a refusal", st)
	}
	if _, counted := s.cameras.byMake["Sony"]; counted || s.cameras.byMake["Apple"] != 800 || s.cameras.byLens["24mm"] != 100 {
		t.Errorf("byMake=%v byLens=%v, want Apple and the lens kept and Sony absent", s.cameras.byMake, s.cameras.byLens)
	}
	p.poll(context.Background())
	s = snap.Load()
	if !s.health.collectors["cameras"].ok || s.cameras.byMake["Sony"] != 200 {
		t.Errorf("cameras not recovered by the retry: %+v, byMake=%v", s.health.collectors["cameras"], s.cameras.byMake)
	}
}

// A key that may not search is refused every count, which is no blip to retry.
func TestCameraBreakdownRefusedIsNotRetried(t *testing.T) {
	var suggestions atomic.Int32
	mux := immichMux(true)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search/suggestions" && r.URL.Query().Get("type") == "camera-make" {
			suggestions.Add(1)
		}
		mux.ServeHTTP(w, r)
	})
	p, snap := testPoller(serve(t, refuse(h, http.StatusForbidden, "/search/statistics")))
	p.cfg.BreakdownInterval = time.Hour
	p.poll(context.Background())
	p.poll(context.Background())
	if st := snap.Load().health.collectors["cameras"]; st.ok || !st.refused {
		t.Errorf("cameras refused every count: %+v, want a refusal", st)
	}
	if n := suggestions.Load(); n != 1 {
		t.Errorf("camera makes listed %d times in two polls, want 1", n)
	}
}

// Without the people list there is nobody to count assets for, which is a failure to retry, not an empty success.
func TestPersonStatsNeedThePeopleList(t *testing.T) {
	var calls atomic.Int32
	p, snap := testPoller(serve(t, failing(immichMux(true), "/people", 1, &calls)))
	p.cfg.BreakdownInterval = time.Hour
	p.poll(context.Background())
	if st := snap.Load().health.collectors["people/statistics"]; st.ok {
		t.Error("people/statistics succeeded without a people list")
	}
	p.poll(context.Background())
	if s := snap.Load(); len(s.people.assets) != 3 || !s.health.collectors["people/statistics"].ok {
		t.Errorf("people/statistics not recovered: %d people, %+v", len(s.people.assets), s.health.collectors["people/statistics"])
	}
}

// Whole-library listings are slow-tier: within one breakdown interval a second
// poll must not fetch them again, yet still report their values.
func TestSlowTierCarriesForward(t *testing.T) {
	calls := map[string]*atomic.Int32{"/map/markers": {}, "/duplicates": {}, "/stacks": {}}
	mux := immichMux(true)
	counted := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, ok := calls[r.URL.Path]; ok {
			c.Add(1)
		}
		mux.ServeHTTP(w, r)
	})
	p, snap := testPoller(serve(t, counted))
	p.cfg.BreakdownInterval = time.Hour
	p.poll(context.Background())
	p.poll(context.Background())
	for path, c := range calls {
		if n := c.Load(); n != 1 {
			t.Errorf("%s fetched %d times in two polls, want 1", path, n)
		}
	}
	s := snap.Load()
	if s.geo.geotagged.v != 4 || !s.content.duplicatesOK || s.content.stacks != 1 {
		t.Errorf("slow-tier values not carried forward: geotagged=%v duplicatesOK=%v stacks=%v",
			s.geo.geotagged.v, s.content.duplicatesOK, s.content.stacks)
	}
	if _, ok := s.health.collectors["geo"]; !ok {
		t.Error("slow-tier collector stats not carried forward")
	}
}

// Before Immich 3.2 the server strips StatisticsSearchDto.filter and would
// count every asset, so no filter body may be sent to it.
func TestSearchFilterNeedsImmich32(t *testing.T) {
	for v, want := range map[string]bool{
		"v3.2.0": true, "v3.3.5": true, "v4.0.0": true, "v3.2.0-rc.1": true,
		"v3.1.9": false, "v2.5.6": false, "": false, "nightly": false,
	} {
		if got := searchFilter(v); got != want {
			t.Errorf("searchFilter(%q) = %v, want %v", v, got, want)
		}
	}
	mux := immichMux(true)
	var filtered atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/server/version" {
			writeJSON(w, mockVersion(3, 1, 0))
			return
		}
		if r.URL.Path == "/search/statistics" {
			var body map[string]any
			_ = json.UnmarshalRead(r.Body, &body)
			if _, ok := body["filter"]; ok {
				filtered.Add(1)
			}
			writeJSON(w, map[string]any{"total": searchStatsTotal(body)})
			return
		}
		mux.ServeHTTP(w, r)
	})
	p, snap := testPoller(serve(t, h))
	p.poll(context.Background())
	if n := filtered.Load(); n != 0 {
		t.Errorf("%d filter queries sent to a v3.1 server", n)
	}
	s := snap.Load()
	if s.metadata.withPeople.ok {
		t.Error("metadata counts must stay absent before Immich 3.2")
	}
	a := s.assets
	if a.visible.v != 1050 || a.favorite.v != 12 || a.notInAlbum.v != 400 || a.byRating["unrated"] != 990 || s.cameras.byMake["Apple"] != 800 {
		t.Errorf("flat-field counts = visible %v, favorite %v, notInAlbum %v, unrated %v, Apple %v",
			a.visible.v, a.favorite.v, a.notInAlbum.v, a.byRating["unrated"], s.cameras.byMake["Apple"])
	}
}

// From Immich 3.2 every count goes through StatisticsSearchDto.filter: the flat fields, now deprecated, count the
// hidden video half of each live photo as an asset.
func TestCountsUseSearchFilterFromImmich32(t *testing.T) {
	mux := immichMux(true)
	var flat atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search/statistics" {
			mux.ServeHTTP(w, r)
			return
		}
		var body map[string]any
		_ = json.UnmarshalRead(r.Body, &body)
		if _, ok := body["filter"]; !ok {
			flat.Add(1)
		}
		writeJSON(w, map[string]any{"total": searchStatsTotal(body)})
	})
	p, snap := testPoller(serve(t, h))
	p.poll(context.Background())
	if n := flat.Load(); n != 0 {
		t.Errorf("%d flat-field queries sent to a v4 server", n)
	}
	s := snap.Load()
	for name, v := range map[string]float64{
		"visible": s.assets.visible.v, "favorite": s.assets.favorite.v, "encoded": s.assets.encoded.v,
		"rating 3": s.assets.byRating["3"], "unrated": s.assets.byRating["unrated"],
		"Apple": s.cameras.byMake["Apple"], "24mm": s.cameras.byLens["24mm"],
	} {
		if v < 0 {
			t.Errorf("%s was counted beyond the visible assets", name)
		}
	}
}

// The markers are aggregated while they stream in, so a listing cut short must leave no part of itself behind.
func TestCollectGeoKeepsNothingOfACutListing(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /search/suggestions", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, []string{"x"}) })
	mux.HandleFunc("GET /map/markers", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"country":"China","city":"Shanghai","lat":31,"lon":121},{"country":"Ja`))
	})
	p, _ := testPoller(serve(t, mux))
	s := newSnapshot()
	if err := p.collectGeo(context.Background(), s); err == nil {
		t.Fatal("a listing cut short must fail the collector")
	}
	if s.geo.geotagged.ok || len(s.geo.byCountry) != 0 || len(s.geo.byCity) != 0 || len(s.geo.countryCentroids) != 0 {
		t.Errorf("partial listing kept: %+v", s.geo)
	}
}

func TestFoldCities(t *testing.T) {
	g := &geoSnap{
		byCity: map[cityKey]float64{
			{"Tokyo", "Japan"}: 50, {"Osaka", "Japan"}: 30, {"Kyoto", "Japan"}: 30, {"Nara", "Japan"}: 5, {"unknown", "Japan"}: 2,
		},
		cityCentroids: map[cityKey]latlon{{"Tokyo", "Japan"}: {"35.68", "139.69"}, {"Nara", "Japan"}: {"34.69", "135.80"}},
	}
	foldCities(g, 3)
	want := map[cityKey]float64{{"Tokyo", "Japan"}: 50, {"Kyoto", "Japan"}: 30, {"Osaka", "Japan"}: 30, {city: "other"}: 7}
	if !maps.Equal(g.byCity, want) {
		t.Errorf("byCity = %v, want %v", g.byCity, want)
	}
	if _, ok := g.cityCentroids[cityKey{"Nara", "Japan"}]; ok {
		t.Error("a folded city must drop its centroid")
	}
	foldCities(g, 0)
	if len(g.byCity) != 4 {
		t.Error("a limit of 0 must keep every city")
	}
}

func TestBackupTime(t *testing.T) {
	cases := []struct {
		name, zone string
		want       time.Time
		ok         bool
	}{
		{"immich-db-backup-20261022T020000-v3.3.3-pg18.6.sql.gz", "UTC", time.Date(2026, 10, 22, 2, 0, 0, 0, time.UTC), true},
		{"immich-db-backup-20261022T020000-v3.3.3-pg18.6.sql.gz", "America/New_York", time.Date(2026, 10, 22, 6, 0, 0, 0, time.UTC), true},
		{"uploaded-immich-db-backup-20250101T000000-v2.5.0-pg17.sql.gz", "nowhere/unknown", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), true},
		{"my-dump.sql", "UTC", time.Time{}, false},
	}
	for _, c := range cases {
		got, ok := backupTime(c.name, c.zone)
		if ok != c.ok || !got.Equal(c.want) {
			t.Errorf("backupTime(%q, %q) = %v, %v; want %v, %v", c.name, c.zone, got, ok, c.want, c.ok)
		}
	}
}

// Once a server drops the deprecated /server/features and /server/config, the
// same flags and settings come from /config (Immich 3.2+).
func TestFeaturesAndConfigFallBackToUserConfig(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /config", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"machineLearning": map[string]any{
				"enabled": true, "clip": map[string]any{"enabled": true}, "ocr": map[string]any{"enabled": false},
				"duplicateDetection": map[string]any{"enabled": true},
				"facialRecognition":  map[string]any{"enabled": true, "minFaces": 4},
			},
			"map": map[string]any{"enabled": true}, "reverseGeocoding": map[string]any{"enabled": true},
			"oauth": map[string]any{"enabled": false, "autoLaunch": false}, "passwordLogin": map[string]any{"enabled": true},
			"ffmpeg": map[string]any{"realtime": map[string]any{"enabled": false}},
			"trash":  map[string]any{"enabled": true, "days": 30}, "user": map[string]any{"deleteDelay": 7},
		})
	})
	p, _ := testPoller(serve(t, mux)) // /server/features and /server/config 404
	s := newSnapshot()
	if err := p.collectFeatures(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if err := p.collectConfig(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	f := s.server.features
	if f["smart_search"] != 1 || f["ocr"] != 0 || f["facial_recognition"] != 1 || f["password_login"] != 1 || f["oauth"] != 0 {
		t.Errorf("features = %v", f)
	}
	if _, ok := f["email"]; ok {
		t.Error("email has no /config counterpart and must stay absent")
	}
	if s.server.trashDays.v != 30 || s.server.userDeleteDelayDays.v != 7 || s.server.minFaces.v != 4 {
		t.Errorf("config = trash %v, delete delay %v, min faces %v", s.server.trashDays, s.server.userDeleteDelayDays, s.server.minFaces)
	}
	if s.server.initialized.ok || s.server.onboarded.ok {
		t.Error("initialized/onboarded have no /config counterpart and must stay absent")
	}
}

// assetStatesSrv serves just the endpoints collectAssetStates needs, optionally
// 403ing one visibility filter like a key without the matching permission.
func assetStatesSrv(t *testing.T, forbiddenVisibility string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /search/statistics", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.UnmarshalRead(r.Body, &body)
		if forbiddenVisibility != "" && body["visibility"] == forbiddenVisibility {
			http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
			return
		}
		writeJSON(w, map[string]any{"total": searchStatsTotal(body)})
	})
	mux.HandleFunc("GET /assets/statistics", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"total": 3})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestCollectAssetStates(t *testing.T) {
	t.Run("all filters allowed", func(t *testing.T) {
		p, _ := testPoller(assetStatesSrv(t, ""))
		s := newSnapshot()
		if err := p.collectAssetStates(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		if !s.assets.archived.ok || s.assets.archived.v != 5 {
			t.Errorf("archived = %v (present=%v)", s.assets.archived.v, s.assets.archived.ok)
		}
		if !s.assets.motion.ok || s.assets.motion.v != 30 {
			t.Errorf("motion = %v (present=%v)", s.assets.motion.v, s.assets.motion.ok)
		}
	})

	t.Run("flat total loses the hidden assets", func(t *testing.T) {
		p, _ := testPoller(assetStatesSrv(t, ""))
		s := newSnapshot()
		if err := p.collectAssetStates(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		if s.assets.visible.v != 1050 {
			t.Errorf("visible = %v, want 1050", s.assets.visible.v)
		}
		p, _ = testPoller(assetStatesSrv(t, "hidden"))
		s = newSnapshot()
		if err := p.collectAssetStates(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		if s.assets.visible.ok {
			t.Errorf("visible = %v without the hidden count, want absent", s.assets.visible.v)
		}
	})

	t.Run("search filter", func(t *testing.T) {
		p, _ := testPoller(assetStatesSrv(t, ""))
		p.filter = true
		s := newSnapshot()
		if err := p.collectAssetStates(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		a := s.assets
		got := []float64{a.visible.v, a.favorite.v, a.archived.v, a.hidden.v, a.offline.v, a.motion.v, a.notInAlbum.v, a.encoded.v}
		if want := []float64{1050, 12, 5, 1, 2, 30, 400, 40}; !slices.Equal(got, want) {
			t.Errorf("states = %v, want %v", got, want)
		}
	})

	t.Run("every filter refused fails", func(t *testing.T) {
		srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"message":"Missing required permission"}`, http.StatusForbidden)
		}))
		p, _ := testPoller(srv)
		if err := p.collectAssetStates(context.Background(), newSnapshot()); !immich.StatusIs(err, http.StatusForbidden) {
			t.Errorf("err = %v, want the 403 rather than an empty success", err)
		}
	})

	t.Run("forbidden filter skips only its state", func(t *testing.T) {
		p, _ := testPoller(assetStatesSrv(t, "archive"))
		s := newSnapshot()
		if err := p.collectAssetStates(context.Background(), s); err != nil {
			t.Fatalf("a 403 on one filter must not fail the collector: %v", err)
		}
		if s.assets.archived.ok {
			t.Error("archived should be absent when its filter is forbidden")
		}
		// Every state after archived in the loop must still populate.
		if s.assets.hidden.v != 1 || s.assets.motion.v != 30 || s.assets.notInAlbum.v != 400 || s.assets.encoded.v != 40 || !s.assets.trashed.ok {
			t.Errorf("states after archived dropped: hidden=%v motion=%v notInAlbum=%v encoded=%v trashed(present)=%v",
				s.assets.hidden.v, s.assets.motion.v, s.assets.notInAlbum.v, s.assets.encoded.v, s.assets.trashed.ok)
		}
	})
}

// One user's statistics failing must fail the collector: a locked total over the other users would pass for all.
func TestCollectUserAssetsIsAllOrNothing(t *testing.T) {
	mux := immichMux(true)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/admin/users/u2/statistics" && r.URL.RawQuery == "visibility=locked" {
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		mux.ServeHTTP(w, r)
	})
	p, _ := testPoller(serve(t, h))
	s := newSnapshot()
	if err := p.collectUserAssets(context.Background(), s); err == nil {
		t.Fatal("want the failed call's error")
	}
	if s.assets.locked.ok || len(s.users.assets) != 0 {
		t.Errorf("partial result kept: locked=%v, %+v", s.assets.locked, s.users.assets)
	}

	p, _ = testPoller(serve(t, immichMux(true)))
	p.cfg.FanoutLimit = 1
	s = newSnapshot()
	if err := p.collectUserAssets(context.Background(), s); err != nil || len(s.users.assets) != 0 || s.assets.locked.ok {
		t.Errorf("more users than the fan-out limit: err=%v, %+v; want them skipped", err, s.users.assets)
	}
}

func TestCollectSharedLinksNone(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /shared-links", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	p, _ := testPoller(srv)
	s := newSnapshot()
	if err := p.collectSharedLinks(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if want := map[string]float64{"ALBUM": 0, "INDIVIDUAL": 0}; !maps.Equal(s.albums.sharedLinks.byType, want) {
		t.Errorf("byType = %v, want %v", s.albums.sharedLinks.byType, want)
	}
}

// A key with library.read but not library.statistics must leave that library's
// sample absent (never a false zero) while the library count is still reported.
func TestCollectLibrariesStatisticsForbidden(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /libraries", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{"id": "l1", "name": "A"}, {"id": "l2", "name": "B"}})
	})
	mux.HandleFunc("GET /libraries/l1/statistics", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	})
	mux.HandleFunc("GET /libraries/l2/statistics", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"total": 42})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	p, _ := testPoller(srv)
	s := newSnapshot()
	if err := p.collectLibraries(context.Background(), s); err != nil {
		t.Fatalf("a 403 on one library's statistics must not fail the collector: %v", err)
	}
	if !s.content.libraries.ok || s.content.libraries.v != 2 {
		t.Errorf("libraries = %v (present=%v), want 2", s.content.libraries.v, s.content.libraries.ok)
	}
	if len(s.content.perLibrary) != 1 || s.content.perLibrary[0].id != "l2" || s.content.perLibrary[0].value != 42 {
		t.Errorf("perLibrary = %+v, want only l2=42", s.content.perLibrary)
	}
}

// collectJobs must fall back to the deprecated /jobs map when /queues is absent
// (older servers 404) or the key lacks queue.read (403).
func TestCollectJobsFallback(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /queues", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "no queues here", status)
		})
		mux.HandleFunc("GET /jobs", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, map[string]any{
				"smartSearch": map[string]any{
					"jobCounts":   map[string]any{"active": 1, "waiting": 7, "failed": 0, "delayed": 0, "completed": 5, "paused": 0},
					"queueStatus": map[string]any{"isPaused": true},
				},
			})
		})
		srv := httptest.NewServer(mux)
		p, _ := testPoller(srv)
		s := newSnapshot()
		if err := p.collectJobs(context.Background(), s); err != nil {
			t.Fatalf("/queues %d should fall back to /jobs: %v", status, err)
		}
		var waiting float64
		var found bool
		for _, jq := range s.jobs.queues {
			if jq.queue == "smartSearch" && jq.state == "waiting" {
				waiting, found = jq.count, true
			}
		}
		if !found || waiting != 7 {
			t.Errorf("status %d: legacy smartSearch waiting = %v (found=%v), want 7", status, waiting, found)
		}
		if v, ok := s.jobs.paused["smartSearch"]; !ok || v != 1 {
			t.Errorf("status %d: legacy paused = %v (present=%v), want 1", status, v, ok)
		}
		srv.Close()
	}
}
