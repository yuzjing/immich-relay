package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yuzjing/immich-relay/internal/config"
	"github.com/yuzjing/immich-relay/internal/plugin"
)

const (
	StatePreparing    = "PREPARING"
	StateQueued       = "QUEUED"
	StatePulled       = "PULLED"
	StateFreedOnPixel = "FREED_ON_PIXEL"
	StateSynced       = "SYNCED"
	StateSkipped      = "SKIPPED"
	StateUnsupported  = "UNSUPPORTED"
	StateUnskipped    = "UNSKIPPED"
	StateRolledBack   = "ROLLED_BACK"
	StateReverted     = "REVERTED"
)

const (
	statsCacheTTL         = 5 * time.Minute
	maxPixelResidentBytes = int64(85) * 1024 * 1024 * 1024
)

type RelayLimits struct {
	Mode             string `json:"mode"`
	MaxBatchGB       int64  `json:"max_batch_gb"`
	MaxBatchCount    int    `json:"max_batch_count"`
	LivePhotoMode    string `json:"live_photo_mode"`
	IncludeLocked    bool   `json:"include_locked"`
	ExtFilterEnabled bool   `json:"ext_filter_enabled"`
	BlockedExts      string `json:"blocked_exts"`
	ExtAction        string `json:"ext_action"`
	RemuxEnabled     bool   `json:"remux_enabled"`
	TranscodeEnabled bool   `json:"transcode_enabled"`
}

type RelayItem struct {
	RowID         int64  `json:"row_id"`
	BatchSeq      int64  `json:"batch_seq"`
	ID            string `json:"id"`
	VirtualName   string `json:"virtual_name"`
	OriginalName  string `json:"original_name"`
	Type          string `json:"type"`
	Visibility    string `json:"visibility"`
	LiveVideoID   string `json:"live_video_id"`
	IsLive        bool   `json:"is_live"`
	CachePath     string `json:"cache_path"`
	TranscodeInfo string `json:"transcode_info"`
	Size          int64  `json:"size"`
	FileCreatedAt string `json:"file_created_at"`
	State         string `json:"state"`
	QueuedAt      string `json:"queued_at"`
	PulledAt      string `json:"pulled_at"`
	FreedAt       string `json:"freed_at"`
	SyncedAt      string `json:"synced_at"`
}

type BatchLease struct {
	BatchSeq  int64       `json:"batch_seq"`
	Status    string      `json:"status"`
	Actor     string      `json:"actor"`
	Policy    string      `json:"policy"`
	CreatedAt string      `json:"created_at"`
	Items     []RelayItem `json:"items"`
}

type BatchSummary struct {
	BatchSeq    int64  `json:"batch_seq"`
	Status      string `json:"status"`
	Actor       string `json:"actor"`
	Policy      string `json:"policy"`
	CreatedAt   string `json:"created_at"`
	CommittedAt string `json:"committed_at"`
	TotalCount  int    `json:"total_count"`
	SyncedCount int    `json:"synced_count"`
	TotalBytes  int64  `json:"total_bytes"`
}

type AuditEvent struct {
	ID        int64  `json:"id"`
	CreatedAt string `json:"created_at"`
	Action    string `json:"action"`
	Actor     string `json:"actor"`
	BatchSeq  int64  `json:"batch_seq"`
	AssetID   string `json:"asset_id"`
	Detail    string `json:"detail"`
}

type YearTelemetry struct {
	Year    int `json:"year"`
	Synced  int `json:"synced"`
	Queued  int `json:"queued"`
	Pending int `json:"pending"`
}

type SizeBucketStat struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

type DailyThroughput struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
	Bytes int64  `json:"bytes"`
}

type MediaTelemetry struct {
	ImagesSynced  int `json:"images_synced"`
	ImagesPending int `json:"images_pending"`
	VideosSynced  int `json:"videos_synced"`
	VideosPending int `json:"videos_pending"`
}

type AutopilotConfig struct {
	Enabled         bool   `json:"enabled"`
	IntervalMinutes int    `json:"interval_minutes"`
	WindowStartHour int    `json:"window_start_hour"`
	WindowEndHour   int    `json:"window_end_hour"`
	AutoCommitFreed bool   `json:"auto_commit_freed"`
	AutoNextBatch   bool   `json:"auto_next_batch"`
	LastRunAt       string `json:"last_run_at"`
	LastResult      string `json:"last_result"`
}

type UserSummary struct {
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name"`
}

type TraceResult struct {
	Items      []RelayItem      `json:"items"`
	TotalCount int              `json:"total_count"`
	TotalBytes int64            `json:"total_bytes"`
	ByExt      []plugin.ExtStat `json:"by_ext"`
}

type StatusSnapshot struct {
	UserSlug           string            `json:"user_slug"`
	UserName           string            `json:"user_name"`
	ImmichExternalURL  string            `json:"immich_external_url"`
	QueuedCount        int               `json:"queued_count"`
	SyncedCount        int               `json:"synced_count"`
	PendingCount       int               `json:"pending_count"`
	SyncedLiveCount    int               `json:"synced_live_count"`
	LivePendingCount   int               `json:"live_pending_count"`
	LockedPendingCount int               `json:"locked_pending_count"`
	SkippedCount       int               `json:"skipped_count"`
	UnsupportedCount   int               `json:"unsupported_count"`
	PreparingCount     int               `json:"preparing_count"`
	SyncedBytes        int64             `json:"synced_bytes"`
	QueuedBytes        int64             `json:"queued_bytes"`
	PendingBytes       int64             `json:"pending_bytes"`
	UnsupportedBytes   int64             `json:"unsupported_bytes"`
	ResidentCapGB      int64             `json:"resident_cap_gb"`
	LimitMode          string            `json:"limit_mode"`
	MaxBatchGB         int64             `json:"max_batch_gb"`
	MaxBatchCount      int               `json:"max_batch_count"`
	LivePhotoMode      string            `json:"live_photo_mode"`
	IncludeLocked      bool              `json:"include_locked"`
	ExtFilterEnabled   bool              `json:"ext_filter_enabled"`
	BlockedExts        string            `json:"blocked_exts"`
	ExtAction          string            `json:"ext_action"`
	RemuxEnabled       bool              `json:"remux_enabled"`
	TranscodeEnabled   bool              `json:"transcode_enabled"`
	WebDAVPrefix       string            `json:"webdav_prefix"`
	WebDAVEnabled      bool              `json:"webdav_enabled"`
	MetricsEnabled     bool              `json:"metrics_enabled"`
	StatsCachedAt      time.Time         `json:"stats_cached_at"`
	Media              MediaTelemetry    `json:"media"`
	Yearly             []YearTelemetry   `json:"yearly"`
	FormatStats        []plugin.ExtStat  `json:"format_stats"`
	SizeBuckets        []SizeBucketStat  `json:"size_buckets"`
	Daily              []DailyThroughput `json:"daily"`
	Live               LiveMetrics       `json:"live"`
	FFmpeg             FFmpegToolState   `json:"ffmpeg"`
	Autopilot          AutopilotConfig   `json:"autopilot"`
	ActiveBatches      []BatchLease      `json:"active_batches"`
	Batches            []BatchSummary    `json:"batches"`
	RecentEvents       []AuditEvent      `json:"recent_events"`
}

type MemberOverview struct {
	UserSlug     string `json:"user_slug"`
	UserName     string `json:"user_name"`
	SyncedCount  int    `json:"synced_count"`
	QueuedCount  int    `json:"queued_count"`
	PendingCount int    `json:"pending_count"`
	SkippedCount int    `json:"skipped_count"`
	SyncedBytes  int64  `json:"synced_bytes"`
	PendingBytes int64  `json:"pending_bytes"`
	ActiveItems  int    `json:"active_items"`
}

type GlobalOverview struct {
	SyncedCount  int               `json:"synced_count"`
	QueuedCount  int               `json:"queued_count"`
	PendingCount int               `json:"pending_count"`
	SkippedCount int               `json:"skipped_count"`
	SyncedBytes  int64             `json:"synced_bytes"`
	PendingBytes int64             `json:"pending_bytes"`
	Live         LiveMetrics       `json:"live"`
	Members      []MemberOverview  `json:"members"`
	Daily        []DailyThroughput `json:"daily"`
}

type cachedImmichStats struct {
	fetchedAt   time.Time
	queued      plugin.StatsBreakdown
	synced      plugin.StatsBreakdown
	pending     plugin.StatsBreakdown
	skipped     int
	unsupported plugin.StatsBreakdown
}

type RelayManager struct {
	mu             sync.RWMutex
	slug           string
	displayName    string
	cfg            *config.Config
	immich         *plugin.ImmichClient
	db             *sql.DB
	meter          *BandwidthMeter
	tools          *ToolManager
	notifyPrep     chan<- struct{}
	user           *plugin.UserMe
	queuedTag      plugin.Tag
	syncedTag      plugin.Tag
	skipTag        plugin.Tag
	unsupportedTag plugin.Tag
	limits         RelayLimits
	autopilot      AutopilotConfig
	cache          *cachedImmichStats
}

