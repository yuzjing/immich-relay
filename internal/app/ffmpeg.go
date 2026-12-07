// internal/app/ffmpeg.go
package app

import (
	"archive/tar"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ulikunitz/xz"
)

type FFmpegToolState struct {
	Installed         bool   `json:"installed"`
	Installing        bool   `json:"installing"`
	Version           string `json:"version"`
	ReleaseTag        string `json:"release_tag"`
	InstalledAt       string `json:"installed_at"`
	ToolsBytes        int64  `json:"tools_bytes"`
	LatestTag         string `json:"latest_tag"`
	LatestPublishedAt string `json:"latest_published_at"`
	CacheFiles        int    `json:"cache_files"`
	CacheBytes        int64  `json:"cache_bytes"`
	ProxyURL          string `json:"proxy_url"`
	LastError         string `json:"last_error"`
}

type ToolManager struct {
	mu         sync.Mutex
	db         *sql.DB
	toolsDir   string
	cacheDir   string
	installing atomic.Bool
	state      FFmpegToolState
}

func NewToolManager(dataDir, defProxy string, db *sql.DB) (*ToolManager, error) {
	toolsDir := filepath.Join(dataDir, "tools")
	cacheDir := filepath.Join(dataDir, "transcode-cache")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}
	tm := &ToolManager{
		db:       db,
		toolsDir: toolsDir,
		cacheDir: cacheDir,
		state:    loadFFmpegState(db, defProxy),
	}
	tm.refreshLocalBinaryState()
	return tm, nil
}

func (t *ToolManager) ffmpegPath() string  { return filepath.Join(t.toolsDir, "ffmpeg") }
func (t *ToolManager) ffprobePath() string { return filepath.Join(t.toolsDir, "ffprobe") }

func (t *ToolManager) IsReady() bool {
	if t.installing.Load() {
		return false
	}
	_, err1 := os.Stat(t.ffmpegPath())
	_, err2 := os.Stat(t.ffprobePath())
	return err1 == nil && err2 == nil
}

func (t *ToolManager) refreshLocalBinaryState() {
	t.mu.Lock()
	defer t.mu.Unlock()

	s1, err1 := os.Stat(t.ffmpegPath())
	s2, err2 := os.Stat(t.ffprobePath())
	if err1 == nil && err2 == nil {
		t.state.Installed = true
		t.state.ToolsBytes = s1.Size() + s2.Size()
		if t.state.Version == "" {
			if out, err := exec.Command(t.ffmpegPath(), "-version").Output(); err == nil {
				line := strings.SplitN(string(out), "\n", 2)[0]
				t.state.Version = strings.TrimSpace(line)
			}
		}
	} else {
		t.state.Installed = false
		t.state.ToolsBytes = 0
		t.state.Version = ""
	}
}

func (t *ToolManager) Snapshot() FFmpegToolState {
	t.refreshLocalBinaryState()
	files, bytes := t.cacheStats()

	t.mu.Lock()
	defer t.mu.Unlock()
	cp := t.state
	cp.Installing = t.installing.Load()
	cp.CacheFiles = files
	cp.CacheBytes = bytes
	return cp
}

func (t *ToolManager) cacheStats() (int, int64) {
	entries, err := os.ReadDir(t.cacheDir)
	if err != nil {
		return 0, 0
	}
	var cnt int
	var sum int64
	for _, e := range entries {
		if !e.IsDir() {
			if info, err := e.Info(); err == nil {
				cnt++
				sum += info.Size()
			}
		}
	}
	return cnt, sum
}

func buildToolHTTPClient(proxyURL string, timeout time.Duration) (*http.Client, error) {
	tr := &http.Transport{}
	if p := strings.TrimSpace(proxyURL); p != "" {
		u, err := url.Parse(p)
		if err != nil {
			return nil, fmt.Errorf("无效代理地址: %w", err)
		}
		tr.Proxy = http.ProxyURL(u)
	}
	return &http.Client{Transport: tr, Timeout: timeout}, nil
}

