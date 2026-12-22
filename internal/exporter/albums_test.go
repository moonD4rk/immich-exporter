package exporter

import (
	"context"
	"net/http"
	"testing"
)

// Before Immich 4 an album doesn't say whether it is pinned, and a zero would claim that none is.
func TestPinnedAlbums(t *testing.T) {
	for name, tc := range map[string]struct {
		version string
		albums  []map[string]any
		want    opt
	}{
		"one of two":                {"4.0.0", []map[string]any{{"id": "a1", "isPinned": true}, {"id": "a2", "isPinned": false}}, set(1)},
		"none":                      {"4.0.0", []map[string]any{{"id": "a1", "isPinned": false}}, set(0)},
		"no albums":                 {"4.0.0", []map[string]any{}, set(0)},
		"before Immich 4":           {"3.4.2", []map[string]any{{"id": "a1"}, {"id": "a2"}}, opt{}},
		"no albums before Immich 4": {"3.4.2", []map[string]any{}, opt{}},
	} {
		t.Run(name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /albums", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, tc.albums) })
			p, _ := testPoller(serve(t, mux))
			p.version = tc.version
			s := newSnapshot()
			if err := p.collectAlbums(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			if s.albums.pinned != tc.want {
				t.Errorf("pinned = %+v, want %+v", s.albums.pinned, tc.want)
			}
		})
	}
}
