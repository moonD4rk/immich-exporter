package main

import (
	"bytes"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/moond4rk/immich-exporter/internal/config"
)

// isolateEnv clears every variable the flags read, so the developer's own environment cannot decide a test.
func isolateEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"IMMICH_CONFIG_FILE", "IMMICH_BASE_URL", "IMMICH_HOST", "IMMICH_PORT", "IMMICH_API_TOKEN_FILE",
		"IMMICH_INSECURE_SKIP_VERIFY",
		"SCRAPE_INTERVAL", "BREAKDOWN_INTERVAL", "REQUEST_TIMEOUT",
		"COLLECT_CAMERA", "COLLECT_GEO", "COLLECT_RATINGS", "COLLECT_PEOPLE", "COLLECT_HEAVY",
		"TOPN", "FANOUT_LIMIT", "FANOUT_CONCURRENCY", "GEO_CITY_LIMIT",
		"EXPORTER_PORT", "SCRAPE_INTERVAL_SECONDS", "BREAKDOWN_INTERVAL_SECONDS", "REQUEST_TIMEOUT_SECONDS",
	} {
		t.Setenv(name, "")
	}
}

// parseFlags resolves the settings the way main does: defaults, then the YAML document, the environment and args.
func parseFlags(t *testing.T, yamlDoc string, args ...string) *appFlags {
	t.Helper()
	cfg := config.Default()
	if yamlDoc != "" {
		path := filepath.Join(t.TempDir(), "config.yml")
		if err := os.WriteFile(path, []byte(yamlDoc), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := cfg.LoadYAML(path); err != nil {
			t.Fatal(err)
		}
	}
	app := kingpin.New("immich-exporter", "")
	flags := registerFlags(app, &cfg)
	if _, err := app.Parse(args); err != nil {
		t.Fatal(err)
	}
	return flags
}

func TestSettingPrecedence(t *testing.T) {
	const doc = "immich:\n  host: from-yaml\nscrape:\n  interval: 5m\nlimits:\n  topn: 10\n"
	env := map[string]string{"IMMICH_HOST": "from-env", "SCRAPE_INTERVAL": "3m", "TOPN": "7"}
	cases := []struct {
		name     string
		yaml     string
		env      map[string]string
		args     []string
		host     string
		interval time.Duration
		topN     int
	}{
		{name: "built-in defaults", host: "localhost", interval: 2 * time.Minute, topN: 25},
		{name: "YAML over defaults", yaml: doc, host: "from-yaml", interval: 5 * time.Minute, topN: 10},
		{name: "environment over YAML", yaml: doc, env: env, host: "from-env", interval: 3 * time.Minute, topN: 7},
		{
			name: "flags over the environment", yaml: doc, env: env,
			args: []string{"--immich.host=from-flag", "--scrape-interval=1m", "--topn=3"},
			host: "from-flag", interval: time.Minute, topN: 3,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			isolateEnv(t)
			for name, v := range c.env {
				t.Setenv(name, v)
			}
			f := parseFlags(t, c.yaml, c.args...)
			if *f.host != c.host || *f.interval != c.interval || *f.topN != c.topN {
				t.Errorf("host=%q interval=%s topn=%d; want %q, %s, %d", *f.host, *f.interval, *f.topN, c.host, c.interval, c.topN)
			}
		})
	}
}

// The legacy names still work: a port, and intervals as whole seconds.
func TestLegacyEnvironment(t *testing.T) {
	isolateEnv(t)
	t.Setenv("EXPORTER_PORT", "9123")
	t.Setenv("SCRAPE_INTERVAL_SECONDS", "30")
	t.Setenv("BREAKDOWN_INTERVAL_SECONDS", "600")
	t.Setenv("REQUEST_TIMEOUT_SECONDS", "5")
	f := parseFlags(t, "scrape:\n  interval: 5m\n")
	if got := *f.web.WebListenAddresses; !slices.Equal(got, []string{":9123"}) {
		t.Errorf("listen addresses = %v, want [:9123]", got)
	}
	if *f.interval != 30*time.Second || *f.breakdownInterval != 10*time.Minute || *f.requestTimeout != 5*time.Second {
		t.Errorf("interval=%s breakdown=%s timeout=%s; want 30s, 10m0s, 5s", *f.interval, *f.breakdownInterval, *f.requestTimeout)
	}

	t.Setenv("SCRAPE_INTERVAL", "45s")
	if f = parseFlags(t, ""); *f.interval != 45*time.Second {
		t.Errorf("interval = %s, want the current name's 45s over the legacy one", *f.interval)
	}
	if f = parseFlags(t, "", "--web.listen-address=:9200"); !slices.Equal(*f.web.WebListenAddresses, []string{":9200"}) {
		t.Errorf("listen addresses = %v, want the flag's [:9200] over EXPORTER_PORT", *f.web.WebListenAddresses)
	}
}

