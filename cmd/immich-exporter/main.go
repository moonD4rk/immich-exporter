// Command immich-exporter exposes Immich photo-library content metrics to
// Prometheus: assets (by type/year/rating/state), cameras & EXIF, geographic
// distribution by country, people & faces, per-user storage & quota, albums &
// sharing, tags/memories/duplicates/stacks/libraries, job-queue depths, and
// server version/storage/health.
//
// It complements Immich's built-in OpenTelemetry (which covers performance
// only). All data is read from the public Immich REST API via the x-api-key
// header; the database is never touched. A background poller stores an atomic
// snapshot and a custom collector emits it fresh on every scrape.
//
// Configuration is layered: built-in defaults < an optional YAML file
// (--config.file) < environment variables < command-line flags.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	// Immich stamps backup file names in its own time zone, which the host may have no zoneinfo for.
	_ "time/tzdata"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/common/model"
	"github.com/prometheus/common/promslog"
	promslogflag "github.com/prometheus/common/promslog/flag"
	"github.com/prometheus/exporter-toolkit/web"
	webflag "github.com/prometheus/exporter-toolkit/web/kingpinflag"

	"github.com/moond4rk/immich-exporter/internal/config"
	"github.com/moond4rk/immich-exporter/internal/exporter"
	"github.com/moond4rk/immich-exporter/internal/immich"
)

var version = "dev" // overridden at build time via -ldflags "-X main.version=..."

// appFlags holds the resolved command-line flag values.
type appFlags struct {
	web               *web.FlagConfig
	telemetryPath     *string
	baseURL           *string
	host, port        *string
	tokenFile         *string
	skipVerify        *bool
	interval          *time.Duration
	breakdownInterval *time.Duration
	requestTimeout    *time.Duration
	camera, geo       *bool
	ratings           *bool
	people, heavy     *bool
	topN              *int
	fanoutLimit       *int
	fanoutConcurrency *int
	cityLimit         *int
}

func main() {
	cfg := config.Default()
	if path := configFilePath(); path != "" {
		if err := cfg.LoadYAML(path); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}

	app := kingpin.New("immich-exporter", "Prometheus exporter for Immich photo-library content.")
	app.Flag("config.file", "Path to a YAML config file (overlaid by env vars and flags).").Envar("IMMICH_CONFIG_FILE").String()
	flags := registerFlags(app, &cfg)
	promslogConfig := &promslog.Config{}
	promslogflag.AddFlags(app, promslogConfig)
	app.Version(version)
	app.HelpFlag.Short('h')
	kingpin.MustParse(app.Parse(os.Args[1:]))

	logger := promslog.New(promslogConfig)
	slog.SetDefault(logger)

	if err := validate(flags); err != nil {
		logger.Error("invalid configuration", "err", err)
		os.Exit(1)
	}
	token, err := resolveToken(*flags.tokenFile, cfg.Immich.Token)
	if err != nil {
		logger.Error("API token", "err", err)
		os.Exit(1)
	}

	base, err := apiURL(*flags.baseURL, *flags.host, *flags.port)
	if err != nil {
		logger.Error("invalid configuration", "err", err)
		os.Exit(1)
	}
	if *flags.fanoutConcurrency < 1 {
		*flags.fanoutConcurrency = 1
	}
	if *flags.skipVerify {
		logger.Warn("Immich's certificate is not checked: whoever answers at its address gets the API key")
	}

	c := immich.New(base.String(), token, "immich-exporter/"+version,
		&http.Client{Timeout: *flags.requestTimeout, Transport: transport(*flags.fanoutConcurrency, *flags.skipVerify)})
	exp := exporter.New(c, version, exporterConfig(flags))

	reg := prometheus.NewRegistry()
	reg.MustRegister(exp, collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go exp.Run(ctx)

	srv := &http.Server{Handler: buildMux(reg, *flags.telemetryPath, logger), ReadHeaderTimeout: 5 * time.Second}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		//nolint:contextcheck // graceful shutdown needs a fresh context; the parent is already canceled.
		if err := srv.Shutdown(shutCtx); err != nil {
			logger.Warn("shutdown cut a scrape short", "err", err)
		}
	}()

	logger.Info("starting immich-exporter", "version", version, "immich", base.Redacted(),
		"scrape_interval", flags.interval.String(), "breakdown_interval", flags.breakdownInterval.String())
	if err := web.ListenAndServe(srv, flags.web, logger); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("web server", "err", err)
		os.Exit(1)
	}
	<-stopped // ListenAndServe returns when the shutdown begins, not when the running scrapes are answered
}

