// internal/app/app.go
package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/yuzjing/immich-relay/assets"
	"github.com/yuzjing/immich-relay/internal/config"
)

type Application struct {
	cfg *config.Config
}

func New(cfg *config.Config) *Application {
	return &Application{cfg: cfg}
}

func (a *Application) Run(ctx context.Context) error {
	meter := NewBandwidthMeter()
	bySlug, ordered, byDAVUser, db, err := InitManagers(ctx, a.cfg, meter)
	if err != nil {
		return err
	}
	defer db.Close()

	tools, err := NewToolManager(a.cfg.App.DataDir, a.cfg.App.CacheDir, a.cfg.App.ToolsDir, a.cfg.App.ToolsProxyEnabled, a.cfg.App.ToolsProxy, a.cfg.App.ToolsMirror, db)
	if err != nil {
		return err
	}

	prepCh := make(chan struct{}, 16)
	for _, m := range ordered {
		m.tools = tools
		m.notifyPrep = prepCh
	}

	var webdavEnabled atomic.Bool
	webdavEnabled.Store(loadBoolSetting(db, "global:webdav_enabled", true))

	var metricsEnabled atomic.Bool
	metricsEnabled.Store(loadBoolSetting(db, "global:metrics_enabled", a.cfg.Server.MetricsEnabled))

	resolveMgr := func(r *http.Request) *RelayManager {
		if slug := r.URL.Query().Get("user"); slug != "" {
			if m, ok := bySlug[slug]; ok {
				return m
			}
		}
		return ordered[0]
	}

	// 后台异步预处理 Worker（FFmpeg Level 0/1/2 与专属修复）
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			for _, m := range ordered {
				for m.ProcessPreparingOne(ctx) {
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-prepCh:
			case <-ticker.C:
			}
		}
	}()

	// 每分钟：流量桶落盘 + 自动巡航调度
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				meter.FlushToDB(db)
				for _, m := range ordered {
					res, err := m.RunAutopilotCycle(ctx, false)
					if err != nil {
						slog.Warn("自动巡航异常", "user", m.slug, "err", err)
					} else if res != "disabled" && res != "outside window" && res != "cooldown" {
						slog.Info("自动巡航执行", "user", m.slug, "result", res)
					}
				}
			}
		}
	}()

	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		if !metricsEnabled.Load() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		meter.WritePrometheus(w, ordered, webdavEnabled.Load())
	})

	mux.HandleFunc("GET /api/users", func(w http.ResponseWriter, r *http.Request) {
		list := make([]UserSummary, 0, len(ordered))
		for _, m := range ordered {
			list = append(list, UserSummary{Slug: m.slug, DisplayName: m.displayName})
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": list})
	})

	mux.HandleFunc("GET /api/overview", func(w http.ResponseWriter, r *http.Request) {
		force := r.URL.Query().Get("refresh") == "1"
		ov, err := BuildGlobalOverview(r.Context(), ordered, meter, force, webdavEnabled.Load(), metricsEnabled.Load())
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, ov)
	})

	mux.HandleFunc("GET /api/metrics/live", func(w http.ResponseWriter, r *http.Request) {
		win := r.URL.Query().Get("window")
		mins := ParseCustomMinutes(r.URL.Query().Get("minutes"))
		writeJSON(w, http.StatusOK, meter.Snapshot(win, mins, db))
	})

	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		force := r.URL.Query().Get("refresh") == "1"
		win := r.URL.Query().Get("window")
		mins := ParseCustomMinutes(r.URL.Query().Get("minutes"))
		st, err := m.Status(r.Context(), force, win, mins, webdavEnabled.Load(), metricsEnabled.Load())
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("POST /api/settings/webdav", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := saveBoolSetting(db, "global:webdav_enabled", body.Enabled); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		webdavEnabled.Store(body.Enabled)
		writeJSON(w, http.StatusOK, map[string]bool{"enabled": body.Enabled})
	})

	mux.HandleFunc("POST /api/settings/metrics", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := saveBoolSetting(db, "global:metrics_enabled", body.Enabled); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		metricsEnabled.Store(body.Enabled)
		writeJSON(w, http.StatusOK, map[string]bool{"enabled": body.Enabled})
	})

	mux.HandleFunc("POST /api/limits", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		var body RelayLimits
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := m.UpdateLimits(body); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, body)
	})

	mux.HandleFunc("POST /api/batch/next", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		batch, err := m.NextBatch(r.Context(), "manual")
		if err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"batch": batch})
	})

	mux.HandleFunc("POST /api/batch/reconcile", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		cleaned, err := m.ReconcileActiveAssets(r.Context(), "manual")
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"cleaned": cleaned})
	})

	mux.HandleFunc("POST /api/batch/repair", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		var body struct {
			AssetIDs      []string `json:"asset_ids"`
			Preset        string   `json:"preset"`
			CustomEnabled *bool    `json:"custom_enabled"`
			CustomArgs    *string  `json:"custom_args"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		fromUnsup := r.URL.Query().Get("mode") == "unsupported"
		batch, err := m.CreateRepairBatch(r.Context(), body.AssetIDs, fromUnsup, body.Preset, body.CustomEnabled, body.CustomArgs, "manual")
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"batch": batch})
	})

	mux.HandleFunc("POST /api/batch/commit", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		var body struct {
			AssetIDs []string `json:"asset_ids"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if len(body.AssetIDs) > 0 {
			count, err := m.CommitSelected(r.Context(), body.AssetIDs, "manual")
			if err != nil {
				writeErr(w, http.StatusBadGateway, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]int{"committed": count})
			return
		}

		onlyFreed := r.URL.Query().Get("mode") == "freed"
		var seq int64
		if s := r.URL.Query().Get("seq"); s != "" {
			seq, _ = strconv.ParseInt(s, 10, 64)
		}
		count, err := m.CommitBatch(r.Context(), seq, onlyFreed, "manual")
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"committed": count})
	})

	mux.HandleFunc("POST /api/batch/skip", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		var body struct {
			AssetIDs []string `json:"asset_ids"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		count, err := m.SkipBatchAssets(r.Context(), body.AssetIDs, "manual")
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"skipped": count})
	})

	mux.HandleFunc("POST /api/batch/unsupported", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		var body struct {
			AssetIDs []string `json:"asset_ids"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		count, err := m.MarkUnsupportedAssets(r.Context(), body.AssetIDs, "manual")
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"unsupported": count})
	})

	mux.HandleFunc("POST /api/batch/rollback", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		var seq int64
		if s := r.URL.Query().Get("seq"); s != "" {
			seq, _ = strconv.ParseInt(s, 10, 64)
		}
		count, err := m.RollbackBatch(r.Context(), seq, "manual")
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"rolled_back": count})
	})

	mux.HandleFunc("POST /api/batches/{seq}/revert", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("无效的批次序号"))
			return
		}
		count, err := m.RevertBatch(r.Context(), seq, "manual")
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"reverted": count})
	})

	mux.HandleFunc("POST /api/batches/{seq}/restore", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("无效的批次序号"))
			return
		}
		count, err := m.RestoreBatchItems(r.Context(), seq, "manual")
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"restored": count})
	})

	mux.HandleFunc("DELETE /api/batches/{seq}", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("无效的批次序号"))
			return
		}
		if err := m.PurgeBatch(seq, "manual"); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "purged"})
	})

	mux.HandleFunc("GET /api/batches/{seq}/items", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("无效的批次序号"))
			return
		}
		items, err := m.GetBatchItems(seq)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("GET /api/trace", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		q := r.URL.Query().Get("q")
		st := r.URL.Query().Get("state")
		ext := r.URL.Query().Get("ext")
		res, err := m.TraceAssets(q, st, ext, 120)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("POST /api/assets/{id}/skip", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		if err := m.SkipAsset(r.Context(), r.PathValue("id"), "manual"); err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "skipped"})
	})

	mux.HandleFunc("POST /api/assets/{id}/unskip", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		if err := m.UnskipAsset(r.Context(), r.PathValue("id"), "manual"); err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "unskipped"})
	})

	mux.HandleFunc("GET /api/assets/{id}/detail", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		d, err := m.immich.GetAssetDetail(r.Context(), r.PathValue("id"))
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, d)
	})

	mux.HandleFunc("GET /api/assets/{id}/thumbnail", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		resp, err := m.immich.GetThumbnail(r.Context(), r.PathValue("id"), r.URL.Query().Get("size"))
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		defer resp.Body.Close()
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})

	mux.HandleFunc("GET /api/assets/{id}/video", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		resp, err := m.immich.OpenVideoPlayback(r.Context(), r.PathValue("id"), r.Header.Get("Range"))
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		defer resp.Body.Close()
		for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
			if v := resp.Header.Get(h); v != "" {
				w.Header().Set(h, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})

	mux.HandleFunc("POST /api/autopilot", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		var body AutopilotConfig
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := m.UpdateAutopilot(body); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
	})

	mux.HandleFunc("POST /api/autopilot/run", func(w http.ResponseWriter, r *http.Request) {
		m := resolveMgr(r)
		res, err := m.RunAutopilotCycle(r.Context(), true)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": res})
	})

	mux.HandleFunc("GET /api/tools/ffmpeg", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("check") == "1" {
			q := r.URL.Query()
			var pe *bool
			if q.Has("proxy_enabled") {
				if b, err := strconv.ParseBool(q.Get("proxy_enabled")); err == nil {
					pe = &b
				}
			}
			saveNet := pe != nil || q.Has("proxy") || q.Has("mirror")
			st, err := tools.CheckLatest(r.Context(), pe, q.Get("proxy"), q.Get("mirror"), saveNet)
			if err != nil {
				writeErr(w, http.StatusBadGateway, err)
				return
			}
			writeJSON(w, http.StatusOK, st)
			return
		}
		writeJSON(w, http.StatusOK, tools.Snapshot())
	})

	mux.HandleFunc("POST /api/tools/ffmpeg/network", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ProxyEnabled bool   `json:"proxy_enabled"`
			ProxyURL     string `json:"proxy_url"`
			MirrorURL    string `json:"mirror_url"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, tools.UpdateNetworkSettings(&body.ProxyEnabled, body.ProxyURL, body.MirrorURL))
	})

	mux.HandleFunc("POST /api/tools/ffmpeg/install", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ProxyEnabled *bool   `json:"proxy_enabled"`
			ProxyURL     *string `json:"proxy_url"`
			MirrorURL    *string `json:"mirror_url"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
		saveNet := body.ProxyEnabled != nil || body.ProxyURL != nil || body.MirrorURL != nil
		var p, m string
		if body.ProxyURL != nil {
			p = *body.ProxyURL
		}
		if body.MirrorURL != nil {
			m = *body.MirrorURL
		}
		if saveNet {
			tools.UpdateNetworkSettings(body.ProxyEnabled, p, m)
		}
		go func(pe *bool, proxy, mirror string, save bool) {
			if err := tools.InstallOrUpdate(context.Background(), pe, proxy, mirror, save); err != nil {
				slog.Error("FFmpeg 安装/更新失败", "err", err)
			}
		}(body.ProxyEnabled, p, m, saveNet)
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "installing"})
	})

	mux.HandleFunc("DELETE /api/tools/ffmpeg", func(w http.ResponseWriter, r *http.Request) {
		if err := tools.Uninstall(); err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "uninstalled"})
	})

	mux.HandleFunc("POST /api/tools/ffmpeg/clear-cache", func(w http.ResponseWriter, r *http.Request) {
		n, err := tools.ClearOrphanCache()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"removed": n})
	})

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, errors.New("API route not found: "+r.Method+" "+r.URL.Path))
	})

	davPrefix := a.cfg.WebDAV.Prefix
	davHandler := NewMultiWebDAVHandler(davPrefix, a.cfg.Users, byDAVUser, ordered[0], webdavEnabled.Load)
	mux.Handle(davPrefix+"/", davHandler)
	mux.Handle(davPrefix, davHandler)

	distFS, err := assets.DistFS()
	if err != nil {
		return err
	}
	mux.Handle("/", http.FileServerFS(distFS))

	srv := &http.Server{
		Addr:              a.cfg.Server.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("HTTP & WebDAV 服务监听中", "addr", a.cfg.Server.Listen, "users", len(ordered), "webdav", davPrefix)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		slog.Info("收到退出信号，正在落盘流量统计并优雅关闭...")
		meter.FlushToDB(db)
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutCtx)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}