func TestDurDefault(t *testing.T) {
	merged := config.Default().Scrape.Interval
	for legacy, want := range map[string]string{"": "2m0s", "90": "1m30s", "0": "2m0s", "-5": "2m0s", "soon": "2m0s", "1.5": "2m0s"} {
		t.Setenv("SCRAPE_INTERVAL_SECONDS", legacy)
		if got := durDefault("SCRAPE_INTERVAL_SECONDS", merged); got != want {
			t.Errorf("SCRAPE_INTERVAL_SECONDS=%q: default %s, want %s", legacy, got, want)
		}
	}
}

func TestConfigFilePath(t *testing.T) {
	saved := os.Args
	t.Cleanup(func() { os.Args = saved })
	cases := []struct {
		name      string
		args      []string
		env, want string
	}{
		{name: "separate value", args: []string{"--config.file", "a.yml"}, want: "a.yml"},
		{name: "joined value", args: []string{"--log.level=debug", "--config.file=b.yml"}, want: "b.yml"},
		{name: "flag over the environment", args: []string{"--config.file=b.yml"}, env: "env.yml", want: "b.yml"},
		{name: "environment", env: "env.yml", want: "env.yml"},
		{name: "flag without a value", args: []string{"--config.file"}},
		{name: "neither"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("IMMICH_CONFIG_FILE", c.env)
			os.Args = append([]string{"immich-exporter"}, c.args...)
			if got := configFilePath(); got != c.want {
				t.Errorf("configFilePath() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestExporterConfig(t *testing.T) {
	isolateEnv(t)
	f := parseFlags(t, "", "--collect.people", "--no-collect.geo", "--topn=5", "--fanout.limit=50",
		"--fanout.concurrency=3", "--geo.city-limit=0", "--breakdown-interval=30m")
	cfg := exporterConfig(f)
	if !cfg.CollectPeople || cfg.CollectGeo || !cfg.CollectCamera || !cfg.CollectRatings || !cfg.CollectHeavy {
		t.Errorf("collect toggles: %+v", cfg)
	}
	if cfg.TopN != 5 || cfg.FanoutLimit != 50 || cfg.FanoutConcurrency != 3 || cfg.CityLimit != 0 {
		t.Errorf("limits: %+v", cfg)
	}
	if cfg.Interval != 2*time.Minute || cfg.BreakdownInterval != 30*time.Minute {
		t.Errorf("intervals: %s, %s", cfg.Interval, cfg.BreakdownInterval)
	}
}

func TestBuildMux(t *testing.T) {
	reg := prometheus.NewRegistry()
	reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "probe", Help: "A probe."}, func() float64 { return 1 }))
	logger := slog.New(slog.DiscardHandler)
	get := func(mux *http.ServeMux, path string) (int, string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody))
		return rec.Code, rec.Body.String()
	}

	mux := buildMux(reg, "/metrics", logger)
	for path, want := range map[string]string{"/metrics": "probe 1", "/healthz": "ok", "/": "Immich Exporter"} {
		if code, body := get(mux, path); code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("GET %s = %d, want 200 with %q in the body", path, code, want)
		}
	}
	if _, body := get(mux, "/"); strings.Contains(body, "debug/pprof") {
		t.Error("the landing page links to pprof, which answers 404")
	}

	// With the metrics at the root there is no room for the landing page.
	if code, body := get(buildMux(reg, "/", logger), "/"); code != http.StatusOK || !strings.Contains(body, "probe 1") {
		t.Errorf("GET / = %d, want the metrics", code)
	}
}

// A series emitted twice costs that series and an error count, not the whole scrape.
func TestMetricsSurviveADuplicateSeries(t *testing.T) {
	desc := prometheus.NewDesc("twice", "Emitted twice.", nil, nil)
	reg := prometheus.NewRegistry()
	reg.MustRegister(prometheus.CollectorFunc(func(ch chan<- prometheus.Metric) {
		ch <- prometheus.MustNewConstMetric(prometheus.NewDesc("once", "Emitted once.", nil, nil), prometheus.GaugeValue, 1)
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, 1)
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, 1)
	}))
	var logged bytes.Buffer
	mux := buildMux(reg, "/metrics", slog.New(slog.NewTextHandler(&logged, nil)))
	var body string
	for range 2 {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", http.NoBody))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /metrics = %d, want 200", rec.Code)
		}
		body = rec.Body.String()
	}
	for _, want := range []string{"once 1", `promhttp_metric_handler_errors_total{cause="gathering"} 1`} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics lacks %q", want)
		}
	}
	if !strings.Contains(logged.String(), "twice") {
		t.Errorf("the duplicate was not logged: %s", logged.String())
	}
}