// transport keeps a connection per fan-out request: the default of two would redo the TLS handshake for the rest.
func transport(conns int, skipVerify bool) http.RoundTripper {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	t = t.Clone()
	t.MaxIdleConnsPerHost = conns
	if skipVerify {
		t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // only when the operator asks for it.
	}
	return t
}

// registerFlags defines every flag, seeding each default from cfg (which has
// already merged YAML over the built-in defaults) and an Envar for env override.
// Precedence ends up flags > env > YAML > defaults. The API token is never a
// flag — it would otherwise be visible in the process list.
func registerFlags(app *kingpin.Application, cfg *config.Config) *appFlags {
	listenDefault := cfg.Web.ListenAddress
	if p := os.Getenv("EXPORTER_PORT"); p != "" { // legacy env compatibility
		listenDefault = ":" + p
	}
	return &appFlags{
		web:               webflag.AddFlags(app, listenDefault),
		telemetryPath:     app.Flag("web.telemetry-path", "Path under which to expose metrics.").Default(cfg.Web.TelemetryPath).String(),
		baseURL:           app.Flag("immich.base-url", "Full Immich API base URL incl. /api (overrides host/port).").Default(cfg.Immich.BaseURL).Envar("IMMICH_BASE_URL").String(),
		host:              app.Flag("immich.host", "Immich server host.").Default(cfg.Immich.Host).Envar("IMMICH_HOST").String(),
		port:              app.Flag("immich.port", "Immich server port.").Default(cfg.Immich.Port).Envar("IMMICH_PORT").String(),
		tokenFile:         app.Flag("immich.token-file", "File holding the API token, e.g. a mounted secret.").Default(cfg.Immich.TokenFile).Envar("IMMICH_API_TOKEN_FILE").String(),
		skipVerify:        app.Flag("immich.insecure-skip-verify", "Accept any certificate from Immich. SSL_CERT_FILE, which names one to trust, is safer.").Default(strconv.FormatBool(cfg.Immich.InsecureSkipVerify)).Envar("IMMICH_INSECURE_SKIP_VERIFY").Bool(),
		interval:          app.Flag("scrape-interval", "Cheap-metric poll interval.").Default(durDefault("SCRAPE_INTERVAL_SECONDS", cfg.Scrape.Interval)).Envar("SCRAPE_INTERVAL").Duration(),
		breakdownInterval: app.Flag("breakdown-interval", "Expensive fan-out refresh interval.").Default(durDefault("BREAKDOWN_INTERVAL_SECONDS", cfg.Scrape.BreakdownInterval)).Envar("BREAKDOWN_INTERVAL").Duration(),
		requestTimeout:    app.Flag("request-timeout", "Per-request HTTP timeout.").Default(durDefault("REQUEST_TIMEOUT_SECONDS", cfg.Scrape.RequestTimeout)).Envar("REQUEST_TIMEOUT").Duration(),
		camera:            app.Flag("collect.camera", "Collect per camera make/model/lens breakdowns.").Default(strconv.FormatBool(cfg.Collect.Camera)).Envar("COLLECT_CAMERA").Bool(),
		geo:               app.Flag("collect.geo", "Collect geographic distribution.").Default(strconv.FormatBool(cfg.Collect.Geo)).Envar("COLLECT_GEO").Bool(),
		ratings:           app.Flag("collect.ratings", "Collect star-rating breakdown.").Default(strconv.FormatBool(cfg.Collect.Ratings)).Envar("COLLECT_RATINGS").Bool(),
		people:            app.Flag("collect.people", "Collect per-person asset stats (one API call per person).").Default(strconv.FormatBool(cfg.Collect.People)).Envar("COLLECT_PEOPLE").Bool(),
		heavy:             app.Flag("collect.heavy", "Collect duplicates & stacks.").Default(strconv.FormatBool(cfg.Collect.Heavy)).Envar("COLLECT_HEAVY").Bool(),
		topN:              app.Flag("topn", "Series cap for model/lens/person/album breakdowns.").Default(strconv.Itoa(cfg.Limits.TopN)).Envar("TOPN").Int(),
		fanoutLimit:       app.Flag("fanout.limit", "Skip a breakdown with more distinct values than this.").Default(strconv.Itoa(cfg.Limits.FanoutLimit)).Envar("FANOUT_LIMIT").Int(),
		fanoutConcurrency: app.Flag("fanout.concurrency", "Concurrent fan-out requests.").Default(strconv.Itoa(cfg.Limits.FanoutConcurrency)).Envar("FANOUT_CONCURRENCY").Int(),
		cityLimit:         app.Flag("geo.city-limit", "Cities kept in immich_assets_by_city; the rest sum into \"other\" (0 keeps all).").Default(strconv.Itoa(cfg.Limits.CityLimit)).Envar("GEO_CITY_LIMIT").Int(),
	}
}

