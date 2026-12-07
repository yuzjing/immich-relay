// internal/app/db.go
package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/yuzjing/immich-relay/internal/config"
	_ "modernc.org/sqlite"
)

type dbExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS batches (
	seq          INTEGER PRIMARY KEY AUTOINCREMENT,
	user_slug    TEXT NOT NULL DEFAULT 'default',
	status       TEXT NOT NULL,
	actor        TEXT NOT NULL,
	policy       TEXT NOT NULL DEFAULT '',
	created_at   TEXT NOT NULL,
	committed_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS batch_items (
	row_id          INTEGER PRIMARY KEY AUTOINCREMENT,
	user_slug       TEXT NOT NULL DEFAULT 'default',
	batch_seq       INTEGER NOT NULL REFERENCES batches(seq),
	asset_id        TEXT NOT NULL,
	virtual_name    TEXT NOT NULL,
	original_name   TEXT NOT NULL,
	media_type      TEXT NOT NULL,
	visibility      TEXT NOT NULL DEFAULT 'timeline',
	live_video_id   TEXT NOT NULL DEFAULT '',
	is_live         INTEGER NOT NULL DEFAULT 0,
	force_transcode INTEGER NOT NULL DEFAULT 0,
	origin_row_id   INTEGER NOT NULL DEFAULT 0,
	repair_spec     TEXT NOT NULL DEFAULT '',
	cache_path      TEXT NOT NULL DEFAULT '',
	transcode_info  TEXT NOT NULL DEFAULT '',
	size_bytes      INTEGER NOT NULL,
	file_created_at TEXT NOT NULL,
	state           TEXT NOT NULL,
	queued_at       TEXT NOT NULL,
	pulled_at       TEXT NOT NULL DEFAULT '',
	freed_at        TEXT NOT NULL DEFAULT '',
	synced_at       TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_batch_items_seq ON batch_items(batch_seq);
CREATE INDEX IF NOT EXISTS idx_batch_items_asset ON batch_items(asset_id);
CREATE INDEX IF NOT EXISTS idx_batch_items_state ON batch_items(state);
CREATE INDEX IF NOT EXISTS idx_batch_items_synced_at ON batch_items(synced_at);

CREATE TABLE IF NOT EXISTS audit_events (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	user_slug  TEXT NOT NULL DEFAULT 'default',
	created_at TEXT NOT NULL,
	action     TEXT NOT NULL,
	actor      TEXT NOT NULL,
	batch_seq  INTEGER NOT NULL DEFAULT 0,
	asset_id   TEXT NOT NULL DEFAULT '',
	detail     TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS transfer_buckets (
	bucket_ts INTEGER PRIMARY KEY,
	bytes     INTEGER NOT NULL
);
`

func openRelayDB(dbPath string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 失败: %w", err)
	}
	db.SetMaxOpenConns(1)

	for _, p := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=10000;",
		"PRAGMA foreign_keys=ON;",
	} {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, fmt.Errorf("执行 %s 失败: %w", p, err)
		}
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化表结构失败: %w", err)
	}

	for _, tbl := range []string{"batches", "batch_items", "audit_events"} {
		if err := ensureColumn(db, tbl, "user_slug", "TEXT NOT NULL DEFAULT 'default'"); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := ensureColumn(db, "batches", "policy", "TEXT NOT NULL DEFAULT ''"); err != nil {
		db.Close()
		return nil, err
	}
	for _, col := range [][2]string{
		{"visibility", "TEXT NOT NULL DEFAULT 'timeline'"},
		{"live_video_id", "TEXT NOT NULL DEFAULT ''"},
		{"is_live", "INTEGER NOT NULL DEFAULT 0"},
		{"force_transcode", "INTEGER NOT NULL DEFAULT 0"},
		{"origin_row_id", "INTEGER NOT NULL DEFAULT 0"},
		{"repair_spec", "TEXT NOT NULL DEFAULT ''"},
		{"cache_path", "TEXT NOT NULL DEFAULT ''"},
		{"transcode_info", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := ensureColumn(db, "batch_items", col[0], col[1]); err != nil {
			db.Close()
			return nil, err
		}
	}

	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_batches_user ON batches(user_slug)`)
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_batch_items_user ON batch_items(user_slug)`)
	return db, nil
}

func ensureColumn(db *sql.DB, table, col, def string) error {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return err
	}
	defer rows.Close()

	var (
		cid       int
		name      string
		ctype     string
		notnull   int
		dfltValue sql.NullString
		pk        int
	)
	for rows.Next() {
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err != nil {
			return err
		}
		if name == col {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, col, def))
	return err
}

func nowStr() string {
	return time.Now().Format(time.RFC3339)
}

func loadBoolSetting(db *sql.DB, key string, def bool) bool {
	var raw string
	err := db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if err != nil {
		return def
	}
	return raw == "true"
}

func saveBoolSetting(db *sql.DB, key string, val bool) error {
	s := "false"
	if val {
		s = "true"
	}
	_, err := db.Exec(`INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, s)
	return err
}