type ghRelease struct {
	TagName     string `json:"tag_name"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func (t *ToolManager) fetchLatestRelease(ctx context.Context, proxyURL string) (*ghRelease, string, error) {
	hc, err := buildToolHTTPClient(proxyURL, 30*time.Second)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/BtbN/FFmpeg-Builds/releases/latest", nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "immich-relay")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("GitHub API 返回 %d", resp.StatusCode)
	}
	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, "", err
	}
	var fallbackURL string
	for _, a := range rel.Assets {
		if strings.HasSuffix(a.Name, "-linux64-gpl.tar.xz") {
			if strings.Contains(a.Name, "master") {
				return &rel, a.BrowserDownloadURL, nil
			}
			if fallbackURL == "" {
				fallbackURL = a.BrowserDownloadURL
			}
		}
	}
	if fallbackURL == "" {
		return nil, "", errors.New("未在 BtbN Release 中找到 linux64-gpl.tar.xz")
	}
	return &rel, fallbackURL, nil
}

func (t *ToolManager) CheckLatest(ctx context.Context, proxyURL string) (FFmpegToolState, error) {
	if proxyURL != "" {
		t.mu.Lock()
		t.state.ProxyURL = proxyURL
		_ = saveFFmpegState(t.db, t.state)
		t.mu.Unlock()
	} else {
		t.mu.Lock()
		proxyURL = t.state.ProxyURL
		t.mu.Unlock()
	}

	rel, _, err := t.fetchLatestRelease(ctx, proxyURL)
	if err != nil {
		return t.Snapshot(), err
	}
	t.mu.Lock()
	t.state.LatestTag = rel.TagName
	t.state.LatestPublishedAt = rel.PublishedAt
	t.state.LastError = ""
	_ = saveFFmpegState(t.db, t.state)
	t.mu.Unlock()
	return t.Snapshot(), nil
}

func (t *ToolManager) InstallOrUpdate(ctx context.Context, proxyURL string) error {
	if !t.installing.CompareAndSwap(false, true) {
		return errors.New("正在下载安装中，请勿重复触发")
	}
	defer t.installing.Store(false)

	if proxyURL != "" {
		t.mu.Lock()
		t.state.ProxyURL = proxyURL
		_ = saveFFmpegState(t.db, t.state)
		t.mu.Unlock()
	} else {
		t.mu.Lock()
		proxyURL = t.state.ProxyURL
		t.mu.Unlock()
	}

	rel, dlURL, err := t.fetchLatestRelease(ctx, proxyURL)
	if err != nil {
		t.setLastErr(err.Error())
		return err
	}

	hc, err := buildToolHTTPClient(proxyURL, 20*time.Minute)
	if err != nil {
		t.setLastErr(err.Error())
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		t.setLastErr(err.Error())
		return err
	}
	req.Header.Set("User-Agent", "immich-relay")
	resp, err := hc.Do(req)
	if err != nil {
		t.setLastErr(err.Error())
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		err := fmt.Errorf("下载静态 FFmpeg 失败: HTTP %d", resp.StatusCode)
		t.setLastErr(err.Error())
		return err
	}

	xzr, err := xz.NewReader(resp.Body)
	if err != nil {
		t.setLastErr(err.Error())
		return err
	}
	tr := tar.NewReader(xzr)

	found := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.setLastErr(err.Error())
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := filepath.Base(hdr.Name)
		if (base == "ffmpeg" || base == "ffprobe") && strings.Contains(hdr.Name, "/bin/") {
			tmpPath := filepath.Join(t.toolsDir, base+".tmp")
			f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if err != nil {
				t.setLastErr(err.Error())
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				_ = os.Remove(tmpPath)
				t.setLastErr(err.Error())
				return err
			}
			f.Close()
			if err := os.Rename(tmpPath, filepath.Join(t.toolsDir, base)); err != nil {
				t.setLastErr(err.Error())
				return err
			}
			found++
		}
	}

	if found < 2 {
		err := errors.New("压缩包中未完整找到 ffmpeg 与 ffprobe")
		t.setLastErr(err.Error())
		return err
	}

	verOut, err := exec.Command(t.ffmpegPath(), "-version").Output()
	if err != nil {
		t.setLastErr(err.Error())
		return fmt.Errorf("校验二进制运行失败(检查挂载是否含 noexec): %w", err)
	}
	verLine := strings.TrimSpace(strings.SplitN(string(verOut), "\n", 2)[0])

	t.mu.Lock()
	t.state.Installed = true
	t.state.Version = verLine
	t.state.ReleaseTag = rel.TagName
	t.state.LatestTag = rel.TagName
	t.state.LatestPublishedAt = rel.PublishedAt
	t.state.InstalledAt = nowStr()
	t.state.LastError = ""
	_ = saveFFmpegState(t.db, t.state)
	t.mu.Unlock()
	t.refreshLocalBinaryState()
	return nil
}

func (t *ToolManager) setLastErr(msg string) {
	t.mu.Lock()
	t.state.LastError = msg
	_ = saveFFmpegState(t.db, t.state)
	t.mu.Unlock()
}

func (t *ToolManager) Uninstall() error {
	if t.installing.Load() {
		return errors.New("正在下载中，请稍后再卸载")
	}
	_ = os.Remove(t.ffmpegPath())
	_ = os.Remove(t.ffprobePath())

	t.mu.Lock()
	t.state.Installed = false
	t.state.Version = ""
	t.state.ReleaseTag = ""
	t.state.ToolsBytes = 0
	t.state.LastError = ""
	_ = saveFFmpegState(t.db, t.state)
	t.mu.Unlock()
	return nil
}

// ClearOrphanCache 仅清理未被活跃 batch_items 引用的转码缓存
func (t *ToolManager) ClearOrphanCache() (int, error) {
	inUse := make(map[string]bool)
	rows, err := t.db.Query(`SELECT cache_path FROM batch_items WHERE cache_path != '' AND state IN ('PREPARING','QUEUED','PULLED','FREED_ON_PIXEL')`)
	if err == nil {
		for rows.Next() {
			var p string
			if rows.Scan(&p) == nil {
				inUse[filepath.Clean(p)] = true
			}
		}
		_ = rows.Err()
		rows.Close()
	}

	entries, err := os.ReadDir(t.cacheDir)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		full := filepath.Clean(filepath.Join(t.cacheDir, e.Name()))
		if !inUse[full] {
			if os.Remove(full) == nil {
				removed++
			}
		}
	}
	return removed, nil
}

type VideoProbe struct {
	VideoCodec    string
	CodecTag      string
	Profile       string
	PixFmt        string
	ColorTransfer string
	HasAudio      bool
}

func (t *ToolManager) ProbeFile(ctx context.Context, filePath string) (*VideoProbe, error) {
	cmd := exec.CommandContext(ctx, t.ffprobePath(),
		"-v", "quiet",
		"-print_format", "json",
		"-show_streams",
		filePath,
	)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ffprobe 探测失败: %w", err)
	}
	var parsed struct {
		Streams []struct {
			CodecType     string `json:"codec_type"`
			CodecName     string `json:"codec_name"`
			CodecTag      string `json:"codec_tag_string"`
			Profile       string `json:"profile"`
			PixFmt        string `json:"pix_fmt"`
			ColorTransfer string `json:"color_transfer"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, err
	}
	vp := &VideoProbe{}
	for _, s := range parsed.Streams {
		switch s.CodecType {
		case "video":
			if vp.VideoCodec == "" {
				vp.VideoCodec = strings.ToLower(s.CodecName)
				vp.CodecTag = strings.ToLower(s.CodecTag)
				vp.Profile = s.Profile
				vp.PixFmt = strings.ToLower(s.PixFmt)
				vp.ColorTransfer = strings.ToLower(s.ColorTransfer)
			}
		case "audio":
			vp.HasAudio = true
		}
	}
	if vp.VideoCodec == "" {
		return nil, errors.New("未发现视频轨")
	}
	return vp, nil
}

