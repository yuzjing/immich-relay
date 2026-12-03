package app

import (
	"database/sql"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

type BandwidthMeter struct {
	mu             sync.Mutex
	secBuckets     [60]int64
	secBucketTS    [60]int64
	qtrBuckets     [60]int64 // 15s 桶 * 60 = 15 分钟
	qtrBucketTS    [60]int64
	pendingDBBytes atomic.Int64
	totalBytes     atomic.Int64
	activeStreams  atomic.Int64
}

type LiveMetrics struct {
	Window        string    `json:"window"` // 60s | 15m | 24h
	CurrentMBps   float64   `json:"current_mbps"`
	PeakMBps      float64   `json:"peak_mbps"`
	WindowTotal   int64     `json:"window_total_bytes"`
	ActiveStreams int64     `json:"active_streams"`
	TotalStreamed int64     `json:"total_streamed_bytes"`
	SeriesMBps    []float64 `json:"series_mbps"`
}

func NewBandwidthMeter() *BandwidthMeter {
	return &BandwidthMeter{}
}

func (b *BandwidthMeter) BeginStream() { b.activeStreams.Add(1) }
func (b *BandwidthMeter) EndStream()   { b.activeStreams.Add(-1) }

func (b *BandwidthMeter) Record(n int) {
	if n <= 0 {
		return
	}
	b.totalBytes.Add(int64(n))
	b.pendingDBBytes.Add(int64(n))

	now := time.Now().Unix()
	sIdx := int(now % 60)
	qTS := now / 15
	qIdx := int(qTS % 60)

	b.mu.Lock()
	if b.secBucketTS[sIdx] != now {
		b.secBucketTS[sIdx] = now
		b.secBuckets[sIdx] = 0
	}
	b.secBuckets[sIdx] += int64(n)

	if b.qtrBucketTS[qIdx] != qTS {
		b.qtrBucketTS[qIdx] = qTS
		b.qtrBuckets[qIdx] = 0
	}
	b.qtrBuckets[qIdx] += int64(n)
	b.mu.Unlock()
}

func (b *BandwidthMeter) FlushToDB(db *sql.DB) {
	delta := b.pendingDBBytes.Swap(0)
	if delta <= 0 || db == nil {
		return
	}
	bucketTS := time.Now().Truncate(30 * time.Minute).Unix()
	_, _ = db.Exec(
		`INSERT INTO transfer_buckets(bucket_ts, bytes) VALUES(?, ?) ON CONFLICT(bucket_ts) DO UPDATE SET bytes = bytes + excluded.bytes`,
		bucketTS, delta,
	)
	cutoff := time.Now().Add(-7 * 24 * time.Hour).Unix()
	_, _ = db.Exec(`DELETE FROM transfer_buckets WHERE bucket_ts < ?`, cutoff)
}

func (b *BandwidthMeter) Snapshot(window string, db *sql.DB) LiveMetrics {
	if window != "15m" && window != "24h" {
		window = "60s"
	}

	now := time.Now().Unix()
	var recent3s int64

	b.mu.Lock()
	for i := 0; i < 3; i++ {
		tSec := now - int64(i)
		idx := int(tSec % 60)
		if b.secBucketTS[idx] == tSec {
			recent3s += b.secBuckets[idx]
		}
	}

	var series []float64
	var peakMBps float64
	var winTotal int64

	switch window {
	case "60s":
		series = make([]float64, 60)
		for i := 0; i < 60; i++ {
			tSec := now - int64(59-i)
			idx := int(tSec % 60)
			var v int64
			if b.secBucketTS[idx] == tSec {
				v = b.secBuckets[idx]
			}
			winTotal += v
			mbps := float64(v) / (1024 * 1024)
			series[i] = mbps
			if mbps > peakMBps {
				peakMBps = mbps
			}
		}
	case "15m":
		series = make([]float64, 60)
		curQ := now / 15
		for i := 0; i < 60; i++ {
			tQ := curQ - int64(59-i)
			idx := int(tQ % 60)
			var v int64
			if b.qtrBucketTS[idx] == tQ {
				v = b.qtrBuckets[idx]
			}
			winTotal += v
			mbps := float64(v) / 15.0 / (1024 * 1024)
			series[i] = mbps
			if mbps > peakMBps {
				peakMBps = mbps
			}
		}
	}
	b.mu.Unlock()

	if window == "24h" {
		series = make([]float64, 48)
		endBucket := time.Now().Truncate(30 * time.Minute)
		startTS := endBucket.Add(-47 * 30 * time.Minute).Unix()
		bucketMap := make(map[int64]int64)
		if db != nil {
			rows, err := db.Query(`SELECT bucket_ts, bytes FROM transfer_buckets WHERE bucket_ts >= ?`, startTS)
			if err == nil {
				for rows.Next() {
					var ts, by int64
					if rows.Scan(&ts, &by) == nil {
						bucketMap[ts] = by
					}
				}
				_ = rows.Err()
				rows.Close()
			}
		}
		// 加上内存还没落盘的增量
		curTS := endBucket.Unix()
		bucketMap[curTS] += b.pendingDBBytes.Load()

		for i := 0; i < 48; i++ {
			ts := startTS + int64(i)*1800
			v := bucketMap[ts]
			winTotal += v
			mbps := float64(v) / 1800.0 / (1024 * 1024)
			series[i] = mbps
			if mbps > peakMBps {
				peakMBps = mbps
			}
		}
	}

	return LiveMetrics{
		Window:        window,
		CurrentMBps:   float64(recent3s) / 3.0 / (1024 * 1024),
		PeakMBps:      peakMBps,
		WindowTotal:   winTotal,
		ActiveStreams: max(0, b.activeStreams.Load()),
		TotalStreamed: b.totalBytes.Load(),
		SeriesMBps:    series,
	}
}

// WritePrometheus 仅读取内存原子计数与已缓存快照，0 Immich 请求
func (b *BandwidthMeter) WritePrometheus(w io.Writer, managers []*RelayManager, webdavOn bool) {
	live := b.Snapshot("60s", nil)
	webdavFlag := 0
	if webdavOn {
		webdavFlag = 1
	}

	fmt.Fprintln(w, "# HELP immich_relay_webdav_enabled Whether WebDAV endpoint is accepting traffic (1=enabled, 0=paused)")
	fmt.Fprintln(w, "# TYPE immich_relay_webdav_enabled gauge")
	fmt.Fprintf(w, "immich_relay_webdav_enabled %d\n", webdavFlag)

	fmt.Fprintln(w, "# HELP immich_relay_webdav_streamed_bytes_total Total bytes streamed over WebDAV since start")
	fmt.Fprintln(w, "# TYPE immich_relay_webdav_streamed_bytes_total counter")
	fmt.Fprintf(w, "immich_relay_webdav_streamed_bytes_total %d\n", live.TotalStreamed)

	fmt.Fprintln(w, "# HELP immich_relay_webdav_active_streams Active WebDAV download streams")
	fmt.Fprintln(w, "# TYPE immich_relay_webdav_active_streams gauge")
	fmt.Fprintf(w, "immich_relay_webdav_active_streams %d\n", live.ActiveStreams)

	fmt.Fprintln(w, "# HELP immich_relay_webdav_rate_bytes_per_second Current 3s average WebDAV bandwidth in bytes/sec")
	fmt.Fprintln(w, "# TYPE immich_relay_webdav_rate_bytes_per_second gauge")
	fmt.Fprintf(w, "immich_relay_webdav_rate_bytes_per_second %.0f\n", live.CurrentMBps*1024*1024)

	fmt.Fprintln(w, "# HELP immich_relay_assets_count Cached asset count by user and state")
	fmt.Fprintln(w, "# TYPE immich_relay_assets_count gauge")
	fmt.Fprintln(w, "# HELP immich_relay_assets_bytes Cached asset volume in bytes by user and state")
	fmt.Fprintln(w, "# TYPE immich_relay_assets_bytes gauge")
	fmt.Fprintln(w, "# HELP immich_relay_autopilot_enabled Whether autopilot is enabled for user")
	fmt.Fprintln(w, "# TYPE immich_relay_autopilot_enabled gauge")

	for _, m := range managers {
		m.mu.RLock()
		c := m.cache
		apOn := 0
		if m.autopilot.Enabled {
			apOn = 1
		}
		slug := m.slug
		m.mu.RUnlock()

		fmt.Fprintf(w, "immich_relay_autopilot_enabled{user=%q} %d\n", slug, apOn)
		if c != nil {
			fmt.Fprintf(w, "immich_relay_assets_count{user=%q,state=\"synced\"} %d\n", slug, c.synced.Total)
			fmt.Fprintf(w, "immich_relay_assets_count{user=%q,state=\"queued\"} %d\n", slug, c.queued.Total)
			fmt.Fprintf(w, "immich_relay_assets_count{user=%q,state=\"pending\"} %d\n", slug, c.pending.Total)
			fmt.Fprintf(w, "immich_relay_assets_count{user=%q,state=\"skipped\"} %d\n", slug, c.skipped)

			fmt.Fprintf(w, "immich_relay_assets_bytes{user=%q,state=\"synced\"} %d\n", slug, c.synced.Bytes)
			fmt.Fprintf(w, "immich_relay_assets_bytes{user=%q,state=\"queued\"} %d\n", slug, c.queued.Bytes)
			fmt.Fprintf(w, "immich_relay_assets_bytes{user=%q,state=\"pending\"} %d\n", slug, c.pending.Bytes)
		}
	}
}
