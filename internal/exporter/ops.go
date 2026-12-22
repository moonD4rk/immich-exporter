package exporter

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// opsSnap is Immich's own upkeep: its integrity checks, database backups and FUTO Backups.
type opsSnap struct {
	integrity                       map[string]float64 // report type -> flagged files
	backups, backupsBytes           float64
	backupsOK                       bool
	lastBackupUnix, lastBackupBytes opt
	futoBackups                     []futoBackup
	futoOK                          bool
}

// futoBackup is a repository FUTO Backups fills from this server, and how its latest finished run went.
type futoBackup struct {
	id, name                      string
	status                        string
	lastUnix, seconds, storedSize opt
}

// futoNever is the status of a backup without a finished run.
const futoNever = "never"

var futoStatuses = []string{"complete", "warn", "failed", "cancelled", "incomplete", futoNever}

var (
	// integrity checks & backups (admin)
	dIntegrity      = groupUpkeep.desc("integrity_issues", "Files flagged by Immich's latest integrity checks, by report type.", "type")
	dBackups        = groupUpkeep.desc("database_backups", "Database backups in Immich's backups folder.")
	dBackupsSize    = groupUpkeep.desc("database_backups_size_bytes", "Total size of the database backups in Immich's backups folder.")
	dBackupLast     = groupUpkeep.desc("database_backup_last_timestamp_seconds", "Unix time of the newest database backup, read from its file name.")
	dBackupLastSize = groupUpkeep.desc("database_backup_last_size_bytes", "Size of the newest database backup, in bytes.")
	dFutoBackups    = groupUpkeep.desc("futo_backups", "Backups set up in Immich's FUTO Backups, without repositories this server only restores from (Immich 4+).")
	dFutoStatus     = groupUpkeep.desc("futo_backup_last_status", "1 for how the backup's latest finished run ended, 0 for the other outcomes: complete, warn, failed, cancelled, incomplete, or never before the first run.", "backup_id", "backup", "status")
	dFutoLast       = groupUpkeep.desc("futo_backup_last_timestamp_seconds", "Unix time the backup's latest run ended, whatever its outcome.", "backup_id", "backup")
	dFutoDuration   = groupUpkeep.desc("futo_backup_last_duration_seconds", "Duration of the backup's latest run, in seconds.", "backup_id", "backup")
	dFutoSize       = groupUpkeep.desc("futo_backup_size_bytes", "Size of the backup's repository, in bytes; absent until Immich has measured it.", "backup_id", "backup")
)

// collectIntegrity reads the files Immich's own integrity checks (Immich 3+) flagged on their latest run.
func (p *poller) collectIntegrity(ctx context.Context, s *snapshot) error {
	var summary map[string]float64
	if err := p.c.Get(ctx, "/admin/integrity/summary", &summary); err != nil {
		return err
	}
	maps.Copy(s.ops.integrity, summary)
	return nil
}

// backupStamp is the local time Immich writes into a backup's file name, e.g.
// immich-db-backup-20261022T020000-v3.3.3-pg18.6.sql.gz; an uploaded backup
// may carry a prefix before it.
var backupStamp = regexp.MustCompile(`immich-db-backup-(\d{8}T\d{6})-`)

// collectBackups lists the database backups Immich (2.5+) keeps.
func (p *poller) collectBackups(ctx context.Context, s *snapshot) error {
	var res struct {
		Backups []struct {
			Filename string  `json:"filename"`
			Filesize float64 `json:"filesize"`
			Timezone string  `json:"timezone"`
		} `json:"backups"`
	}
	if err := p.c.Get(ctx, "/admin/database-backups", &res); err != nil {
		return err
	}
	o := &s.ops
	o.backupsOK = true
	o.backups = float64(len(res.Backups))
	var newest time.Time
	for _, b := range res.Backups {
		o.backupsBytes += b.Filesize
		if t, ok := backupTime(b.Filename, b.Timezone); ok && t.After(newest) {
			newest = t
			o.lastBackupBytes = set(b.Filesize)
		}
	}
	if !newest.IsZero() {
		o.lastBackupUnix = set(float64(newest.Unix()))
	}
	return nil
}

// backupTime reads when Immich wrote a backup from its file name, stamped in
// the server's time zone; an unknown zone falls back to UTC.
func backupTime(name, zone string) (time.Time, bool) {
	m := backupStamp.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, false
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.UTC
	}
	t, err := time.ParseInLocation("20060102T150405", m[1], loc)
	return t, err == nil
}

// collectFutoBackups reads an API that Immich leaves out of its OpenAPI spec, so the drift check can't watch it.
func (p *poller) collectFutoBackups(ctx context.Context, s *snapshot) error {
	var res struct {
		Repositories []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			Configuration *struct {
				RestoreOnly bool `json:"restoreOnly"`
			} `json:"configuration"`
			Metrics struct {
				SizeBytes float64 `json:"sizeBytes"`
			} `json:"metrics"`
			BackupState struct {
				Last *struct {
					Status   string    `json:"status"`
					At       time.Time `json:"at"`
					Duration *float64  `json:"duration"` // milliseconds
				} `json:"last"`
			} `json:"backupState"`
		} `json:"repositories"`
	}
	if err := p.c.Get(ctx, "/futo-backups/repository", &res); err != nil {
		return err
	}
	o := &s.ops
	o.futoOK = true
	for _, r := range res.Repositories {
		// A repository without a configuration belongs to another server on the same FUTO account.
		if r.Configuration == nil || r.Configuration.RestoreOnly {
			continue
		}
		b := futoBackup{id: r.ID, name: r.Name, status: futoNever}
		if last := r.BackupState.Last; last != nil {
			b.status, b.lastUnix = last.Status, set(float64(last.At.Unix()))
			if last.Duration != nil {
				b.seconds = set(*last.Duration / 1000)
			}
		}
		if r.Metrics.SizeBytes > 0 {
			b.storedSize = set(r.Metrics.SizeBytes)
		}
		o.futoBackups = append(o.futoBackups, b)
	}
	return nil
}

func emitFutoBackups(ch chan<- prometheus.Metric, o *opsSnap) {
	if !o.futoOK {
		return
	}
	emit(ch, dFutoBackups, float64(len(o.futoBackups)))
	for _, b := range o.futoBackups {
		statuses := futoStatuses
		if !slices.Contains(statuses, b.status) {
			statuses = append(slices.Clone(statuses), b.status)
		}
		for _, st := range statuses {
			emit(ch, dFutoStatus, boolf(st == b.status), b.id, b.name, st)
		}
		emitOpt(ch, dFutoLast, b.lastUnix, b.id, b.name)
		emitOpt(ch, dFutoDuration, b.seconds, b.id, b.name)
		emitOpt(ch, dFutoSize, b.storedSize, b.id, b.name)
	}
}

func emitOps(ch chan<- prometheus.Metric, s *snapshot) {
	o := &s.ops
	for t, v := range o.integrity {
		emit(ch, dIntegrity, v, t)
	}
	if o.backupsOK {
		emit(ch, dBackups, o.backups)
		emit(ch, dBackupsSize, o.backupsBytes)
	}
	emitOpt(ch, dBackupLast, o.lastBackupUnix)
	emitOpt(ch, dBackupLastSize, o.lastBackupBytes)
	emitFutoBackups(ch, o)
}
