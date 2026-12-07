// internal/app/metrics.go
package app

import (
	"database/sql"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type BandwidthMeter struct {
	mu             sync.Mutex
	secBuckets     [60]int64
	secBucketTS    [60]int64
	qtrBuckets     [60]int64
	qtrBucketTS    [60]int64
	pendingDBBytes atomic.Int64
	totalBytes     atomic.Int64
	activeStreams  atomic.Int64
}

type SpeedPoint struct {
	Label string  `json:"label"`
	MBps  float64 `json:"mbps"`
	Bytes int64   `json:"bytes"`
}

type LiveMetrics struct {
	Window        string       `json:"window"`
	CustomMinutes int          `json:"custom_minutes"`
	CurrentMBps   float64      `json:"current_mbps"`
	PeakMBps      float64      `json:"peak_mbps"`
	WindowTotal   int64        `json:"window_total_bytes"`
	ActiveStreams int64        `json:"active_streams"`
	TotalStreamed int64        `json:"total_streamed_bytes"`
	Series        []SpeedPoint `json:"series"`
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
	// 按 1 分钟粒度落盘，空转分钟不写库
	bucketTS := time.Now().Truncate(time.Minute).Unix()
	_, _ = db.Exec(
		`INSERT INTO transfer_buckets(bucket_ts, bytes) VALUES(?, ?) ON CONFLICT(bucket_ts) DO UPDATE SET bytes = bytes + excluded.bytes`,
		bucketTS, delta,
	)
	cutoff := time.Now().Add(-7 * 24 * time.Hour).Unix()
	_, _ = db.Exec(`DELETE FROM transfer_buckets WHERE bucket_ts < ?`, cutoff)
}

func (b *BandwidthMeter) Snapshot(window string, customMin int, db *sql.DB) LiveMetrics {
	switch window {
	case "60s", "15m", "1h", "6h", "24h", "7d", "custom":
	default:
		window = "60s"
	}
	if customMin < 5 {
		customMin = 5
	}
	if customMin > 10080 {
		customMin = 10080
	}

	now := time.Now()
	nowUnix := now.Unix()
	var recent3s int64

	b.mu.Lock()
	for i := 0; i < 3; i++ {
		tSec := nowUnix - int64(i)
		idx := int(tSec % 60)
		if b.secBucketTS[idx] == tSec {
			recent3s += b.secBuckets[idx]
		}
	}

	var series []SpeedPoint
	var peakMBps float64
	var winTotal int64

	switch window {
	case "60s":
		series = make([]SpeedPoint, 60)
		for i := range 60 {
			tSec := nowUnix - int64(59-i)
			idx := int(tSec % 60)
			var v int64
			if b.secBucketTS[idx] == tSec {
				v = b.secBuckets[idx]
			}
			winTotal += v
			mbps := float64(v) / (1024 * 1024)
			series[i] = SpeedPoint{
				Label: time.Unix(tSec, 0).Format("15:04:05"),
				MBps:  mbps,
				Bytes: v,
			}
			if mbps > peakMBps {
				peakMBps = mbps
			}
		}
	case "15m":
		series = make([]SpeedPoint, 60)
		curQ := nowUnix / 15
		for i := 0; i < 60; i++ {
			tQ := curQ - int64(59-i)
			idx := int(tQ % 60)
			var v int64
			if b.qtrBucketTS[idx] == tQ {
				v = b.qtrBuckets[idx]
			}
			winTotal += v
			mbps := float64(v) / 15.0 / (1024 * 1024)
			series[i] = SpeedPoint{
				Label: time.Unix(tQ*15, 0).Format("15:04:05"),
				MBps:  mbps,
				Bytes: v,
			}
			if mbps > peakMBps {
				peakMBps = mbps
			}
		}
	}
	b.mu.Unlock()

	if window != "60s" && window != "15m" {
		var totalMinutes int
		var stepMinutes int
		timeFmt := "15:04"
		switch window {
		case "1h":
			totalMinutes, stepMinutes = 60, 1
		case "6h":
			totalMinutes, stepMinutes = 360, 5
		case "24h":
			totalMinutes, stepMinutes = 1440, 30
		case "7d":
			totalMinutes, stepMinutes, timeFmt = 10080, 180, "01-02 15:04"
		case "custom":
			totalMinutes = customMin
			stepMinutes = max(1, totalMinutes/60)
			if totalMinutes > 1440 {
				timeFmt = "01-02 15:04"
			}
		}

		slots := max(1, totalMinutes/stepMinutes)
		stepSec := int64(stepMinutes) * 60
		endBucket := now.Truncate(time.Minute)
		startTS := endBucket.Unix() - int64(slots-1)*stepSec

		slotBytes := make([]int64, slots)
		if db != nil {
			rows, err := db.Query(`SELECT bucket_ts, bytes FROM transfer_buckets WHERE bucket_ts >= ?`, startTS)
			if err == nil {
				for rows.Next() {
					var ts, by int64
					if rows.Scan(&ts, &by) == nil {
						idx := int((ts - startTS) / stepSec)
						if idx >= 0 && idx < slots {
							slotBytes[idx] += by
						}
					}
				}
				_ = rows.Err()
				rows.Close()
			}
		}
		// 合并内存尚未落盘的数据
		if curIdx := int((endBucket.Unix() - startTS) / stepSec); curIdx >= 0 && curIdx < slots {
			slotBytes[curIdx] += b.pendingDBBytes.Load()
		}

		series = make([]SpeedPoint, slots)
		for i := 0; i < slots; i++ {
			v := slotBytes[i]
			winTotal += v
			mbps := float64(v) / float64(stepSec) / (1024 * 1024)
			series[i] = SpeedPoint{
				Label: time.Unix(startTS+int64(i)*stepSec, 0).Format(timeFmt),
				MBps:  mbps,
				Bytes: v,
			}
			if mbps > peakMBps {
				peakMBps = mbps
			}
		}
	}

	return LiveMetrics{
		Window:        window,
		CustomMinutes: customMin,
		CurrentMBps:   float64(recent3s) / 3.0 / (1024 * 1024),
		PeakMBps:      peakMBps,
		WindowTotal:   winTotal,
		ActiveStreams: max(0, b.activeStreams.Load()),
		TotalStreamed: b.totalBytes.Load(),
		Series:        series,
	}
}

func ParseCustomMinutes(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 180
	}
	return n
}

func (b *BandwidthMeter) WritePrometheus(w io.Writer, managers []*RelayManager, webdavOn bool) {
	live := b.Snapshot("60s", 60, nil)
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