func loadAutopilotConfig(db *sql.DB, slug string) (AutopilotConfig, error) {
	cfg := AutopilotConfig{
		Enabled:         false,
		IntervalMinutes: 360,
		WindowStartHour: 1,
		WindowEndHour:   6,
		AutoCommitFreed: true,
		AutoNextBatch:   true,
	}
	key := "autopilot:" + slug
	var raw string
	err := db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return cfg, saveAutopilotConfig(db, slug, cfg)
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func saveAutopilotConfig(db *sql.DB, slug string, cfg AutopilotConfig) error {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = db.Exec(
		`INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		"autopilot:"+slug, string(raw),
	)
	return err
}

func loadRelayLimits(db *sql.DB, slug string, def config.RelayConfig) (RelayLimits, error) {
	lim := RelayLimits{
		Mode:                def.LimitMode,
		MaxBatchGB:          def.MaxBatchGB,
		MaxBatchCount:       def.MaxBatchCount,
		LivePhotoMode:       def.LivePhotoMode,
		IncludeLocked:       def.IncludeLocked,
		ExtFilterEnabled:    def.ExtFilterEnabled,
		BlockedExts:         def.BlockedExts,
		ExtAction:           def.ExtAction,
		RemuxEnabled:        def.RemuxEnabled,
		TranscodeEnabled:    def.TranscodeEnabled,
		RepairPreset:        def.RepairPreset,
		RepairCustomEnabled: def.RepairCustomEnabled,
		RepairCustomArgs:    def.RepairCustomArgs,
	}
	normalizeRelayLimits(&lim)

	var raw string
	err := db.QueryRow(`SELECT value FROM settings WHERE key = ?`, "limits:"+slug).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return lim, saveRelayLimits(db, slug, lim)
	}
	if err != nil {
		return lim, err
	}
	if err := json.Unmarshal([]byte(raw), &lim); err != nil {
		return lim, err
	}
	normalizeRelayLimits(&lim)
	return lim, nil
}

func normalizeRelayLimits(lim *RelayLimits) {
	if lim.Mode != "size" && lim.Mode != "count" && lim.Mode != "both" {
		lim.Mode = "size"
	}
	if lim.LivePhotoMode != "skip_live" && lim.LivePhotoMode != "still_only" && lim.LivePhotoMode != "pair" {
		lim.LivePhotoMode = "still_only"
	}
	if lim.ExtAction != "skip" && lim.ExtAction != "mark_unsupported" {
		lim.ExtAction = "skip"
	}
	if lim.RepairPreset != "h264_8bit" && lim.RepairPreset != "hevc_10bit" && lim.RepairPreset != "remux_mp4" {
		lim.RepairPreset = "h264_8bit"
	}
}

func saveRelayLimits(db *sql.DB, slug string, lim RelayLimits) error {
	raw, err := json.Marshal(lim)
	if err != nil {
		return err
	}
	_, err = db.Exec(
		`INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		"limits:"+slug, string(raw),
	)
	return err
}

func loadFFmpegState(db *sql.DB, defProxyEnabled bool, defProxy, defMirror string) FFmpegToolState {
	var raw string
	err := db.QueryRow(`SELECT value FROM settings WHERE key = 'global:ffmpeg_tools'`).Scan(&raw)
	if err != nil {
		return FFmpegToolState{
			ProxyEnabled: defProxyEnabled,
			ProxyURL:     defProxy,
			MirrorURL:    defMirror,
		}
	}
	var st FFmpegToolState
	_ = json.Unmarshal([]byte(raw), &st)
	return st
}

func saveFFmpegState(db *sql.DB, st FFmpegToolState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO settings(key, value) VALUES('global:ffmpeg_tools', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw))
	return err
}

func insertAudit(exec dbExecer, slug, action, actor string, batchSeq int64, assetID, detail string) {
	_, _ = exec.Exec(
		`INSERT INTO audit_events(user_slug, created_at, action, actor, batch_seq, asset_id, detail) VALUES(?,?,?,?,?,?,?)`,
		slug, nowStr(), action, actor, batchSeq, assetID, detail,
	)
	_, _ = exec.Exec(`
		DELETE FROM audit_events
		WHERE user_slug = ? AND id NOT IN (
			SELECT id FROM audit_events WHERE user_slug = ? ORDER BY id DESC LIMIT 200
		)`, slug, slug)
}
