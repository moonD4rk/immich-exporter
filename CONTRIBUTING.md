# Contributing to immich-exporter

Thanks for taking the time to contribute! This is a small, focused project — a read-only Prometheus exporter for Immich library content. Bug reports, metric suggestions, dashboard improvements and docs fixes are all welcome.

## Development setup

You need Go (see the version in [`go.mod`](go.mod)) and, for linting, [golangci-lint](https://golangci-lint.run).

```sh
git clone https://github.com/moond4rk/immich-exporter
cd immich-exporter
go build ./cmd/immich-exporter
```

Run it against a real Immich instance:

```sh
IMMICH_HOST=immich.example.com IMMICH_API_TOKEN=<admin-key> \
  go run ./cmd/immich-exporter
# metrics on http://localhost:8000/metrics
```

## Before you open a pull request

Please make sure the same checks CI runs pass locally:

```sh
gofmt -l .          # must print nothing
go vet ./...
golangci-lint run   # config in .golangci.yml
go test -race ./...
```

- Keep code self-documenting; comments explain _why_, not _what_.
- **New metrics:** each domain has one file under `internal/exporter/` (`assets.go`, `users.go`, …) with its snapshot fields, descriptors, collectors and emit function. Declare the descriptor with its group's `desc`, emit it, and run `go generate ./internal/exporter`, which lists it in [`docs/metrics.md`](docs/metrics.md). Prefer gauges (no `_total` suffix unless the value only ever increases), and leave a value the exporter doesn't know absent rather than zero.
- **Watch label cardinality.** Breakdowns that can explode must respect `TOPN`, `FANOUT_LIMIT` or `GEO_CITY_LIMIT` like the existing camera, person and city breakdowns.
- **The Immich client stays read-only** (`GET`, plus `POST /search/statistics` which is a read-only count query). The exporter must never mutate a library.
- **Collectors** run through `r.soft(...)` or `r.hard(...)` in `poll.go`, which records `immich_exporter_collector_success` and its duration under the collector's name. Admin-only or version-dependent endpoints use `soft` so the exporter degrades gracefully on non-admin keys and older Immich versions; a 403 or 404 never fails the poll, even for a `hard` collector. Anything that pages through the whole library or fans out per value belongs in `breakdowns`, which refreshes on `BREAKDOWN_INTERVAL` and retries a failure once on the next poll. Read a whole-library listing with `immich.Each`, which never holds it in memory.
- **Counting assets** goes through `p.count` with a `query`, which carries both search dialects: `StatisticsSearchDto.filter` only exists from Immich 3.2, older servers silently ignore it and count every asset, and the flat fields are deprecated. Build the filter with `visible(...)`, or the count includes the trash and the hidden video half of each live photo.
- **Immich API calls** are checked against Immich's OpenAPI spec by the API drift workflow: on pull requests that touch `internal/` or the dashboard's Go, and every week, for Immich's latest release and its main branch. It learns what the exporter calls from the routes of `immichMux` in `internal/exporter/poll_test.go`, so a new call needs a route there, and an entry in `undocumented` in `api_test.go` when Immich keeps it out of the spec. The workflow also fails when Immich gains a feature flag that `serverFeatures` in `grafana/dashboard.go` doesn't list. To run both locally, download [`immich-openapi-specs.json`](https://github.com/immich-app/immich/blob/main/open-api/immich-openapi-specs.json) and run `IMMICH_OPENAPI_SPEC=<that file> go test ./internal/exporter ./grafana -run 'TestImmichAPIMatchesOpenAPI|TestFeaturesPanelListsEveryFlag'`.
- **Alert rules** live in [`deploy/alerts.yml`](deploy/alerts.yml). `go test ./grafana` checks that they only use exported metrics, and the Dashboard workflow evaluates each expression on Prometheus and VictoriaMetrics. Every rule also needs a case in [`grafana/testdata/alerts.test.yml`](grafana/testdata/alerts.test.yml), which plays a situation and lists every alert that fires in it, so that one cause raises one alert. To run the cases locally: `docker run --rm -v "$PWD:/src:ro" --entrypoint promtool prom/prometheus test rules /src/grafana/testdata/alerts.test.yml`.

## Dashboard changes

`grafana/dashboard.json` is generated: the dashboard is defined in [`grafana/dashboard.go`](grafana/dashboard.go) from the panel kinds in [`grafana/design.go`](grafana/design.go), which also hold its visual rules (blue for volume, purple for videos, gold for star ratings, neutral text for counts, grey for what is off, zero or missing, green, orange and red only for health). Edit the Go, then run `go generate ./grafana`; `go test ./grafana` fails while the two disagree, so a hand edit to the JSON or an export from Grafana doesn't survive. Grafana's editor is still the quickest place to try out a panel, then port what works to the Go.

Prometheus and VictoriaMetrics evaluate some queries differently (VictoriaMetrics matches a label-less `sum(...)` like a scalar and drops `NaN` results, for example), so the dashboard is checked against both:

- `go test ./grafana`, part of the normal test run, checks that every queried metric is in `internal/exporter/testdata/metrics.golden` and that range windows cover four scrape intervals of [`deploy/prometheus.yml`](deploy/prometheus.yml), counting `$__interval` at the panel's minimum interval.
- The **Dashboard** workflow runs every panel query on Prometheus and VictoriaMetrics instances that scrape the golden metrics, and fails if either backend errors, returns no data, or returns different series. To run it locally:

```sh
docker compose -f grafana/testdata/compose.yml up -d --wait
DASHBOARD_PROMETHEUS_URL=http://127.0.0.1:19090 DASHBOARD_VICTORIAMETRICS_URL=http://127.0.0.1:18428 \
  go test ./grafana -count=1
docker compose -f grafana/testdata/compose.yml down
```

A query on a metric the poll mock doesn't produce yet needs it in `internal/exporter/poll_test.go` first, then `UPDATE_GOLDEN=1 go test ./internal/exporter -run TestGoldenMetrics`.

The `datasource` variable's current value is `${DS_PROMETHEUS}` with text `Prometheus`, so an import uses the datasource picked in its dialog and file provisioning falls back to the one named Prometheus; `go test ./grafana` checks that the input stays referenced.

After a visible dashboard change, refresh the screenshots with `grafana/demo/screenshots.sh` (needs Docker, Go, jq and ImageMagick). It renders the dashboard in the dark and light themes over a synthetic library from `internal/exporter/demo_test.go`, so no real data is involved, and `KEEP=1` leaves Grafana running on http://127.0.0.1:13001 to look around. The README shows the WebP files in `docs/images/`; grafana.com takes no WebP, so the script also writes the dark ones to `grafana/screenshots/` as PNG. A new metric needs a demo value too, or `TestDemoCoversEveryMetric` fails.

The dashboard is also published as [grafana.com dashboard 26030](https://grafana.com/grafana/dashboards/26030). A release keeps that page equal to the repository with [publish-grafana](https://github.com/moond4rk/publish-grafana): `grafana/dashboard.json` becomes a new revision when it changed, `grafana/README.md` the page's README and `grafana/screenshots/` its screenshots. A pull request that touches one of them shows what the next release would publish, in the job summary of its `grafana.com` check.

## Commit messages

Imperative mood, concise subject (≤ 72 chars). Explain the _why_ in the body when it isn't obvious.

## License

By contributing, you agree that your contributions will be licensed under the [Apache-2.0 License](LICENSE).