// minInterval keeps a mistyped interval from turning the poller into a tight loop against Immich.
const minInterval = 10 * time.Second

func validate(f *appFlags) error {
	switch {
	case *f.interval < minInterval:
		return fmt.Errorf("--scrape-interval %s is below the %s minimum", *f.interval, minInterval)
	case *f.breakdownInterval < minInterval:
		return fmt.Errorf("--breakdown-interval %s is below the %s minimum", *f.breakdownInterval, minInterval)
	case *f.requestTimeout <= 0:
		return fmt.Errorf("--request-timeout %s must be positive", *f.requestTimeout)
	case *f.topN < 0, *f.fanoutLimit < 0, *f.cityLimit < 0:
		return errors.New("--topn, --fanout.limit and --geo.city-limit must not be negative")
	}
	return nil
}

// apiURL is where Immich serves its REST API: below /api, as the web app has the root.
func apiURL(base, host, port string) (*url.URL, error) {
	if base == "" {
		base = "http://" + net.JoinHostPort(strings.Trim(host, "[]"), port) + "/api"
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("--immich.base-url: %w", errors.Unwrap(err)) // the outer error quotes the URL, password included
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("--immich.base-url %q must look like http://immich-server:2283/api", u.Redacted())
	}
	return u, nil
}

func exporterConfig(f *appFlags) exporter.Config {
	return exporter.Config{
		Interval:          *f.interval,
		BreakdownInterval: *f.breakdownInterval,
		CollectCamera:     *f.camera,
		CollectGeo:        *f.geo,
		CollectRatings:    *f.ratings,
		CollectPeople:     *f.people,
		CollectHeavy:      *f.heavy,
		TopN:              *f.topN,
		FanoutLimit:       *f.fanoutLimit,
		FanoutConcurrency: *f.fanoutConcurrency,
		CityLimit:         *f.cityLimit,
	}
}

func buildMux(reg *prometheus.Registry, metricsPath string, logger *slog.Logger) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle(metricsPath, promhttp.HandlerFor(reg, promhttp.HandlerOpts{
		ErrorLog:      slog.NewLogLogger(logger.Handler(), slog.LevelError),
		ErrorHandling: promhttp.ContinueOnError, // one bad series must not take the others down
		Registry:      reg,
	}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	if metricsPath != "/" {
		landing, err := web.NewLandingPage(web.LandingConfig{
			Name:        "Immich Exporter",
			Description: "Prometheus exporter for Immich photo-library content.",
			Version:     version,
			Links: []web.LandingLinks{
				{Address: metricsPath, Text: "Metrics"},
				{Address: "/healthz", Text: "Health"},
			},
			Profiling: "false", // its links lead to pprof, which is not served
		})
		if err != nil {
			logger.Error("landing page", "err", err)
		} else {
			mux.Handle("/", landing)
		}
	}
	return mux
}

// configFilePath finds --config.file (or IMMICH_CONFIG_FILE) before the main
// flag parse, so the YAML can seed the other flags' defaults.
func configFilePath() string {
	args := os.Args[1:]
	for i, a := range args {
		if a == "--config.file" && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, "--config.file="); ok {
			return v
		}
	}
	return os.Getenv("IMMICH_CONFIG_FILE")
}

// resolveToken reads the API token with precedence IMMICH_API_TOKEN > token
// file (--immich.token-file, IMMICH_API_TOKEN_FILE or YAML token_file) > inline
// YAML token.
func resolveToken(tokenFile, inline string) (string, error) {
	if v := os.Getenv("IMMICH_API_TOKEN"); v != "" {
		return v, nil
	}
	if tokenFile != "" {
		b, err := os.ReadFile(tokenFile) //nolint:gosec // the path is operator-supplied configuration.
		if err != nil {
			return "", fmt.Errorf("read token file: %w", err)
		}
		if token := strings.TrimSpace(string(b)); token != "" {
			return token, nil
		}
		return "", fmt.Errorf("token file %s is empty", tokenFile)
	}
	if inline != "" {
		return inline, nil
	}
	return "", errors.New("no API token: set IMMICH_API_TOKEN, IMMICH_API_TOKEN_FILE, immich.token_file, or immich.token")
}

// durDefault seeds a duration flag's default from the legacy *_SECONDS env var
// (plain integer seconds) when set, else from the merged YAML/built-in value.
func durDefault(legacyEnv string, merged model.Duration) string {
	if v := os.Getenv(legacyEnv); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return (time.Duration(n) * time.Second).String()
		}
	}
	return time.Duration(merged).String()
}
