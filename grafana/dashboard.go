// Package grafana defines the Immich Library dashboard; dashboard.json is generated from it.
package grafana

import (
	_ "embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"
)

//go:generate go run gen.go

// immich-logo.svg is Immich's logo (design/immich-logo.svg in immich-app/immich) with its styles inlined and its
// view cropped to the flower.
//
//go:embed immich-logo.svg
var logo string

// JSON renders the dashboard exactly as dashboard.json holds it.
func JSON() ([]byte, error) {
	b, err := json.Marshal(definition(), json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func definition() obj {
	l := &layout{}
	header(l)
	library(l)
	places(l)
	cameras(l)
	people(l)
	albums(l)
	users(l)
	jobs(l)
	server(l)
	more(l)
	return obj{
		"__inputs": []obj{{
			"name": "DS_PROMETHEUS", "label": "Prometheus", "description": "Prometheus data source scraping immich-exporter",
			"type": "datasource", "pluginId": "prometheus", "pluginName": "Prometheus",
		}},
		"__requires": requires(l.items),
		"annotations": obj{"list": []obj{{
			"builtIn": 1, "datasource": obj{"type": "grafana", "uid": "-- Grafana --"}, "enable": true, "hide": true,
			"iconColor": "rgba(0, 211, 255, 1)", "name": "Annotations & Alerts", "type": "dashboard",
		}}},
		"description": "What an Immich library holds: assets, storage, people, places, cameras, albums, jobs, backups " +
			"and integrity checks. Uses immich-exporter with Prometheus or VictoriaMetrics.",
		"editable":             true,
		"fiscalYearStartMonth": 0,
		"graphTooltip":         1,
		"id":                   nil,
		"links": []obj{{
			"title": "immich-exporter", "type": "link", "url": "https://github.com/moond4rk/immich-exporter",
			"tooltip": "Exporter setup, metrics reference and issues", "icon": "external link", "targetBlank": true,
			"asDropdown": false, "includeVars": false, "keepTime": false, "tags": []string{},
		}},
		"panels":        l.items,
		"refresh":       "5m",
		"schemaVersion": 41,
		"tags":          []string{"immich", "photos", "library"},
		"templating": obj{"list": []obj{{
			// ${DS_PROMETHEUS} makes an import use the datasource picked in its dialog.
			"name": "datasource", "type": "datasource", "query": "prometheus", "label": "Data source",
			"current": obj{"selected": false, "text": "Prometheus", "value": "${DS_PROMETHEUS}"},
			"hide":    0, "refresh": 1, "regex": "",
		}}},
		"time":       obj{"from": "now-7d", "to": "now"},
		"timepicker": obj{},
		"timezone":   "browser",
		"title":      "Immich Library",
		"uid":        "immich-library",
		"version":    1,
		"weekStart":  "",
	}
}

// requires lists Grafana, the datasource and every panel plugin the dashboard uses, for the import dialog.
func requires(items []any) []obj {
	names := map[string]string{
		"barchart": "Bar chart", "bargauge": "Bar gauge", "canvas": "Canvas", "gauge": "Gauge", "geomap": "Geomap",
		"stat": "Stat", "table": "Table", "timeseries": "Time series",
	}
	var used []string
	add := func(p *panel) {
		if !slices.Contains(used, p.Type) {
			used = append(used, p.Type)
		}
	}
	for _, item := range items {
		switch it := item.(type) {
		case *panel:
			add(it)
		case *row:
			for _, p := range it.Panels {
				add(p)
			}
		}
	}
	slices.Sort(used)
	out := []obj{
		{"type": "grafana", "id": "grafana", "name": "Grafana", "version": "11.0.0"},
		{"type": "datasource", "id": "prometheus", "name": "Prometheus", "version": "1.0.0"},
	}
	for _, t := range used {
		out = append(out, obj{"type": "panel", "id": t, "name": names[t], "version": ""})
	}
	return out
}

// logoURI inlines the logo as text, not base64: Canvas prefixes a fixed image path with Grafana's build directory
// unless the path contains ":/", which the SVG namespace URL supplies.
func logoURI() string {
	return "data:image/svg+xml;utf8," + strings.ReplaceAll(strings.TrimSpace(logo), "#", "%23")
}

// brand heads the dashboard: Immich's logo and name, whether its API answers, and the server version.
func brand() *panel {
	const up, version, update = "Value #A", "version", "Value #B"
	p := canvas("", "Whether the exporter could reach the Immich API on its last poll, and the server version, "+
		"orange when a newer release is available (needs Immich's version check enabled).",
		[]obj{
			image("Logo", logoURI(), pinned(2, 0, 50, 50)),
			label("Name", "Immich", 24, "left", pinned(66, 13, 130, 30)),
			dot("Status light", up, pinned(67, -11, 8, 8)),
			reading("Status", up, up, "No data", 13, "left", pinned(82, -14, 100, 18)),
			// Canvas shows "Double click to set text" for empty text, so a missing version is a zero-width space.
			reading("Version", version, update, "\u200b", 13, "left", pinned(130, -14, 90, 18)),
		},
		// Immich in maintenance answers nothing else, so there is no version to share the line with the longer word.
		frame("(max(immich_server_maintenance_mode) == 1) + 1 or min(immich_up)"),
		frame("max by (version) (immich_server_info) * on () group_left () "+
			"(max(immich_server_update_available) or vector(0))"))
	p.Transparent = true
	// An empty result still has the field, so noValue covers what the reading's fallback can't.
	return p.override(up, prop("mappings", valueMappings(when(0, "Offline", red), when(1, "Online", green),
		when(2, "Maintenance", orange))), prop("thresholds", steps(red, at(1, green), at(2, orange))), prop("noValue", "No data")).
		override(update, prop("thresholds", steps(text, at(1, orange))))
}

const (
	hour = 60 * 60
	day  = 24 * hour
)

func header(l *layout) {
	l.line(2,
		span(6, brand()),
		span(3, vital("DB backup", "Age of the newest database backup in Immich's backups folder. Immich writes one every "+
			"night unless its backup job is disabled; orange after 26 hours, red after 3 days.",
			"time() - max(immich_database_backup_last_timestamp_seconds) or (max(immich_database_backups) == 0) - 2",
			when(-2, "None", orange), whenBelow(hour, "< 1 hour", "")).
			unit(duration).decimals(0).thresholds(text, at(26*hour, orange), at(3*day, red))),
		span(3, vital("Disk used", "Used share of the volume that holds the library: orange from 90%, red from 95%.", diskUsed).
			unit("percentunit").decimals(1).thresholds(text, diskLevels...)),
		span(3, vital("Disk full in", "When the library volume fills up at the past week's growth rate.", diskFullIn).
			override("Disk full in", fullIn()...)),
		span(3, vital("Queued jobs", "Jobs waiting or delayed across all Immich queues. Spikes after uploads are normal.",
			`sum(max by (queue, state) (immich_job_queue{state=~"waiting|delayed"}))`)),
		span(3, failedJobs()),
		span(3, vital("Exporter", "Healthy while immich-exporter's polls succeed. Waiting means Immich does not answer; stale "+
			"means no poll has succeeded for 30 minutes; limited means the API key is not an admin's, which leaves the "+
			"instance-wide, per-user and job panels empty.",
			"(min(immich_up) + min(immich_exporter_up) == 0) + 4 or min(immich_exporter_up) == 0 or "+
				"(time() - max(immich_exporter_last_success_timestamp_seconds) > bool 1800) * 3 > 0 or "+
				"(min(immich_key_is_admin) == 0) + 2 or min(immich_exporter_up)",
			when(0, "Failing", red), when(1, "Healthy", text), when(2, "Limited", orange), when(3, "Stale", orange),
			when(4, "Waiting", muted))),
	)
}

// failedJobs is orange only while the count rose in the range: failures stay until cleared, so a threshold never resets.
func failedJobs() *panel {
	const failed = `sum(max by (queue) (immich_job_queue{state="failed"}))`
	const rose = "(" + failed + ` - sum(min by (queue) (min_over_time(immich_job_queue{state="failed"}[$__range:$__interval]))) > 0)`
	p := vital("Failed jobs", "Jobs Immich holds as failed, across all queues. They stay until an admin clears them, "+
		"so the count is orange only while it has risen during the selected time range.", failed)
	// Grafana 11 and 13 build thresholds from a query differently; a fixed color from a label reads the same on both.
	color := frame(`label_replace(vector(1), "color", "` + orange + `", "", "") and on () ` + rose +
		` or label_replace(vector(1), "color", "` + text + `", "", "") unless on () ` + rose)
	p.Targets = append(p.Targets, color.json("B"))
	return p.transform(obj{"id": "configFromData", "options": obj{
		"configRefId": "B", "mappings": []obj{{"fieldName": "color", "handlerKey": "color"}},
	}})
}

func library(l *layout) {
	l.section("Library", false)
	l.line(3,
		span(4, kpi("Assets", "Photos and videos in the library. The percentage is the change over the selected time range.",
			"sum(max by (type) (immich_assets))", blue)),
		span(4, kpi("Photos", "Image assets.", `max(immich_assets{type="IMAGE"})`, blue)),
		span(4, kpi("Videos", "Video assets.", `max(immich_assets{type="VIDEO"})`, purple)),
		span(4, kpi("Library size", "Size of every user's uploaded originals. External libraries, the trash and generated "+
			"files such as thumbnails are not counted; Disk used covers the whole volume.",
			"max(immich_server_usage_bytes)", blue).unit("bytes")),
		span(4, kpi("People", "Recognized people, named or not.", "max(immich_people)", blue)),
		span(4, kpi("Albums", "Albums, shared or private.", "sum(max by (shared) (immich_albums))", blue)),
	)
	l.line(10,
		span(16, assetTypes(timeseries("New assets",
			"Net change in photos and videos per interval: uploads and imports minus deletions.",
			seriesStyle{stacked: true, bars: true, signed: true},
			series("max by (type) (immich_assets) - max by (type) (immich_assets offset $__interval)", "{{type}}")).every("1d"))),
		span(8, storageByType(), coverage()),
	)
	l.line(8,
		span(16, assetsByYear()),
		span(8, bars("Asset states", "The API key owner's assets by state. Hidden are mostly the video halves of live "+
			"photos; locked counts every user's locked folder. Offline assets are missing on disk and turn red.",
			latest("max(immich_assets_favorite)", "Favorites"),
			latest("max(immich_assets_archived)", "Archived"),
			latest("max(immich_assets_motion)", "Motion photos"),
			latest("max(immich_assets_encoded)", "Transcoded"),
			latest("max(immich_assets_hidden)", "Hidden"),
			latest("max(immich_assets_locked)", "Locked"),
			latest("max(immich_assets_trashed)", "In trash"),
			latest("max(immich_assets_offline)", "Offline")).
			override("Offline", flag(red)...)),
	)
}

func storageByType() *panel {
	const size = "max by (type) (immich_assets_storage_bytes)"
	return table("Storage by type", "Space the uploaded originals take, photos versus videos, counted like Library size, "+
		"and the average size of one.",
		frame(size), frame(size+" / (max by (type) (immich_assets) > 0)")).
		transform(obj{"id": "merge", "options": obj{}}, organize([]string{"Time"},
			col("type", "Type"), col("Value #A", "Storage"), col("Value #B", "Average"))).
		override("Type", prop("mappings", valueMappings(whenText("IMAGE", "Photos", ""), whenText("VIDEO", "Videos", ""))),
			prop("custom.width", 64)).
		override("Storage", append(barCell("bytes"), prop("min", 0))...).
		override("Average", prop("unit", "bytes"), prop("decimals", 1), prop("custom.width", 80))
}

// coverage is how well the library is described, one meter per share on the same scale.
func coverage() *panel {
	const sized = "clamp_min(sum(max by (size) (immich_assets_by_file_size)), 1)"
	return bars("Coverage", "Share of the API key owner's assets whose EXIF names a camera or a location, that are in an "+
		"album, and that show a recognized person (camera and people need Immich 3.2+), and share of recognized people "+
		"with a name.",
		latest("max(immich_assets_with_camera) / "+sized, "Camera known"),
		latest("max(immich_assets_geotagged) / clamp_min("+ownerAssets+", 1)", "Location known"),
		latest("1 - max(immich_assets_not_in_album) / clamp_min("+ownerAssets+", 1)", "In an album"),
		latest("max(immich_assets_with_people) / "+sized, "Shows people"),
		latest("max(immich_people_named) / clamp_min(max(immich_people), 1)", "People named")).
		unit("percentunit").decimals(0).set("max", 1)
}

// ownerAssets is the base of the search-based counts; immich_assets covers every user and stands in before exporter 1.5.
const ownerAssets = "(max(immich_assets_visible) or sum(max by (type) (immich_assets)))"

func assetsByYear() *panel {
	p := newPanel("barchart", "Assets by year", "Assets by the year they were taken (EXIF capture date).",
		frame("max by (year) (immich_assets_by_year)"))
	p.set("color", fixed(blue)).set("thresholds", steps(blue)).set("custom", obj{
		"lineWidth": 0, "fillOpacity": 80, "gradientMode": "none", "axisPlacement": "auto", "axisLabel": "",
		"axisBorderShow": false, "axisCenteredZero": false, "axisSoftMin": 0, "scaleDistribution": obj{"type": "linear"},
		"thresholdsStyle": obj{"mode": "off"}, "hideFrom": hideNothing(),
	})
	p.Options = obj{
		"orientation": "vertical", "xField": "year", "showValue": "always", "stacking": "none",
		"groupWidth": 0.7, "barWidth": 0.8, "barRadius": 0.05, "fullHighlight": false,
		"xTickLabelRotation": 0, "xTickLabelSpacing": 0,
		"legend":  obj{"showLegend": false, "displayMode": "list", "placement": "bottom", "calcs": []string{}},
		"tooltip": obj{"mode": "single", "sort": "none"},
	}
	return p.override("Assets", prop("unit", "short")).
		override("year", prop("unit", "none"), prop("decimals", 0)).
		transform(rename([]string{"Time"}, col("Value", "Assets")),
			obj{"id": "sortBy", "options": obj{"sort": []obj{{"field": "year", "desc": false}}}})
}

func places(l *layout) {
	l.section("Places", false)
	// The geotagged share is a meter of Coverage, just above.
	l.line(2,
		span(6, count("Geotagged assets", "The API key owner's assets with GPS coordinates.", "max(immich_assets_geotagged)", blue)),
		span(6, count("Without location", "The API key owner's assets with no GPS coordinates.",
			ownerAssets+" - max(immich_assets_geotagged)", text)),
		span(4, count("Countries", "Distinct countries in reverse-geocoded EXIF.", "max(immich_places_countries)", blue)),
		span(4, count("States / provinces", "Distinct states or provinces.", "max(immich_places_states)", blue)),
		span(4, count("Cities", "Distinct cities.", "max(immich_places_cities)", blue)),
	)
	l.line(14,
		span(10, worldMap()),
		span(6, ranking("Top countries", "Countries with the most geotagged assets.",
			`topk(15, max by (country) (immich_assets_by_country{country!="unknown"}))`, col("country", "Country"))),
		span(8, ranking("Top cities", "Cities with the most geotagged assets.",
			`topk(15, max by (city, country) (immich_assets_by_city{city!~"unknown|other"}))`,
			col("city", "City"), col("country", "Country"))),
	)
}

func worldMap() *panel {
	markers := func(name, refID string, legend bool, opacity float64, size obj) obj {
		value := "Value #" + refID
		size["field"] = value
		return obj{
			"type": "markers", "name": name, "filterData": obj{"id": "byRefId", "options": refID},
			"location": obj{"mode": "coords", "latitude": "lat", "longitude": "lon"}, "tooltip": true,
			"config": obj{"showLegend": legend, "style": obj{
				"symbol":      obj{"mode": "fixed", "fixed": "img/icons/marker/circle.svg"},
				"symbolAlign": obj{"horizontal": "center", "vertical": "center"},
				"opacity":     opacity, "color": obj{"field": value}, "size": size,
			}},
		}
	}
	// "other" sums the cities beyond the exporter's city limit and has no coordinates to place.
	p := newPanel("geomap", "Map", "Countries as large bubbles, cities as small dots, both sized and colored by asset count. "+
		"Each sits at the centroid of its own geotagged assets.",
		target{
			expr: `max by (country, lat, lon) (immich_assets_by_country{country!="unknown"})`, legend: "{{country}}",
			format: "table", instant: true,
		},
		target{
			expr: `max by (city, country, lat, lon) (immich_assets_by_city{city!~"unknown|other"})`, legend: "{{city}}",
			format: "table", instant: true,
		})
	p.set("unit", "short").set("color", obj{"mode": "continuous-BlPu"}).set("thresholds", steps(blue)).
		set("custom", obj{"hideFrom": hideNothing()})
	p.Options = obj{
		"view":    obj{"id": "fit", "lat": 20, "lon": 0, "zoom": 1, "allLayers": true},
		"basemap": obj{"type": "default", "name": "Basemap"},
		"controls": obj{
			"showZoom": true, "mouseWheelZoom": false, "showAttribution": true, "showScale": false,
			"showMeasure": false, "showDebug": false,
		},
		"tooltip": obj{"mode": "details"},
		"layers": []obj{
			markers("Countries", "A", true, 0.45, obj{"fixed": 5, "min": 8, "max": 44}),
			markers("Cities", "B", false, 0.9, obj{"fixed": 3, "min": 3, "max": 10}),
		},
	}
	return p.transform(obj{"id": "convertFieldType", "options": obj{"conversions": []obj{
		{"targetField": "lat", "destinationType": "number"},
		{"targetField": "lon", "destinationType": "number"},
	}}})
}

func cameras(l *layout) {
	l.section("Cameras & lenses", true)
	l.line(2,
		span(8, count("Makes", "Distinct camera makes in EXIF.", "max(immich_camera_makes)", blue)),
		span(8, count("Models", "Distinct camera models in EXIF.", "max(immich_camera_models)", blue)),
		span(8, count("Lenses", "Distinct lenses in EXIF.", "max(immich_lenses)", blue)),
	)
	const limited = " Empty when the library has more of them than the exporter's FANOUT_LIMIT, 200 by default."
	l.line(11,
		span(8, ranking("Top camera models", "Assets per camera model."+limited,
			"topk(15, max by (model) (immich_assets_by_camera_model))", col("model", "Model"))),
		span(10, ranking("Top lenses", "Assets per lens."+limited,
			"topk(15, max by (lens) (immich_assets_by_lens))", col("lens", "Lens"))),
		span(6, ranking("Camera makes", "Assets per camera make."+limited,
			"max by (make) (immich_assets_by_camera_make)", col("make", "Make"))),
	)
}

func people(l *layout) {
	l.section("People", true)
	l.line(2,
		span(4, count("People", "Recognized people.", "max(immich_people)", blue)),
		span(4, count("Named", "People with a name.", "max(immich_people_named)", blue)),
		span(4, count("Unnamed", "People still to be named.", "max(immich_people_unnamed)", text)),
		span(4, count("Hidden", "People hidden from the people view.", "max(immich_people_hidden)", text)),
		span(4, count("With birthday", "People with a birth date set.", "max(immich_people_with_birthdate)", blue)),
		span(4, count("Named share", "Share of recognized people that have a name.",
			"max(immich_people_named) / clamp_min(max(immich_people), 1)", blue).unit("percentunit").decimals(1)),
	)
	l.line(10,
		span(12, ranking("Top people", "Named people appearing in the most assets. Needs COLLECT_PEOPLE=true.",
			`topk(15, max by (person_id, person) (immich_person_assets{person!="(unnamed)"}))`, col("person", "Person"))),
		span(12, timeseries("Naming progress", "Named versus unnamed people over time.", seriesStyle{stacked: true},
			series("max(immich_people_named)", "Named"), series("max(immich_people_unnamed)", "Unnamed")).
			override("Named", prop("color", fixed(blue))).override("Unnamed", prop("color", fixed(purple)))),
	)
}

func albums(l *layout) {
	l.section("Albums & sharing", true)
	l.line(2,
		span(4, count("Albums", "All albums.", "sum(max by (shared) (immich_albums))", blue)),
		span(4, count("Shared", "Albums shared with other users.", "max(immich_albums_shared)", blue)),
		span(4, count("Private", "Albums not shared with anyone.", "max(immich_albums_not_shared)", blue)),
		span(4, count("Empty", "Albums with no assets.", "max(immich_albums_empty)", text)),
		span(4, count("Average size", "Average assets per album.", "max(immich_album_assets_avg)", blue)),
		span(4, count("Largest", "Assets in the largest album.", "max(immich_album_assets_max)", blue)),
	)
	l.line(10,
		span(12, ranking("Top albums", "Albums with the most assets.",
			"topk(10, max by (album_id, album) (immich_album_top_assets))", col("album", "Album"))),
		span(12, bars("Sharing", "Public share links and their protection, and partners who share their library with you "+
			"(incoming) or see yours (outgoing). Links that never expire turn orange.",
			latest(`max(immich_shared_links{type="ALBUM"})`, "Album links"),
			latest(`max(immich_shared_links{type="INDIVIDUAL"})`, "Asset links"),
			latest("max(immich_albums_with_shared_link)", "Albums with a link"),
			latest("max(immich_shared_links_password_protected)", "With a password"),
			latest("max(immich_shared_links_never_expire)", "Never expire"),
			latest("max(immich_shared_links_expired)", "Expired"),
			latest(`max(immich_partners{direction="incoming"})`, "Incoming partners"),
			latest(`max(immich_partners{direction="outgoing"})`, "Outgoing partners")).
			override("Never expire", flag(orange)...)),
	)
}

func users(l *layout) {
	// Trend last and scoped by refId: merge lets later frames blank it, and one user's table queries would become trends.
	growth := obj{
		"id": "timeSeriesTable", "filter": obj{"id": "byRefId", "options": "I"},
		"options": obj{"I": obj{"timeField": "Time", "stat": "lastNotNull"}},
	}
	l.section("Users & storage", true)
	l.line(6,
		span(8, diskUsage()),
		span(8, diskSpace()),
		span(8, list("Accounts", "Users by status and role.",
			latest("max by (status) (immich_users)", "{{status}}"),
			latest("max by (role) (immich_users_by_role)", "{{role}}s")).
			override("active", prop("displayName", "Active")).
			override("removing", prop("displayName", "Being removed")).
			override("deleted", prop("displayName", "Deleted")).
			override("admins", prop("displayName", "Admins")).
			override("users", prop("displayName", "Users"))),
	)
	l.line(7,
		span(24, table("Users", "Assets and storage per user, how their storage grew over the selected range, how much of "+
			"their quota is used, and their favorites, archive, trash and locked folder. Storage is the size of the "+
			"uploaded originals; the quota also counts the trash.",
			frame("max by (user_id, user) (immich_user_photos)"),
			frame("max by (user_id, user) (immich_user_videos)"),
			frame("max by (user_id, user) (immich_user_usage_bytes)"),
			frame(quotaUsed),
			frame("max by (user_id, user) (immich_user_assets_favorite)"),
			frame("max by (user_id, user) (immich_user_assets_archived)"),
			frame("max by (user_id, user) (immich_user_assets_trashed)"),
			frame("max by (user_id, user) (immich_user_assets_locked)"),
			series("max by (user_id, user) (immich_user_usage_bytes)", "{{user}}")).
			transform(growth, obj{"id": "merge", "options": obj{}}, organize([]string{"Time", "user_id"},
				col("user", "User"), col("Value #A", "Photos"), col("Value #B", "Videos"),
				col("Value #C", "Storage"), col("Trend #I", "Growth"), col("Value #D", "Quota used"),
				col("Value #E", "Favorites"), col("Value #F", "Archived"), col("Value #G", "In trash"),
				col("Value #H", "Locked"))).
			override("Photos", prop("custom.width", 80)).
			override("Videos", prop("custom.width", 80)).
			override("Storage", barCell("bytes")...).
			override("Growth", prop("custom.cellOptions", obj{"type": "sparkline", "hideValue": true}),
				prop("custom.width", 110), prop("color", fixed(blue))).
			override("Quota used", prop("unit", "percentunit"), prop("decimals", 0),
				prop("mappings", valueMappings(when(-1, "Unlimited", text))),
				prop("custom.cellOptions", obj{"type": "color-text"}), prop("color", obj{"mode": "thresholds"}),
				prop("thresholds", steps(text, at(0.9, orange), at(1, red))), prop("custom.width", 110)).
			override("Favorites", prop("custom.width", 90)).
			override("Archived", prop("custom.width", 90)).
			override("In trash", prop("custom.width", 90)).
			override("Locked", prop("custom.width", 90)).
			// An hour per point: storage hardly moves faster, and a finer step than the samples draws no line.
			sortBy(descending("Storage")).every("1h")),
	)
}

// quotaUsed is the used share of each user's quota, and -1 for a user without one.
const quotaUsed = "clamp_max(max by (user_id, user) (immich_user_quota_usage_bytes) / " +
	"clamp_min(max by (user_id, user) (immich_user_quota_bytes), 1), 1) or " +
	"-1 * (max by (user_id, user) (immich_user_quota_unlimited) == 1)"

const (
	diskUsed = "max(immich_storage_used_bytes) / clamp_min(max(immich_storage_size_bytes), 1)"
	// diskFullIn is the seconds until the volume fills up at its average growth over the last week, and Inf while it
	// isn't growing; without storage metrics it stays empty rather than claiming the volume isn't filling.
	// The growth is read from the aggregate, which a restarted exporter's new series doesn't reset.
	diskFullIn = "max(immich_storage_available_bytes) / (deriv(max(immich_storage_used_bytes)[7d:1h]) > 0)" +
		" or (max(immich_storage_available_bytes) + Inf)"
)

// diskLevels end in red where ImmichStorageLow fires.
var diskLevels = []level{at(0.9, orange), at(0.95, red)}

// fullIn shows a forecast in seconds as the time left: red within a month, orange within a quarter, and Not filling
// from a century on, which includes the Inf of a volume that isn't growing.
func fullIn() []obj {
	return []obj{
		prop("unit", duration), prop("decimals", 0), prop("color", obj{"mode": "thresholds"}),
		prop("thresholds", steps(red, at(30*day, orange), at(90*day, text))),
		prop("mappings", valueMappings(whenFrom(100*365*day, "Not filling", text), noData())),
	}
}

func diskUsage() *panel {
	return gauge("Disk usage", "Used share of the volume that holds the library, and its trend over the selected range.",
		series(diskUsed, "Used")).
		unit("percentunit").decimals(1).set("min", 0).set("max", 1).thresholds(green, diskLevels...)
}

func diskSpace() *panel {
	return list("Disk space", "Used, free and total space on the library volume, and when it fills up at "+
		"the past week's growth rate.",
		latest("max(immich_storage_used_bytes)", "Used"),
		latest("max(immich_storage_available_bytes)", "Free"),
		latest("max(immich_storage_size_bytes)", "Total"),
		latest(diskFullIn, "Full in")).
		unit("bytes").override("Full in", fullIn()...)
}

// stage is a box of the pipeline: an Immich queue, or the uploads that start the pipeline, and the boxes it feeds.
type stage struct {
	name, field string
	col         int
	row         float64
	feeds       []string
}

// pipelineStages follow an upload through Immich's processing queues in the order Immich chains their jobs.
var pipelineStages = []stage{
	{"Uploads · 1h", "uploads", 0, 1.5, []string{"Metadata"}},
	{"Metadata", "metadataExtraction", 1, 1.5, []string{"Storage template"}},
	{"Storage template", "storageTemplateMigration", 2, 1.5, []string{"Thumbnails"}},
	{"Thumbnails", "thumbnailGeneration", 3, 1.5, []string{"Smart search", "Faces", "OCR", "Transcoding"}},
	{"Smart search", "smartSearch", 4, 0, []string{"Duplicates"}},
	{"Faces", "faceDetection", 4, 1, []string{"Recognition"}},
	{"OCR", "ocr", 4, 2, nil},
	{"Transcoding", "videoConversion", 4, 3, nil},
	{"Duplicates", "duplicateDetection", 5, 0, nil},
	{"Recognition", "facialRecognition", 5, 1, nil},
}

// pipeline draws pipelineStages. A box shows its queue's backlog, or a dash for a queue the server doesn't have, and
// turns blue while there is a backlog; the link into a queue moves while that queue is running, so the panel is still
// when Immich is idle.
func pipeline() *panel {
	field := map[string]string{}
	for _, s := range pipelineStages {
		field[s.name] = s.field
	}
	const width, height = 13.6, 20.5
	var elements []obj
	for _, s := range pipelineStages {
		left, top := 1+16.6*float64(s.col), 3+24.5*s.row
		box := element("rectangle", s.name, scaled(left, top, width, height), obj{"text": obj{"mode": "fixed", "fixed": ""}})
		box["background"] = obj{"color": fieldColor(s.field, "transparent")}
		box["border"] = obj{"color": fieldColor(s.field+" outline", faint), "width": 1, "radius": 8}
		var links []obj
		for _, next := range s.feeds {
			// Canvas animates a link always or never, so the moving one stays transparent until its queue runs.
			flow := link(next, fieldColor(field[next]+" running", "transparent"), 3)
			flow["lineStyle"] = obj{"style": "dashed", "animate": true}
			links = append(links, link(next, obj{"fixed": faint}, 1.5), flow)
		}
		if links != nil {
			box["connections"] = links
		}
		// Name over count rather than side by side, so a phone-width panel doesn't overlap them.
		elements = append(elements, box,
			label(s.name+" label", s.name, 13, "center", scaled(left, top+1, width, 9)),
			reading(s.name+" backlog", s.field, "", "–", 20, "center", scaled(left, top+9.5, width, 10)))
	}
	const backlog = `sum by (queue) (max by (queue, state) (immich_job_queue{state=~"waiting|delayed|active"}))`
	const uploads = "clamp_min(sum(max by (type) (immich_assets)) - sum(max by (type) (min_over_time(immich_assets[1h]))), 0)"
	return canvas("Pipeline", "How an upload moves through Immich's processing queues, in the order Immich runs them. "+
		"Each box shows the jobs waiting or running in its queue and turns blue while there are any; the link into a "+
		"queue moves while that queue is running. Uploads counts assets added in the last hour.",
		elements,
		latest(backlog, "{{queue}}"),
		latest(backlog, "{{queue}} outline"),
		latest(`max by (queue) (immich_job_queue{state="active"})`, "{{queue}} running"),
		latest(uploads, "uploads"),
		latest(uploads, "uploads outline")).
		unit("short").decimals(0).thresholds("transparent", at(1, tint)).
		overrideMatching(".* outline$", prop("thresholds", steps(faint, at(1, blue)))).
		overrideMatching(".* running$", prop("thresholds", steps("transparent", at(1, blue))))
}

func jobs(l *layout) {
	l.section("Jobs", true)
	l.line(10, span(24, pipeline()))
	l.line(9,
		span(24, timeseries("Backlog over time", "Jobs queued (waiting or delayed) and running, summed over every queue.",
			seriesStyle{},
			series(`sum(max by (queue, state) (immich_job_queue{state=~"waiting|delayed"}))`, "Queued"),
			series(`sum(max by (queue, state) (immich_job_queue{state="active"}))`, "Running")).
			override("Queued", prop("color", fixed(blue))).override("Running", prop("color", fixed(green)))),
	)
	l.line(8, span(24, queues()))
}

func queues() *panel {
	// The paused switch joins the job counts as one more state, so it gets a column of its own.
	const states = `max by (queue, state) (immich_job_queue)` +
		` or label_replace(max by (queue) (immich_job_queue_paused), "state", "switch", "", "")`
	columns := []column{col(`queue\state`, "Queue"), col("switch", "Status")}
	for _, s := range []string{"waiting", "active", "delayed", "failed", "paused", "completed"} {
		columns = append(columns, col(s, string(s[0]-'a'+'A')+s[1:]))
	}
	return table("Queues", "Every queue by state, as Immich reports it. Zeros show as a dash; failed jobs turn red. A queue "+
		"that an admin has paused keeps its jobs until it is resumed.",
		frame(states)).mappings(when(0, "–", "")).
		transform(obj{"id": "groupingToMatrix", "options": obj{
			"columnField": "state", "rowField": "queue", "valueField": "Value", "emptyValue": "zero",
		}}, organize(nil, columns...)).
		override("Queue", prop("custom.width", 190)).
		override("Status", prop("custom.cellOptions", obj{"type": "color-text"}), prop("custom.align", "left"),
			prop("mappings", valueMappings(when(0, "Open", text), when(1, "Paused", orange)))).
		override("Failed", append([]obj{prop("custom.cellOptions", obj{"type": "color-text"})}, alarm(red)...)...).
		sortBy(descending("Waiting"))
}

func server(l *layout) {
	l.section("Server & exporter", true)
	l.line(4, span(24, serverInfo()))
	l.line(8,
		span(6, timeseries("Refresh duration", "How long exporter refreshes of the Immich API take: the average "+
			"and the slowest per interval.", seriesStyle{},
			series("max(avg_over_time(immich_exporter_last_scrape_duration_seconds[$__interval]))", "Typical"),
			series("max(max_over_time(immich_exporter_last_scrape_duration_seconds[$__interval]))", "Slowest")).
			unit("s").every("10m").
			override("Typical", prop("color", fixed(blue))).
			override("Slowest", prop("color", fixed(text)), prop("custom.fillOpacity", 0),
				prop("custom.lineStyle", obj{"fill": "dash", "dash": []int{6, 4}}))),
		span(6, timeseries("Collector errors", "Exporter collector runs that failed, per interval (at least an hour). "+
			"A refresh that cannot reach Immich counts once.",
			seriesStyle{noLegend: true, bars: true},
			series("sum(increase(immich_exporter_scrape_errors_total[$__interval]))", "Errors")).color(red).every("1h")),
		span(12, collectors()),
	)
	l.line(5,
		span(6, integrity()),
		span(6, backups()),
		span(12, futoBackups()),
	)
	l.line(5,
		span(12, features()),
		span(6, list("Settings", "Server settings that shape retention and face grouping.",
			latest("max(immich_config_trash_days)", "Trash kept for"),
			latest("max(immich_config_user_delete_delay_days)", "Deleted users kept for"),
			latest("max(immich_config_min_faces)", "A person needs")).
			unit("suffix: days").override("A person needs", prop("unit", "suffix: faces"))),
		span(6, list("Access & automation", "Sessions and API keys of the API key's owner, and Immich's workflows and plugins.",
			latest("max(immich_sessions)", "Sessions"),
			latest("max(immich_api_keys)", "API keys"),
			latest("sum(max by (enabled) (immich_workflows))", "Workflows"),
			latest("max(immich_plugins)", "Plugins"))),
	)
}

// serverInfo is one line about what runs: Immich and its media tooling, since when, and the exporter.
func serverInfo() *panel {
	age := func(more ...obj) []obj {
		return append([]obj{prop("unit", duration), prop("decimals", 0), prop("custom.align", "left")}, more...)
	}
	const wide = 120 // a fixed width: a higher minimum would widen the table on a laptop
	return table("Server", "The Immich build and its media tooling, how long this version has been running, the age of "+
		"Immich's last check for new releases (orange after a week, when the update status is withheld as stale), and the "+
		"version of immich-exporter.",
		frame("max by (version, build, nodejs, ffmpeg, imagemagick, libvips, exiftool) (immich_server_info)"),
		frame("time() - max(immich_server_version_installed_timestamp_seconds)"),
		frame("time() - max(immich_server_version_check_timestamp_seconds)"),
		frame(`max by (exporter) (label_replace(immich_exporter_build_info, "exporter", "$1", "version", "(.+)"))`)).
		unit("string").
		transform(obj{"id": "merge", "options": obj{}}, organize([]string{"Time", "Value #A", "Value #D"},
			col("version", "Immich"), col("Value #B", "Running for"), col("Value #C", "Release check"),
			col("exporter", "Exporter"), col("build", "Build"), col("nodejs", "Node.js"), col("ffmpeg", "FFmpeg"),
			col("imagemagick", "ImageMagick"), col("libvips", "libvips"), col("exiftool", "ExifTool"))).
		override("Running for", age()...).
		override("Release check", age(prop("custom.width", wide), prop("custom.cellOptions", obj{"type": "color-text"}),
			prop("color", obj{"mode": "thresholds"}), prop("thresholds", steps(text, at(7*day, orange))))...).
		override("Build", prop("custom.width", wide)).
		override("ImageMagick", prop("custom.width", wide))
}

// feature is a switch of Immich: the flag it reports, and what people call it.
type feature struct{ flag, name string }

// serverFeatures groups Immich's switches by what they serve: finding things, the library, and access.
var serverFeatures = [][]feature{
	{
		{"search", "Search"},
		{"smart_search", "Smart search"},
		{"ocr", "OCR"},
		{"facial_recognition", "Facial recognition"},
		{"import_faces", "Import faces"},
		{"duplicate_detection", "Duplicates"},
	},
	{
		{"map", "Map"},
		{"reverse_geocoding", "Geocoding"},
		{"trash", "Trash"},
		{"sidecar", "Sidecar files"},
		{"realtime_transcoding", "Live transcoding"},
		{"backups", "FUTO Backups"},
	},
	{
		{"password_login", "Password login"},
		{"oauth", "OAuth"},
		{"oauth_auto_launch", "OAuth auto launch"},
		{"email", "Email"},
		{"config_file", "Config file"},
		{"licensed", "Licensed"},
	},
}

// features is a checklist: a green tick is on, a muted dash is off, and no mark means this Immich doesn't have it.
func features() *panel {
	var elements []obj
	width := 100 / float64(len(serverFeatures))
	for i, group := range serverFeatures {
		height := 100 / float64(len(group))
		for j, f := range group {
			left, top := width*float64(i), height*float64(j)
			elements = append(elements,
				reading(f.name+" mark", f.flag, f.flag, " ", 15, "center", scaled(left, top, 4, height)),
				label(f.name, f.name, 13, "left", scaled(left+4.5, top, width-4.5, height), fieldColor(f.flag+" name", muted)))
		}
	}
	const flags = `max by (feature) (immich_server_feature)` +
		` or label_replace(max(immich_server_licensed), "feature", "licensed", "", "")`
	return canvas("Features", "What is switched on in Immich. FUTO Backups is always on from Immich 4; the FUTO backups "+
		"panel shows whether any backup is set up.", elements,
		latest(flags, "{{feature}}"), latest(flags, "{{feature}} name")).
		overrideMatching("^[a-z_]+$", prop("mappings", valueMappings(when(0, "–", muted), when(1, "✓", green)))).
		overrideMatching("^.* name$", prop("thresholds", steps(muted, at(1, text))))
}

// integrity shows what Immich's own integrity checks flagged on their latest run.
func integrity() *panel {
	found := func(color string) obj { return prop("thresholds", steps(muted, at(1, color))) }
	return list("Integrity checks", "Files Immich's integrity checks flagged on their latest run: originals missing "+
		"on disk, originals whose checksum changed, and files in the library folders Immich doesn't track. Offline assets "+
		"are files of an external library that are gone.",
		latest(`max(immich_integrity_issues{type="missing_file"})`, "Missing files"),
		latest(`max(immich_integrity_issues{type="checksum_mismatch"})`, "Changed files"),
		latest(`max(immich_integrity_issues{type="untracked_file"})`, "Untracked files"),
		latest("max(immich_assets_offline)", "Offline assets")).
		override("Missing files", found(red)).override("Changed files", found(red)).
		override("Untracked files", found(orange)).override("Offline assets", found(red))
}

func backups() *panel {
	return list("Database backups", "Database backups in Immich's backups folder, and the age and size of the newest. "+
		"Immich writes one every night unless its backup job is disabled; the age turns orange after 26 hours.",
		latest("max(immich_database_backups)", "Backups"),
		latest("max(immich_database_backups_size_bytes)", "Total size"),
		latest("time() - max(immich_database_backup_last_timestamp_seconds)", "Newest"),
		latest("max(immich_database_backup_last_size_bytes)", "Newest size")).
		override("Backups", prop("thresholds", steps(orange, at(1, text)))).
		override("Total size", prop("unit", "bytes")).
		override("Newest size", prop("unit", "bytes")).
		override("Newest", prop("unit", duration), prop("decimals", 0), prop("color", obj{"mode": "thresholds"}),
			prop("thresholds", steps(text, at(26*hour, orange), at(3*day, red))))
}

// futoBackups tells whether anything is backed up, which Immich 4's always enabled feature does not.
func futoBackups() *panel {
	const missing = "–"
	return table("FUTO backups", "Backups set up in Immich's FUTO Backups (Immich 4+): how the latest run ended, how long "+
		"ago, and the size of the repository. The age turns orange after 8 days, which leaves room for a weekly schedule.",
		frame("max by (backup_id, backup, status) (immich_futo_backup_last_status) == 1"),
		frame("time() - max by (backup_id, backup) (immich_futo_backup_last_timestamp_seconds)"),
		frame("max by (backup_id, backup) (immich_futo_backup_size_bytes)")).
		set("noValue", "No backup set up").
		transform(obj{"id": "merge", "options": obj{}}, organize([]string{"Time", "backup_id", "Value #A"},
			col("backup", "Backup"), col("status", "Last run"), col("Value #B", "Age"), col("Value #C", "Size"))).
		override("Last run", prop("custom.cellOptions", obj{"type": "color-text"}),
			prop("mappings", valueMappings(whenText("complete", "Complete", green), whenText("warn", "Warnings", orange),
				whenText("failed", "Failed", red), whenText("cancelled", "Canceled", orange),
				whenText("incomplete", "Incomplete", orange), whenText("never", "Never", orange)))).
		override("Age", prop("unit", duration), prop("decimals", 0), prop("noValue", missing),
			prop("custom.cellOptions", obj{"type": "color-text"}), prop("color", obj{"mode": "thresholds"}),
			prop("thresholds", steps(text, at(8*day, orange)))).
		override("Size", prop("unit", "bytes"), prop("noValue", missing))
}

// collectors lists every exporter collector by how its latest run went: the failing ones, then the slowest.
func collectors() *panel {
	return table("Collectors", "Each exporter collector's latest run: whether it got its data, and how long it took. "+
		"A failing collector usually means the API key lacks that permission or the Immich version lacks the endpoint; "+
		"the exporter log names which.",
		frame("max by (collector) (immich_exporter_collector_success)"),
		frame("max by (collector) (immich_exporter_collector_duration_seconds)")).
		transform(obj{"id": "merge", "options": obj{}}, organize([]string{"Time"},
			col("collector", "Collector"), col("Value #A", "Status"), col("Value #B", "Duration"))).
		override("Status", prop("mappings", valueMappings(when(0, "Failing", red), when(1, "OK", green))),
			prop("custom.cellOptions", obj{"type": "color-text"}), prop("custom.width", 80)).
		override("Duration", barCell("s")...).
		sortBy(ascending("Status"), descending("Duration"))
}

func more(l *layout) {
	l.section("More", true)
	l.line(5,
		span(8, list("Organization", "Tags, memories and pinned albums.",
			latest("max(immich_tags)", "Tags"),
			latest("max(immich_tags_root)", "Top-level tags"),
			latest("max(immich_memories)", "Memories"),
			latest("max(immich_albums_pinned)", "Pinned albums"))),
		span(8, list("Duplicates & stacks", "Duplicates Immich found, and assets grouped into stacks.",
			latest("max(immich_duplicate_sets)", "Duplicate groups"),
			latest("max(immich_duplicate_assets)", "Duplicate assets"),
			latest("max(immich_stacks)", "Stacks"),
			latest("max(immich_stacked_assets)", "Stacked assets"))),
		span(8, list("External libraries", "Folders Immich reads without importing them. Offline assets are missing on disk.",
			latest("max(immich_libraries)", "Libraries"),
			latest("sum(max by (library_id) (immich_library_assets))", "Assets"),
			latest("sum(max by (library_id) (immich_library_usage_bytes))", "Size"),
			latest("max(immich_assets_offline)", "Offline assets")).
			override("Size", prop("unit", "bytes")).
			override("Offline assets", prop("thresholds", steps(muted, at(1, red))))),
	)
	l.line(6,
		span(12, fileSizes()),
		span(12, bars("Star ratings", "Rated assets by star rating. Unrated assets are left out so the scale stays readable.",
			latest(`max by (rating) (immich_assets_by_rating{rating!="unrated"})`, "{{rating}} ★")).
			color(gold).thresholds(gold)),
	)
}

// fileSizes keeps the buckets in size order, which one query by label would sort as text.
func fileSizes() *panel {
	buckets := []struct{ size, legend string }{
		{"0-1MiB", "Under 1 MiB"},
		{"1-5MiB", "1–5 MiB"},
		{"5-20MiB", "5–20 MiB"},
		{"20-100MiB", "20–100 MiB"},
		{"100MiB-1GiB", "100 MiB–1 GiB"},
		{"1GiB+", "Over 1 GiB"},
		{"unknown", "Unknown size"},
	}
	var targets []target
	for _, b := range buckets {
		targets = append(targets, latest(`max(immich_assets_by_file_size{size="`+b.size+`"})`, b.legend))
	}
	return bars("File sizes", "The API key owner's visible assets (timeline and archive) by the size of their "+
		"original file (Immich 3.2+).", targets...)
}