func TestAPIURL(t *testing.T) {
	const login = "me:secret@"
	cases := []struct {
		name, base, host, port string
		want                   string // empty when it must be refused
	}{
		{name: "host and port", host: "immich-server", port: "2283", want: "http://immich-server:2283/api"},
		{name: "IPv6 host", host: "fd00::5", port: "2283", want: "http://[fd00::5]:2283/api"},
		{name: "IPv6 host in brackets", host: "[fd00::5]", port: "2283", want: "http://[fd00::5]:2283/api"},
		{name: "base URL first", base: "https://photos.test/api", host: "immich-server", port: "2283", want: "https://photos.test/api"},
		{name: "credentials for a proxy", base: "https://" + login + "photos.test/api", want: "https://" + login + "photos.test/api"},
		{name: "no scheme", base: "photos.test/api"},
		{name: "host and port as the base URL", base: "photos.test:2283/api"},
		{name: "another scheme", base: "ftp://" + login + "photos.test/api"},
		{name: "no host", base: "http:///api"},
		{name: "a port without a host", base: "http://:2283/api"},
		{name: "not a URL", base: "http://" + login + "photos test/api"},
		{name: "a word for a port", host: "immich-server", port: "http"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u, err := apiURL(c.base, c.host, c.port)
			if c.want == "" {
				if err == nil {
					t.Fatalf("accepted as %s", u)
				}
				if strings.Contains(err.Error(), "secret") {
					t.Errorf("the error shows the password: %v", err)
				}
				return
			}
			if err != nil || u.String() != c.want {
				t.Errorf("apiURL = %v, %v; want %s", u, err, c.want)
			}
		})
	}
}

func TestTransportKeepsAConnectionPerFanoutRequest(t *testing.T) {
	tr, ok := transport(8, false).(*http.Transport)
	if !ok || tr.MaxIdleConnsPerHost != 8 {
		t.Fatalf("transport(8, false) = %#v, want an *http.Transport with 8 idle connections per host", tr)
	}
	if def, ok := http.DefaultTransport.(*http.Transport); ok && def.MaxIdleConnsPerHost == 8 {
		t.Error("transport changed http.DefaultTransport")
	}
}

func TestUnknownCertificateIsRefusedUnlessAskedFor(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	cases := []struct {
		name, yaml, env string
		args            []string
		accepted        bool
	}{
		{name: "by default"},
		{name: "YAML", yaml: "immich:\n  insecure_skip_verify: true\n", accepted: true},
		{name: "environment", env: "true", accepted: true},
		{name: "flag", args: []string{"--immich.insecure-skip-verify"}, accepted: true},
		{name: "flag over the environment", env: "true", args: []string{"--no-immich.insecure-skip-verify"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			isolateEnv(t)
			t.Setenv("IMMICH_INSECURE_SKIP_VERIFY", c.env)
			client := &http.Client{Transport: transport(1, *parseFlags(t, c.yaml, c.args...).skipVerify)}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
			if (err == nil) != c.accepted {
				t.Errorf("err = %v, want accepted=%v", err, c.accepted)
			}
		})
	}
}

func TestResolveToken(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "token")
	if err := os.WriteFile(file, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, env, file, inline, want string
		wantErr                       bool
	}{
		{name: "env wins", env: "from-env", file: file, inline: "inline", want: "from-env"},
		{name: "file beats inline", file: file, inline: "inline", want: "from-file"},
		{name: "inline last", inline: "inline", want: "inline"},
		{name: "missing file", file: filepath.Join(dir, "absent"), wantErr: true},
		{name: "empty file", file: empty, inline: "inline", wantErr: true},
		{name: "nothing", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("IMMICH_API_TOKEN", c.env)
			got, err := resolveToken(c.file, c.inline)
			if (err != nil) != c.wantErr || got != c.want {
				t.Errorf("resolveToken = %q, %v; want %q, error=%v", got, err, c.want, c.wantErr)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	valid := func() *appFlags {
		interval, breakdown, timeout := 2*time.Minute, 15*time.Minute, 20*time.Second
		topN, fanout, cities := 25, 200, 200
		return &appFlags{
			interval: &interval, breakdownInterval: &breakdown, requestTimeout: &timeout,
			topN: &topN, fanoutLimit: &fanout, cityLimit: &cities,
		}
	}
	if err := validate(valid()); err != nil {
		t.Fatalf("defaults rejected: %v", err)
	}
	for name, breakIt := range map[string]func(*appFlags){
		"zero interval":     func(f *appFlags) { *f.interval = 0 },
		"tiny breakdown":    func(f *appFlags) { *f.breakdownInterval = time.Second },
		"no timeout":        func(f *appFlags) { *f.requestTimeout = 0 },
		"negative topn":     func(f *appFlags) { *f.topN = -1 },
		"negative city cap": func(f *appFlags) { *f.cityLimit = -5 },
		"negative fanout":   func(f *appFlags) { *f.fanoutLimit = -1 },
	} {
		f := valid()
		breakIt(f)
		if err := validate(f); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
