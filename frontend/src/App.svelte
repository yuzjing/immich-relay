<script lang="ts">
  type ThemeMode = 'auto' | 'dark' | 'light';
  type LiveWindow = '60s' | '15m' | '1h' | '6h' | '24h' | '7d' | 'custom';
  type LimitMode = 'size' | 'count' | 'both';
  type LivePhotoMode = 'skip_live' | 'still_only' | 'pair';
  type ExtAction = 'skip' | 'mark_unsupported';
  type RepairPreset = 'h264_8bit' | 'hevc_10bit' | 'remux_mp4';
  type StageTab = 'queue' | 'pulled' | 'freed' | 'audit';

  interface UserSummary { slug: string; display_name: string; }
  interface ExtStat { ext: string; count: number; bytes: number; }
  interface SizeBucketStat { label: string; count: number; }
  interface FFmpegToolState {
    installed: boolean; installing: boolean; version: string; release_tag: string;
    installed_at: string; tools_bytes: number; latest_tag: string; latest_published_at: string;
    cache_files: number; cache_bytes: number; tools_dir: string; cache_dir: string;
    proxy_enabled: boolean; proxy_url: string; mirror_url: string; last_error: string;
  }
  interface SpeedPoint { label: string; mbps: number; bytes: number; }
  interface LiveMetrics {
    window: LiveWindow; custom_minutes: number; current_mbps: number; peak_mbps: number;
    window_total_bytes: number; active_streams: number; total_streamed_bytes: number; series: SpeedPoint[];
  }
  interface MemberOverview {
    user_slug: string; user_name: string; synced_count: number; queued_count: number;
    pending_count: number; skipped_count: number; synced_bytes: number; pending_bytes: number; active_items: number;
  }
  interface GlobalOverview {
    synced_count: number; queued_count: number; pending_count: number; skipped_count: number;
    synced_bytes: number; pending_bytes: number; live: LiveMetrics; members: MemberOverview[];
  }
  interface RelayItem {
    row_id: number; batch_seq: number; id: string; virtual_name: string; original_name: string;
    type: string; visibility: string; live_video_id: string; is_live: boolean; force_transcode?: boolean;
    cache_path: string; transcode_info: string; size: number; file_created_at: string;
    state: string; queued_at: string; pulled_at: string; freed_at: string; synced_at: string;
  }
  interface TraceResult { items: RelayItem[]; total_count: number; total_bytes: number; by_ext: ExtStat[]; }
  interface AssetDetail {
    id: string; type: string; visibility: string; livePhotoVideoId?: string;
    originalFileName: string; originalPath: string; localDateTime: string;
  }
  interface BatchLease { batch_seq: number; status: string; actor: string; policy: string; created_at: string; items: RelayItem[]; }
  interface BatchSummary {
    batch_seq: number; status: string; actor: string; policy: string; created_at: string;
    committed_at: string; total_count: number; synced_count: number; total_bytes: number;
  }
  interface YearTelemetry { year: number; synced: number; queued: number; pending: number; }
  interface MediaTelemetry { images_synced: number; images_pending: number; videos_synced: number; videos_pending: number; }
  interface AutopilotConfig {
    enabled: boolean; interval_minutes: number; window_start_hour: number; window_end_hour: number;
    auto_commit_freed: boolean; auto_next_batch: boolean; last_run_at: string; last_result: string;
  }
  interface StatusSnapshot {
    user_slug: string; user_name: string; immich_external_url: string;
    queued_count: number; synced_count: number; pending_count: number;
    synced_live_count: number; live_pending_count: number; locked_pending_count: number;
    skipped_count: number; unsupported_count: number; source_deleted_count: number; preparing_count: number;
    synced_bytes: number; queued_bytes: number; pending_bytes: number; unsupported_bytes: number; source_deleted_bytes: number;
    resident_cap_gb: number; limit_mode: LimitMode; max_batch_gb: number; max_batch_count: number;
    live_photo_mode: LivePhotoMode; include_locked: boolean; ext_filter_enabled: boolean;
    blocked_exts: string; ext_action: ExtAction; remux_enabled: boolean; transcode_enabled: boolean;
    repair_preset: RepairPreset; repair_custom_enabled: boolean; repair_custom_args: string;
    webdav_prefix: string; webdav_enabled: boolean; metrics_enabled: boolean; stats_cached_at: string;
    media: MediaTelemetry; yearly: YearTelemetry[]; format_stats: ExtStat[]; size_buckets: SizeBucketStat[];
    live: LiveMetrics; ffmpeg: FFmpegToolState; autopilot: AutopilotConfig;
    active_batches: BatchLease[]; batches: BatchSummary[];
  }

  let users = $state<UserSummary[]>([]);
  let currentUserSlug = $state('');
  let multiUserMode = $state(typeof localStorage !== 'undefined' ? localStorage.getItem('relay_multi_mode') === '1' : false);
  let overview = $state<GlobalOverview | null>(null);
  let status = $state<StatusSnapshot | null>(null);

  let liveWindow = $state<LiveWindow>('60s');
  let customMinutes = $state(180);
  let live = $state<LiveMetrics>({
    window: '60s', custom_minutes: 180, current_mbps: 0, peak_mbps: 0,
    window_total_bytes: 0, active_streams: 0, total_streamed_bytes: 0, series: []
  });

  let busy = $state(false);
  let errorMsg = $state('');
  let notice = $state('');
  let confirmKey = $state<string | null>(null);
  let confirmTimer: number | undefined;

  let theme = $state<ThemeMode>((typeof localStorage !== 'undefined' && (localStorage.getItem('relay_theme') as ThemeMode)) || 'auto');
  let hoverYear = $state<YearTelemetry | null>(null);
  let yearLogScale = $state(false);
  let hoverSpeedIdx = $state<number | null>(null);
  let hoverBatch = $state<BatchSummary | null>(null);

  // 工作台 Tab & 布局状态
  let activeTab = $state<StageTab>('queue');
  let tabInitialized = $state(false);
  let autopilotOpen = $state(false);
  let chartsExpanded = $state(typeof localStorage !== 'undefined' ? localStorage.getItem('relay_charts_open') !== '0' : true);

  let selectedActiveSeq = $state(0);
  let previewExpanded = $state(typeof localStorage !== 'undefined' ? localStorage.getItem('relay_preview_open') !== '0' : true);
  let subFilter = $state<'ALL' | 'PREPARING' | 'QUEUED' | 'VIDEO' | 'LIVE'>('ALL');
  let batchExtFilter = $state('ALL');
  let batchPage = $state(0);
  const PAGE_SIZE = 40;

  let selectMode = $state(false);
  let selectedIDs = $state<string[]>([]);
  const selectedSet = $derived(new Set(selectedIDs));

  let limitMode = $state<LimitMode>('size');
  let limitGB = $state(50);
  let limitCount = $state(5000);
  let livePhotoMode = $state<LivePhotoMode>('still_only');
  let includeLocked = $state(false);
  let extFilterEnabled = $state(false);
  let blockedExts = $state('');
  let extAction = $state<ExtAction>('skip');
  let remuxEnabled = $state(false);
  let transcodeEnabled = $state(false);
  let repairPreset = $state<RepairPreset>('h264_8bit');
  let repairCustomEnabled = $state(false);
  let repairCustomArgs = $state('');

  let ffmpegOpen = $state(false);
  let toolProxyEnabled = $state(false);
  let toolProxy = $state('');
  let toolMirror = $state('');
  let toolNetSynced = $state(false);
  let toolNotice = $state('');

  let apDraft = $state<AutopilotConfig>({
    enabled: false, interval_minutes: 360, window_start_hour: 1, window_end_hour: 6,
    auto_commit_freed: true, auto_next_batch: true, last_run_at: '', last_result: ''
  });

  let batchHistPage = $state(0);
  const HIST_PAGE_SIZE = 6;

  let traceQuery = $state('');
  let traceState = $state('ALL');
  let traceExt = $state('ALL');
  let traceResult = $state<TraceResult | null>(null);

  let inspectedSeq = $state<number | null>(null);
  let inspectedItems = $state<RelayItem[]>([]);
  let inspectPage = $state(0);
  const INSPECT_PAGE_SIZE = 24;

  let previewItem = $state<RelayItem | null>(null);
  let previewDetail = $state<AssetDetail | null>(null);

  const memberColors = ['var(--mauve)', 'var(--teal)', 'var(--peach)', 'var(--sky)', 'var(--pink)'];
  const extColors = ['var(--mauve)', 'var(--sky)', 'var(--teal)', 'var(--green)', 'var(--peach)', 'var(--pink)', 'var(--lavender)', 'var(--muted)'];

  const userParam = $derived(currentUserSlug ? `user=${encodeURIComponent(currentUserSlug)}` : '');
  const activeBatches = $derived(status?.active_batches ?? []);

  const allActiveItems = $derived.by(() => {
    const out: RelayItem[] = [];
    for (const b of activeBatches) {
      for (const it of b.items ?? []) {
        if (it.state === 'PREPARING' || it.state === 'QUEUED' || it.state === 'PULLED' || it.state === 'FREED_ON_PIXEL') out.push(it);
      }
    }
    return out;
  });

  const allPrepOrQueued = $derived(allActiveItems.filter((i) => i.state === 'PREPARING' || i.state === 'QUEUED').length);
  const allPulledCount = $derived(allActiveItems.filter((i) => i.state === 'PULLED').length);
  const allFreedCount = $derived(allActiveItems.filter((i) => i.state === 'FREED_ON_PIXEL').length);
  const allActiveImages = $derived(allActiveItems.filter((i) => i.type !== 'VIDEO').length);
  const allActiveVideos = $derived(allActiveItems.filter((i) => i.type === 'VIDEO').length);
  const allActiveLive = $derived(allActiveItems.filter((i) => i.is_live).length);
  const allActiveBytes = $derived(allActiveItems.reduce((a, i) => a + i.size, 0));
  const residentBytes = $derived(allActiveItems.filter((i) => i.state === 'PREPARING' || i.state === 'QUEUED' || i.state === 'PULLED').reduce((a, i) => a + i.size, 0));

  // 当前工作台 Tab 对应的批次胶囊（只展示在本阶段有资产的批次）
  const tabStageBatches = $derived.by(() => {
    if (activeTab === 'audit') return [];
    return activeBatches
      .map((b) => {
        const items = (b.items ?? []).filter((it) => {
          if (activeTab === 'queue') return it.state === 'PREPARING' || it.state === 'QUEUED';
          if (activeTab === 'pulled') return it.state === 'PULLED';
          return it.state === 'FREED_ON_PIXEL';
        });
        return {
          batch_seq: b.batch_seq,
          actor: b.actor,
          policy: b.policy,
          created_at: b.created_at,
          items,
          bytes: items.reduce((a, x) => a + x.size, 0)
        };
      })
      .filter((b) => b.items.length > 0);
  });

  const effectiveSeq = $derived(
    selectedActiveSeq > 0 && tabStageBatches.some((b) => b.batch_seq === selectedActiveSeq) ? selectedActiveSeq : 0
  );

  const selectedBatchMeta = $derived(
    effectiveSeq > 0 ? tabStageBatches.find((b) => b.batch_seq === effectiveSeq) ?? null : null
  );

  const stageItems = $derived.by(() => {
    if (effectiveSeq > 0 && selectedBatchMeta) return selectedBatchMeta.items;
    return tabStageBatches.flatMap((b) => b.items);
  });

  const stageBytesTotal = $derived(stageItems.reduce((a, i) => a + i.size, 0));
  const stageExts = $derived.by(() => {
    const s = new Set<string>();
    for (const it of stageItems) {
      const idx = it.original_name.lastIndexOf('.');
      if (idx > 0) s.add(it.original_name.slice(idx).toLowerCase());
    }
    return Array.from(s).sort();
  });

  const canLockNext = $derived.by(() => {
    if (!status || status.pending_count === 0 || allPrepOrQueued > 0) return false;
    const capBytes = (status.resident_cap_gb || 85) * 1024 * 1024 * 1024;
    return capBytes - residentBytes >= 256 * 1024 * 1024;
  });

  const filteredStageItems = $derived.by(() => {
    return stageItems.filter((i) => {
      if (batchExtFilter !== 'ALL' && !i.original_name.toLowerCase().endsWith(batchExtFilter)) return false;
      if (subFilter === 'ALL') return true;
      if (subFilter === 'VIDEO') return i.type === 'VIDEO';
      if (subFilter === 'LIVE') return i.is_live;
      return i.state === subFilter;
    });
  });
  const totalPages = $derived(Math.max(1, Math.ceil(filteredStageItems.length / PAGE_SIZE)));
  const pagedItems = $derived(filteredStageItems.slice(batchPage * PAGE_SIZE, (batchPage + 1) * PAGE_SIZE));

  const histBatches = $derived(status?.batches ?? []);
  const histTotalPages = $derived(Math.max(1, Math.ceil(histBatches.length / HIST_PAGE_SIZE)));
  const pagedHistBatches = $derived(histBatches.slice(batchHistPage * HIST_PAGE_SIZE, (batchHistPage + 1) * HIST_PAGE_SIZE));
  const inspectTotalPages = $derived(Math.max(1, Math.ceil(inspectedItems.length / INSPECT_PAGE_SIZE)));
  const pagedInspectedItems = $derived(inspectedItems.slice(inspectPage * INSPECT_PAGE_SIZE, (inspectPage + 1) * INSPECT_PAGE_SIZE));

  const coverageStats = $derived.by(() => {
    const s = status?.synced_count ?? 0;
    const q = status?.queued_count ?? 0;
    const p = status?.pending_count ?? 0;
    const k = (status?.skipped_count ?? 0) + (status?.unsupported_count ?? 0);
    const managedCount = Math.max(1, s + q + p);
    const total = Math.max(1, s + q + p + k);
    const sb = status?.synced_bytes ?? 0;
    const qb = status?.queued_bytes ?? 0;
    const pb = status?.pending_bytes ?? 0;
    const totalBytes = Math.max(1, sb + qb + pb);
    const bytesPctNum = (sb / totalBytes) * 100;
    const pS = (s / total) * 100, pQ = (q / total) * 100, pP = (p / total) * 100, pK = (k / total) * 100;
    return {
      syncedCount: s, managedCount: s + q + p, syncedBytes: sb, totalBytes: sb + qb + pb,
      countPct: ((s / managedCount) * 100).toFixed(1), bytesPctNum, bytesPct: bytesPctNum.toFixed(1),
      segs: [
        { len: pS, off: 25, color: 'var(--green)' },
        { len: pQ, off: 25 - pS, color: 'var(--peach)' },
        { len: pP, off: 25 - pS - pQ, color: 'var(--sky)' },
        { len: pK, off: 25 - pS - pQ - pP, color: 'var(--pink)' }
      ]
    };
  });

  const displayFormatStats = $derived.by(() => {
    const list = status?.format_stats ?? [];
    if (list.length <= 8) return list;
    const top = list.slice(0, 7);
    const rest = list.slice(7);
    return [...top, { ext: `其他(${rest.length})`, count: rest.reduce((a, b) => a + b.count, 0), bytes: rest.reduce((a, b) => a + b.bytes, 0) }];
  });
  const maxFormatCount = $derived(Math.max(1, ...displayFormatStats.map((f) => f.count)));
  const maxSizeBucket = $derived(Math.max(1, ...(status?.size_buckets ?? []).map((b) => b.count)));

  const yearlyStats = $derived.by(() => {
    const list = status?.yearly ?? [];
    const maxRaw = Math.max(1, ...list.map((y) => y.synced + y.queued + y.pending));
    const maxLog = Math.max(1, Math.log10(maxRaw + 1));
    const compactLabel = list.length > 16;
    const bars = list.map((y) => {
      const tot = y.synced + y.queued + y.pending;
      let totalHeightPct = (tot / maxRaw) * 100;
      if (yearLogScale && tot > 0) totalHeightPct = (Math.log10(tot + 1) / maxLog) * 100;
      const safeTot = Math.max(1, tot);
      return {
        raw: y, label: compactLabel ? `'${String(y.year).slice(-2)}` : String(y.year),
        hSync: (y.synced / safeTot) * totalHeightPct, hQueue: (y.queued / safeTot) * totalHeightPct, hPend: (y.pending / safeTot) * totalHeightPct
      };
    });
    return { maxRaw, bars };
  });

  const recentBatchBars = $derived.by(() => {
    const list = [...(status?.batches ?? [])].slice(0, 14).reverse();
    return { list, maxBytes: Math.max(1, ...list.map((b) => b.total_bytes)) };
  });

  const speedChart = $derived.by(() => {
    const arr = live.series ?? [];
    const realPeak = arr.length > 0 ? Math.max(...arr.map((p) => p.mbps)) : 0;
    const scaleMax = Math.max(0.1, realPeak);
    const w = 360, h = 84;
    const step = arr.length > 1 ? w / (arr.length - 1) : w;
    const coords = arr.map((pt, idx) => ({ x: idx * step, y: h - (pt.mbps / scaleMax) * (h - 12) - 6, pt }));
    const line = coords.map((c) => `${c.x.toFixed(1)},${c.y.toFixed(1)}`).join(' ');
    const area = coords.length > 0 ? `0,${h} ${line} ${w},${h}` : '';
    const hovered = hoverSpeedIdx !== null && coords[hoverSpeedIdx] ? coords[hoverSpeedIdx] : null;
    return { coords, line, area, hovered };
  });

  const policyDirty = $derived.by(() => {
    if (!status) return false;
    return (
      status.limit_mode !== limitMode || status.max_batch_gb !== limitGB ||
      status.max_batch_count !== limitCount || status.live_photo_mode !== livePhotoMode ||
      status.include_locked !== includeLocked || status.ext_filter_enabled !== extFilterEnabled ||
      status.blocked_exts !== blockedExts || status.ext_action !== extAction ||
      status.remux_enabled !== remuxEnabled || status.transcode_enabled !== transcodeEnabled ||
      status.repair_preset !== repairPreset || status.repair_custom_enabled !== repairCustomEnabled ||
      (status.repair_custom_args ?? '') !== repairCustomArgs
    );
  });

  const toolNetDirty = $derived.by(() => {
    const ff = status?.ffmpeg;
    if (!ff) return false;
    return (
      !!ff.proxy_enabled !== toolProxyEnabled ||
      (ff.proxy_url ?? '') !== toolProxy.trim() ||
      (ff.mirror_url ?? '') !== toolMirror.trim()
    );
  });

  const davEndpoint = $derived(typeof window !== 'undefined' && status ? `${window.location.origin}${status.webdav_prefix}` : '');

  const apDirty = $derived.by(() => {
    const saved = status?.autopilot;
    if (!saved) return false;
    return (
      saved.enabled !== apDraft.enabled || saved.interval_minutes !== apDraft.interval_minutes ||
      saved.window_start_hour !== apDraft.window_start_hour || saved.window_end_hour !== apDraft.window_end_hour ||
      saved.auto_commit_freed !== apDraft.auto_commit_freed || saved.auto_next_batch !== apDraft.auto_next_batch
    );
  });

  const apStatus = $derived.by(() => {
    const ap = status?.autopilot;
    if (!ap || !ap.enabled) return { tone: 'paused', short: 'PAUSED', label: 'PAUSED · 已停用' };
    const h = new Date().getHours(), s = ap.window_start_hour, e = ap.window_end_hour;
    const inWin = s === e ? true : s < e ? h >= s && h < e : h >= s || h < e;
    if (!inWin) return { tone: 'standby', short: 'STANDBY', label: `STANDBY · 等待窗口 (${String(s).padStart(2, '0')}:00-${String(e).padStart(2, '0')}:00)` };
    if (ap.last_run_at) {
      const remainMin = Math.max(0, Math.ceil(ap.interval_minutes - (Date.now() - new Date(ap.last_run_at).getTime()) / 60000));
      if (remainMin > 0) return { tone: 'armed', short: `${remainMin}m`, label: `ARMED · 约 ${remainMin}m 后巡航` };
    }
    return { tone: 'armed', short: 'ARMED', label: 'ARMED · 窗口激活待命' };
  });

  function withUser(path: string): string {
    if (!userParam) return path;
    return path.includes('?') ? `${path}&${userParam}` : `${path}?${userParam}`;
  }
  function setTheme(m: ThemeMode) {
    theme = m;
    if (typeof localStorage !== 'undefined') localStorage.setItem('relay_theme', m);
  }
  function toggleCharts() {
    chartsExpanded = !chartsExpanded;
    if (typeof localStorage !== 'undefined') localStorage.setItem('relay_charts_open', chartsExpanded ? '1' : '0');
  }
  function togglePreview() {
    previewExpanded = !previewExpanded;
    if (typeof localStorage !== 'undefined') localStorage.setItem('relay_preview_open', previewExpanded ? '1' : '0');
  }
  function switchTab(t: StageTab) {
    activeTab = t;
    selectedActiveSeq = 0;
    selectedIDs = [];
    selectMode = false;
    subFilter = 'ALL';
    batchExtFilter = 'ALL';
    batchPage = 0;
  }
  async function jumpAudit(state: string) {
    switchTab('audit');
    traceState = state;
    await runTrace();
  }
  function toggleSelectMode() {
    selectMode = !selectMode;
    if (!selectMode) selectedIDs = [];
  }
  function toggleItemSelect(id: string) {
    selectedIDs = selectedSet.has(id) ? selectedIDs.filter((x) => x !== id) : [...selectedIDs, id];
  }
  function selectAllPage() {
    const next = new Set(selectedIDs);
    for (const it of pagedItems) next.add(it.id);
    selectedIDs = Array.from(next);
  }
  function selectAllFiltered() {
    const next = new Set(selectedIDs);
    for (const it of filteredStageItems) next.add(it.id);
    selectedIDs = Array.from(next);
  }
  function toggleMultiUser() {
    multiUserMode = !multiUserMode;
    if (typeof localStorage !== 'undefined') localStorage.setItem('relay_multi_mode', multiUserMode ? '1' : '0');
    if (multiUserMode && !overview) loadOverview(false);
  }
  function fmtBytes(bytes: number): string {
    if (!bytes) return '0 B';
    const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
    const i = Math.floor(Math.log(bytes) / Math.log(1024));
    return `${(bytes / 1024 ** i).toFixed(2)} ${units[i]}`;
  }
  function fmtTime(iso: string): string {
    if (!iso) return '-';
    return new Date(iso).toLocaleString('zh-CN', { hour12: false });
  }
  function armConfirm(key: string, action: () => void) {
    if (confirmKey === key) { confirmKey = null; clearTimeout(confirmTimer); action(); return; }
    confirmKey = key; clearTimeout(confirmTimer);
    confirmTimer = window.setTimeout(() => { confirmKey = null; }, 3500);
  }

  async function fetchLiveMetrics() {
    try {
      const res = await fetch(`/api/metrics/live?window=${liveWindow}&minutes=${customMinutes}`);
      if (res.ok) live = await res.json();
    } catch { /* ignore */ }
  }
  async function switchLiveWindow(w: LiveWindow) {
    liveWindow = w; hoverSpeedIdx = null;
    await fetchLiveMetrics();
  }
  async function initApp() {
    try {
      const res = await fetch('/api/users', { signal: AbortSignal.timeout(15000) });
      const data = await res.json();
      users = data.users ?? [];
      if (users.length > 0 && !currentUserSlug) currentUserSlug = users[0].slug;
      if (users.length > 1 && localStorage.getItem('relay_multi_mode') === null) multiUserMode = true;
    } catch (e) {
      errorMsg = `初始化用户失败: ${e instanceof Error ? e.message : String(e)}`;
    }
    await refreshAll(false);
  }
  async function loadOverview(force: boolean) {
    try {
      const res = await fetch(force ? '/api/overview?refresh=1' : '/api/overview', { signal: AbortSignal.timeout(30000) });
      if (res.ok) overview = await res.json();
    } catch { /* ignore */ }
  }
  async function switchUser(slug: string) {
    currentUserSlug = slug; selectedActiveSeq = 0; selectedIDs = []; selectMode = false;
    inspectedSeq = null; traceResult = null; batchPage = 0; batchHistPage = 0; tabInitialized = false;
    await refresh(false);
  }
  async function refresh(force = false) {
    errorMsg = '';
    try {
      const base = force ? `/api/status?refresh=1&window=${liveWindow}&minutes=${customMinutes}` : `/api/status?window=${liveWindow}&minutes=${customMinutes}`;
      const res = await fetch(withUser(base), { signal: AbortSignal.timeout(30000) });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || '加载失败');
      status = data; live = data.live ?? live; apDraft = { ...data.autopilot };
      limitMode = data.limit_mode || 'size'; limitGB = data.max_batch_gb; limitCount = data.max_batch_count;
      livePhotoMode = data.live_photo_mode || 'still_only'; includeLocked = !!data.include_locked;
      extFilterEnabled = !!data.ext_filter_enabled; blockedExts = data.blocked_exts ?? '';
      extAction = data.ext_action || 'skip'; remuxEnabled = !!data.remux_enabled; transcodeEnabled = !!data.transcode_enabled;
      repairPreset = data.repair_preset || 'h264_8bit'; repairCustomEnabled = !!data.repair_custom_enabled;
      repairCustomArgs = data.repair_custom_args ?? '';

      if (!toolNetSynced && data.ffmpeg) {
        toolProxyEnabled = !!data.ffmpeg.proxy_enabled;
        toolProxy = data.ffmpeg.proxy_url ?? '';
        toolMirror = data.ffmpeg.mirror_url ?? '';
        toolNetSynced = true;
      }

      if (!tabInitialized) {
        let freedN = 0, pulledN = 0, queueN = 0;
        for (const b of data.active_batches ?? []) {
          for (const it of b.items ?? []) {
            if (it.state === 'FREED_ON_PIXEL') freedN++;
            else if (it.state === 'PULLED') pulledN++;
            else if (it.state === 'PREPARING' || it.state === 'QUEUED') queueN++;
          }
        }
        if (freedN > 0) activeTab = 'freed';
        else if (pulledN > 0) activeTab = 'pulled';
        else if (queueN > 0 || (data.pending_count ?? 0) > 0) activeTab = 'queue';
        else activeTab = 'audit';
        tabInitialized = true;
      }

      if (batchPage >= Math.ceil(filteredStageItems.length / PAGE_SIZE)) batchPage = 0;
      if (batchHistPage >= Math.ceil((data.batches ?? []).length / HIST_PAGE_SIZE)) batchHistPage = 0;
    } catch (e) {
      errorMsg = e instanceof Error ? e.message : String(e);
    }
  }
  async function refreshAll(force = false) {
    await refresh(force);
    if (multiUserMode) await loadOverview(force);
  }
  async function act(path: string, successText: string | ((data: any) => string), body?: unknown, method: 'POST' | 'DELETE' = 'POST') {
    busy = true; errorMsg = ''; notice = ''; toolNotice = '';
    try {
      const res = await fetch(withUser(path), {
        method, headers: body ? { 'Content-Type': 'application/json' } : undefined,
        body: body ? JSON.stringify(body) : undefined
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || '操作失败');
      notice = typeof successText === 'function' ? successText(data) : successText;
      selectedIDs = [];
      await refreshAll(true);
      if (traceResult !== null || traceState !== 'ALL' || traceExt !== 'ALL') await runTrace();
    } catch (e) {
      errorMsg = e instanceof Error ? e.message : String(e);
    } finally { busy = false; }
  }
  async function saveToolNetwork() {
    busy = true; errorMsg = ''; notice = ''; toolNotice = '';
    try {
      const res = await fetch('/api/tools/ffmpeg/network', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ proxy_enabled: toolProxyEnabled, proxy_url: toolProxy.trim(), mirror_url: toolMirror.trim() })
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || '保存网络配置失败');
      if (status) status = { ...status, ffmpeg: data };
      toolProxyEnabled = !!data.proxy_enabled;
      toolProxy = data.proxy_url ?? '';
      toolMirror = data.mirror_url ?? '';
      notice = 'FFmpeg 下载网络配置已保存';
      toolNotice = notice;
    } catch (e) { errorMsg = e instanceof Error ? e.message : String(e); } finally { busy = false; }
  }
  async function checkLatestFFmpeg() {
    busy = true; errorMsg = ''; notice = ''; toolNotice = '';
    try {
      const qs = new URLSearchParams({
        check: '1',
        proxy_enabled: String(toolProxyEnabled),
        proxy: toolProxy.trim(),
        mirror: toolMirror.trim()
      });
      const res = await fetch(`/api/tools/ffmpeg?${qs.toString()}`);
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || '检查失败');
      if (status) status = { ...status, ffmpeg: data };
      toolProxyEnabled = !!data.proxy_enabled;
      toolProxy = data.proxy_url ?? '';
      toolMirror = data.mirror_url ?? '';
      notice = `BtbN 最新版: ${data.latest_tag}${data.latest_published_at ? ` (${fmtTime(data.latest_published_at)})` : ''}`;
      toolNotice = notice;
    } catch (e) { errorMsg = e instanceof Error ? e.message : String(e); } finally { busy = false; }
  }
  function triggerRepair(assetIDs: string[], fromUnsupported = false) {
    const path = fromUnsupported ? '/api/batch/repair?mode=unsupported' : '/api/batch/repair';
    return act(path, (d) => `已创建修复批次 #${d.batch?.batch_seq ?? '?'} (${d.batch?.items?.length ?? 0} 项)`, {
      asset_ids: assetIDs,
      preset: repairPreset,
      custom_enabled: repairCustomEnabled,
      custom_args: repairCustomArgs
    });
  }
  async function inspectBatch(seq: number) {
    if (inspectedSeq === seq) { inspectedSeq = null; inspectedItems = []; return; }
    const res = await fetch(withUser(`/api/batches/${seq}/items`));
    const data = await res.json();
    if (res.ok) { inspectedSeq = seq; inspectedItems = data.items ?? []; inspectPage = 0; }
  }
  async function runTrace() {
    const res = await fetch(withUser(`/api/trace?q=${encodeURIComponent(traceQuery)}&state=${encodeURIComponent(traceState)}&ext=${encodeURIComponent(traceExt)}`));
    const data = await res.json();
    if (res.ok) traceResult = data;
  }
  async function openPreview(item: RelayItem) {
    previewItem = item; previewDetail = null;
    try {
      const res = await fetch(withUser(`/api/assets/${item.id}/detail`));
      if (res.ok) previewDetail = await res.json();
    } catch { /* ignore */ }
  }
  async function copyDAV() {
    if (!davEndpoint) return;
    await navigator.clipboard.writeText(davEndpoint);
    notice = `已复制 WebDAV 地址: ${davEndpoint}`;
  }

  $effect(() => {
    initApp();
    const timer = window.setInterval(() => {
      if (document.hidden) return;
      fetchLiveMetrics();
      if (status?.ffmpeg?.installing || (status?.preparing_count ?? 0) > 0) refresh(false);
    }, 2500);
    return () => clearInterval(timer);
  });