// ClassifyVideoLevel 返回: 0=native直通 | 1=remux无损换壳 | 2=transcode重编码
func ClassifyVideoLevel(ext string, p *VideoProbe) int {
	ext = strings.ToLower(ext)
	is8Bit := !strings.Contains(p.PixFmt, "10") && !strings.Contains(p.PixFmt, "12") &&
		!strings.Contains(p.Profile, "10") && !strings.HasPrefix(p.CodecTag, "dv")
	compatibleCodec := (p.VideoCodec == "h264" || p.VideoCodec == "hevc") && is8Bit
	if !compatibleCodec {
		return 2
	}
	if ext == ".mp4" || ext == ".m4v" {
		return 0
	}
	return 1
}

func (t *ToolManager) RemuxToMP4(ctx context.Context, srcPath, dstPath string) error {
	tmp := dstPath + ".tmp.mp4"
	_ = os.Remove(tmp)
	args := []string{
		"-y", "-v", "error",
		"-i", srcPath,
		"-map", "0:v:0",
		"-map", "0:a:0?",
		"-sn", "-dn",
		"-c", "copy",
		"-movflags", "+faststart",
		tmp,
	}
	if out, err := exec.CommandContext(ctx, t.ffmpegPath(), args...).CombinedOutput(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("remux 失败: %v (%s)", err, string(out))
	}
	return os.Rename(tmp, dstPath)
}

func (t *ToolManager) TranscodeToH264(ctx context.Context, srcPath, dstPath string, p *VideoProbe) error {
	tmp := dstPath + ".tmp.mp4"
	_ = os.Remove(tmp)

	vf := "scale=trunc(iw/2)*2:trunc(ih/2)*2,format=yuv420p"
	if p.ColorTransfer == "smpte2084" || p.ColorTransfer == "arib-std-b67" {
		// 10-bit HDR 转 8-bit SDR 色调映射防止发灰
		vf = "zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709,tonemap=tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=tv,scale=trunc(iw/2)*2:trunc(ih/2)*2,format=yuv420p"
	}

	args := []string{
		"-y", "-v", "error",
		"-i", srcPath,
		"-map", "0:v:0",
		"-map", "0:a:0?",
		"-sn", "-dn",
		"-threads", "4",
		"-vf", vf,
		"-c:v", "libx264",
		"-pix_fmt", "yuv420p",
		"-profile:v", "high",
		"-level:v", "4.1",
		"-crf", "18",
		"-preset", "medium",
		"-c:a", "aac",
		"-b:a", "192k",
		"-movflags", "+faststart",
		tmp,
	}
	if out, err := exec.CommandContext(ctx, t.ffmpegPath(), args...).CombinedOutput(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("transcode 失败: %v (%s)", err, string(out))
	}
	return os.Rename(tmp, dstPath)
}