func InitManagers(ctx context.Context, cfg *config.Config, meter *BandwidthMeter) (map[string]*RelayManager, []*RelayManager, map[string]*RelayManager, *sql.DB, error) {
	if err := os.MkdirAll(cfg.App.DataDir, 0o755); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("创建 data_dir 失败: %w", err)
	}
	db, err := openRelayDB(filepath.Join(cfg.App.DataDir, "relay.db"))
	if err != nil {
		return nil, nil, nil, nil, err
	}

	bySlug := make(map[string]*RelayManager)
	byDAVUser := make(map[string]*RelayManager)
	ordered := make([]*RelayManager, 0, len(cfg.Users))

	for i, u := range cfg.Users {
		if i == 0 && u.Slug != "default" {
			_, _ = db.Exec(`UPDATE batches SET user_slug = ? WHERE user_slug = 'default'`, u.Slug)
			_, _ = db.Exec(`UPDATE batch_items SET user_slug = ? WHERE user_slug = 'default'`, u.Slug)
			_, _ = db.Exec(`UPDATE audit_events SET user_slug = ? WHERE user_slug = 'default'`, u.Slug)
		}

		client := plugin.NewImmichClient(cfg.Immich.BaseURL, u.ImmichAPIKey)
		mgr, err := newRelayManager(ctx, db, cfg, u, client, meter)
		if err != nil {
			db.Close()
			return nil, nil, nil, nil, fmt.Errorf("初始化用户 %s 失败: %w", u.Slug, err)
		}
		bySlug[u.Slug] = mgr
		ordered = append(ordered, mgr)
		if u.WebDAVUser != "" {
			byDAVUser[u.WebDAVUser] = mgr
		}
	}
	return bySlug, ordered, byDAVUser, db, nil
}

func newRelayManager(ctx context.Context, db *sql.DB, cfg *config.Config, uCfg config.UserAccountConfig, immich *plugin.ImmichClient, meter *BandwidthMeter) (*RelayManager, error) {
	apCfg, err := loadAutopilotConfig(db, uCfg.Slug)
	if err != nil {
		return nil, err
	}
	lim, err := loadRelayLimits(db, uCfg.Slug, cfg.Relay)
	if err != nil {
		return nil, err
	}
	me, err := immich.GetMe(ctx)
	if err != nil {
		return nil, fmt.Errorf("连接 Immich 鉴权失败: %w", err)
	}
	qTag, err := immich.EnsureTag(ctx, cfg.Relay.QueuedTag)
	if err != nil {
		return nil, err
	}
	sTag, err := immich.EnsureTag(ctx, cfg.Relay.SyncedTag)
	if err != nil {
		return nil, err
	}
	kTag, err := immich.EnsureTag(ctx, cfg.Relay.SkipTag)
	if err != nil {
		return nil, err
	}
	uTag, err := immich.EnsureTag(ctx, cfg.Relay.UnsupportedTag)
	if err != nil {
		return nil, err
	}

	disp := uCfg.DisplayName
	if disp == "" {
		disp = me.Name
	}

	slog.Info("用户中继实例就绪", "slug", uCfg.Slug, "display", disp, "live_mode", lim.LivePhotoMode)
	return &RelayManager{
		slug:           uCfg.Slug,
		displayName:    disp,
		cfg:            cfg,
		immich:         immich,
		db:             db,
		meter:          meter,
		user:           me,
		queuedTag:      qTag,
		syncedTag:      sTag,
		skipTag:        kTag,
		unsupportedTag: uTag,
		limits:         lim,
		autopilot:      apCfg,
	}, nil
}

