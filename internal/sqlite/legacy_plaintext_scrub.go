package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cpa-key-billing/internal/billing"
)

// One-time physical scrub of legacy plaintext (stage-2 review S2-D1).
//
// Builds before the current schema 35 migration dropped the restore_secret /
// restore_groups_json columns with secure_delete OFF. Checkpointing the WAL
// (c674cb9) moves those pages into the main file, but the old bytes stay in the
// unallocated space inside pages, which only a rebuild (VACUUM) rewrites. With
// scrub_legacy_plaintext: once (the default) every database is rebuilt once, on the
// first open that finds no completion marker.

const (
	// legacyPlaintextScrubMarkerKey is the plugin_maintenance row written after a
	// successful scrub. It lives inside the database, so it travels with copies and
	// backups of the file.
	legacyPlaintextScrubMarkerKey = "legacy_plaintext_scrub"
	// legacyPlaintextScrubFormat identifies the scrub procedure; bump it only if the
	// scrub must run again on databases an earlier procedure already marked.
	legacyPlaintextScrubFormat = 1
)

// normalizeScrubMode maps the empty value to the default, once.
func normalizeScrubMode(mode billing.ScrubLegacyPlaintext) (billing.ScrubLegacyPlaintext, error) {
	switch billing.ScrubLegacyPlaintext(strings.ToLower(strings.TrimSpace(string(mode)))) {
	case "", billing.ScrubLegacyPlaintextOnce:
		return billing.ScrubLegacyPlaintextOnce, nil
	case billing.ScrubLegacyPlaintextOff:
		return billing.ScrubLegacyPlaintextOff, nil
	}
	return "", fmt.Errorf("scrub_legacy_plaintext must be once or off")
}

// OpenOptions selects optional behavior of Open. The zero value uses the defaults.
type OpenOptions struct {
	// ScrubLegacyPlaintext is the plugin's scrub_legacy_plaintext setting; empty means once.
	ScrubLegacyPlaintext billing.ScrubLegacyPlaintext
}

// availableDiskBytes reports the free space available to this user on the file system
// holding dir. Tests replace it to simulate a full disk.
var availableDiskBytes = diskAvailable

// scrubLegacyPlaintext runs the one-time scrub unless it is off or already recorded.
// It never fails Open: a skipped or failed scrub leaves no marker and is retried on the
// next open. It runs inside Open, after migration and the post-migration checkpoint,
// while this process holds only the plugin's own connection.
func (d *DB) scrubLegacyPlaintext(mode billing.ScrubLegacyPlaintext) {
	if mode == billing.ScrubLegacyPlaintextOff {
		return
	}
	done, err := d.legacyPlaintextScrubRecorded()
	if err != nil {
		d.recordLegacyPlaintextScrubWarning(fmt.Errorf("read completion marker: %w", err))
		return
	}
	if done {
		return
	}
	if needed, free, ok := d.scrubDiskSpace(); ok && free < needed {
		d.recordLegacyPlaintextScrubWarning(fmt.Errorf("not enough free disk space: %d bytes available, about %d needed", free, needed))
		return
	}
	if err := d.rebuildDatabaseFiles(); err != nil {
		d.recordLegacyPlaintextScrubWarning(err)
		return
	}
	if err := d.recordLegacyPlaintextScrub(); err != nil {
		d.recordLegacyPlaintextScrubWarning(fmt.Errorf("write completion marker: %w", err))
	}
}

// rebuildDatabaseFiles rewrites the whole database (VACUUM) and moves the result from
// the WAL into the main file (checkpoint TRUNCATE), with secure_delete on so freed
// content is zeroed. In WAL mode VACUUM writes the rebuilt database to the -wal file,
// so the checkpoint is what replaces the old main-file pages.
func (d *DB) rebuildDatabaseFiles() error {
	var previous int
	if err := d.db.QueryRow(`PRAGMA secure_delete`).Scan(&previous); err != nil {
		return fmt.Errorf("read secure_delete: %w", err)
	}
	if _, err := d.db.Exec(`PRAGMA secure_delete = ON`); err != nil {
		return fmt.Errorf("enable secure_delete: %w", err)
	}
	defer func() {
		if previous != 1 {
			_, _ = d.db.Exec(fmt.Sprintf(`PRAGMA secure_delete = %d`, previous))
		}
	}()
	if _, err := d.db.Exec(`VACUUM`); err != nil {
		return fmt.Errorf("rebuild (VACUUM): %w", err)
	}
	if err := d.checkpointTruncate(); err != nil {
		return err
	}
	return nil
}

// scrubDiskSpace estimates the free space VACUUM needs: the rebuilt database is about
// the size of the live data and is written to the WAL next to the database, so about
// one database size (main file plus WAL) of free space. ok is false when the free
// space cannot be determined; the scrub then relies on VACUUM failing cleanly.
func (d *DB) scrubDiskSpace() (needed, free uint64, ok bool) {
	for _, name := range []string{d.path, d.path + "-wal"} {
		if info, err := os.Stat(name); err == nil && info.Size() > 0 {
			needed += uint64(info.Size())
		}
	}
	free, ok = availableDiskBytes(filepath.Dir(d.path))
	return needed, free, ok
}

func (d *DB) legacyPlaintextScrubRecorded() (bool, error) {
	var exists int
	if err := d.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'plugin_maintenance'`).Scan(&exists); err != nil {
		return false, err
	}
	if exists == 0 {
		return false, nil
	}
	var value string
	err := d.db.QueryRow(`SELECT value FROM plugin_maintenance WHERE key = ?`, legacyPlaintextScrubMarkerKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// recordLegacyPlaintextScrub stores the completion marker with the time and the schema
// version, then checkpoints so the marker is in the main file as well.
func (d *DB) recordLegacyPlaintextScrub() error {
	value := fmt.Sprintf("format=%d;schema=%d;completed_at=%s", legacyPlaintextScrubFormat, schemaVersion, time.Now().UTC().Format(time.RFC3339))
	if err := d.transact(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS plugin_maintenance (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL DEFAULT ''
		)`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO plugin_maintenance(key, value) VALUES(?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, legacyPlaintextScrubMarkerKey, value)
		return err
	}); err != nil {
		return err
	}
	return d.checkpointTruncate()
}

// recordLegacyPlaintextScrubWarning reports a skipped or failed scrub in the plugin log.
// Startup continues; the missing marker makes the next open retry.
func (d *DB) recordLegacyPlaintextScrubWarning(cause error) {
	now := time.Now()
	entry := billing.PluginLog{At: now, Level: billing.PluginLogError, Message: fmt.Sprintf(
		"Could not scrub freed space that may hold legacy plaintext API keys from the billing database %s; the plugin keeps running and retries on the next start: %v", d.path, cause)}
	if err := d.AppendPluginLog(entry, now.Add(-billing.PluginLogRetention)); err != nil {
		fmt.Fprintf(os.Stderr, "cpa-key-billing: %s (plugin log write failed: %v)\n", entry.Message, err)
	}
}
