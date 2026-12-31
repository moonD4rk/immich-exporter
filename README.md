<h1 align="center">
  <picture><img src="https://moond4rk.com/icons/immich-exporter/logo.svg" alt="" width="96"></picture><br>
  immich-exporter
</h1>

<p align="center"><b>See what's inside your <a href="https://immich.app">Immich</a> library, in Prometheus and Grafana</b></p>

<div align="center">

[![Go CI](https://github.com/moond4rk/immich-exporter/actions/workflows/ci.yml/badge.svg)](https://github.com/moond4rk/immich-exporter/actions/workflows/ci.yml) [![codecov](https://codecov.io/gh/moond4rk/immich-exporter/branch/main/graph/badge.svg)](https://codecov.io/gh/moond4rk/immich-exporter) [![Release](https://img.shields.io/github/v/release/moond4rk/immich-exporter)](https://github.com/moond4rk/immich-exporter/releases/latest) [![License](https://img.shields.io/github/license/moond4rk/immich-exporter)](LICENSE) [![Grafana dashboard](https://img.shields.io/badge/Grafana-26030-F46800?logo=grafana&logoColor=white)](https://grafana.com/grafana/dashboards/26030)

[Quick start](#quick-start) · [Configuration](#configuration) · [Metrics](#metrics) · [Alerts](#alerts) · [Troubleshooting](#troubleshooting)

</div>

immich-exporter counts what your Immich library holds: photos and videos, places, cameras, people, albums and storage. It also watches the job queues, backups and integrity checks. A ready-made Grafana dashboard and alert rules put the numbers to use.

<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/images/dashboard-overview-light.webp">
  <img alt="The dashboard: server status, and the library with its growth" src="docs/images/dashboard-overview.webp">
</picture>

Open a row to see the rest of the dashboard:

<details>
<summary><picture><img src="docs/images/icons/places.svg" alt="" width="20" align="absmiddle"></picture> <b>Places</b>: a world map, countries, states and cities</summary>
<br>
<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/images/dashboard-geography-light.webp">
  <img alt="The Places row of the dashboard" src="docs/images/dashboard-geography.webp">
</picture>
</details>

<details>
<summary><picture><img src="docs/images/icons/cameras.svg" alt="" width="20" align="absmiddle"></picture> <b>Cameras & lenses</b>: which ones took your photos</summary>
<br>
<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/images/dashboard-cameras-light.webp">
  <img alt="The Cameras & lenses row of the dashboard" src="docs/images/dashboard-cameras.webp">
</picture>
</details>

<details>
<summary><picture><img src="docs/images/icons/people.svg" alt="" width="20" align="absmiddle"></picture> <b>People</b>: who appears the most, and how many faces have a name</summary>
<br>
<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/images/dashboard-people-light.webp">
  <img alt="The People row of the dashboard" src="docs/images/dashboard-people.webp">
</picture>
</details>

<details>
<summary><picture><img src="docs/images/icons/albums.svg" alt="" width="20" align="absmiddle"></picture> <b>Albums & sharing</b>: album sizes, share links and partners</summary>
<br>
<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/images/dashboard-albums-light.webp">
  <img alt="The Albums & sharing row of the dashboard" src="docs/images/dashboard-albums.webp">
</picture>
</details>

<details>
<summary><picture><img src="docs/images/icons/storage.svg" alt="" width="20" align="absmiddle"></picture> <b>Users & storage</b>: who uses how much, and when the disk fills up</summary>
<br>
<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/images/dashboard-users-light.webp">
  <img alt="The Users & storage row of the dashboard" src="docs/images/dashboard-users.webp">
</picture>
</details>

<details>
<summary><picture><img src="docs/images/icons/jobs.svg" alt="" width="20" align="absmiddle"></picture> <b>Jobs</b>: what each queue is working on, and what failed</summary>
<br>
<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/images/dashboard-jobs-light.webp">
  <img alt="The Jobs row of the dashboard" src="docs/images/dashboard-jobs.webp">
</picture>
</details>

<details>
<summary><picture><img src="docs/images/icons/server.svg" alt="" width="20" align="absmiddle"></picture> <b>Server & exporter</b>: versions, backups, integrity checks, features and settings</summary>
<br>
<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/images/dashboard-server-light.webp">
  <img alt="The Server & exporter row of the dashboard" src="docs/images/dashboard-server.webp">
</picture>
</details>

<details>
<summary><picture><img src="docs/images/icons/more.svg" alt="" width="20" align="absmiddle"></picture> <b>More</b>: duplicates, stacks, external libraries, file sizes and star ratings</summary>
<br>
<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/images/dashboard-more-light.webp">
  <img alt="The More row of the dashboard" src="docs/images/dashboard-more.webp">
</picture>
</details>

## How it works

<img src="docs/images/how-it-works.svg" alt="The exporter reads Immich's API, Prometheus collects its /metrics, and the Grafana dashboard and the alerts use them" width="100%">

- **Read-only**: it needs an API key, changes nothing in your library and never touches the database.
- **Light on your server**: counts refresh every 2 minutes, and heavier breakdowns, such as cameras and places, every 15.
- **Works with** Immich 3 and 4, Prometheus or VictoriaMetrics, and Grafana 11 or later, on amd64 and arm64.

## Quick start

> [!TIP]
>
> No Prometheus or Grafana yet? Do step 1, then [start everything at once](#start-everything-at-once).

### 1. Create an API key

In Immich, open **Account Settings → API Keys** and create a key with the `all` permission. Only an admin's key gets every metric.

### 2. Run the exporter

Add it to the `docker-compose.yml` that runs Immich, with your key, and run `docker compose up -d`:

```yaml
services:
  immich-exporter:
    image: ghcr.io/moond4rk/immich-exporter:latest
    environment:
      IMMICH_HOST: immich-server
      IMMICH_API_TOKEN: your-api-key
    ports:
      - "8000:8000"
    restart: unless-stopped
```

Then open http://localhost:8000/metrics: `immich_up 1` means that the exporter reaches Immich.

It also runs on Kubernetes, with [`deploy/kubernetes.yaml`](deploy/kubernetes.yaml), and as a [binary](https://github.com/moond4rk/immich-exporter/releases) on Linux, macOS and Windows.

### 3. Connect Prometheus and Grafana

Add a scrape job to Prometheus:

```yaml
scrape_configs:
  - job_name: immich-exporter
    static_configs:
      - targets: ["your-docker-host:8000"]
```

In Grafana, open **Dashboards → New → Import**, enter `26030` and pick your Prometheus data source. Without internet access, upload [`grafana/dashboard.json`](grafana/dashboard.json) instead.

### Start everything at once

This runs the exporter, Prometheus and Grafana, with the dashboard and the alerts already set up:

```sh
git clone https://github.com/moond4rk/immich-exporter
cd immich-exporter/deploy
cp .env.example .env   # now set your API key and Immich's address in it
docker compose up -d
```

Grafana is then at http://localhost:3000 (admin / admin).

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `IMMICH_HOST` | `localhost` | Immich's host name or address |
| `IMMICH_PORT` | `2283` | Immich's port |
| `IMMICH_BASE_URL` | — | Full API URL, such as `https://photos.example.com/api`; replaces host and port |
| `IMMICH_API_TOKEN` | — | The API key; `IMMICH_API_TOKEN_FILE` reads it from a file |
| `SCRAPE_INTERVAL` | `2m` | How often the counts refresh |
| `BREAKDOWN_INTERVAL` | `15m` | How often the heavier breakdowns refresh |
| `COLLECT_PEOPLE` | `false` | Photos per person, at one API call per person |

[docs/configuration.md](docs/configuration.md) lists every setting, with its command-line flag and YAML key.

> [!IMPORTANT]
>
> Keep `/metrics` private: it carries places and the names of users, people and albums.

## Metrics

There are over 100, and [docs/metrics.md](docs/metrics.md) explains each. A few examples in PromQL:

```promql
# Which cameras took the most photos?
topk(5, immich_assets_by_camera_model)

# How much did the library grow in 30 days?
delta(immich_server_usage_bytes[30d])

# How old is the newest database backup, in seconds?
time() - immich_database_backup_last_timestamp_seconds
```

Immich's built-in telemetry measures how the server performs. [Collect both](docs/metrics.md#immichs-own-metrics) for the full picture.

## Alerts

[`deploy/alerts.yml`](deploy/alerts.yml) warns you when, for example:

- Immich or the exporter is down, or part of the data stops coming in
- a job queue fails, stalls or stays paused
- the disk is almost full, or will be within 30 days
- integrity checks find missing or damaged files
- a backup failed, is overdue or never ran

One cause raises one alert: while Immich is down, only that one fires. Load the file with `rule_files` in Prometheus, with `vmalert -rule`, or as a `PrometheusRule`.

## Troubleshooting

| You see | Do this |
| --- | --- |
| `no such host` or `connection refused` in the log | Set `IMMICH_HOST` to an address that the container can reach. `localhost` is the container itself. |
| `certificate signed by unknown authority` in the log | Immich's certificate is self-signed: [trust it, or skip the check](docs/configuration.md#https-with-your-own-certificate). |
| Users, jobs or backups are empty | Use an admin's API key with the `all` permission. |
| **Top people** is empty | Set `COLLECT_PEOPLE` to `true`. |
| The map says "API KEY REQUIRED" | Update Grafana to 12.4.11, 13.0.9, 13.1.6, 13.2.2 or later. |

Something else? [Open an issue](https://github.com/moond4rk/immich-exporter/issues/new/choose).

## Contributing

Ideas, bug reports and pull requests are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md). [SECURITY.md](SECURITY.md) says how to report a vulnerability.

## License

[Apache-2.0](LICENSE). An unofficial community project, not affiliated with or endorsed by the Immich project.