func BuildGlobalOverview(ctx context.Context, ordered []*RelayManager, meter *BandwidthMeter, force bool, webdavOn, metricsOn bool) (*GlobalOverview, error) {
	snaps := make([]*StatusSnapshot, len(ordered))
	errs := make([]error, len(ordered))
	var wg sync.WaitGroup
	for i, m := range ordered {
		wg.Add(1)
		go func(idx int, mgr *RelayManager) {
			defer wg.Done()
			snaps[idx], errs[idx] = mgr.Status(ctx, force, "60s", 60, webdavOn, metricsOn)
		}(i, m)
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	ov := &GlobalOverview{
		Live:    meter.Snapshot("60s", 60, ordered[0].db),
		Members: make([]MemberOverview, 0, len(snaps)),
	}
	dailyMap := make(map[string]*DailyThroughput)

	for _, s := range snaps {
		ov.SyncedCount += s.SyncedCount
		ov.QueuedCount += s.QueuedCount
		ov.PendingCount += s.PendingCount
		ov.SkippedCount += s.SkippedCount
		ov.SyncedBytes += s.SyncedBytes
		ov.PendingBytes += s.PendingBytes + s.QueuedBytes

		activeN := 0
		for _, b := range s.ActiveBatches {
			for _, it := range b.Items {
				if it.State == StatePreparing || it.State == StateQueued || it.State == StatePulled || it.State == StateFreedOnPixel {
					activeN++
				}
			}
		}

		ov.Members = append(ov.Members, MemberOverview{
			UserSlug:     s.UserSlug,
			UserName:     s.UserName,
			SyncedCount:  s.SyncedCount,
			QueuedCount:  s.QueuedCount,
			PendingCount: s.PendingCount,
			SkippedCount: s.SkippedCount,
			SyncedBytes:  s.SyncedBytes,
			PendingBytes: s.PendingBytes + s.QueuedBytes,
			ActiveItems:  activeN,
		})

		for _, d := range s.Daily {
			acc, ok := dailyMap[d.Date]
			if !ok {
				cp := d
				dailyMap[d.Date] = &cp
			} else {
				acc.Count += d.Count
				acc.Bytes += d.Bytes
			}
		}
	}

	ov.Daily = make([]DailyThroughput, 0, 14)
	for i := 13; i >= 0; i-- {
		d := time.Now().AddDate(0, 0, -i).Format("2006-01-02")
		if v, ok := dailyMap[d]; ok {
			ov.Daily = append(ov.Daily, *v)
		} else {
			ov.Daily = append(ov.Daily, DailyThroughput{Date: d})
		}
	}
	return ov, nil
}

func (m *RelayManager) invalidateCacheLocked() {
	m.cache = nil
}

func (m *RelayManager) Status(ctx context.Context, forceRefresh bool, window string, customMin int, webdavOn, metricsOn bool) (*StatusSnapshot, error) {
	m.mu.RLock()
	c := m.cache
	incLocked := m.limits.IncludeLocked
	m.mu.RUnlock()

	if forceRefresh || c == nil || time.Since(c.fetchedAt) > statsCacheTTL {
		var (
			qStats, sStats, pStats, kStats, uStats plugin.StatsBreakdown
			qErr, sErr, pErr, kErr, uErr           error
			wg                                     sync.WaitGroup
		)
		exclude := []string{m.queuedTag.ID, m.syncedTag.ID, m.skipTag.ID, m.unsupportedTag.ID}
		wg.Add(5)
		go func() { defer wg.Done(); qStats, qErr = m.immich.StatsByTag(ctx, m.user.ID, m.queuedTag.ID, true) }()
		go func() { defer wg.Done(); sStats, sErr = m.immich.StatsByTag(ctx, m.user.ID, m.syncedTag.ID, true) }()
		go func() {
			defer wg.Done()
			pStats, pErr = m.immich.StatsPending(ctx, m.user.ID, exclude, m.cfg.Relay.SinceDate, incLocked)
		}()
		go func() { defer wg.Done(); kStats, kErr = m.immich.StatsByTag(ctx, m.user.ID, m.skipTag.ID, true) }()
		go func() {
			defer wg.Done()
			uStats, uErr = m.immich.StatsByTag(ctx, m.user.ID, m.unsupportedTag.ID, true)
		}()
		wg.Wait()

		if err := errors.Join(qErr, sErr, pErr, kErr, uErr); err != nil {
			return nil, err
		}
		c = &cachedImmichStats{
			fetchedAt:   time.Now(),
			queued:      qStats,
			synced:      sStats,
			pending:     pStats,
			skipped:     kStats.Total,
			unsupported: uStats,
		}
		m.mu.Lock()
		m.cache = c
		m.mu.Unlock()
	}

	yearSet := make(map[int]struct{})
	for y := range c.synced.ByYear {
		yearSet[y] = struct{}{}
	}
	for y := range c.queued.ByYear {
		yearSet[y] = struct{}{}
	}
	for y := range c.pending.ByYear {
		yearSet[y] = struct{}{}
	}
	years := make([]int, 0, len(yearSet))
	for y := range yearSet {
		years = append(years, y)
	}
	sort.Ints(years)
	yearly := make([]YearTelemetry, 0, len(years))
	for _, y := range years {
		yearly = append(yearly, YearTelemetry{
			Year:    y,
			Synced:  c.synced.ByYear[y],
			Queued:  c.queued.ByYear[y],
			Pending: c.pending.ByYear[y],
		})
	}

	extMap := make(map[string]plugin.ExtStat)
	for _, src := range []map[string]plugin.ExtStat{c.synced.ByExt, c.queued.ByExt, c.pending.ByExt, c.unsupported.ByExt} {
		for k, v := range src {
			cur := extMap[k]
			cur.Ext = k
			cur.Count += v.Count
			cur.Bytes += v.Bytes
			extMap[k] = cur
		}
	}
	formatStats := make([]plugin.ExtStat, 0, len(extMap))
	for _, v := range extMap {
		formatStats = append(formatStats, v)
	}
	sort.Slice(formatStats, func(i, j int) bool {
		return formatStats[i].Count > formatStats[j].Count
	})

	sizeLabels := []string{"<2MB", "2-10MB", "10-50MB", "50-200MB", ">200MB"}
	sizeBuckets := make([]SizeBucketStat, 0, len(sizeLabels))
	for _, lbl := range sizeLabels {
		cnt := c.synced.BySize[lbl] + c.queued.BySize[lbl] + c.pending.BySize[lbl]
		sizeBuckets = append(sizeBuckets, SizeBucketStat{Label: lbl, Count: cnt})
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	activeBatches, err := m.loadActiveBatchesLocked()
	if err != nil {
		return nil, err
	}
	batches, err := m.loadBatchSummariesLocked(100)
	if err != nil {
		return nil, err
	}
	daily, err := m.loadDailyThroughputLocked(14)
	if err != nil {
		return nil, err
	}
	events, err := m.loadRecentEventsLocked(25)
	if err != nil {
		return nil, err
	}

	var prepCount int
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM batch_items WHERE user_slug = ? AND state = ?`, m.slug, StatePreparing).Scan(&prepCount)

	var ffState FFmpegToolState
	if m.tools != nil {
		ffState = m.tools.Snapshot()
	}

	return &StatusSnapshot{
		UserSlug:           m.slug,
		UserName:           m.displayName,
		ImmichExternalURL:  m.cfg.Immich.ExternalURL,
		QueuedCount:        c.queued.Total,
		SyncedCount:        c.synced.Total,
		PendingCount:       c.pending.Total,
		SyncedLiveCount:    c.synced.LiveCount,
		LivePendingCount:   c.pending.LiveCount,
		LockedPendingCount: c.pending.LockedCount,
		SkippedCount:       c.skipped,
		UnsupportedCount:   c.unsupported.Total,
		PreparingCount:     prepCount,
		SyncedBytes:        c.synced.Bytes,
		QueuedBytes:        c.queued.Bytes,
		PendingBytes:       c.pending.Bytes,
		UnsupportedBytes:   c.unsupported.Bytes,
		ResidentCapGB:      maxPixelResidentBytes / (1024 * 1024 * 1024),
		LimitMode:          m.limits.Mode,
		MaxBatchGB:         m.limits.MaxBatchGB,
		MaxBatchCount:      m.limits.MaxBatchCount,
		LivePhotoMode:      m.limits.LivePhotoMode,
		IncludeLocked:      m.limits.IncludeLocked,
		ExtFilterEnabled:   m.limits.ExtFilterEnabled,
		BlockedExts:        m.limits.BlockedExts,
		ExtAction:          m.limits.ExtAction,
		RemuxEnabled:       m.limits.RemuxEnabled,
		TranscodeEnabled:   m.limits.TranscodeEnabled,
		WebDAVPrefix:       m.cfg.WebDAV.Prefix,
		WebDAVEnabled:      webdavOn,
		MetricsEnabled:     metricsOn,
		StatsCachedAt:      c.fetchedAt,
		Media: MediaTelemetry{
			ImagesSynced:  c.synced.Images,
			ImagesPending: c.pending.Images,
			VideosSynced:  c.synced.Videos,
			VideosPending: c.pending.Videos,
		},
		Yearly:        yearly,
		FormatStats:   formatStats,
		SizeBuckets:   sizeBuckets,
		Daily:         daily,
		Live:          m.meter.Snapshot(window, customMin, m.db),
		FFmpeg:        ffState,
		Autopilot:     m.autopilot,
		ActiveBatches: activeBatches,
		Batches:       batches,
		RecentEvents:  events,
	}, nil
}

func (m *RelayManager) UpdateLimits(in RelayLimits) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if in.Mode != "size" && in.Mode != "count" && in.Mode != "both" {
		in.Mode = "size"
	}
	if in.LivePhotoMode != "skip_live" && in.LivePhotoMode != "still_only" && in.LivePhotoMode != "pair" {
		in.LivePhotoMode = "still_only"
	}
	if in.ExtAction != "skip" && in.ExtAction != "mark_unsupported" {
		in.ExtAction = "skip"
	}
	if in.MaxBatchGB < 1 {
		in.MaxBatchGB = 1
	}
	if in.MaxBatchCount < 10 {
		in.MaxBatchCount = 10
	}
	if err := saveRelayLimits(m.db, m.slug, in); err != nil {
		return err
	}
	m.limits = in
	m.invalidateCacheLocked()
	slog.Info("更新拉取策略", "user", m.slug, "mode", in.Mode, "gb", in.MaxBatchGB, "cnt", in.MaxBatchCount, "live", in.LivePhotoMode, "ext_filter", in.ExtFilterEnabled, "remux", in.RemuxEnabled, "transcode", in.TranscodeEnabled)
	return nil
}

func (m *RelayManager) loadActiveBatchesLocked() ([]BatchLease, error) {
	rows, err := m.db.Query(`SELECT seq, status, actor, policy, created_at FROM batches WHERE user_slug = ? AND status = 'ACTIVE' ORDER BY seq ASC`, m.slug)
	if err != nil {
		return nil, err
	}
	headers := make([]BatchLease, 0)
	for rows.Next() {
		var b BatchLease
		if err := rows.Scan(&b.BatchSeq, &b.Status, &b.Actor, &b.Policy, &b.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		headers = append(headers, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range headers {
		items, err := m.queryBatchItemsLocked(headers[i].BatchSeq)
		if err != nil {
			return nil, err
		}
		headers[i].Items = items
	}
	return headers, nil
}

func (m *RelayManager) queryBatchItemsLocked(batchSeq int64) ([]RelayItem, error) {
	rows, err := m.db.Query(`
		SELECT row_id, batch_seq, asset_id, virtual_name, original_name, media_type,
		       visibility, live_video_id, is_live, cache_path, transcode_info,
		       size_bytes, file_created_at, state, queued_at, pulled_at, freed_at, synced_at
		FROM batch_items WHERE user_slug = ? AND batch_seq = ? ORDER BY row_id ASC`, m.slug, batchSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]RelayItem, 0)
	for rows.Next() {
		var it RelayItem
		var isLiveInt int
		if err := rows.Scan(
			&it.RowID, &it.BatchSeq, &it.ID, &it.VirtualName, &it.OriginalName,
			&it.Type, &it.Visibility, &it.LiveVideoID, &isLiveInt, &it.CachePath, &it.TranscodeInfo,
			&it.Size, &it.FileCreatedAt, &it.State,
			&it.QueuedAt, &it.PulledAt, &it.FreedAt, &it.SyncedAt,
		); err != nil {
			return nil, err
		}
		it.IsLive = isLiveInt != 0
		items = append(items, it)
	}
	return items, rows.Err()
}

func (m *RelayManager) loadBatchSummariesLocked(limit int) ([]BatchSummary, error) {
	rows, err := m.db.Query(`
		SELECT b.seq, b.status, b.actor, b.policy, b.created_at, b.committed_at,
		       COUNT(i.row_id),
		       COALESCE(SUM(CASE WHEN i.state = 'SYNCED' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(i.size_bytes), 0)
		FROM batches b
		LEFT JOIN batch_items i ON i.batch_seq = b.seq
		WHERE b.user_slug = ?
		GROUP BY b.seq
		ORDER BY b.seq DESC LIMIT ?`, m.slug, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]BatchSummary, 0)
	for rows.Next() {
		var s BatchSummary
		if err := rows.Scan(&s.BatchSeq, &s.Status, &s.Actor, &s.Policy, &s.CreatedAt, &s.CommittedAt, &s.TotalCount, &s.SyncedCount, &s.TotalBytes); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (m *RelayManager) loadDailyThroughputLocked(days int) ([]DailyThroughput, error) {
	dayMap := make(map[string]DailyThroughput)
	cutoff := time.Now().AddDate(0, 0, -(days - 1)).Format("2006-01-02")

	rows, err := m.db.Query(`
		SELECT substr(synced_at, 1, 10) AS d, COUNT(*), COALESCE(SUM(size_bytes), 0)
		FROM batch_items
		WHERE user_slug = ? AND state = 'SYNCED' AND synced_at != '' AND substr(synced_at, 1, 10) >= ?
		GROUP BY d ORDER BY d ASC`, m.slug, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var dt DailyThroughput
		if err := rows.Scan(&dt.Date, &dt.Count, &dt.Bytes); err != nil {
			return nil, err
		}
		dayMap[dt.Date] = dt
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]DailyThroughput, 0, days)
	for i := days - 1; i >= 0; i-- {
		d := time.Now().AddDate(0, 0, -i).Format("2006-01-02")
		if v, ok := dayMap[d]; ok {
			out = append(out, v)
		} else {
			out = append(out, DailyThroughput{Date: d})
		}
	}
	return out, nil
}

func (m *RelayManager) loadRecentEventsLocked(limit int) ([]AuditEvent, error) {
	rows, err := m.db.Query(`SELECT id, created_at, action, actor, batch_seq, asset_id, detail FROM audit_events WHERE user_slug = ? ORDER BY id DESC LIMIT ?`, m.slug, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]AuditEvent, 0)
	for rows.Next() {
		var ev AuditEvent
		if err := rows.Scan(&ev.ID, &ev.CreatedAt, &ev.Action, &ev.Actor, &ev.BatchSeq, &ev.AssetID, &ev.Detail); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (m *RelayManager) GetBatchItems(batchSeq int64) ([]RelayItem, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.queryBatchItemsLocked(batchSeq)
}

func (m *RelayManager) TraceAssets(query, stateFilter, extFilter string, limit int) (TraceResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var whereParts []string
	var args []any
	whereParts = append(whereParts, "user_slug = ?")
	args = append(args, m.slug)

	if stateFilter != "" && stateFilter != "ALL" {
		whereParts = append(whereParts, "state = ?")
		args = append(args, stateFilter)
	}
	if ext := strings.TrimSpace(strings.ToLower(extFilter)); ext != "" && ext != "all" {
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		whereParts = append(whereParts, "lower(original_name) LIKE ?")
		args = append(args, "%"+ext)
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		whereParts = append(whereParts, "(original_name LIKE ? OR asset_id LIKE ? OR virtual_name LIKE ?)")
		args = append(args, like, like, like)
	}

	whereSQL := strings.Join(whereParts, " AND ")

	var res TraceResult
	extMap := make(map[string]plugin.ExtStat)
	sumRows, err := m.db.Query(`SELECT original_name, size_bytes FROM batch_items WHERE `+whereSQL, args...)
	if err != nil {
		return res, err
	}
	for sumRows.Next() {
		var name string
		var sz int64
		if err := sumRows.Scan(&name, &sz); err != nil {
			sumRows.Close()
			return res, err
		}
		res.TotalCount++
		res.TotalBytes += sz
		e := strings.ToLower(filepath.Ext(name))
		if e == "" {
			e = "(none)"
		}
		es := extMap[e]
		es.Ext = e
		es.Count++
		es.Bytes += sz
		extMap[e] = es
	}
	sumRows.Close()
	if err := sumRows.Err(); err != nil {
		return res, err
	}
	res.ByExt = make([]plugin.ExtStat, 0, len(extMap))
	for _, v := range extMap {
		res.ByExt = append(res.ByExt, v)
	}
	sort.Slice(res.ByExt, func(i, j int) bool { return res.ByExt[i].Count > res.ByExt[j].Count })

	listArgs := append(append([]any(nil), args...), limit)
	rows, err := m.db.Query(`
		SELECT row_id, batch_seq, asset_id, virtual_name, original_name, media_type,
		       visibility, live_video_id, is_live, cache_path, transcode_info,
		       size_bytes, file_created_at, state, queued_at, pulled_at, freed_at, synced_at
		FROM batch_items
		WHERE `+whereSQL+`
		ORDER BY row_id DESC LIMIT ?`, listArgs...)
	if err != nil {
		return res, err
	}
	defer rows.Close()

	res.Items = make([]RelayItem, 0)
	for rows.Next() {
		var it RelayItem
		var isLiveInt int
		if err := rows.Scan(
			&it.RowID, &it.BatchSeq, &it.ID, &it.VirtualName, &it.OriginalName,
			&it.Type, &it.Visibility, &it.LiveVideoID, &isLiveInt, &it.CachePath, &it.TranscodeInfo,
			&it.Size, &it.FileCreatedAt, &it.State,
			&it.QueuedAt, &it.PulledAt, &it.FreedAt, &it.SyncedAt,
		); err != nil {
			return res, err
		}
		it.IsLive = isLiveInt != 0
		res.Items = append(res.Items, it)
	}
	return res, rows.Err()
}

func parseBlockedExts(raw string) map[string]bool {
	set := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(strings.ToLower(part))
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, ".") {
			p = "." + p
		}
		set[p] = true
	}
	return set
}

func formatPolicySummary(lim RelayLimits) string {
	var limPart string
	switch lim.Mode {
	case "size":
		limPart = fmt.Sprintf("按容量 %d GiB", lim.MaxBatchGB)
	case "count":
		limPart = fmt.Sprintf("按数量 %d 项", lim.MaxBatchCount)
	default:
		limPart = fmt.Sprintf("双限 %d GiB/%d 项", lim.MaxBatchGB, lim.MaxBatchCount)
	}
	liveLabel := "仅主图"
	switch lim.LivePhotoMode {
	case "skip_live":
		liveLabel = "跳过"
	case "pair":
		liveLabel = "双传"
	}
	ffPart := "直通"
	if lim.TranscodeEnabled {
		ffPart = "L1+L2转码"
	} else if lim.RemuxEnabled {
		ffPart = "L1换壳"
	} else if lim.ExtFilterEnabled && lim.BlockedExts != "" {
		ffPart = "拦截:" + lim.BlockedExts
	}
	return fmt.Sprintf("%s · iOS实况=%s · %s", limPart, liveLabel, ffPart)
}

func (m *RelayManager) NextBatch(ctx context.Context, actor string) (*BatchLease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var queuedLeft int
	if err := m.db.QueryRow(`
		SELECT COUNT(*) FROM batch_items i
		INNER JOIN batches b ON b.seq = i.batch_seq
		WHERE i.user_slug = ? AND b.status = 'ACTIVE' AND i.state IN ('QUEUED', 'PREPARING')`, m.slug).Scan(&queuedLeft); err != nil {
		return nil, err
	}
	if queuedLeft > 0 {
		return nil, fmt.Errorf("当前仍有 %d 项处于待拉取或转码中，请完成后再锁下一批", queuedLeft)
	}

	var residentBytes int64
	if err := m.db.QueryRow(`
		SELECT COALESCE(SUM(i.size_bytes), 0) FROM batch_items i
		INNER JOIN batches b ON b.seq = i.batch_seq
		WHERE i.user_slug = ? AND b.status = 'ACTIVE' AND i.state IN ('PREPARING', 'QUEUED', 'PULLED')`, m.slug).Scan(&residentBytes); err != nil {
		return nil, err
	}
	headroom := maxPixelResidentBytes - residentBytes
	if headroom < 256*1024*1024 {
		return nil, fmt.Errorf("手机端活跃未释放总体积已达 %.1f GiB (安全水位 %d GiB)，请先在 Google Photos 释放空间", float64(residentBytes)/(1024*1024*1024), maxPixelResidentBytes/(1024*1024*1024))
	}

	mode := m.limits.Mode
	liveMode := m.limits.LivePhotoMode
	incLocked := m.limits.IncludeLocked
	var blockedSet map[string]bool
	if m.limits.ExtFilterEnabled {
		blockedSet = parseBlockedExts(m.limits.BlockedExts)
	}
	extAction := m.limits.ExtAction
	toolsReady := m.tools != nil && m.tools.IsReady()
	remuxOn := m.limits.RemuxEnabled
	transcodeOn := m.limits.TranscodeEnabled

	maxBytes := min(m.limits.MaxBatchGB*1024*1024*1024, headroom)
	maxCount := m.limits.MaxBatchCount
	hitLimit := func(nextBytes int64, curCount int) bool {
		switch mode {
		case "size":
			return nextBytes > maxBytes || curCount >= 50000
		case "count":
			return nextBytes > headroom || curCount >= maxCount
		default:
			return nextBytes > maxBytes || curCount >= maxCount
		}
	}

	exclude := []string{m.queuedTag.ID, m.syncedTag.ID, m.skipTag.ID, m.unsupportedTag.ID}

	var items []RelayItem
	var autoUnsupportedIDs []string
	var totalBytes int64
	hasPreparing := false
	cursor := ""

	for !hitLimit(totalBytes, len(items)) {
		assets, nextCursor, err := m.immich.SearchPendingChunk(ctx, exclude, m.cfg.Relay.SinceDate, cursor, 500)
		if err != nil {
			return nil, err
		}
		if len(assets) == 0 {
			break
		}

		for _, a := range assets {
			if a.IsTrashed || a.IsOffline || a.OwnerID != m.user.ID {
				continue
			}
			if a.Visibility == "hidden" {
				continue
			}
			if a.Visibility == "locked" && !incLocked {
				continue
			}

			liveID := ""
			if a.LivePhotoVideoID != nil {
				liveID = *a.LivePhotoVideoID
			}
			isLive := liveID != ""
			if isLive && liveMode == "skip_live" {
				continue
			}

			ext := strings.ToLower(filepath.Ext(a.OriginalFileName))
			needsFFmpeg := toolsReady && !isLive && a.Type == "VIDEO" &&
				(transcodeOn || (remuxOn && ((blockedSet != nil && blockedSet[ext]) || (ext != ".mp4" && ext != ".m4v"))))

			if !needsFFmpeg && !isLive && blockedSet != nil && blockedSet[ext] {
				if extAction == "mark_unsupported" {
					autoUnsupportedIDs = append(autoUnsupportedIDs, a.ID)
				}
				continue
			}

			sz := a.ExifInfo.FileSizeInByte
			if sz <= 0 {
				if headSz, err := m.immich.HeadAssetOriginalSize(ctx, a.ID); err == nil {
					sz = headSz
				}
			}

			var movSize int64
			if isLive && liveMode == "pair" {
				if headSz, err := m.immich.HeadAssetOriginalSize(ctx, liveID); err == nil {
					movSize = headSz
				}
			}

			addCount := 1
			if isLive && liveMode == "pair" {
				addCount = 2
			}
			if len(items) > 0 && hitLimit(totalBytes+sz+movSize, len(items)+addCount-1) {
				goto done
			}

			shortID := a.ID
			if len(shortID) > 8 {
				shortID = shortID[:8]
			}
			cleanOrig := sanitizeName(a.OriginalFileName)
			vis := a.Visibility
			if vis == "" {
				vis = "timeline"
			}

			initState := StateQueued
			if needsFFmpeg {
				initState = StatePreparing
				hasPreparing = true
			}

			items = append(items, RelayItem{
				ID:            a.ID,
				VirtualName:   fmt.Sprintf("%s_%s", shortID, cleanOrig),
				OriginalName:  a.OriginalFileName,
				Type:          a.Type,
				Visibility:    vis,
				LiveVideoID:   liveID,
				IsLive:        isLive,
				Size:          sz,
				FileCreatedAt: a.FileCreatedAt.Format(time.RFC3339),
				State:         initState,
			})
			totalBytes += sz

			if isLive && liveMode == "pair" {
				stem := strings.TrimSuffix(cleanOrig, filepath.Ext(cleanOrig))
				items = append(items, RelayItem{
					ID:            liveID,
					VirtualName:   fmt.Sprintf("%s_%s.MOV", shortID, stem),
					OriginalName:  fmt.Sprintf("%s.MOV (Live)", stem),
					Type:          "VIDEO",
					Visibility:    "hidden",
					LiveVideoID:   "",
					IsLive:        true,
					Size:          movSize,
					FileCreatedAt: a.FileCreatedAt.Format(time.RFC3339),
					State:         StateQueued,
				})
				totalBytes += movSize
			}
		}
		if nextCursor == "" {
			break
		}
		cursor = nextCursor
	}

done:
	if len(autoUnsupportedIDs) > 0 {
		if err := m.immich.TagAssets(ctx, m.unsupportedTag.ID, autoUnsupportedIDs); err == nil {
			insertAudit(m.db, m.slug, "AUTO_UNSUPPORTED", actor, 0, "", fmt.Sprintf("auto marked %d blocked ext items", len(autoUnsupportedIDs)))
		}
	}

	if len(items) == 0 {
		m.invalidateCacheLocked()
		return nil, nil
	}

	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	if err := m.immich.TagAssets(ctx, m.queuedTag.ID, ids); err != nil {
		return nil, fmt.Errorf("打标 gphotos-queued 失败: %w", err)
	}

	policyText := formatPolicySummary(m.limits)
	ts := nowStr()
	tx, err := m.db.Begin()
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(`INSERT INTO batches(user_slug, status, actor, policy, created_at) VALUES(?, 'ACTIVE', ?, ?, ?)`, m.slug, actor, policyText, ts)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}

	stmt, err := tx.Prepare(`
		INSERT INTO batch_items(user_slug, batch_seq, asset_id, virtual_name, original_name, media_type, visibility, live_video_id, is_live, cache_path, transcode_info, size_bytes, file_created_at, state, queued_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	for i := range items {
		items[i].BatchSeq = seq
		items[i].QueuedAt = ts
		isLiveInt := 0
		if items[i].IsLive {
			isLiveInt = 1
		}
		if _, err := stmt.Exec(m.slug, seq, items[i].ID, items[i].VirtualName, items[i].OriginalName, items[i].Type, items[i].Visibility, items[i].LiveVideoID, isLiveInt, items[i].CachePath, items[i].TranscodeInfo, items[i].Size, items[i].FileCreatedAt, items[i].State, ts); err != nil {
			stmt.Close()
			_ = tx.Rollback()
			return nil, err
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	insertAudit(m.db, m.slug, "BATCH_CREATED", actor, seq, "", fmt.Sprintf("%d items, %d bytes (%s)", len(items), totalBytes, policyText))
	m.invalidateCacheLocked()

	if hasPreparing && m.notifyPrep != nil {
		select {
		case m.notifyPrep <- struct{}{}:
		default:
		}
	}

	loaded, err := m.queryBatchItemsLocked(seq)
	if err != nil {
		return nil, err
	}
	return &BatchLease{BatchSeq: seq, Status: "ACTIVE", Actor: actor, Policy: policyText, CreatedAt: ts, Items: loaded}, nil
}

func (m *RelayManager) ProcessPreparingOne(ctx context.Context) bool {
	if m.tools == nil || !m.tools.IsReady() {
		return false
	}

	m.mu.RLock()
	var (
		rowID       int64
		batchSeq    int64
		assetID     string
		virtName    string
		origName    string
		remuxOn     = m.limits.RemuxEnabled
		transcodeOn = m.limits.TranscodeEnabled
	)
	err := m.db.QueryRow(`
		SELECT i.row_id, i.batch_seq, i.asset_id, i.virtual_name, i.original_name
		FROM batch_items i
		INNER JOIN batches b ON b.seq = i.batch_seq
		WHERE i.user_slug = ? AND b.status = 'ACTIVE' AND i.state = 'PREPARING'
		ORDER BY i.row_id ASC LIMIT 1`, m.slug).Scan(&rowID, &batchSeq, &assetID, &virtName, &origName)
	m.mu.RUnlock()

	if err != nil {
		return false
	}

	ext := strings.ToLower(filepath.Ext(origName))
	srcPath := filepath.Join(m.tools.cacheDir, fmt.Sprintf("src_%s%s", assetID, ext))
	defer os.Remove(srcPath)

	resp, err := m.immich.OpenAssetOriginal(ctx, assetID, 0)
	if err != nil {
		m.markPrepUnsupported(ctx, rowID, batchSeq, assetID, "拉取原片探测失败: "+err.Error())
		return true
	}
	f, err := os.Create(srcPath)
	if err != nil {
		resp.Body.Close()
		m.markPrepUnsupported(ctx, rowID, batchSeq, assetID, "创建临时文件失败: "+err.Error())
		return true
	}
	_, copyErr := io.Copy(f, resp.Body)
	f.Close()
	resp.Body.Close()
	if copyErr != nil {
		m.markPrepUnsupported(ctx, rowID, batchSeq, assetID, "下载原片中断: "+copyErr.Error())
		return true
	}

	probe, err := m.tools.ProbeFile(ctx, srcPath)
	if err != nil {
		m.markPrepUnsupported(ctx, rowID, batchSeq, assetID, err.Error())
		return true
	}

	level := ClassifyVideoLevel(ext, probe)
	switch level {
	case 0:
		m.mu.Lock()
		_, _ = m.db.Exec(`UPDATE batch_items SET state = ?, transcode_info = ? WHERE row_id = ?`, StateQueued, "Level0: 原生兼容直通", rowID)
		m.mu.Unlock()
	case 1:
		if !remuxOn {
			m.markPrepUnsupported(ctx, rowID, batchSeq, assetID, fmt.Sprintf("Level1(%s %s) 未开启无损换壳开关", probe.VideoCodec, ext))
			return true
		}
		dstPath := filepath.Join(m.tools.cacheDir, assetID+".mp4")
		if err := m.tools.RemuxToMP4(ctx, srcPath, dstPath); err != nil {
			m.markPrepUnsupported(ctx, rowID, batchSeq, assetID, err.Error())
			return true
		}
		info, _ := os.Stat(dstPath)
		newSize := info.Size()
		newVirt := strings.TrimSuffix(virtName, filepath.Ext(virtName)) + ".mp4"
		m.mu.Lock()
		_, _ = m.db.Exec(`UPDATE batch_items SET state = ?, virtual_name = ?, size_bytes = ?, cache_path = ?, transcode_info = ? WHERE row_id = ?`,
			StateQueued, newVirt, newSize, dstPath, fmt.Sprintf("Level1: %s无损换壳MP4", probe.VideoCodec), rowID)
		m.mu.Unlock()
	default:
		if !transcodeOn {
			m.markPrepUnsupported(ctx, rowID, batchSeq, assetID, fmt.Sprintf("Level2(%s %s) 10-bit/HDR 需开启有损转码", probe.VideoCodec, probe.PixFmt))
			return true
		}
		dstPath := filepath.Join(m.tools.cacheDir, assetID+".mp4")
		if err := m.tools.TranscodeToH264(ctx, srcPath, dstPath, probe); err != nil {
			m.markPrepUnsupported(ctx, rowID, batchSeq, assetID, err.Error())
			return true
		}
		info, _ := os.Stat(dstPath)
		newSize := info.Size()
		newVirt := strings.TrimSuffix(virtName, filepath.Ext(virtName)) + ".mp4"
		m.mu.Lock()
		_, _ = m.db.Exec(`UPDATE batch_items SET state = ?, virtual_name = ?, size_bytes = ?, cache_path = ?, transcode_info = ? WHERE row_id = ?`,
			StateQueued, newVirt, newSize, dstPath, fmt.Sprintf("Level2: %s(%s)->8bit H.264", probe.VideoCodec, probe.PixFmt), rowID)
		m.mu.Unlock()
	}

	m.mu.Lock()
	m.invalidateCacheLocked()
	m.mu.Unlock()
	return true
}

func (m *RelayManager) markPrepUnsupported(ctx context.Context, rowID, batchSeq int64, assetID, reason string) {
	_ = m.immich.TagAssets(ctx, m.unsupportedTag.ID, []string{assetID})
	_ = m.immich.UntagAssets(ctx, m.queuedTag.ID, []string{assetID})

	m.mu.Lock()
	defer m.mu.Unlock()
	_, _ = m.db.Exec(`UPDATE batch_items SET state = ?, transcode_info = ? WHERE row_id = ?`, StateUnsupported, reason, rowID)
	var left int
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM batch_items WHERE batch_seq = ? AND state IN ('PREPARING','QUEUED','PULLED','FREED_ON_PIXEL')`, batchSeq).Scan(&left)
	if left == 0 {
		_, _ = m.db.Exec(`UPDATE batches SET status = 'COMMITTED', committed_at = ? WHERE seq = ?`, nowStr(), batchSeq)
	}
	insertAudit(m.db, m.slug, "ASSET_UNSUPPORTED", "prepare", batchSeq, assetID, reason)
	m.invalidateCacheLocked()
}

func cleanupCachePaths(paths []string) {
	for _, p := range paths {
		if p != "" {
			_ = os.Remove(p)
		}
	}
}

func (m *RelayManager) CommitBatch(ctx context.Context, batchSeq int64, onlyFreed bool, actor string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	batches, err := m.loadActiveBatchesLocked()
	if err != nil || len(batches) == 0 {
		return 0, err
	}

	type commitTarget struct {
		seq       int64
		id        string
		cachePath string
	}
	var targets []commitTarget
	remainBySeq := make(map[int64]int)

	for _, b := range batches {
		if batchSeq > 0 && b.BatchSeq != batchSeq {
			continue
		}
		for _, it := range b.Items {
			switch it.State {
			case StateFreedOnPixel:
				targets = append(targets, commitTarget{seq: b.BatchSeq, id: it.ID, cachePath: it.CachePath})
			case StatePreparing, StateQueued, StatePulled:
				if !onlyFreed {
					targets = append(targets, commitTarget{seq: b.BatchSeq, id: it.ID, cachePath: it.CachePath})
				} else {
					remainBySeq[b.BatchSeq]++
				}
			}
		}
	}

	if len(targets) == 0 {
		return 0, nil
	}

	targetIDs := make([]string, len(targets))
	cachePaths := make([]string, 0, len(targets))
	touchedSeqs := make(map[int64]struct{})
	for i, t := range targets {
		targetIDs[i] = t.id
		if t.cachePath != "" {
			cachePaths = append(cachePaths, t.cachePath)
		}
		touchedSeqs[t.seq] = struct{}{}
	}

	if err := m.immich.TagAssets(ctx, m.syncedTag.ID, targetIDs); err != nil {
		return 0, fmt.Errorf("打标 gphotos-synced 失败: %w", err)
	}
	if err := m.immich.UntagAssets(ctx, m.queuedTag.ID, targetIDs); err != nil {
		return 0, fmt.Errorf("移除 gphotos-queued 失败: %w", err)
	}

	ts := nowStr()
	tx, err := m.db.Begin()
	if err != nil {
		return 0, err
	}
	stmt, err := tx.Prepare(`UPDATE batch_items SET state = ?, synced_at = ?, cache_path = '' WHERE user_slug = ? AND batch_seq = ? AND asset_id = ?`)
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	for _, t := range targets {
		if _, err := stmt.Exec(StateSynced, ts, m.slug, t.seq, t.id); err != nil {
			stmt.Close()
			_ = tx.Rollback()
			return 0, err
		}
	}
	stmt.Close()

	for seq := range touchedSeqs {
		if remainBySeq[seq] == 0 {
			if _, err := tx.Exec(`UPDATE batches SET status = 'COMMITTED', committed_at = ? WHERE seq = ?`, ts, seq); err != nil {
				_ = tx.Rollback()
				return 0, err
			}
			insertAudit(m.db, m.slug, "BATCH_COMMITTED", actor, seq, "", fmt.Sprintf("batch #%d fully committed", seq))
		} else {
			insertAudit(m.db, m.slug, "BATCH_PARTIAL_COMMITTED", actor, seq, "", fmt.Sprintf("batch #%d partial committed (%d left)", seq, remainBySeq[seq]))
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}

	cleanupCachePaths(cachePaths)
	m.invalidateCacheLocked()
	return len(targets), nil
}

func (m *RelayManager) CommitSelected(ctx context.Context, assetIDs []string, actor string) (int, error) {
	if len(assetIDs) == 0 {
		return 0, nil
	}
	want := make(map[string]bool, len(assetIDs))
	for _, id := range assetIDs {
		if id != "" {
			want[id] = true
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	batches, err := m.loadActiveBatchesLocked()
	if err != nil || len(batches) == 0 {
		return 0, err
	}

	type commitTarget struct {
		seq       int64
		id        string
		cachePath string
	}
	var targets []commitTarget
	remainBySeq := make(map[int64]int)
	touchedSeqs := make(map[int64]struct{})

	for _, b := range batches {
		for _, it := range b.Items {
			if it.State != StatePreparing && it.State != StateQueued && it.State != StatePulled && it.State != StateFreedOnPixel {
				continue
			}
			if want[it.ID] {
				targets = append(targets, commitTarget{seq: b.BatchSeq, id: it.ID, cachePath: it.CachePath})
				touchedSeqs[b.BatchSeq] = struct{}{}
			} else {
				remainBySeq[b.BatchSeq]++
			}
		}
	}

	if len(targets) == 0 {
		return 0, nil
	}

	targetIDs := make([]string, len(targets))
	cachePaths := make([]string, 0, len(targets))
	for i, t := range targets {
		targetIDs[i] = t.id
		if t.cachePath != "" {
			cachePaths = append(cachePaths, t.cachePath)
		}
	}

	if err := m.immich.TagAssets(ctx, m.syncedTag.ID, targetIDs); err != nil {
		return 0, fmt.Errorf("打标 gphotos-synced 失败: %w", err)
	}
	if err := m.immich.UntagAssets(ctx, m.queuedTag.ID, targetIDs); err != nil {
		return 0, fmt.Errorf("移除 gphotos-queued 失败: %w", err)
	}

	ts := nowStr()
	tx, err := m.db.Begin()
	if err != nil {
		return 0, err
	}
	stmt, err := tx.Prepare(`UPDATE batch_items SET state = ?, synced_at = ?, cache_path = '' WHERE user_slug = ? AND batch_seq = ? AND asset_id = ?`)
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	for _, t := range targets {
		if _, err := stmt.Exec(StateSynced, ts, m.slug, t.seq, t.id); err != nil {
			stmt.Close()
			_ = tx.Rollback()
			return 0, err
		}
	}
	stmt.Close()

	for seq := range touchedSeqs {
		if remainBySeq[seq] == 0 {
			if _, err := tx.Exec(`UPDATE batches SET status = 'COMMITTED', committed_at = ? WHERE seq = ?`, ts, seq); err != nil {
				_ = tx.Rollback()
				return 0, err
			}
			insertAudit(m.db, m.slug, "BATCH_COMMITTED", actor, seq, "", fmt.Sprintf("batch #%d fully committed via selection", seq))
		} else {
			insertAudit(m.db, m.slug, "BATCH_PARTIAL_COMMITTED", actor, seq, "", fmt.Sprintf("batch #%d selected commit (%d left)", seq, remainBySeq[seq]))
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}

	cleanupCachePaths(cachePaths)
	m.invalidateCacheLocked()
	return len(targets), nil
}

func (m *RelayManager) MarkUnsupportedAssets(ctx context.Context, assetIDs []string, actor string) (int, error) {
	if len(assetIDs) == 0 {
		return 0, nil
	}
	want := make(map[string]bool, len(assetIDs))
	for _, id := range assetIDs {
		if id != "" {
			want[id] = true
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	batches, err := m.loadActiveBatchesLocked()
	if err != nil || len(batches) == 0 {
		return 0, err
	}

	var targetIDs []string
	var cachePaths []string
	touchedSeqs := make(map[int64]struct{})
	remainBySeq := make(map[int64]int)

	for _, b := range batches {
		for _, it := range b.Items {
			if it.State != StatePreparing && it.State != StateQueued && it.State != StatePulled && it.State != StateFreedOnPixel {
				continue
			}
			if want[it.ID] {
				targetIDs = append(targetIDs, it.ID)
				if it.CachePath != "" {
					cachePaths = append(cachePaths, it.CachePath)
				}
				touchedSeqs[b.BatchSeq] = struct{}{}
			} else {
				remainBySeq[b.BatchSeq]++
			}
		}
	}

	if len(targetIDs) == 0 {
		return 0, nil
	}

	if err := m.immich.TagAssets(ctx, m.unsupportedTag.ID, targetIDs); err != nil {
		return 0, err
	}
	_ = m.immich.UntagAssets(ctx, m.queuedTag.ID, targetIDs)

	ts := nowStr()
	for seq := range touchedSeqs {
		for _, id := range targetIDs {
			_, _ = m.db.Exec(`UPDATE batch_items SET state = ?, cache_path = '' WHERE user_slug = ? AND batch_seq = ? AND asset_id = ?`, StateUnsupported, m.slug, seq, id)
		}
		if remainBySeq[seq] == 0 {
			_, _ = m.db.Exec(`UPDATE batches SET status = 'COMMITTED', committed_at = ? WHERE seq = ?`, ts, seq)
		}
		insertAudit(m.db, m.slug, "ASSET_UNSUPPORTED", actor, seq, "", fmt.Sprintf("marked %d items unsupported", len(targetIDs)))
	}

	cleanupCachePaths(cachePaths)
	m.invalidateCacheLocked()
	return len(targetIDs), nil
}

func (m *RelayManager) RollbackBatch(ctx context.Context, batchSeq int64, actor string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	batches, err := m.loadActiveBatchesLocked()
	if err != nil || len(batches) == 0 {
		return 0, err
	}

	var target *BatchLease
	for i := range batches {
		if batchSeq == 0 || batches[i].BatchSeq == batchSeq {
			target = &batches[i]
			if batchSeq > 0 {
				break
			}
		}
	}
	if target == nil {
		return 0, errors.New("未找到可回滚的活跃批次")
	}

	var rollbackIDs []string
	var cachePaths []string
	for _, it := range target.Items {
		if it.State == StatePreparing || it.State == StateQueued || it.State == StatePulled || it.State == StateFreedOnPixel {
			rollbackIDs = append(rollbackIDs, it.ID)
			if it.CachePath != "" {
				cachePaths = append(cachePaths, it.CachePath)
			}
		}
	}
	if len(rollbackIDs) > 0 {
		if err := m.immich.UntagAssets(ctx, m.queuedTag.ID, rollbackIDs); err != nil {
			return 0, err
		}
	}

	ts := nowStr()
	if _, err := m.db.Exec(`UPDATE batch_items SET state = ?, cache_path = '' WHERE user_slug = ? AND batch_seq = ? AND state IN ('PREPARING','QUEUED','PULLED','FREED_ON_PIXEL')`, StateRolledBack, m.slug, target.BatchSeq); err != nil {
		return 0, err
	}
	if _, err := m.db.Exec(`UPDATE batches SET status = 'ROLLED_BACK', committed_at = ? WHERE seq = ?`, ts, target.BatchSeq); err != nil {
		return 0, err
	}

	cleanupCachePaths(cachePaths)
	insertAudit(m.db, m.slug, "BATCH_ROLLED_BACK", actor, target.BatchSeq, "", fmt.Sprintf("rolled back %d items", len(rollbackIDs)))
	m.invalidateCacheLocked()
	return len(rollbackIDs), nil
}

func (m *RelayManager) RevertBatch(ctx context.Context, batchSeq int64, actor string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var status string
	if err := m.db.QueryRow(`SELECT status FROM batches WHERE user_slug = ? AND seq = ?`, m.slug, batchSeq).Scan(&status); err != nil {
		return 0, errors.New("未找到对应批次")
	}
	if status != "COMMITTED" && status != "ACTIVE" {
		return 0, fmt.Errorf("批次当前状态为 %s，无法撤回", status)
	}

	rows, err := m.db.Query(`SELECT asset_id FROM batch_items WHERE user_slug = ? AND batch_seq = ? AND state = 'SYNCED'`, m.slug, batchSeq)
	if err != nil {
		return 0, err
	}
	var syncedIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		syncedIDs = append(syncedIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	if len(syncedIDs) == 0 {
		return 0, errors.New("该批次没有可撤回的已同步资产")
	}

	if err := m.immich.UntagAssets(ctx, m.syncedTag.ID, syncedIDs); err != nil {
		return 0, fmt.Errorf("撤回移除 gphotos-synced 失败: %w", err)
	}

	if _, err := m.db.Exec(`UPDATE batch_items SET state = ?, synced_at = '' WHERE user_slug = ? AND batch_seq = ? AND state = 'SYNCED'`, StateReverted, m.slug, batchSeq); err != nil {
		return 0, err
	}
	if status == "COMMITTED" {
		if _, err := m.db.Exec(`UPDATE batches SET status = 'REVERTED' WHERE seq = ?`, batchSeq); err != nil {
			return 0, err
		}
	}

	insertAudit(m.db, m.slug, "BATCH_REVERTED", actor, batchSeq, "", fmt.Sprintf("reverted %d synced items back to pending", len(syncedIDs)))
	m.invalidateCacheLocked()
	return len(syncedIDs), nil
}

func (m *RelayManager) PurgeBatch(batchSeq int64, actor string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	var status string
	if err := m.db.QueryRow(`SELECT status FROM batches WHERE user_slug = ? AND seq = ?`, m.slug, batchSeq).Scan(&status); err != nil {
		return errors.New("未找到对应批次")
	}
	if status != "ROLLED_BACK" && status != "REVERTED" {
		return fmt.Errorf("安全拦截：状态为 %s 的批次受保护不可删除", status)
	}

	var protected int
	if err := m.db.QueryRow(`
		SELECT COUNT(*) FROM batch_items
		WHERE user_slug = ? AND batch_seq = ? AND state IN ('PREPARING','QUEUED','PULLED','FREED_ON_PIXEL','SYNCED')`,
		m.slug, batchSeq,
	).Scan(&protected); err != nil {
		return err
	}
	if protected > 0 {
		return fmt.Errorf("安全拦截：该批次仍包含 %d 条有效追踪记录，禁止删除", protected)
	}

	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM batch_items WHERE user_slug = ? AND batch_seq = ?`, m.slug, batchSeq); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`DELETE FROM batches WHERE user_slug = ? AND seq = ?`, m.slug, batchSeq); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	insertAudit(m.db, m.slug, "BATCH_PURGED", actor, batchSeq, "", fmt.Sprintf("purged %s batch #%d", status, batchSeq))
	return nil
}

func (m *RelayManager) SkipAsset(ctx context.Context, assetID, actor string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.immich.TagAssets(ctx, m.skipTag.ID, []string{assetID}); err != nil {
		return err
	}
	_ = m.immich.UntagAssets(ctx, m.queuedTag.ID, []string{assetID})

	var (
		batchSeq  int64
		cachePath string
	)
	err := m.db.QueryRow(`
		SELECT i.batch_seq, i.cache_path FROM batch_items i
		INNER JOIN batches b ON b.seq = i.batch_seq
		WHERE i.user_slug = ? AND i.asset_id = ? AND b.status = 'ACTIVE' AND i.state IN ('PREPARING','QUEUED','PULLED','FREED_ON_PIXEL')
		LIMIT 1`, m.slug, assetID).Scan(&batchSeq, &cachePath)
	if err == nil {
		if _, err := m.db.Exec(`UPDATE batch_items SET state = ?, cache_path = '' WHERE user_slug = ? AND batch_seq = ? AND asset_id = ?`, StateSkipped, m.slug, batchSeq, assetID); err != nil {
			return err
		}
		var left int
		_ = m.db.QueryRow(`SELECT COUNT(*) FROM batch_items WHERE batch_seq = ? AND state IN ('PREPARING','QUEUED','PULLED','FREED_ON_PIXEL')`, batchSeq).Scan(&left)
		if left == 0 {
			_, _ = m.db.Exec(`UPDATE batches SET status = 'COMMITTED', committed_at = ? WHERE seq = ?`, nowStr(), batchSeq)
		}
		if cachePath != "" {
			_ = os.Remove(cachePath)
		}
		insertAudit(m.db, m.slug, "ASSET_SKIPPED", actor, batchSeq, assetID, "marked gphotos-skip")
	}
	m.invalidateCacheLocked()
	return nil
}

func (m *RelayManager) SkipBatchAssets(ctx context.Context, assetIDs []string, actor string) (int, error) {
	if len(assetIDs) == 0 {
		return 0, nil
	}
	want := make(map[string]bool, len(assetIDs))
	for _, id := range assetIDs {
		if id != "" {
			want[id] = true
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	batches, err := m.loadActiveBatchesLocked()
	if err != nil || len(batches) == 0 {
		return 0, err
	}

	var targetIDs []string
	var cachePaths []string
	touchedSeqs := make(map[int64]struct{})
	remainBySeq := make(map[int64]int)

	for _, b := range batches {
		for _, it := range b.Items {
			if it.State != StatePreparing && it.State != StateQueued && it.State != StatePulled && it.State != StateFreedOnPixel {
				continue
			}
			if want[it.ID] {
				targetIDs = append(targetIDs, it.ID)
				if it.CachePath != "" {
					cachePaths = append(cachePaths, it.CachePath)
				}
				touchedSeqs[b.BatchSeq] = struct{}{}
			} else {
				remainBySeq[b.BatchSeq]++
			}
		}
	}

	if len(targetIDs) == 0 {
		return 0, nil
	}

	if err := m.immich.TagAssets(ctx, m.skipTag.ID, targetIDs); err != nil {
		return 0, err
	}
	_ = m.immich.UntagAssets(ctx, m.queuedTag.ID, targetIDs)

	ts := nowStr()
	for seq := range touchedSeqs {
		for _, id := range targetIDs {
			_, _ = m.db.Exec(`UPDATE batch_items SET state = ?, cache_path = '' WHERE user_slug = ? AND batch_seq = ? AND asset_id = ?`, StateSkipped, m.slug, seq, id)
		}
		if remainBySeq[seq] == 0 {
			_, _ = m.db.Exec(`UPDATE batches SET status = 'COMMITTED', committed_at = ? WHERE seq = ?`, ts, seq)
		}
		insertAudit(m.db, m.slug, "ASSET_BATCH_SKIPPED", actor, seq, "", fmt.Sprintf("skipped %d items", len(targetIDs)))
	}

	cleanupCachePaths(cachePaths)
	m.invalidateCacheLocked()
	return len(targetIDs), nil
}

func (m *RelayManager) UnskipAsset(ctx context.Context, assetID, actor string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	_ = m.immich.UntagAssets(ctx, m.skipTag.ID, []string{assetID})
	_ = m.immich.UntagAssets(ctx, m.unsupportedTag.ID, []string{assetID})
	_, _ = m.db.Exec(`UPDATE batch_items SET state = ? WHERE user_slug = ? AND asset_id = ? AND state IN (?, ?)`, StateUnskipped, m.slug, assetID, StateSkipped, StateUnsupported)
	insertAudit(m.db, m.slug, "ASSET_UNSKIPPED", actor, 0, assetID, "restored to pending")
	m.invalidateCacheLocked()
	return nil
}

func (m *RelayManager) ListActiveDAVItems() []RelayItem {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rows, err := m.db.Query(`
		SELECT i.row_id, i.batch_seq, i.asset_id, i.virtual_name, i.original_name, i.media_type,
		       i.visibility, i.live_video_id, i.is_live, i.cache_path, i.transcode_info,
		       i.size_bytes, i.file_created_at, i.state, i.queued_at, i.pulled_at, i.freed_at, i.synced_at
		FROM batch_items i
		INNER JOIN batches b ON b.seq = i.batch_seq
		WHERE i.user_slug = ? AND b.status = 'ACTIVE' AND i.state IN ('QUEUED', 'PULLED')
		ORDER BY i.row_id ASC`, m.slug)
	if err != nil {
		return nil
	}
	defer rows.Close()

	out := make([]RelayItem, 0)
	for rows.Next() {
		var it RelayItem
		var isLiveInt int
		if err := rows.Scan(
			&it.RowID, &it.BatchSeq, &it.ID, &it.VirtualName, &it.OriginalName,
			&it.Type, &it.Visibility, &it.LiveVideoID, &isLiveInt, &it.CachePath, &it.TranscodeInfo,
			&it.Size, &it.FileCreatedAt, &it.State,
			&it.QueuedAt, &it.PulledAt, &it.FreedAt, &it.SyncedAt,
		); err == nil {
			it.IsLive = isLiveInt != 0
			out = append(out, it)
		}
	}
	_ = rows.Err()
	return out
}

func (m *RelayManager) FindActiveDAVItem(name string) (RelayItem, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var it RelayItem
	var isLiveInt int
	err := m.db.QueryRow(`
		SELECT i.row_id, i.batch_seq, i.asset_id, i.virtual_name, i.original_name, i.media_type,
		       i.visibility, i.live_video_id, i.is_live, i.cache_path, i.transcode_info,
		       i.size_bytes, i.file_created_at, i.state, i.queued_at, i.pulled_at, i.freed_at, i.synced_at
		FROM batch_items i
		INNER JOIN batches b ON b.seq = i.batch_seq
		WHERE i.user_slug = ? AND b.status = 'ACTIVE' AND i.virtual_name = ? AND i.state IN ('QUEUED', 'PULLED')
		LIMIT 1`, m.slug, name).Scan(
		&it.RowID, &it.BatchSeq, &it.ID, &it.VirtualName, &it.OriginalName,
		&it.Type, &it.Visibility, &it.LiveVideoID, &isLiveInt, &it.CachePath, &it.TranscodeInfo,
		&it.Size, &it.FileCreatedAt, &it.State,
		&it.QueuedAt, &it.PulledAt, &it.FreedAt, &it.SyncedAt,
	)
	if err != nil {
		return RelayItem{}, false
	}
	it.IsLive = isLiveInt != 0
	return it, true
}

func (m *RelayManager) MarkPulled(batchSeq int64, assetID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _ = m.db.Exec(
		`UPDATE batch_items SET state = ?, pulled_at = ? WHERE user_slug = ? AND batch_seq = ? AND asset_id = ? AND state = ?`,
		StatePulled, nowStr(), m.slug, batchSeq, assetID, StateQueued,
	)
}

func (m *RelayManager) MarkFreedByDAVName(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	var (
		batchSeq int64
		assetID  string
		origName string
		state    string
	)
	err := m.db.QueryRow(`
		SELECT i.batch_seq, i.asset_id, i.original_name, i.state
		FROM batch_items i
		INNER JOIN batches b ON b.seq = i.batch_seq
		WHERE i.user_slug = ? AND b.status = 'ACTIVE' AND i.virtual_name = ?
		LIMIT 1`, m.slug, name).Scan(&batchSeq, &assetID, &origName, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return os.ErrNotExist
	}
	if err != nil {
		return err
	}
	if state != StatePulled && state != StateFreedOnPixel {
		return os.ErrPermission
	}
	if state == StatePulled {
		if _, err := m.db.Exec(
			`UPDATE batch_items SET state = ?, freed_at = ? WHERE user_slug = ? AND batch_seq = ? AND asset_id = ?`,
			StateFreedOnPixel, nowStr(), m.slug, batchSeq, assetID,
		); err != nil {
			return err
		}
		insertAudit(m.db, m.slug, "ASSET_FREED", "webdav", batchSeq, assetID, origName)
	}
	return nil
}

func (m *RelayManager) UpdateAutopilot(cfg AutopilotConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cfg.IntervalMinutes < 5 {
		cfg.IntervalMinutes = 5
	}
	cfg.WindowStartHour = max(0, min(23, cfg.WindowStartHour))
	cfg.WindowEndHour = max(0, min(23, cfg.WindowEndHour))
	cfg.LastRunAt = m.autopilot.LastRunAt
	cfg.LastResult = m.autopilot.LastResult

	if err := saveAutopilotConfig(m.db, m.slug, cfg); err != nil {
		return err
	}
	m.autopilot = cfg
	slog.Info("更新巡航策略", "user", m.slug, "enabled", cfg.Enabled, "every_m", cfg.IntervalMinutes)
	return nil
}

func (m *RelayManager) RunAutopilotCycle(ctx context.Context, force bool) (string, error) {
	m.mu.RLock()
	ap := m.autopilot
	m.mu.RUnlock()

	if !force {
		if !ap.Enabled {
			return "disabled", nil
		}
		if !inHourWindow(time.Now().Hour(), ap.WindowStartHour, ap.WindowEndHour) {
			return "outside window", nil
		}
		if ap.LastRunAt != "" {
			if last, err := time.Parse(time.RFC3339, ap.LastRunAt); err == nil {
				if time.Since(last) < time.Duration(ap.IntervalMinutes)*time.Minute {
					return "cooldown", nil
				}
			}
		}
	}

	var msgs []string
	if ap.AutoCommitFreed {
		if n, err := m.CommitBatch(ctx, 0, true, "autopilot"); err != nil {
			m.recordAutopilotRun("commit err: " + err.Error())
			m.notifyWebhook("autopilot_error", err.Error())
			return "", err
		} else if n > 0 {
			msgs = append(msgs, fmt.Sprintf("自动提交已释放 %d 项", n))
		}
	}

	if ap.AutoNextBatch {
		m.mu.RLock()
		actives, _ := m.loadActiveBatchesLocked()
		m.mu.RUnlock()
		if len(actives) == 0 {
			b, err := m.NextBatch(ctx, "autopilot")
			if err != nil {
				m.recordAutopilotRun("next batch err: " + err.Error())
				m.notifyWebhook("autopilot_error", err.Error())
				return "", err
			}
			if b != nil {
				msgs = append(msgs, fmt.Sprintf("自动锁定 Batch #%d (%d 项)", b.BatchSeq, len(b.Items)))
			} else {
				msgs = append(msgs, "无新增待同步资产")
			}
		}
	}

	summary := "巡航检查完成 (无变更)"
	if len(msgs) > 0 {
		summary = strings.Join(msgs, "; ")
		m.notifyWebhook("autopilot_sync", summary)
	}
	m.recordAutopilotRun(summary)
	return summary, nil
}

func (m *RelayManager) recordAutopilotRun(res string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.autopilot.LastRunAt = nowStr()
	m.autopilot.LastResult = res
	_ = saveAutopilotConfig(m.db, m.slug, m.autopilot)
}

func (m *RelayManager) notifyWebhook(event, message string) {
	if m.cfg.Notify.WebhookURL == "" {
		return
	}
	payload, _ := json.Marshal(map[string]string{
		"event":   event,
		"user":    m.displayName,
		"message": message,
		"time":    nowStr(),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.cfg.Notify.WebhookURL, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		resp.Body.Close()
	}
}

func inHourWindow(now, start, end int) bool {
	if start == end {
		return true
	}
	if start < end {
		return now >= start && now < end
	}
	return now >= start || now < end
}

func sanitizeName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.ReplaceAll(name, "/", "_")
	if name == "" || name == "." || name == ".." {
		return "asset.bin"
	}
	return name
}
