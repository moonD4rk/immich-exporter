package exporter

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestCollectFutoBackups(t *testing.T) {
	p, _ := testPoller(immichMock(t, true))
	s := newSnapshot()
	if err := p.collectFutoBackups(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	ended := float64(time.Date(2026, 10, 22, 3, 18, 0, 0, time.UTC).Unix())
	want := []futoBackup{
		{id: "r1", name: "Offsite", status: "complete", lastUnix: set(ended), seconds: set(120.5), storedSize: set(5000)},
		{id: "r2", name: "Basement", status: futoNever},
	}
	if !s.ops.futoOK || !slices.Equal(s.ops.futoBackups, want) {
		t.Errorf("backups = %+v, want %+v without the restored-only and the other server's", s.ops.futoBackups, want)
	}
}

func TestEmitFutoBackups(t *testing.T) {
	render := func(o opsSnap) string {
		s := newSnapshot()
		s.ops = o
		reg := prometheus.NewRegistry()
		reg.MustRegister(prometheus.CollectorFunc(func(ch chan<- prometheus.Metric) { emitOps(ch, s) }))
		return renderText(t, reg)
	}
	if out := render(opsSnap{}); strings.Contains(out, "immich_futo_backup") {
		t.Error("an unknown state must stay absent")
	}
	if out := render(opsSnap{futoOK: true}); !strings.Contains(out, "immich_futo_backups 0") {
		t.Error("no backup set up must read 0")
	}
	out := render(opsSnap{futoOK: true, futoBackups: []futoBackup{{id: "r1", name: "Offsite", status: "skipped"}}})
	for _, line := range []string{
		`immich_futo_backup_last_status{backup="Offsite",backup_id="r1",status="skipped"} 1`,
		`immich_futo_backup_last_status{backup="Offsite",backup_id="r1",status="complete"} 0`,
	} {
		if !strings.Contains(out, line) {
			t.Errorf("a status Immich adds later: missing %s", line)
		}
	}
}

// Immich 3.4 has the API behind a beta switch, and earlier versions lack it.
func TestFutoBackupsNeedImmich4AndAnAdmin(t *testing.T) {
	const path = "/futo-backups/repository"
	cases := []struct {
		name    string
		admin   bool
		version map[string]any
		want    bool
	}{
		{"Immich 4", true, mockVersion(4, 0, 0), true},
		{"Immich 3.4", true, mockVersion(3, 4, 3), false},
		{"a user's key", false, mockVersion(4, 0, 0), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mux := immichMux(c.admin)
			var asked bool
			p, snap := testPoller(serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/server/version":
					writeJSON(w, c.version)
				case path:
					asked = true
					mux.ServeHTTP(w, r)
				default:
					mux.ServeHTTP(w, r)
				}
			})))
			p.poll(t.Context())
			if _, ran := snap.Load().health.collectors["futo-backups"]; asked != c.want || ran != c.want {
				t.Errorf("asked = %v, reported = %v; want %v", asked, ran, c.want)
			}
		})
	}
}