</script>

<div class="root" data-theme={theme}>
  <div class="shell">
    <!-- 1. Topbar（含极简巡航胶囊按钮） -->
    <header class="topbar">
      <div class="brand">
        <span class="led" class:active={live.active_streams > 0 || (status?.preparing_count ?? 0) > 0 || allActiveItems.length > 0}></span>
        <span class="title">IMMICH-RELAY</span>
        <span class="tag">{multiUserMode ? 'FAMILY' : (status?.user_name ?? '...')}</span>
        {#if live.active_streams > 0}<span class="live-badge mono">LIVE {live.current_mbps.toFixed(1)} MB/s</span>{/if}
        {#if (status?.preparing_count ?? 0) > 0}<span class="prep-badge mono">FFMPEG 处理中: {status?.preparing_count}</span>{/if}
      </div>

      <div class="top-actions">
        {#if status}
          <button class="btn-ghost mono" class:ap-on={status.autopilot.enabled} class:mode-on={autopilotOpen}
            title={status.autopilot.last_run_at ? `上次巡航: ${fmtTime(status.autopilot.last_run_at)} · ${status.autopilot.last_result}` : '点击展开自动巡航设置'}
            onclick={() => (autopilotOpen = !autopilotOpen)}>
            <span class="ap-dot" class:armed={status.autopilot.enabled}></span>
            巡航:{apStatus.short}
          </button>
          <button class="btn-ghost mono" class:mode-on={status.webdav_enabled} disabled={busy}
            onclick={() => act('/api/settings/webdav', status!.webdav_enabled ? 'WebDAV 通道已暂停' : 'WebDAV 通道已开启', { enabled: !status!.webdav_enabled })}>
            DAV:{status.webdav_enabled ? 'ON' : 'PAUSED'}
          </button>
          <button class="btn-ghost mono" class:mode-on={status.metrics_enabled} disabled={busy}
            onclick={() => act('/api/settings/metrics', status!.metrics_enabled ? '已关闭 /metrics 暴露' : '已开启 Prometheus /metrics', { enabled: !status!.metrics_enabled })}>
            Metrics:{status.metrics_enabled ? 'ON' : 'OFF'}
          </button>
        {/if}
        <button class="btn-ghost" class:mode-on={multiUserMode} onclick={toggleMultiUser}>{multiUserMode ? '多用户总览' : '单用户模式'}</button>
        <div class="theme-group">
          <button class:active={theme === 'auto'} onclick={() => setTheme('auto')}>AUTO</button>
          <button class:active={theme === 'dark'} onclick={() => setTheme('dark')}>MACCHIATO</button>
          <button class:active={theme === 'light'} onclick={() => setTheme('light')}>LATTE</button>
        </div>
        {#if davEndpoint}<button class="btn-ghost mono" onclick={copyDAV}>复制DAV</button>{/if}
        <button class="btn-ghost" onclick={() => refreshAll(true)} disabled={busy}>刷新</button>
      </div>
    </header>

    <!-- 按需展开的 Autopilot 折叠设置面板（平时 0 占用） -->
    {#if status && autopilotOpen}
      <section class="panel ap-drawer">
        <div class="panel-header" style="margin-bottom:8px;">
          <div class="ap-title-row">
            <span class="panel-title">AUTOPILOT CONTROLLER</span>
            <span class={`status-pill mono pill-${apStatus.tone}`}><i class="pill-dot"></i>{apStatus.label}</span>
          </div>
          <span class="muted mono">{#if status.autopilot.last_run_at}上次: {fmtTime(status.autopilot.last_run_at)} · {status.autopilot.last_result}{:else}尚未运行过自动巡航{/if}</span>
        </div>
        <div class="ap-grid">
          <label class="toggle"><input type="checkbox" bind:checked={apDraft.enabled} /><span>启用定时巡航</span></label>
          <label class="toggle"><input type="checkbox" bind:checked={apDraft.auto_commit_freed} /><span>自动提交 FREED_ON_PIXEL</span></label>
          <label class="toggle"><input type="checkbox" bind:checked={apDraft.auto_next_batch} /><span>完全空闲时自动锁定下一批</span></label>
          <label class="num-in"><span>周期(分)</span><input type="number" min="5" bind:value={apDraft.interval_minutes} /></label>
          <label class="num-in"><span>窗口(时)</span><input type="number" min="0" max="23" bind:value={apDraft.window_start_hour} /><span>-</span><input type="number" min="0" max="23" bind:value={apDraft.window_end_hour} /></label>
          <div class="actions">
            <button class="btn-primary" disabled={busy} onclick={() => act('/api/autopilot', '巡航策略已保存', apDraft)}>{apDirty ? '保存策略 *' : '保存策略'}</button>
            <button class="btn-ghost" disabled={busy} onclick={() => act('/api/autopilot/run', (d) => `巡航完成: ${d.result ?? ''}`)}>立即巡航一次</button>
            <button class="btn-mini" onclick={() => (autopilotOpen = false)}>收起</button>
          </div>
        </div>
      </section>
    {/if}

    {#if errorMsg}<div class="banner err">ERR: {errorMsg}</div>{/if}
    {#if notice}<div class="banner ok">{notice}</div>{/if}

    {#if multiUserMode && overview}
      <section class="panel overview-panel">
        <div class="panel-header">
          <span class="panel-title">FAMILY OVERVIEW (全局中继总面板)</span>
          <span class="muted mono">全家已上云 {overview.synced_count.toLocaleString()} ({fmtBytes(overview.synced_bytes)}) · 待传 {overview.pending_count.toLocaleString()} ({fmtBytes(overview.pending_bytes)})</span>
        </div>
        <div class="member-grid">
          {#each overview.members as m, idx (m.user_slug)}
            {@const mTotal = Math.max(1, m.synced_count + m.queued_count + m.pending_count)}
            {@const mPct = ((m.synced_count / mTotal) * 100).toFixed(1)}
            <button class="member-card" class:member-active={currentUserSlug === m.user_slug} style={`--m-color: ${memberColors[idx % memberColors.length]}`} onclick={() => switchUser(m.user_slug)}>
              <div class="member-top"><span class="member-name">{m.user_name}</span><span class="mono" style="color:var(--m-color);font-weight:800;">{mPct}%</span></div>
              <div class="member-bar"><div class="member-fill" style={`width:${mPct}%;background:var(--m-color)`}></div></div>
              <div class="member-sub mono">已传 {m.synced_count} ({fmtBytes(m.synced_bytes)}) · 待传 {m.pending_count} ({fmtBytes(m.pending_bytes)})</div>
            </button>
          {/each}
        </div>
      </section>
    {/if}

    {#if status}
      {#if users.length > 1 || multiUserMode}
        <div class="user-strip">
          <span class="muted">当前管理用户：</span>
          <div class="user-tabs">
            {#each users as u (u.slug)}
              <button class:active={currentUserSlug === u.slug} onclick={() => switchUser(u.slug)}>{u.display_name || u.slug}</button>
            {/each}
          </div>
        </div>
      {/if}

      <!-- 2. 全局总览 KPI 4 卡 -->
      <section class="kpi-grid">
        <div class="panel kpi">
          <div class="kpi-top"><span class="kpi-label">COVERAGE (同心双环)</span><span class="kpi-pill mono">{fmtBytes(coverageStats.totalBytes)}</span></div>
          <div class="donut-row">
            <svg viewBox="0 0 42 42" class="donut-svg">
              <circle cx="21" cy="21" r="16.5" pathLength="100" fill="transparent" stroke="var(--well)" stroke-width="3.8" />
              {#each coverageStats.segs as seg}
                {#if seg.len > 0}<circle cx="21" cy="21" r="16.5" pathLength="100" fill="transparent" stroke={seg.color} stroke-width="3.8" stroke-dasharray={`${seg.len} ${100 - seg.len}`} stroke-dashoffset={seg.off} />{/if}
              {/each}
              <circle cx="21" cy="21" r="11" pathLength="100" fill="transparent" stroke="var(--well)" stroke-width="3.2" />
              <circle cx="21" cy="21" r="11" pathLength="100" fill="transparent" stroke="var(--mauve)" stroke-width="3.2" stroke-dasharray={`${coverageStats.bytesPctNum} ${100 - coverageStats.bytesPctNum}`} stroke-dashoffset="25" />
            </svg>
            <div class="dual-metrics mono">
              <div class="dual-line"><span class="dot green-bg"></span><span class="muted">数量</span><strong class="green">{coverageStats.countPct}%</strong><span class="muted">({coverageStats.syncedCount.toLocaleString()}/{coverageStats.managedCount.toLocaleString()})</span></div>
              <div class="dual-line"><span class="dot mauve-bg"></span><span class="muted">体积</span><strong class="mauve">{coverageStats.bytesPct}%</strong><span class="muted">({fmtBytes(coverageStats.syncedBytes)})</span></div>
            </div>
          </div>
        </div>

        <button class="panel kpi kpi-btn" onclick={() => jumpAudit('SYNCED')} title="点击查看已归档与审计超集">
          <div class="kpi-top"><span class="kpi-label">SYNCED (GOOGLE)</span><span class="kpi-pill mono green-pill">{fmtBytes(status.synced_bytes)}</span></div>
          <div class="kpi-val green">{status.synced_count.toLocaleString()}</div>
          <div class="kpi-foot mono">
            <span>图 {status.media.images_synced.toLocaleString()} · 视 {status.media.videos_synced.toLocaleString()}</span>
            {#if status.synced_live_count > 0}<span class="micro-pill live-pill">iOS实况 {status.synced_live_count}</span>{/if}
          </div>
        </button>

        <button class="panel kpi kpi-btn" onclick={() => switchTab(allFreedCount > 0 ? 'freed' : allPulledCount > 0 ? 'pulled' : 'queue')} title="点击跳转到当前活跃工作台">
          <div class="kpi-top"><span class="kpi-label">ACTIVE QUEUE ({activeBatches.length} 批)</span><span class="kpi-pill mono peach-pill">{fmtBytes(allActiveBytes)}</span></div>
          <div class="kpi-val peach">{allActiveItems.length.toLocaleString()}</div>
          <div class="kpi-foot mono">
            <span>图 {allActiveImages} · 视 {allActiveVideos}</span>
            {#if allActiveLive > 0}<span class="micro-pill live-pill">iOS实况 {allActiveLive}</span>{/if}
            {#if allActiveItems.length > 0}<span class="muted">备{allPrepOrQueued}/拉{allPulledCount}/释{allFreedCount}</span>{/if}
          </div>
        </button>

        <div class="panel kpi">
          <div class="kpi-top"><span class="kpi-label">PENDING BACKLOG</span><span class="kpi-pill mono sky-pill">{fmtBytes(status.pending_bytes)}</span></div>
          <button class="kpi-val-btn sky" onclick={() => switchTab('queue')} title="跳转到锁定下一批">{status.pending_count.toLocaleString()}</button>
          <div class="kpi-foot mono">
            <span>图 {status.media.images_pending.toLocaleString()} · 视 {status.media.videos_pending.toLocaleString()}</span>
            {#if status.live_pending_count > 0}<span class="micro-pill live-pill">iOS实况 {status.live_pending_count}</span>{/if}
            {#if status.locked_pending_count > 0}<span class="micro-pill lock-pill">锁定 {status.locked_pending_count}</span>{/if}
            {#if status.unsupported_count > 0}<button class="micro-pill unsup-pill pill-click" onclick={() => jumpAudit('UNSUPPORTED')}>不支持 {status.unsupported_count}</button>{/if}
            {#if status.skipped_count > 0}<button class="micro-pill skip-pill pill-click" onclick={() => jumpAudit('SKIPPED')}>跳过 {status.skipped_count}</button>{/if}
            {#if status.source_deleted_count > 0}<button class="micro-pill del-pill pill-click" onclick={() => jumpAudit('SOURCE_DELETED')}>源端已清理 {status.source_deleted_count}</button>{/if}
          </div>
        </div>
      </section>

      <!-- 3. 黄金视口区：四态工作台 -->
      <section class="panel workspace">
        <div class="stage-tabs" role="tablist">
          <button class="stage-tab" class:tab-active={activeTab === 'queue'} onclick={() => switchTab('queue')}>
            <span class="st-num mono">1</span>
            <span>锁定与准备</span>
            <span class="st-badge mono" class:badge-hot={allPrepOrQueued > 0}>{allPrepOrQueued > 0 ? allPrepOrQueued : `待锁 ${status.pending_count}`}</span>
          </button>
          <button class="stage-tab" class:tab-active={activeTab === 'pulled'} onclick={() => switchTab('pulled')}>
            <span class="st-num mono">2</span>
            <span>手机拉取</span>
            <span class="st-badge mono" class:badge-peach={allPulledCount > 0}>{allPulledCount}</span>
          </button>
          <button class="stage-tab" class:tab-active={activeTab === 'freed'} onclick={() => switchTab('freed')}>
            <span class="st-num mono">3</span>
            <span>终端释放</span>
            <span class="st-badge mono" class:badge-green={allFreedCount > 0}>{allFreedCount}</span>
          </button>
          <button class="stage-tab" class:tab-active={activeTab === 'audit'} onclick={() => switchTab('audit')}>
            <span class="st-num mono">4</span>
            <span>归档与审计 (超集)</span>
            <span class="st-badge mono">{histBatches.length}批</span>
          </button>
        </div>

        <!-- TAB 1: 锁定与准备 (QUEUE & PREP) -->
        {#if activeTab === 'queue'}
          <div class="stage-head">
            <div class="limit-editor mono">
              <select bind:value={limitMode}>
                <option value="size">按容量上限</option><option value="count">按数量上限</option><option value="both">双限(先到先停)</option>
              </select>
              {#if limitMode !== 'count'}<input type="number" min="1" max="200" bind:value={limitGB} /><span>GiB</span>{/if}
              {#if limitMode !== 'size'}<input type="number" min="10" max="50000" bind:value={limitCount} /><span>项</span>{/if}
              <select bind:value={livePhotoMode} title="仅针对 iPhone 分体式实况 (HEIC+MOV)；Android 单文件动态照片始终原画同步">
                <option value="skip_live">iOS实况(HEIC+MOV): 跳过留待最后</option>
                <option value="still_only">iOS实况(HEIC+MOV): 仅传高清主图</option>
                <option value="pair">iOS实况(HEIC+MOV): 成对双传</option>
              </select>
              <label class="toggle"><input type="checkbox" bind:checked={includeLocked} /><span>含锁定箱</span></label>
              <button class="btn-mini" onclick={() => (ffmpegOpen = !ffmpegOpen)}>{ffmpegOpen ? '▾ FFmpeg/高级设置' : '▸ FFmpeg/高级设置'}</button>
              <button class="btn-mini" class:btn-primary={policyDirty} disabled={busy}
                onclick={() => act('/api/limits', '拉取与修复策略已保存', {
                  mode: limitMode, max_batch_gb: limitGB, max_batch_count: limitCount,
                  live_photo_mode: livePhotoMode, include_locked: includeLocked,
                  ext_filter_enabled: extFilterEnabled, blocked_exts: blockedExts, ext_action: extAction,
                  remux_enabled: remuxEnabled, transcode_enabled: transcodeEnabled,
                  repair_preset: repairPreset, repair_custom_enabled: repairCustomEnabled, repair_custom_args: repairCustomArgs
                })}>
                {policyDirty ? '保存策略 *' : '保存策略'}
              </button>
            </div>
            <span class="muted mono" style="font-size:11px;">手机驻留水位：{fmtBytes(residentBytes)} / {status.resident_cap_gb} GiB</span>
          </div>

          {#if ffmpegOpen}
            <div class="ff-drawer mono">
              <div class="ff-row">
                <span>
                  FFmpeg 工具:
                  {#if status.ffmpeg.installing}<b class="peach">正在下载解压中...</b>
                  {:else if status.ffmpeg.installed}<b class="green">已就绪 ({status.ffmpeg.release_tag || 'installed'}, {fmtBytes(status.ffmpeg.tools_bytes)})</b>
                  {:else}<b class="muted">未安装 (按需拉取 BtbN 静态版)</b>{/if}
                  {#if status.ffmpeg.latest_tag} · 最新: {status.ffmpeg.latest_tag}{/if}
                  {#if status.ffmpeg.cache_files > 0} · 缓存 {status.ffmpeg.cache_files} 项 ({fmtBytes(status.ffmpeg.cache_bytes)}){/if}
                  <span class="muted"> · 工具: {status.ffmpeg.tools_dir} · 缓存: {status.ffmpeg.cache_dir}</span>
                </span>
                <div class="actions">
                  {#if status.ffmpeg.installed}
                    <button class="btn-mini btn-danger" disabled={busy || status.ffmpeg.installing} onclick={() => act('/api/tools/ffmpeg', '已卸载 FFmpeg 工具', undefined, 'DELETE')}>卸载工具</button>
                  {/if}
                  {#if status.ffmpeg.cache_files > 0}
                    <button class="btn-mini" disabled={busy} onclick={() => act('/api/tools/ffmpeg/clear-cache', '已清理孤儿转码缓存')}>清缓存</button>
                  {/if}
                </div>
              </div>

              <div class="ff-row">
                <div class="actions">
                  <label class="toggle"><input type="checkbox" bind:checked={toolProxyEnabled} /><span>启用代理:</span></label>
                  <input class="proxy-in" type="text" disabled={!toolProxyEnabled} bind:value={toolProxy} placeholder="http://sing-box:50000" />
                  <span class="muted">镜像前缀:</span>
                  <input class="proxy-in" type="text" bind:value={toolMirror} placeholder="留空直连 (如 https://gh-proxy.org)" />
                </div>
                <div class="actions">
                  <button class="btn-mini" class:btn-primary={toolNetDirty} disabled={busy} onclick={saveToolNetwork}>{toolNetDirty ? '保存网络 *' : '保存网络'}</button>
                  <button class="btn-mini" disabled={busy || status.ffmpeg.installing} onclick={checkLatestFFmpeg}>检查新版</button>
                  <button class="btn-mini btn-primary" disabled={busy || status.ffmpeg.installing} onclick={() => act('/api/tools/ffmpeg/install', '已触发后台下载/更新 FFmpeg', { proxy_enabled: toolProxyEnabled, proxy_url: toolProxy.trim(), mirror_url: toolMirror.trim() })}>
                    {status.ffmpeg.installed ? '更新工具' : '下载安装'}
                  </button>
                </div>
              </div>

              <div class="ff-row" style="border-top:1px dashed var(--border);padding-top:8px;">
                <div class="actions">
                  <span>修复重推参数:</span>
                  <select bind:value={repairPreset} disabled={repairCustomEnabled}>
                    <option value="h264_8bit">预设: 8-bit H.264 + AAC (兼容最稳)</option>
                    <option value="hevc_10bit">预设: 10-bit HEVC (hvc1 保HDR)</option>
                    <option value="remux_mp4">预设: 无损视频流 + AAC 洗容器</option>
                  </select>
                  <label class="toggle"><input type="checkbox" bind:checked={repairCustomEnabled} /><span>自定义 FFmpeg 输出参数:</span></label>
                </div>
                <input class="custom-args-in" type="text" disabled={!repairCustomEnabled} bind:value={repairCustomArgs}
                  placeholder="不含 -i，例: -map 0:v:0 -map 0:a:0? -sn -dn -c:v libx265 -pix_fmt yuv420p10le -tag:v hvc1 -crf 20 -c:a aac -b:a 192k -movflags +faststart" />
              </div>

              <div class="ff-row" style="border-top:1px dashed var(--border);padding-top:8px;">
                <label class="toggle"><input type="checkbox" bind:checked={extFilterEnabled} /><span>高级·扩展名拦截:</span></label>
                <input class="ext-input" type="text" disabled={!extFilterEnabled} bind:value={blockedExts} placeholder="留空不拦截 (示例: .mov,.dng)" />
                <select bind:value={extAction} disabled={!extFilterEnabled}>
                  <option value="skip">暂跳过留待最后</option><option value="mark_unsupported">自动标为不支持</option>
                </select>
                <label class="toggle"><input type="checkbox" bind:checked={remuxEnabled} disabled={!status.ffmpeg.installed} /><span>高级·全局L1无损换壳</span></label>
                <label class="toggle"><input type="checkbox" bind:checked={transcodeEnabled} disabled={!status.ffmpeg.installed} /><span>高级·全局L2转H.264</span></label>
              </div>
              {#if status.ffmpeg.last_error}<div class="banner err" style="margin:0;">FFmpeg Err: {status.ffmpeg.last_error}</div>{/if}
              {#if toolNotice}<div class="banner ok" style="margin:0;">{toolNotice}</div>{/if}
            </div>
          {/if}

          {#if tabStageBatches.length > 0}
            <div class="capsule-strip">
              <div class="win-tabs">
                <button class:active={effectiveSeq === 0} onclick={() => { selectedActiveSeq = 0; batchPage = 0; }}>
                  全部待拉取 ({tabStageBatches.length}批 · {allPrepOrQueued}项)
                </button>
                {#each tabStageBatches as tb (tb.batch_seq)}
                  <button class:active={effectiveSeq === tb.batch_seq} onclick={() => { selectedActiveSeq = tb.batch_seq; batchPage = 0; }}>
                    #{tb.batch_seq}{tb.actor === 'repair' ? ' 修复' : ''} ({tb.items.length}项 · {fmtBytes(tb.bytes)})
                  </button>
                {/each}
              </div>
            </div>
          {/if}

          <div class="batch-bar">
            <div>
              <div class="mono">
                {#if stageItems.length > 0}
                  {effectiveSeq === 0 ? `QUEUE & PREP (${tabStageBatches.length}批)` : `BATCH #${effectiveSeq}`} · {stageItems.length} 项 ({fmtBytes(stageBytesTotal)})
                {:else}
                  待锁池剩余 {status.pending_count.toLocaleString()} 项 ({fmtBytes(status.pending_bytes)}) · 当前无待拉取/预处理项
                {/if}
              </div>
              {#if selectedBatchMeta}
                <div class="muted mono" style="font-size:11px;margin-top:3px;">创建于 {fmtTime(selectedBatchMeta.created_at)}{selectedBatchMeta.policy ? ` · ${selectedBatchMeta.policy}` : ''}</div>
              {:else}
                <div class="muted mono" style="font-size:11px;margin-top:3px;">
                  下次锁定：{status.limit_mode === 'size' ? `按容量 ${status.max_batch_gb} GiB` : status.limit_mode === 'count' ? `按数量 ${status.max_batch_count} 项` : `双限 ${status.max_batch_gb} GiB/${status.max_batch_count} 项`} · 常规={status.transcode_enabled ? 'L1+L2转码' : status.remux_enabled ? 'L1换壳' : '原画直通'}
                </div>
              {/if}
            </div>

            <div class="actions">
              <button class="btn-primary" disabled={busy || !canLockNext || policyDirty} onclick={() => act('/api/batch/next', '已锁定新批次加入队列')}>
                {#if policyDirty}请先保存策略{:else if allPrepOrQueued > 0}等待拉取/处理 ({allPrepOrQueued} 项){:else}锁定下一批 ({status.limit_mode === 'count' ? `${status.max_batch_count} 项` : `${status.max_batch_gb} GB`}){/if}
              </button>
              {#if allActiveItems.length > 0}
                <button class="btn-ghost" disabled={busy} title="核对活跃队列在 Immich 是否已被删掉或移入回收站"
                  onclick={() => act('/api/batch/reconcile', (d) => `核对源端完成：自动清理 ${d.cleaned ?? 0} 项已删除资产`)}>
                  核对源端
                </button>
              {/if}
              {#if selectedIDs.length > 0}
                <button class="btn-ghost" class:armed={confirmKey === 'repair-q'} disabled={busy || !status.ffmpeg.installed}
                  onclick={() => armConfirm('repair-q', () => triggerRepair(selectedIDs, false))}>
                  {confirmKey === 'repair-q' ? `确认修复重推 ${selectedIDs.length} 项?` : `FFmpeg 修复重推 (${selectedIDs.length})`}
                </button>
                <button class="btn-ghost" class:armed={confirmKey === 'unsup-q'} disabled={busy}
                  onclick={() => armConfirm('unsup-q', () => act('/api/batch/unsupported', (d) => `已标为不支持 ${d.unsupported ?? 0} 项`, { asset_ids: selectedIDs }))}>
                  {confirmKey === 'unsup-q' ? '确认标为不支持?' : `标为不支持 (${selectedIDs.length})`}
                </button>
                <button class="btn-danger" class:armed={confirmKey === 'skip-q'} disabled={busy}
                  onclick={() => armConfirm('skip-q', () => act('/api/batch/skip', (d) => `已跳过 ${d.skipped ?? 0} 项`, { asset_ids: selectedIDs }))}>
                  {confirmKey === 'skip-q' ? `确认跳过 ${selectedIDs.length} 项?` : `跳过选中 (${selectedIDs.length})`}
                </button>
              {/if}
              {#if effectiveSeq > 0 && stageItems.length > 0}
                <button class="btn-ghost" class:armed={confirmKey === `commit-force-${effectiveSeq}`} disabled={busy}
                  onclick={() => armConfirm(`commit-force-${effectiveSeq}`, () => act(`/api/batch/commit?seq=${effectiveSeq}`, (d) => `已强制提交 Batch #${effectiveSeq} (${d.committed ?? 0} 项)`))}>
                  {confirmKey === `commit-force-${effectiveSeq}` ? '确认强制 Commit?' : `强制 Commit #${effectiveSeq}`}
                </button>
                <button class="btn-danger" class:armed={confirmKey === `rollback-${effectiveSeq}`} disabled={busy}
                  onclick={() => armConfirm(`rollback-${effectiveSeq}`, () => act(`/api/batch/rollback?seq=${effectiveSeq}`, `已回滚 Batch #${effectiveSeq}`))}>
                  {confirmKey === `rollback-${effectiveSeq}` ? '确认回滚本批?' : `回滚 #${effectiveSeq}`}
                </button>
              {/if}
            </div>
          </div>

        <!-- TAB 2: 手机拉取 (PULLED) -->
        {:else if activeTab === 'pulled'}
          <div class="stage-head">
            <div class="mono" style="font-size:12px;">
              WebDAV 通道：<strong class={status.webdav_enabled ? 'teal' : 'peach'}>{status.webdav_enabled ? '开启中' : '已暂停'}</strong>
              <span class="muted"> · 手机端驻留水位 {fmtBytes(residentBytes)} / {status.resident_cap_gb} GiB</span>
            </div>
            {#if davEndpoint}<button class="btn-mini mono" onclick={copyDAV}>复制 WebDAV 地址</button>{/if}
          </div>

          {#if tabStageBatches.length > 0}
            <div class="capsule-strip">
              <div class="win-tabs">
                <button class:active={effectiveSeq === 0} onclick={() => { selectedActiveSeq = 0; batchPage = 0; }}>
                  全部已拉取 ({tabStageBatches.length}批 · {allPulledCount}项)
                </button>
                {#each tabStageBatches as tb (tb.batch_seq)}
                  <button class:active={effectiveSeq === tb.batch_seq} onclick={() => { selectedActiveSeq = tb.batch_seq; batchPage = 0; }}>
                    #{tb.batch_seq}{tb.actor === 'repair' ? ' 修复' : ''} ({tb.items.length}项 · {fmtBytes(tb.bytes)})
                  </button>
                {/each}
              </div>
            </div>
          {/if}

          <div class="batch-bar">
            <div>
              <div class="mono">
                {#if stageItems.length > 0}
                  {effectiveSeq === 0 ? `已拉取待谷歌备份 (${tabStageBatches.length}批)` : `BATCH #${effectiveSeq}`} · {stageItems.length} 项 ({fmtBytes(stageBytesTotal)})
                {:else}
                  当前无停留在手机端待备份/待释放的资产
                {/if}
              </div>
              {#if selectedBatchMeta}
                <div class="muted mono" style="font-size:11px;margin-top:3px;">创建于 {fmtTime(selectedBatchMeta.created_at)}{selectedBatchMeta.policy ? ` · ${selectedBatchMeta.policy}` : ''}</div>
              {:else if stageItems.length > 0}
                <div class="muted mono" style="font-size:11px;margin-top:3px;">若遇 Google Photos 长期不识别的钉子户视频，可「多选」后点 FFmpeg 修复重推</div>
              {/if}
            </div>

            <div class="actions">
              {#if allActiveItems.length > 0}
                <button class="btn-ghost" disabled={busy} title="核对活跃队列在 Immich 是否已被删掉或移入回收站"
                  onclick={() => act('/api/batch/reconcile', (d) => `核对源端完成：自动清理 ${d.cleaned ?? 0} 项已删除资产`)}>
                  核对源端
                </button>
              {/if}
              {#if selectedIDs.length > 0}
                {#if status.ffmpeg.installed}
                  <select class="ext-sel mono" bind:value={repairPreset} disabled={repairCustomEnabled} title="选择修复转码预设">
                    <option value="h264_8bit">8-bit H.264</option>
                    <option value="hevc_10bit">10-bit HEVC</option>
                    <option value="remux_mp4">无损洗容器</option>
                  </select>
                {/if}
                <button class="btn-primary" class:armed={confirmKey === 'repair-p'} disabled={busy || !status.ffmpeg.installed}
                  title={status.ffmpeg.installed ? `按当前参数(${repairCustomEnabled ? '自定义' : repairPreset})新建修复批次重推` : '请先到 Tab 1「锁定与准备」安装 FFmpeg'}
                  onclick={() => armConfirm('repair-p', () => triggerRepair(selectedIDs, false))}>
                  {confirmKey === 'repair-p' ? `确认修复重推 ${selectedIDs.length} 项?` : `FFmpeg 修复重推 (${selectedIDs.length})`}
                </button>
                <button class="btn-ghost" class:armed={confirmKey === 'commit-sel-p'} disabled={busy}
                  onclick={() => armConfirm('commit-sel-p', () => act('/api/batch/commit', (d) => `已手动提交 ${d.committed ?? 0} 项`, { asset_ids: selectedIDs }))}>
                  {confirmKey === 'commit-sel-p' ? `确认提交 ${selectedIDs.length} 项?` : `提交选中 (${selectedIDs.length})`}
                </button>
                <button class="btn-ghost" class:armed={confirmKey === 'unsup-p'} disabled={busy}
                  onclick={() => armConfirm('unsup-p', () => act('/api/batch/unsupported', (d) => `已标为不支持 ${d.unsupported ?? 0} 项`, { asset_ids: selectedIDs }))}>
                  {confirmKey === 'unsup-p' ? '确认标为不支持?' : `标为不支持 (${selectedIDs.length})`}
                </button>
                <button class="btn-danger" class:armed={confirmKey === 'skip-p'} disabled={busy}
                  onclick={() => armConfirm('skip-p', () => act('/api/batch/skip', (d) => `已跳过 ${d.skipped ?? 0} 项`, { asset_ids: selectedIDs }))}>
                  {confirmKey === 'skip-p' ? `确认跳过 ${selectedIDs.length} 项?` : `跳过选中 (${selectedIDs.length})`}
                </button>
              {/if}
              {#if effectiveSeq > 0 && stageItems.length > 0}
                <button class="btn-ghost" class:armed={confirmKey === `commit-force-${effectiveSeq}`} disabled={busy}
                  onclick={() => armConfirm(`commit-force-${effectiveSeq}`, () => act(`/api/batch/commit?seq=${effectiveSeq}`, (d) => `已强制提交 Batch #${effectiveSeq} (${d.committed ?? 0} 项)`))}>
                  {confirmKey === `commit-force-${effectiveSeq}` ? '确认强制 Commit?' : `强制 Commit #${effectiveSeq}`}
                </button>
                <button class="btn-danger" class:armed={confirmKey === `rollback-${effectiveSeq}`} disabled={busy}
                  onclick={() => armConfirm(`rollback-${effectiveSeq}`, () => act(`/api/batch/rollback?seq=${effectiveSeq}`, `已回滚 Batch #${effectiveSeq}`))}>
                  {confirmKey === `rollback-${effectiveSeq}` ? '确认回滚本批?' : `回滚 #${effectiveSeq}`}
                </button>
              {/if}
            </div>
          </div>

        <!-- TAB 3: 终端释放 (FREED) -->
        {:else if activeTab === 'freed'}
          {#if tabStageBatches.length > 0}
            <div class="capsule-strip">
              <div class="win-tabs">
                <button class:active={effectiveSeq === 0} onclick={() => { selectedActiveSeq = 0; batchPage = 0; }}>
                  全部已释放 ({tabStageBatches.length}批 · {allFreedCount}项)
                </button>
                {#each tabStageBatches as tb (tb.batch_seq)}
                  <button class:active={effectiveSeq === tb.batch_seq} onclick={() => { selectedActiveSeq = tb.batch_seq; batchPage = 0; }}>
                    #{tb.batch_seq}{tb.actor === 'repair' ? ' 修复' : ''} ({tb.items.length}项 · {fmtBytes(tb.bytes)})
                  </button>
                {/each}
              </div>
            </div>
          {/if}

          <div class="batch-bar">
            <div>
              <div class="mono">
                {#if stageItems.length > 0}
                  {effectiveSeq === 0 ? `ALL FREED (${tabStageBatches.length}批)` : `BATCH #${effectiveSeq}`} · 已释放 {stageItems.length} 项 ({fmtBytes(stageBytesTotal)})，等待最终归档打标
                {:else}
                  当前无待提交的 FREED_ON_PIXEL 资产（请在 Pixel Google Photos 释放空间后运行 RoundSync 回传）
                {/if}
              </div>
              {#if selectedBatchMeta}
                <div class="muted mono" style="font-size:11px;margin-top:3px;">创建于 {fmtTime(selectedBatchMeta.created_at)}{selectedBatchMeta.policy ? ` · ${selectedBatchMeta.policy}` : ''}</div>
              {/if}
            </div>

            <div class="actions">
              {#if allActiveItems.length > 0}
                <button class="btn-ghost" disabled={busy} title="核对活跃队列在 Immich 是否已被删掉或移入回收站"
                  onclick={() => act('/api/batch/reconcile', (d) => `核对源端完成：自动清理 ${d.cleaned ?? 0} 项已删除资产`)}>
                  核对源端
                </button>
              {/if}
              {#if selectedIDs.length > 0}
                <button class="btn-primary" class:armed={confirmKey === 'commit-sel-f'} disabled={busy}
                  onclick={() => armConfirm('commit-sel-f', () => act('/api/batch/commit', (d) => `已提交选中 ${d.committed ?? 0} 项`, { asset_ids: selectedIDs }))}>
                  {confirmKey === 'commit-sel-f' ? `确认提交 ${selectedIDs.length} 项?` : `提交选中 (${selectedIDs.length})`}
                </button>
                <button class="btn-danger" class:armed={confirmKey === 'skip-f'} disabled={busy}
                  onclick={() => armConfirm('skip-f', () => act('/api/batch/skip', (d) => `已跳过 ${d.skipped ?? 0} 项`, { asset_ids: selectedIDs }))}>
                  {confirmKey === 'skip-f' ? `确认跳过 ${selectedIDs.length} 项?` : `跳过选中 (${selectedIDs.length})`}
                </button>
              {/if}
              <button class="btn-primary" class:armed={confirmKey === `commit-freed-${effectiveSeq}`} disabled={busy || stageItems.length === 0}
                onclick={() => armConfirm(`commit-freed-${effectiveSeq}`, () => act(effectiveSeq > 0 ? `/api/batch/commit?mode=freed&seq=${effectiveSeq}` : '/api/batch/commit?mode=freed', (d) => `已提交归档 ${d.committed ?? 0} 项`))}>
                {confirmKey === `commit-freed-${effectiveSeq}` ? `确认提交归档 ${stageItems.length} 项?` : effectiveSeq > 0 ? `提交 #${effectiveSeq} 已释放 (${stageItems.length})` : `提交全部已释放 (${allFreedCount})`}
              </button>
            </div>
          </div>

        <!-- TAB 4: 归档与审计 (超集) -->
        {:else}
          <div class="stage-head">
            <div class="win-tabs">
              {#each [
                ['ALL', `全部状态`],
                ['SYNCED', `已同步 (${status.synced_count})`],
                ['SOURCE_DELETED', `源端已清理 (${status.source_deleted_count})`],
                ['UNSUPPORTED', `不支持 (${status.unsupported_count})`],
                ['SKIPPED', `已跳过 (${status.skipped_count})`],
                ['REPAIRED_OUT', `已转入修复批`]
              ] as [st, lbl]}
                <button class:active={traceState === st && traceResult !== null} onclick={() => { traceState = st; runTrace(); }}>{lbl}</button>
              {/each}
            </div>
            <div class="actions">
              {#if status.unsupported_count > 0}
                <button class="btn-mini btn-primary" class:armed={confirmKey === 'repair-unsup-audit'} disabled={busy || !status.ffmpeg.installed}
                  title={status.ffmpeg.installed ? '一键把全部不支持的视频捞回新建修复批次' : '需先在 Tab 1 安装 FFmpeg'}
                  onclick={() => armConfirm('repair-unsup-audit', () => triggerRepair([], true))}>
                  {confirmKey === 'repair-unsup-audit' ? '确认修复全部不支持?' : `FFmpeg 修复不支持 (${status.unsupported_count})`}
                </button>
              {/if}
              <div class="trace-box">
                <select bind:value={traceExt} onchange={runTrace}>
                  <option value="ALL">全部格式</option>
                  {#each (status.format_stats ?? []) as fs (fs.ext)}<option value={fs.ext}>{fs.ext}</option>{/each}
                </select>
                <input type="text" placeholder="文件名或 Asset ID..." bind:value={traceQuery} onkeydown={(e: KeyboardEvent) => e.key === 'Enter' && runTrace()} />
                <button class="btn-mini btn-ghost" onclick={runTrace}>查询</button>
                {#if traceResult}<button class="btn-mini" onclick={() => (traceResult = null)}>清除</button>{/if}
              </div>
            </div>
          </div>

          {#if traceResult}
            <div class="trace-summary mono">
              <span><b>共命中 {traceResult.total_count} 项</b> ({fmtBytes(traceResult.total_bytes)}{traceResult.total_count > traceResult.items.length ? ` · 仅展示前 ${traceResult.items.length} 行` : ''})</span>
              <span class="muted">分布: {(traceResult.by_ext ?? []).map((e) => `${e.ext} ${e.count}`).join(' / ')}</span>
            </div>
            {#if traceResult.items.length > 0}
              <div class="table-wrap" style="margin-bottom:14px;">
                <table>
                  <thead><tr><th>PREVIEW</th><th>BATCH</th><th>FILE / ASSET ID</th><th>STATE</th><th>TIME</th><th style="text-align:right;">ACTION</th></tr></thead>
                  <tbody class="mono">
                    {#each traceResult.items as r (r.row_id)}
                      <tr>
                        <td><button class="mini-thumb" onclick={() => openPreview(r)}><img src={withUser(`/api/assets/${r.id}/thumbnail`)} alt={r.original_name} loading="lazy" /></button></td>
                        <td>#{r.batch_seq}</td>
                        <td>
                          <button class="link-btn" onclick={() => openPreview(r)}>{r.original_name}</button>
                          {#if r.is_live}<span class="mini-tag live-pill">iOS LIVE</span>{/if}
                          {#if r.visibility === 'locked'}<span class="mini-tag lock-pill">LOCKED</span>{/if}
                          {#if r.transcode_info}<div class="muted" style="font-size:10px;">{r.transcode_info}</div>{/if}
                          <div class="muted" style="font-size:10px;">{r.id}</div>
                        </td>
                        <td><span class="state-badge">{r.state}</span></td>
                        <td>{fmtTime(r.synced_at || r.freed_at || r.pulled_at || r.queued_at)}</td>
                        <td style="text-align:right;">
                          <a class="btn-mini link-a" href={`${status.immich_external_url}/photos/${r.id}`} target="_blank" rel="noreferrer">↗ Immich</a>
                          {#if r.state === 'SKIPPED' || r.state === 'UNSUPPORTED'}
                            <button class="btn-mini" disabled={busy} onclick={() => act(`/api/assets/${r.id}/unskip`, `已恢复 ${r.original_name}`)}>恢复同步</button>
                            {#if r.type === 'VIDEO' && status.ffmpeg.installed}
                              <button class="btn-mini btn-primary" disabled={busy} onclick={() => triggerRepair([r.id], false)}>FFmpeg修复</button>
                            {/if}
                          {/if}
                        </td>
                      </tr>
                    {/each}
                  </tbody>
                </table>
              </div>
            {/if}
          {/if}

          <div class="table-wrap">
            <table>
              <thead><tr><th>BATCH</th><th>ACTOR</th><th>CREATED</th><th>PROGRESS</th><th>VOLUME</th><th>STATUS</th><th style="text-align:right;">ACTION</th></tr></thead>
              <tbody class="mono">
                {#if histBatches.length === 0}
                  <tr><td colspan="7" class="muted" style="text-align:center;padding:16px;">暂无历史批次记录</td></tr>
                {:else}
                  {#each pagedHistBatches as b (b.batch_seq)}
                    <tr>
                      <td>#{b.batch_seq}</td><td>{b.actor}</td>
                      <td><div>{fmtTime(b.created_at)}</div>{#if b.policy}<div class="muted" style="font-size:10px;">{b.policy}</div>{/if}</td>
                      <td>{b.synced_count}/{b.total_count}</td><td>{fmtBytes(b.total_bytes)}</td>
                      <td><span class:green={b.status === 'COMMITTED'} class:peach={b.status === 'ACTIVE'} class:muted={b.status === 'REVERTED' || b.status === 'ROLLED_BACK'}>{b.status}</span></td>
                      <td style="text-align:right;">
                        <button class="btn-mini" onclick={() => inspectBatch(b.batch_seq)}>{inspectedSeq === b.batch_seq ? '收起明细' : '明细'}</button>
                        {#if b.synced_count > 0 && (b.status === 'COMMITTED' || b.status === 'ACTIVE')}
                          <button class="btn-mini" class:armed={confirmKey === `rev-${b.batch_seq}`} disabled={busy}
                            onclick={() => armConfirm(`rev-${b.batch_seq}`, () => act(`/api/batches/${b.batch_seq}/revert`, `已撤回 Batch #${b.batch_seq}`))}>
                            {confirmKey === `rev-${b.batch_seq}` ? '确认撤回?' : '撤回标签'}
                          </button>
                        {/if}
                        {#if (b.status === 'ROLLED_BACK' || b.status === 'REVERTED') && b.synced_count === 0}
                          <button class="btn-mini btn-danger" class:armed={confirmKey === `purge-${b.batch_seq}`} disabled={busy}
                            onclick={() => armConfirm(`purge-${b.batch_seq}`, () => act(`/api/batches/${b.batch_seq}`, `已清理作废批次 #${b.batch_seq}`, undefined, 'DELETE'))}>
                            {confirmKey === `purge-${b.batch_seq}` ? '确认清理?' : '清理'}
                          </button>
                        {/if}
                      </td>
                    </tr>
                    {#if inspectedSeq === b.batch_seq}
                      {@const restorableIds = inspectedItems.filter((it) => it.state === 'UNSUPPORTED' || it.state === 'SKIPPED').map((it) => it.id)}
                      <tr>
                        <td colspan="7" style="background:var(--well);padding:10px 12px;">
                          <div class="inspect-head">
                            <div class="actions">
                              <span class="muted">Batch #{b.batch_seq} 明细（共 {inspectedItems.length} 项）</span>
                              {#if restorableIds.length > 0}
                                <button class="btn-mini" disabled={busy}
                                  onclick={async () => { await act(`/api/batches/${b.batch_seq}/restore`, (d) => `已恢复 ${d.restored ?? 0} 项`); inspectedSeq = null; await inspectBatch(b.batch_seq); }}>
                                  撤销不支持/跳过 ({restorableIds.length})
                                </button>
                                {#if status.ffmpeg.installed}
                                  <button class="btn-mini btn-primary" disabled={busy}
                                    onclick={async () => { await triggerRepair(restorableIds, false); inspectedSeq = null; }}>
                                    重推FFmpeg修复 ({restorableIds.length})
                                  </button>
                                {/if}
                              {/if}
                            </div>
                            <div class="pager mono">
                              <button class="btn-mini" disabled={inspectPage === 0} onclick={() => inspectPage--}>&lt;</button>
                              <span>{inspectPage + 1}/{inspectTotalPages}</span>
                              <button class="btn-mini" disabled={inspectPage + 1 >= inspectTotalPages} onclick={() => inspectPage++}>&gt;</button>
                            </div>
                          </div>
                          <div class="mini-grid">
                            {#each pagedInspectedItems as it (it.row_id)}
                              <button class="mini-row-btn" onclick={() => openPreview(it)}>
                                <img src={withUser(`/api/assets/${it.id}/thumbnail`)} alt={it.original_name} loading="lazy" />
                                <div class="mini-row-info"><div>{it.original_name} {#if it.is_live}[iOS LIVE]{/if}</div><div class="muted">[{it.state}] · {fmtBytes(it.size)}</div></div>
                              </button>
                            {/each}
                          </div>
                        </td>
                      </tr>
                    {/if}
                  {/each}
                {/if}
              </tbody>
            </table>
          </div>

          {#if histTotalPages > 1}
            <div class="pager mono" style="justify-content:flex-end;margin-top:10px;">
              <button class="btn-mini" disabled={batchHistPage === 0} onclick={() => batchHistPage--}>上一页</button>
              <span>{batchHistPage + 1} / {histTotalPages}</span>
              <button class="btn-mini" disabled={batchHistPage + 1 >= histTotalPages} onclick={() => batchHistPage++}>下一页</button>
            </div>
          {/if}
        {/if}

        <!-- Tab 1/2/3 共用的本阶段预览网格区 -->
        {#if activeTab !== 'audit' && stageItems.length > 0}
          <div class="filter-bar">
            <div class="tabs">
              <button class="btn-ghost" onclick={togglePreview}>{previewExpanded ? '▾ 收起预览' : `▸ 展开预览 (${stageItems.length})`}</button>
              {#if previewExpanded}
                <button class:tab-on={subFilter === 'ALL'} onclick={() => { subFilter = 'ALL'; batchPage = 0; }}>全部 ({stageItems.length})</button>
                {#if activeTab === 'queue'}
                  <button class:tab-on={subFilter === 'PREPARING'} onclick={() => { subFilter = 'PREPARING'; batchPage = 0; }}>预处理</button>
                  <button class:tab-on={subFilter === 'QUEUED'} onclick={() => { subFilter = 'QUEUED'; batchPage = 0; }}>待拉取</button>
                {/if}
                <button class:tab-on={subFilter === 'LIVE'} onclick={() => { subFilter = 'LIVE'; batchPage = 0; }}>iOS实况</button>
                <button class:tab-on={subFilter === 'VIDEO'} onclick={() => { subFilter = 'VIDEO'; batchPage = 0; }}>仅视频</button>
                <select class="ext-sel mono" bind:value={batchExtFilter} onchange={() => (batchPage = 0)}>
                  <option value="ALL">全部格式</option>
                  {#each stageExts as ex}<option value={ex}>{ex}</option>{/each}
                </select>
                <button class="btn-ghost" class:mode-on={selectMode} onclick={toggleSelectMode}>{selectMode ? `☑ 退出多选 (${selectedIDs.length})` : '☐ 多选部分操作'}</button>
                {#if selectMode}
                  <button class="btn-mini" onclick={selectAllPage}>全选本页</button>
                  <button class="btn-mini" onclick={selectAllFiltered}>全选筛选({filteredStageItems.length})</button>
                  {#if selectedIDs.length > 0}<button class="btn-mini" onclick={() => (selectedIDs = [])}>清空</button>{/if}
                {/if}
              {/if}
            </div>
            {#if previewExpanded}
              <div class="pager mono">
                <button disabled={batchPage === 0} onclick={() => batchPage--}>&lt;</button>
                <span>{batchPage + 1}/{totalPages} ({filteredStageItems.length})</span>
                <button disabled={batchPage + 1 >= totalPages} onclick={() => batchPage++}>&gt;</button>
              </div>
            {/if}
          </div>

          {#if previewExpanded}
            <div class="thumb-grid">
              {#each pagedItems as item (item.row_id)}
                <div class="thumb" class:pulled={item.state === 'PULLED'} class:freed={item.state === 'FREED_ON_PIXEL'} class:selected={selectedSet.has(item.id)}>
                  <button class="thumb-open" onclick={() => (selectMode ? toggleItemSelect(item.id) : openPreview(item))} title={selectMode ? '点击勾选/取消' : `预览 ${item.original_name} (#${item.batch_seq})`}>
                    <img src={withUser(`/api/assets/${item.id}/thumbnail`)} alt={item.original_name} loading="lazy" />
                  </button>
                  {#if item.is_live}<span class="badge-tl live-pill mono">iOS LIVE</span>
                  {:else if item.visibility === 'locked'}<span class="badge-tl lock-pill mono">LOCK</span>
                  {:else if item.force_transcode}<span class="badge-tl seq-pill mono">FIX</span>
                  {:else if item.transcode_info && item.cache_path}<span class="badge-tl seq-pill mono">MP4</span>
                  {:else if effectiveSeq === 0 && tabStageBatches.length > 1}<span class="badge-tl seq-pill mono">#{item.batch_seq}</span>{/if}
                  {#if selectMode}
                    <span class="check-box mono">{selectedSet.has(item.id) ? '✓' : ''}</span>
                  {:else}
                    <button class="skip-btn" disabled={busy} onclick={() => act(`/api/assets/${item.id}/skip`, `已永久跳过 ${item.original_name}`)}>跳过</button>
                  {/if}
                  <div class="thumb-meta mono">
                    <span>{item.type === 'VIDEO' ? 'VID' : 'IMG'} {fmtBytes(item.size)}</span>
                    <span class:green={item.state === 'FREED_ON_PIXEL'} class:peach={item.state === 'PULLED'}>
                      {item.state === 'FREED_ON_PIXEL' ? 'FREED' : item.state === 'PULLED' ? 'PULLED' : item.state === 'PREPARING' ? 'PREP' : 'QUEUE'}
                    </span>
                  </div>
                </div>
              {/each}
            </div>
          {/if}
        {/if}
      </section>

      <!-- 4. 次级数据区：可折叠遥测与分布图表 -->
      <div class="analytics-toggle">
        <button class="btn-ghost mono" onclick={toggleCharts}>{chartsExpanded ? '▾ 收起遥测与分布图表' : '▸ 展开遥测与分布图表 (速率 · 批次 · 格式 · 年度)'}</button>
        <span class="muted mono" style="font-size:11px;">统计缓存于 {fmtTime(status.stats_cached_at)}</span>
      </div>

      {#if chartsExpanded}
        <section class="charts-row">
          <div class="panel chart-panel">
            <div class="panel-header fixed-head">
              <span class="panel-title">WEBDAV TRANSFER RATE</span>
              <div class="speed-ctrl">
                <span class="hover-readout mono teal">
                  {#if speedChart.hovered}[{speedChart.hovered.pt.label}] {speedChart.hovered.pt.mbps.toFixed(2)} MB/s · {fmtBytes(speedChart.hovered.pt.bytes)}
                  {:else}当前 {live.current_mbps.toFixed(1)} · 峰值 {live.peak_mbps.toFixed(1)} MB/s · 窗口 {fmtBytes(live.window_total_bytes)}{/if}
                </span>
              </div>
            </div>
            <div class="win-bar">
              <div class="win-tabs">
                {#each [['60s', '60s'], ['15m', '15m'], ['1h', '1h'], ['6h', '6h'], ['24h', '24h'], ['7d', '7d'], ['custom', '自定义']] as [w, lbl]}
                  <button class:active={liveWindow === w} onclick={() => switchLiveWindow(w as LiveWindow)}>{lbl}</button>
                {/each}
              </div>
              {#if liveWindow === 'custom'}
                <div class="custom-win mono"><input type="number" min="5" max="10080" bind:value={customMinutes} /><span>分</span><button class="btn-mini" onclick={fetchLiveMetrics}>应用</button></div>
              {/if}
            </div>
            <div class="line-box">
              <svg viewBox="0 0 360 88" preserveAspectRatio="none" class="line-svg">
                <defs><linearGradient id="speedGrad" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="var(--teal)" stop-opacity="0.38" /><stop offset="100%" stop-color="var(--teal)" stop-opacity="0.02" /></linearGradient></defs>
                <line x1="0" y1="22" x2="360" y2="22" stroke="var(--border)" stroke-dasharray="3 3" stroke-width="0.7" />
                <line x1="0" y1="44" x2="360" y2="44" stroke="var(--border)" stroke-dasharray="3 3" stroke-width="0.7" />
                <line x1="0" y1="66" x2="360" y2="66" stroke="var(--border)" stroke-dasharray="3 3" stroke-width="0.7" />
                {#if speedChart.area}<polygon points={speedChart.area} fill="url(#speedGrad)" /><polyline points={speedChart.line} fill="none" stroke="var(--teal)" stroke-width="2" />{/if}
                {#if speedChart.hovered}<line x1={speedChart.hovered.x} y1="0" x2={speedChart.hovered.x} y2="88" stroke="var(--mauve)" stroke-dasharray="2 2" stroke-width="1" /><circle cx={speedChart.hovered.x} cy={speedChart.hovered.y} r="3.2" fill="var(--teal)" stroke="var(--panel)" stroke-width="1.5" />{/if}
              </svg>
              <div class="day-hits" role="presentation" onmouseleave={() => (hoverSpeedIdx = null)}>
                {#each speedChart.coords as _, idx (idx)}<div class="hit-slice" role="presentation" onmouseenter={() => (hoverSpeedIdx = idx)}></div>{/each}
              </div>
            </div>
          </div>

          <div class="panel chart-panel">
            <div class="panel-header fixed-head">
              <span class="panel-title">VOLUME & BATCH HISTORY (体量 & 批次记录)</span>
              <span class="hover-readout mono">
                {#if hoverBatch}[#{hoverBatch.batch_seq}] {hoverBatch.synced_count}/{hoverBatch.total_count} 项 · {fmtBytes(hoverBatch.total_bytes)}
                {:else}已传 {coverageStats.bytesPct}% ({fmtBytes(status.synced_bytes)}){/if}
              </span>
            </div>
            <div class="vol-split-wrap">
              <div class="vol-split-bar">
                <div class="green-bg" style={`width:${(status.synced_bytes / Math.max(1, coverageStats.totalBytes)) * 100}%`}></div>
                <div class="peach-bg" style={`width:${(status.queued_bytes / Math.max(1, coverageStats.totalBytes)) * 100}%`}></div>
                <div class="sky-bg" style={`width:${(status.pending_bytes / Math.max(1, coverageStats.totalBytes)) * 100}%`}></div>
              </div>
              <div class="vol-labels mono">
                <span class="green">已上云 {fmtBytes(status.synced_bytes)}</span>
                {#if status.queued_bytes > 0}<span class="peach">队列 {fmtBytes(status.queued_bytes)}</span>{/if}
                <span class="sky">待传 {fmtBytes(status.pending_bytes)}</span>
              </div>
            </div>
            <div class="batch-bars">
              {#if recentBatchBars.list.length === 0}<div class="muted" style="margin:auto;">暂无已创建批次</div>
              {:else}
                {#each recentBatchBars.list as b (b.batch_seq)}
                  {@const hPct = Math.max(8, (b.total_bytes / recentBatchBars.maxBytes) * 100)}
                  <div class="b-slot" role="img" aria-label={`Batch ${b.batch_seq}`} onmouseenter={() => (hoverBatch = b)} onmouseleave={() => (hoverBatch = null)}>
                    <div class="b-well"><div class="b-fill" class:green-bg={b.status === 'COMMITTED'} class:peach-bg={b.status === 'ACTIVE'} class:pink-bg={b.status === 'REVERTED' || b.status === 'ROLLED_BACK'} style={`height:${hPct}%`}></div></div>
                    <span class="bar-year mono">#{b.batch_seq}</span>
                  </div>
                {/each}
              {/if}
            </div>
          </div>

          <div class="panel chart-panel chart-wide">
            <div class="panel-header fixed-head">
              <span class="panel-title">MEDIA FORMAT & SIZE DISTRIBUTION (全库格式 & 大小分布)</span>
              <span class="muted mono">
                {#if status.unsupported_count > 0}已隔离不支持 {status.unsupported_count} 项 ({fmtBytes(status.unsupported_bytes)})
                {:else}零额外 API 扫描 · 全库扩展名及体量分布{/if}
              </span>
            </div>
            <div class="format-split">
              <div class="ext-list">
                {#each displayFormatStats as fs, idx (fs.ext)}
                  <div class="ext-row mono">
                    <span class="ext-name">{fs.ext}</span>
                    <div class="ext-track"><div class="ext-fill" style={`width:${Math.max(2, (fs.count / maxFormatCount) * 100)}%;background:${extColors[idx % extColors.length]}`}></div></div>
                    <span class="ext-val">{fs.count.toLocaleString()} ({fmtBytes(fs.bytes)})</span>
                  </div>
                {/each}
              </div>
              <div class="size-bars">
                {#each (status.size_buckets ?? []) as sb (sb.label)}
                  <div class="s-slot" title={`${sb.label}: ${sb.count.toLocaleString()} 项`}>
                    <span class="s-num mono">{sb.count > 999 ? `${(sb.count / 1000).toFixed(1)}k` : sb.count}</span>
                    <div class="s-well"><div class="s-fill sky-bg" style={`height:${Math.max(4, (sb.count / maxSizeBucket) * 100)}%`}></div></div>
                    <span class="bar-year mono">{sb.label}</span>
                  </div>
                {/each}
              </div>
            </div>
          </div>

          {#if yearlyStats.bars.length > 0}
            <div class="panel chart-panel chart-wide">
              <div class="panel-header fixed-head">
                <div class="ap-title-row">
                  <span class="panel-title">YEARLY COVERAGE (峰值 {yearlyStats.maxRaw.toLocaleString()})</span>
                  <div class="win-tabs">
                    <button class:active={!yearLogScale} onclick={() => (yearLogScale = false)}>线性</button>
                    <button class:active={yearLogScale} onclick={() => (yearLogScale = true)}>对数 Log</button>
                  </div>
                </div>
                <span class="hover-readout mono">
                  {#if hoverYear}[{hoverYear.year}] 已上云 {hoverYear.synced} · 队列 {hoverYear.queued} · 待传 {hoverYear.pending}
                  {:else}<i class="dot green-bg"></i>已上云 <i class="dot peach-bg"></i>队列 <i class="dot sky-bg"></i>待传{/if}
                </span>
              </div>
              <div class="css-bars">
                <div class="grid-lines"><div></div><div></div><div></div></div>
                {#each yearlyStats.bars as b (b.raw.year)}
                  <div class="bar-slot" role="img" aria-label={`${b.raw.year}`} onmouseenter={() => (hoverYear = b.raw)} onmouseleave={() => (hoverYear = null)}>
                    <div class="bar-well">
                      <div class="seg sky-bg" style={`height:${b.hPend}%`}></div>
                      <div class="seg peach-bg" style={`height:${b.hQueue}%`}></div>
                      <div class="seg green-bg" style={`height:${b.hSync}%`}></div>
                    </div>
                    <span class="bar-year mono">{b.label}</span>
                  </div>
                {/each}
              </div>
            </div>
          {/if}
        </section>
      {/if}
    {/if}
  </div>

  <!-- 预览弹窗 -->
  {#if previewItem && status}
    <div class="modal-backdrop" role="presentation" onclick={(e: MouseEvent) => e.target === e.currentTarget && (previewItem = null)}>
      <div class="modal-card" role="dialog" aria-modal="true">
        <div class="modal-head">
          <div class="mono" style="font-weight:700;">
            {previewItem.original_name}
            {#if previewItem.is_live}<span class="mini-tag live-pill">iOS LIVE</span>{/if}
            {#if previewItem.visibility === 'locked'}<span class="mini-tag lock-pill">LOCKED</span>{/if}
          </div>
          <button class="btn-mini" onclick={() => (previewItem = null)}>关闭</button>
        </div>
        <div class="modal-media">
          {#if previewItem.type === 'VIDEO'}
            <!-- svelte-ignore a11y_media_has_caption -->
            <video controls autoplay playsinline src={withUser(`/api/assets/${previewItem.id}/video`)}></video>
          {:else}
            <img src={withUser(`/api/assets/${previewItem.id}/thumbnail?size=preview`)} alt={previewItem.original_name} />
          {/if}
        </div>
        <div class="modal-meta mono">
          <div><b>状态:</b> {previewItem.state} (Batch #{previewItem.batch_seq}) · <b>可见性:</b> {previewItem.visibility} · <b>大小:</b> {fmtBytes(previewItem.size)}</div>
          {#if previewItem.transcode_info}<div><b>处理说明:</b> {previewItem.transcode_info}</div>{/if}
          {#if previewItem.live_video_id}<div><b>iOS 实况伴生 MOV ID:</b> {previewItem.live_video_id}</div>{/if}
          <div><b>时间线:</b> 入队 {fmtTime(previewItem.queued_at)} / 拉取 {fmtTime(previewItem.pulled_at)} / 释放 {fmtTime(previewItem.freed_at)} / 归档 {fmtTime(previewItem.synced_at)}</div>
          {#if previewDetail}<div><b>拍摄时间:</b> {fmtTime(previewDetail.localDateTime)}</div><div class="path-line"><b>NAS 路径:</b> {previewDetail.originalPath}</div>{/if}
        </div>
        <div class="modal-foot">
          <a class="btn-primary link-a" href={`${status.immich_external_url}/photos/${previewItem.id}`} target="_blank" rel="noreferrer">↗ 在 Immich 中打开</a>
          {#if previewItem.state === 'PREPARING' || previewItem.state === 'QUEUED' || previewItem.state === 'PULLED' || previewItem.state === 'FREED_ON_PIXEL'}
            <button class="btn-ghost" disabled={busy}
              onclick={() => { previewItem = null; act('/api/batch/reconcile', (d) => `核对源端完成：自动清理 ${d.cleaned ?? 0} 项已删除资产`); }}>
              已在 Immich 删除 (核对)
            </button>
          {/if}
          {#if previewItem.type === 'VIDEO' && previewItem.state !== 'SYNCED' && previewItem.state !== 'PREPARING' && previewItem.state !== 'SOURCE_DELETED' && previewItem.state !== 'REPAIRED_OUT'}
            <button class="btn-ghost" disabled={busy || !status.ffmpeg.installed}
              title={status.ffmpeg.installed ? '按当前预设/自定义参数新建修复批次重推' : '需先安装 FFmpeg'}
              onclick={() => { const id = previewItem!.id; previewItem = null; triggerRepair([id], false); }}>
              FFmpeg 修复重推
            </button>
          {/if}
          {#if previewItem.state === 'SKIPPED' || previewItem.state === 'UNSUPPORTED'}
            <button class="btn-ghost" disabled={busy} onclick={() => act(`/api/assets/${previewItem!.id}/unskip`, '已恢复同步')}>恢复同步</button>
          {:else if previewItem.state !== 'SYNCED' && previewItem.state !== 'SOURCE_DELETED' && previewItem.state !== 'REPAIRED_OUT'}
            <button class="btn-danger" disabled={busy} onclick={() => { act(`/api/assets/${previewItem!.id}/skip`, '已永久跳过'); previewItem = null; }}>永久跳过</button>
          {/if}
        </div>
      </div>
    </div>
  {/if}
</div>

<style>
  .root {
    --bg: #1e2030; --panel: #24273a; --well: #181926; --border: #363a4f; --border-soft: #2d3145;
    --text: #cad3f5; --text-strong: #f4dbd6; --muted: #939ab7;
    --green: #a6da95; --teal: #8bd5ca; --sky: #7dc4e4; --peach: #f5a97f;
    --yellow: #eed49f; --lavender: #b7bdf8; --mauve: #c6a0f6; --pink: #f5bde6; --red: #ed8796;
    --on-accent: #181926; --btn-bg: #363a4f; --primary-bg: #c6a0f6; --primary-text: #181926; --primary-border: #c6a0f6;
    --danger-bg: rgba(237, 135, 150, 0.18); --danger-text: #ed8796;
    min-height: 100vh; background: var(--bg); color: var(--text); font-family: system-ui, -apple-system, sans-serif; font-size: 13px;
  }
  .root[data-theme='light'] {
    --bg: #eff1f5; --panel: #ffffff; --well: #e6e9ef; --border: #ccd0da; --border-soft: #e6e9ef;
    --text: #4c4f69; --text-strong: #1e1e2e; --muted: #6c6f85;
    --green: #40a02b; --teal: #179299; --sky: #04a5e5; --peach: #fe640b;
    --yellow: #df8e1d; --lavender: #7287fd; --mauve: #8839ef; --pink: #ea76cb; --red: #d20f39;
    --on-accent: #ffffff; --btn-bg: #e6e9ef; --primary-bg: #8839ef; --primary-text: #ffffff; --primary-border: #8839ef;
    --danger-bg: #fdecef; --danger-text: #d20f39;
  }
  @media (prefers-color-scheme: light) {
    .root[data-theme='auto'] {
      --bg: #eff1f5; --panel: #ffffff; --well: #e6e9ef; --border: #ccd0da; --border-soft: #e6e9ef;
      --text: #4c4f69; --text-strong: #1e1e2e; --muted: #6c6f85;
      --green: #40a02b; --teal: #179299; --sky: #04a5e5; --peach: #fe640b;
      --yellow: #df8e1d; --lavender: #7287fd; --mauve: #8839ef; --pink: #ea76cb; --red: #d20f39;
      --on-accent: #ffffff; --btn-bg: #e6e9ef; --primary-bg: #8839ef; --primary-text: #ffffff; --primary-border: #8839ef;
      --danger-bg: #fdecef; --danger-text: #d20f39;
    }
  }
  :global(body) { margin: 0; }
  .mono { font-family: 'Maple Mono NF CN', ui-monospace, SFMono-Regular, Menlo, monospace; font-variant-numeric: tabular-nums; }
  .shell { max-width: 1180px; margin: 0 auto; padding: 14px 16px 48px; display: flex; flex-direction: column; gap: 12px; }
  .topbar { position: relative; overflow: hidden; display: flex; justify-content: space-between; align-items: center; padding: 12px 14px 10px; background: var(--panel); border: 1px solid var(--border); border-radius: 8px; flex-wrap: wrap; gap: 8px; box-shadow: 0 2px 10px rgba(0, 0, 0, 0.05); }
  .topbar::before { content: ''; position: absolute; inset: 0 0 auto 0; height: 3px; background: linear-gradient(90deg, var(--mauve), var(--pink), var(--peach), var(--yellow), var(--green), var(--sky)); }
  .brand { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
  .title { font-weight: 800; letter-spacing: 0.05em; color: var(--text-strong); }
  .tag { background: rgba(234, 118, 203, 0.16); color: var(--pink); border: 1px solid rgba(234, 118, 203, 0.35); padding: 2px 9px; border-radius: 999px; font-size: 11px; font-weight: 700; }
  .live-badge { background: rgba(139, 213, 202, 0.16); color: var(--teal); border: 1px solid var(--teal); padding: 2px 8px; border-radius: 999px; font-size: 11px; font-weight: 700; }
  .prep-badge { background: rgba(245, 169, 127, 0.16); color: var(--peach); border: 1px solid var(--peach); padding: 2px 8px; border-radius: 999px; font-size: 11px; font-weight: 700; }
  .led { width: 8px; height: 8px; border-radius: 50%; background: var(--muted); }
  .led.active { background: var(--green); box-shadow: 0 0 8px var(--green); }
  .top-actions { display: flex; gap: 6px; align-items: center; flex-wrap: wrap; }
  .mode-on { border-color: var(--teal); color: var(--teal); }
  .ap-on { border-color: var(--green); color: var(--green); }
  .ap-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--muted); margin-right: 6px; }
  .ap-dot.armed { background: var(--green); box-shadow: 0 0 6px var(--green); }
  .ap-drawer { border-top: 2px solid var(--teal); }
  .user-tabs, .theme-group, .win-tabs { display: inline-flex; border: 1px solid var(--border); border-radius: 6px; overflow: hidden; background: var(--well); padding: 2px; gap: 2px; flex-wrap: wrap; }
  .user-tabs button, .theme-group button, .win-tabs button { border: 0; border-radius: 4px; padding: 3px 9px; font-size: 11px; font-weight: 600; background: transparent; color: var(--text); opacity: 0.68; }
  .user-tabs button:hover, .theme-group button:hover, .win-tabs button:hover { opacity: 1; }
  .user-tabs button.active, .theme-group button.active, .win-tabs button.active { background: var(--mauve); color: var(--on-accent); opacity: 1; font-weight: 800; box-shadow: 0 1px 4px rgba(0, 0, 0, 0.25); }
  .ff-drawer { display: flex; flex-direction: column; gap: 8px; padding: 10px 12px; margin-bottom: 10px; background: var(--well); border: 1px solid var(--border); border-radius: 6px; font-size: 11px; }
  .ff-drawer select { padding: 3px 6px; background: var(--panel); border: 1px solid var(--border); color: var(--text); border-radius: 4px; font-size: 11px; }
  .ff-row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; justify-content: space-between; }
  .ext-input { width: 220px; padding: 3px 6px; background: var(--panel); border: 1px solid var(--border); color: var(--text); border-radius: 4px; font-size: 11px; }
  .proxy-in { width: 185px; padding: 3px 6px; background: var(--panel); border: 1px solid var(--border); color: var(--text); border-radius: 4px; font-size: 11px; }
  .custom-args-in { flex: 1 1 380px; min-width: 240px; padding: 3px 6px; background: var(--panel); border: 1px solid var(--border); color: var(--text); border-radius: 4px; font-size: 11px; }
  .win-bar { display: flex; justify-content: space-between; align-items: center; gap: 10px; margin-bottom: 8px; flex-wrap: wrap; }
  .capsule-strip { display: flex; align-items: center; gap: 8px; margin-bottom: 8px; flex-wrap: wrap; }
  .custom-win { display: flex; align-items: center; gap: 4px; font-size: 11px; color: var(--muted); }
  .custom-win input { width: 58px; padding: 3px 5px; background: var(--well); border: 1px solid var(--border); color: var(--text); border-radius: 4px; font-size: 11px; }
  .speed-ctrl { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
  .user-strip { display: flex; align-items: center; gap: 10px; padding: 4px 2px; }
  .overview-panel { border-top: 3px solid var(--teal); }
  .member-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 10px; }
  .member-card { text-align: left; display: flex; flex-direction: column; gap: 6px; padding: 10px 12px; background: var(--well); border: 1px solid var(--border); border-radius: 6px; }
  .member-card.member-active { border-color: var(--m-color); box-shadow: 0 0 0 1px var(--m-color); }
  .member-top { display: flex; justify-content: space-between; align-items: center; width: 100%; }
  .member-name { font-weight: 700; color: var(--text-strong); }
  .member-bar { width: 100%; height: 6px; background: var(--panel); border-radius: 99px; overflow: hidden; }
  .member-fill { height: 100%; border-radius: 99px; }
  .member-sub { font-size: 11px; color: var(--muted); }
  .panel { background: var(--panel); border: 1px solid var(--border); border-radius: 8px; padding: 14px; box-shadow: 0 2px 8px rgba(0, 0, 0, 0.03); }
  .kpi-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(235px, 1fr)); gap: 12px; }
  .kpi-grid > .panel:nth-child(1) { border-top: 3px solid var(--mauve); }
  .kpi-grid > .panel:nth-child(2) { border-top: 3px solid var(--green); }
  .kpi-grid > .panel:nth-child(3) { border-top: 3px solid var(--peach); }
  .kpi-grid > .panel:nth-child(4) { border-top: 3px solid var(--sky); }
  .kpi-btn { text-align: left; display: block; width: 100%; transition: border-color 0.15s; }
  .kpi-btn:hover { border-color: var(--mauve); }
  .kpi-val-btn { border: 0; background: transparent; padding: 0; font-size: 26px; font-weight: 800; line-height: 1.1; margin: 2px 0 6px; font-variant-numeric: tabular-nums; }
  .kpi-top { display: flex; justify-content: space-between; align-items: center; gap: 6px; margin-bottom: 6px; }
  .kpi-label { font-size: 11px; color: var(--muted); letter-spacing: 0.06em; font-weight: 700; }
  .kpi-pill { font-size: 11px; font-weight: 700; padding: 2px 7px; border-radius: 99px; background: var(--well); border: 1px solid var(--border); color: var(--text); }
  .green-pill { color: var(--green); border-color: rgba(64, 160, 43, 0.35); }
  .peach-pill { color: var(--peach); border-color: rgba(254, 100, 11, 0.35); }
  .sky-pill { color: var(--sky); border-color: rgba(4, 165, 229, 0.35); }
  .donut-row { display: flex; align-items: center; gap: 12px; margin-top: 2px; }
  .donut-svg { width: 54px; height: 54px; flex-shrink: 0; }
  .dual-metrics { display: flex; flex-direction: column; gap: 5px; font-size: 12px; }
  .dual-line { display: flex; align-items: center; gap: 5px; flex-wrap: wrap; }
  .kpi-val { font-size: 26px; font-weight: 800; line-height: 1.1; margin: 2px 0 6px; font-variant-numeric: tabular-nums; }
  .kpi-foot { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; font-size: 11px; color: var(--muted); }
  .micro-pill { padding: 1px 6px; border-radius: 4px; font-size: 10px; font-weight: 700; border: 0; }
  .pill-click { cursor: pointer; }
  .pill-click:hover { filter: brightness(1.15); }
  .skip-pill { background: rgba(234, 118, 203, 0.16); color: var(--pink); }
  .unsup-pill { background: rgba(245, 169, 127, 0.22); color: var(--peach); }
  .del-pill { background: rgba(147, 154, 183, 0.2); color: var(--muted); }

  /* 四态工作台 */
  .workspace { padding-top: 10px; }
  .stage-tabs { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; margin-bottom: 12px; padding-bottom: 10px; border-bottom: 1px solid var(--border); }
  @media (max-width: 760px) { .stage-tabs { grid-template-columns: repeat(2, 1fr); } }
  .stage-tab { display: flex; align-items: center; justify-content: space-between; gap: 6px; padding: 8px 11px; background: var(--well); border: 1px solid var(--border); border-radius: 7px; color: var(--muted); font-size: 12px; font-weight: 700; }
  .stage-tab:hover { color: var(--text); border-color: var(--lavender); }
  .stage-tab.tab-active { background: rgba(198, 160, 246, 0.14); border-color: var(--mauve); color: var(--text-strong); box-shadow: inset 0 -2px 0 var(--mauve); }
  .st-num { width: 18px; height: 18px; border-radius: 50%; background: var(--panel); border: 1px solid var(--border); display: inline-flex; align-items: center; justify-content: center; font-size: 10px; flex-shrink: 0; }
  .tab-active .st-num { background: var(--mauve); color: var(--on-accent); border-color: var(--mauve); }
  .st-badge { padding: 1px 7px; border-radius: 99px; font-size: 10px; background: var(--panel); color: var(--muted); border: 1px solid var(--border); }
  .badge-hot { background: rgba(125, 196, 228, 0.18); color: var(--sky); border-color: var(--sky); }
  .badge-peach { background: rgba(245, 169, 127, 0.18); color: var(--peach); border-color: var(--peach); }
  .badge-green { background: rgba(166, 218, 149, 0.18); color: var(--green); border-color: var(--green); }
  .stage-head { display: flex; justify-content: space-between; align-items: center; gap: 10px; flex-wrap: wrap; margin-bottom: 10px; }
  .analytics-toggle { display: flex; justify-content: space-between; align-items: center; gap: 10px; flex-wrap: wrap; padding: 0 2px; }

  .panel-header { display: flex; justify-content: space-between; align-items: center; gap: 10px; flex-wrap: wrap; margin-bottom: 10px; }
  .fixed-head { min-height: 22px; }
  .panel-title { font-size: 11px; font-weight: 700; letter-spacing: 0.07em; color: var(--muted); }
  .hover-readout { font-size: 11px; color: var(--text); display: flex; align-items: center; gap: 6px; }
  .green { color: var(--green); } .teal { color: var(--teal); } .peach { color: var(--peach); } .sky { color: var(--sky); } .mauve { color: var(--mauve); }
  .muted { color: var(--muted); font-size: 12px; }
  .green-bg { background: var(--green); } .peach-bg { background: var(--peach); } .sky-bg { background: var(--sky); }
  .lavender-bg { background: var(--lavender); } .mauve-bg { background: var(--mauve); } .pink-bg { background: var(--pink); }
  .dot { display: inline-block; width: 8px; height: 8px; border-radius: 2px; }
  .charts-row { display: grid; grid-template-columns: 1.15fr 1fr; gap: 12px; }
  .chart-wide { grid-column: 1 / -1; }
  @media (max-width: 860px) { .charts-row { grid-template-columns: 1fr; } }
  .line-box { position: relative; height: 104px; background: var(--well); border: 1px solid var(--border); border-radius: 6px; padding: 6px; box-sizing: border-box; }
  .line-svg { width: 100%; height: 100%; display: block; }
  .day-hits { position: absolute; inset: 0; display: flex; }
  .hit-slice { flex: 1; cursor: crosshair; }
  .vol-split-wrap { margin-bottom: 10px; }
  .vol-split-bar { display: flex; height: 9px; background: var(--well); border-radius: 99px; overflow: hidden; border: 1px solid var(--border); }
  .vol-split-bar div { height: 100%; }
  .vol-labels { display: flex; gap: 12px; font-size: 11px; margin-top: 5px; flex-wrap: wrap; }
  .batch-bars { display: flex; align-items: stretch; gap: 6px; height: 96px; padding: 8px; background: var(--well); border: 1px solid var(--border); border-radius: 6px; overflow-x: auto; }
  .b-slot { flex: 1 0 26px; max-width: 44px; display: flex; flex-direction: column; align-items: center; cursor: crosshair; }
  .b-slot:hover { background: rgba(198, 160, 246, 0.12); border-radius: 4px; }
  .b-well { flex: 1; width: 70%; display: flex; align-items: flex-end; }
  .b-fill { width: 100%; border-radius: 2px 2px 0 0; }
  .format-split { display: grid; grid-template-columns: 1.4fr 1fr; gap: 14px; align-items: stretch; }
  @media (max-width: 860px) { .format-split { grid-template-columns: 1fr; } }
  .ext-list { display: flex; flex-direction: column; gap: 6px; justify-content: center; }
  .ext-row { display: grid; grid-template-columns: 62px 1fr 140px; align-items: center; gap: 8px; font-size: 11px; }
  .ext-name { font-weight: 700; }
  .ext-track { height: 8px; background: var(--well); border-radius: 99px; overflow: hidden; border: 1px solid var(--border); }
  .ext-fill { height: 100%; border-radius: 99px; }
  .ext-val { text-align: right; color: var(--muted); }
  .size-bars { display: flex; align-items: stretch; gap: 8px; height: 128px; padding: 8px; background: var(--well); border: 1px solid var(--border); border-radius: 6px; }
  .s-slot { flex: 1; display: flex; flex-direction: column; align-items: center; }
  .s-num { font-size: 10px; color: var(--muted); margin-bottom: 4px; }
  .s-well { flex: 1; width: 55%; max-width: 28px; display: flex; align-items: flex-end; }
  .s-fill { width: 100%; border-radius: 2px 2px 0 0; }
  .css-bars { position: relative; display: flex; align-items: stretch; gap: 4px; height: 128px; padding: 10px 8px 6px; background: var(--well); border: 1px solid var(--border); border-radius: 6px; overflow-x: auto; }
  .grid-lines { position: absolute; inset: 10px 8px 24px; display: flex; flex-direction: column; justify-content: space-between; pointer-events: none; }
  .grid-lines div { border-top: 1px dashed var(--border); opacity: 0.65; }
  .bar-slot { position: relative; z-index: 1; flex: 1 0 24px; display: flex; flex-direction: column; align-items: center; cursor: crosshair; }
  .bar-slot:hover { background: rgba(198, 160, 246, 0.12); border-radius: 4px; }
  .bar-well { flex: 1; width: 65%; max-width: 24px; display: flex; flex-direction: column; justify-content: flex-end; gap: 1px; }
  .seg { width: 100%; border-radius: 2px; }
  .bar-year { margin-top: 6px; font-size: 10px; color: var(--muted); line-height: 1; }
  .limit-editor { display: flex; align-items: center; gap: 8px; font-size: 11px; color: var(--muted); flex-wrap: wrap; }
  .limit-editor select, .limit-editor input, .ext-sel { padding: 3px 6px; background: var(--well); border: 1px solid var(--border); color: var(--text); border-radius: 4px; font-size: 11px; }
  .limit-editor input[type='number'] { width: 56px; }
  .batch-bar { display: flex; justify-content: space-between; align-items: center; padding: 10px 12px; background: var(--well); border: 1px solid var(--border); border-radius: 6px; gap: 12px; flex-wrap: wrap; }
  .actions { display: flex; gap: 8px; flex-wrap: wrap; align-items: center; }
  .filter-bar { display: flex; justify-content: space-between; align-items: center; margin-top: 10px; flex-wrap: wrap; gap: 8px; }
  .tabs, .pager { display: flex; gap: 4px; align-items: center; flex-wrap: wrap; }
  .tabs button.tab-on { background: var(--lavender); color: var(--on-accent); border-color: var(--lavender); }
  button, .link-a { border: 1px solid var(--border); border-radius: 6px; padding: 5px 11px; font-size: 12px; font-weight: 600; cursor: pointer; background: var(--btn-bg); color: var(--text); text-decoration: none; display: inline-flex; align-items: center; }
  button:disabled { opacity: 0.45; cursor: not-allowed; }
  .btn-primary { background: var(--primary-bg); border-color: var(--primary-border); color: var(--primary-text); }
  .btn-danger { background: var(--danger-bg); border-color: var(--red); color: var(--danger-text); }
  .btn-ghost { background: var(--well); }
  .btn-mini { padding: 3px 8px; font-size: 11px; margin-left: 4px; }
  .link-btn { border: 0; background: transparent; padding: 0; color: var(--sky); font-weight: 600; text-align: left; }
  .armed { background: var(--yellow) !important; border-color: var(--yellow) !important; color: #181926 !important; }
  .ap-title-row { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
  .status-pill { display: inline-flex; align-items: center; gap: 6px; padding: 2px 9px; border-radius: 999px; font-size: 11px; font-weight: 600; border: 1px solid var(--border); background: var(--well); color: var(--muted); }
  .pill-dot { width: 7px; height: 7px; border-radius: 50%; background: var(--muted); }
  .pill-armed { color: var(--green); border-color: var(--green); background: rgba(166, 218, 149, 0.12); }
  .pill-armed .pill-dot { background: var(--green); box-shadow: 0 0 6px var(--green); }
  .pill-standby { color: var(--yellow); border-color: var(--yellow); background: rgba(238, 212, 159, 0.12); }
  .pill-standby .pill-dot { background: var(--yellow); }
  .ap-grid { display: flex; align-items: center; gap: 14px; flex-wrap: wrap; }
  .toggle { display: flex; align-items: center; gap: 6px; font-size: 12px; cursor: pointer; }
  .num-in { display: flex; align-items: center; gap: 6px; font-size: 12px; }
  .num-in input { width: 54px; padding: 4px 6px; background: var(--well); border: 1px solid var(--border); color: var(--text); border-radius: 5px; }
  .trace-box { display: flex; gap: 6px; flex-wrap: wrap; align-items: center; }
  .trace-box select, .trace-box input { padding: 4px 8px; background: var(--well); border: 1px solid var(--border); color: var(--text); border-radius: 5px; font-size: 12px; }
  .trace-box input { width: 175px; }
  .trace-summary { display: flex; justify-content: space-between; align-items: center; padding: 7px 10px; margin-bottom: 10px; background: var(--well); border: 1px solid var(--border); border-radius: 5px; font-size: 11px; flex-wrap: wrap; gap: 8px; }
  .banner { padding: 8px 12px; border-radius: 6px; border: 1px solid; font-size: 12px; }
  .banner.err { background: rgba(237, 135, 150, 0.14); border-color: var(--red); color: var(--red); }
  .banner.ok { background: rgba(166, 218, 149, 0.14); border-color: var(--green); color: var(--green); }
  .thumb-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(124px, 1fr)); gap: 8px; margin-top: 10px; }
  .thumb { position: relative; aspect-ratio: 1; background: var(--well); border: 1px solid var(--border); border-radius: 6px; overflow: hidden; }
  .thumb.pulled { border-color: var(--peach); } .thumb.freed { border-color: var(--green); }
  .thumb.selected { outline: 3px solid var(--mauve); outline-offset: -3px; }
  .thumb-open { width: 100%; height: 100%; padding: 0; border: 0; background: transparent; display: block; }
  .thumb-open img { width: 100%; height: 100%; object-fit: cover; display: block; }
  .badge-tl { position: absolute; top: 4px; left: 4px; padding: 1px 5px; border-radius: 3px; font-size: 9px; font-weight: 800; pointer-events: none; }
  .mini-tag { padding: 1px 5px; border-radius: 3px; font-size: 10px; font-weight: 700; margin-left: 5px; }
  .live-pill { background: rgba(198, 160, 246, 0.25); color: var(--mauve); }
  .lock-pill { background: rgba(237, 135, 150, 0.25); color: var(--red); }
  .seq-pill { background: rgba(139, 213, 202, 0.88); color: #181926; }
  .badge-tl.live-pill { background: rgba(198, 160, 246, 0.9); color: #181926; }
  .badge-tl.lock-pill { background: rgba(237, 135, 150, 0.9); color: #181926; }
  .check-box { position: absolute; top: 5px; right: 5px; width: 18px; height: 18px; border-radius: 4px; background: rgba(24, 25, 38, 0.85); border: 2px solid var(--mauve); color: var(--mauve); display: flex; align-items: center; justify-content: center; font-size: 12px; font-weight: 900; pointer-events: none; }
  .skip-btn { position: absolute; top: 4px; right: 4px; padding: 2px 6px; font-size: 10px; background: rgba(24, 25, 38, 0.85); color: #cad3f5; border: 1px solid #494d64; opacity: 0; transition: opacity 0.15s; }
  .thumb:hover .skip-btn { opacity: 1; }
  .thumb-meta { position: absolute; inset: auto 0 0 0; padding: 3px 6px; font-size: 10px; background: rgba(24, 25, 38, 0.82); color: #cad3f5; display: flex; justify-content: space-between; pointer-events: none; }
  .table-wrap { overflow-x: auto; }
  table { width: 100%; border-collapse: collapse; font-size: 12px; }
  th { text-align: left; color: var(--muted); font-size: 11px; padding: 6px 8px; border-bottom: 1px solid var(--border); }
  td { padding: 7px 8px; border-bottom: 1px solid var(--border-soft); vertical-align: middle; }
  .mini-thumb { width: 42px; height: 42px; padding: 0; border-radius: 5px; overflow: hidden; border: 1px solid var(--border); }
  .mini-thumb img { width: 100%; height: 100%; object-fit: cover; display: block; }
  .state-badge { background: rgba(245, 189, 230, 0.16); color: var(--pink); padding: 2px 7px; border-radius: 4px; font-size: 11px; font-weight: 700; }
  .inspect-head { display: flex; justify-content: space-between; align-items: center; margin-bottom: 8px; flex-wrap: wrap; gap: 6px; }
  .mini-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(240px, 1fr)); gap: 6px; }
  .mini-row-btn { display: flex; align-items: center; gap: 8px; padding: 4px 6px; background: var(--panel); text-align: left; }
  .mini-row-btn img { width: 34px; height: 34px; object-fit: cover; border-radius: 4px; flex-shrink: 0; }
  .mini-row-info { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; font-size: 11px; }
  .modal-backdrop { position: fixed; inset: 0; background: rgba(17, 17, 27, 0.72); backdrop-filter: blur(4px); display: flex; align-items: center; justify-content: center; padding: 16px; z-index: 50; }
  .modal-card { width: 100%; max-width: 760px; max-height: 92vh; overflow-y: auto; background: var(--panel); border: 1px solid var(--border); border-radius: 10px; padding: 14px; display: flex; flex-direction: column; gap: 12px; }
  .modal-head { display: flex; justify-content: space-between; align-items: center; gap: 8px; }
  .modal-media { background: var(--well); border-radius: 6px; display: flex; justify-content: center; align-items: center; max-height: 55vh; overflow: hidden; }
  .modal-media img, .modal-media video { max-width: 100%; max-height: 55vh; display: block; }
  .modal-meta { font-size: 11px; display: flex; flex-direction: column; gap: 4px; background: var(--well); padding: 10px; border-radius: 6px; border: 1px solid var(--border); }
  .path-line { word-break: break-all; color: var(--muted); }
  .modal-foot { display: flex; justify-content: flex-end; gap: 8px; flex-wrap: wrap; }
</style>