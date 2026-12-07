// internal/app/webdav.go
package app

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/yuzjing/immich-relay/internal/config"
	"github.com/yuzjing/immich-relay/internal/plugin"
	"golang.org/x/net/webdav"
)

type relayWebDAVFS struct {
	mgr    *RelayManager
	immich *plugin.ImmichClient
}

type davRoute struct {
	mgr      *RelayManager
	password string
	handler  http.Handler
}

func NewMultiWebDAVHandler(
	prefix string,
	users []config.UserAccountConfig,
	byDAVUser map[string]*RelayManager,
	fallback *RelayManager,
	isEnabled func() bool,
) http.Handler {
	routes := make(map[string]davRoute)
	for _, u := range users {
		if mgr, ok := byDAVUser[u.WebDAVUser]; ok && u.WebDAVUser != "" {
			routes[u.WebDAVUser] = davRoute{
				mgr:      mgr,
				password: u.WebDAVPassword,
				handler: &webdav.Handler{
					Prefix:     prefix,
					FileSystem: &relayWebDAVFS{mgr: mgr, immich: mgr.immich},
					LockSystem: webdav.NewMemLS(),
				},
			}
		}
	}

	openHandler := &webdav.Handler{
		Prefix:     prefix,
		FileSystem: &relayWebDAVFS{mgr: fallback, immich: fallback.immich},
		LockSystem: webdav.NewMemLS(),
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isEnabled != nil && !isEnabled() {
			http.Error(w, "WebDAV relay is currently paused", http.StatusServiceUnavailable)
			return
		}

		activeMgr := fallback
		var targetHandler http.Handler = openHandler

		if len(routes) > 0 {
			u, p, ok := r.BasicAuth()
			rt, exists := routes[u]
			if !ok || !exists || subtle.ConstantTimeCompare([]byte(p), []byte(rt.password)) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="immich-relay"`)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			activeMgr = rt.mgr
			targetHandler = rt.handler
		}

		// 响应 RFC 4331 配额查询 (rclone about / RClone Manager / 桌面挂载)
		if r.Method == "PROPFIND" && (r.URL.Path == prefix || r.URL.Path == prefix+"/") {
			if handled := tryServeQuotaPROPFIND(w, r, activeMgr, prefix); handled {
				return
			}
		}

		targetHandler.ServeHTTP(w, r)
	})
}

func tryServeQuotaPROPFIND(w http.ResponseWriter, r *http.Request, mgr *RelayManager, prefix string) bool {
	if r.Body == nil {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil || len(raw) == 0 {
		return false
	}

	// 仅当客户端专门探测 quota 属性时直出 RFC 4331 XML，其余 PROPFIND 交给标准 webdav.Handler
	asksQuota := bytes.Contains(raw, []byte("quota-available-bytes")) || bytes.Contains(raw, []byte("quota-used-bytes"))
	asksListingProps := bytes.Contains(raw, []byte("getcontentlength")) || bytes.Contains(raw, []byte("getetag")) || bytes.Contains(raw, []byte("allprop"))
	if !asksQuota || asksListingProps {
		return false
	}

	items := mgr.ListActiveDAVItems()
	var used int64
	for _, it := range items {
		used += it.Size
	}
	mgr.mu.RLock()
	quotaBytes := mgr.limits.MaxBatchGB * 1024 * 1024 * 1024
	mgr.mu.RUnlock()
	if quotaBytes < used {
		quotaBytes = used
	}
	avail := quotaBytes - used

	href := prefix + "/"
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(webdav.StatusMulti)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
  <D:response>
    <D:href>%s</D:href>
    <D:propstat>
      <D:prop>
        <D:resourcetype><D:collection/></D:resourcetype>
        <D:quota-used-bytes>%d</D:quota-used-bytes>
        <D:quota-available-bytes>%d</D:quota-available-bytes>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`, href, used, avail)
	return true
}

func cleanDAVName(name string) string {
	c := path.Clean("/" + name)
	return strings.TrimPrefix(c, "/")
}

func parseModTime(rfc string) time.Time {
	if t, err := time.Parse(time.RFC3339, rfc); err == nil {
		return t
	}
	return time.Now()
}

func (f *relayWebDAVFS) Mkdir(_ context.Context, _ string, _ os.FileMode) error {
	return os.ErrPermission
}

func (f *relayWebDAVFS) Rename(_ context.Context, _, _ string) error {
	return os.ErrPermission
}

func (f *relayWebDAVFS) RemoveAll(_ context.Context, name string) error {
	clean := cleanDAVName(name)
	if clean == "" {
		return os.ErrPermission
	}
	return f.mgr.MarkFreedByDAVName(clean)
}

func (f *relayWebDAVFS) Stat(_ context.Context, name string) (os.FileInfo, error) {
	clean := cleanDAVName(name)
	if clean == "" {
		return &virtualInfo{id: "root", name: "/", isDir: true, modTime: time.Now()}, nil
	}
	item, ok := f.mgr.FindActiveDAVItem(clean)
	if !ok {
		return nil, os.ErrNotExist
	}
	return &virtualInfo{
		id:      item.ID,
		name:    item.VirtualName,
		size:    item.Size,
		modTime: parseModTime(item.FileCreatedAt),
	}, nil
}

func (f *relayWebDAVFS) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	clean := cleanDAVName(name)
	isWrite := flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0

	if isWrite {
		if clean != "" {
			if item, ok := f.mgr.FindActiveDAVItem(clean); ok && item.State == StatePulled {
				return &discardWriteFile{
					id:      item.ID,
					name:    item.VirtualName,
					modTime: parseModTime(item.FileCreatedAt),
				}, nil
			}
			if item, ok := f.mgr.IsKnownInactiveDAVName(clean); ok {
				return &discardWriteFile{
					id:      item.ID,
					name:    item.VirtualName,
					modTime: parseModTime(item.FileCreatedAt),
				}, nil
			}
		}
		return nil, os.ErrPermission
	}

	if clean == "" {
		return &virtualDir{mgr: f.mgr}, nil
	}
	item, ok := f.mgr.FindActiveDAVItem(clean)
	if !ok {
		return nil, os.ErrNotExist
	}

	if item.CachePath != "" {
		file, err := os.Open(item.CachePath)
		if err != nil {
			return nil, err
		}
		return &localCacheStreamFile{
			file: file,
			item: item,
			mgr:  f.mgr,
		}, nil
	}

	return &immichStreamFile{
		ctx:    ctx,
		item:   item,
		mgr:    f.mgr,
		immich: f.immich,
	}, nil
}

type virtualInfo struct {
	id      string
	name    string
	size    int64
	isDir   bool
	modTime time.Time
}

func (v *virtualInfo) Name() string { return v.name }
func (v *virtualInfo) Size() int64  { return v.size }
func (v *virtualInfo) Mode() os.FileMode {
	if v.isDir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}
func (v *virtualInfo) ModTime() time.Time { return v.modTime }
func (v *virtualInfo) IsDir() bool        { return v.isDir }
func (v *virtualInfo) Sys() any           { return nil }

// 实现 webdav.ContentTyper：避免 PROPFIND 逐个打开文件读 512 字节猜 MIME
func (v *virtualInfo) ContentType(_ context.Context) (string, error) {
	if v.isDir {
		return "httpd/unix-directory", nil
	}
	if ct := mime.TypeByExtension(filepath.Ext(v.name)); ct != "" {
		return ct, nil
	}
	return "application/octet-stream", nil
}

// 实现 webdav.ETager：用 AssetID + 体积生成稳定 ETag
func (v *virtualInfo) ETag(_ context.Context) (string, error) {
	if v.isDir {
		return fmt.Sprintf(`"dir-%d"`, v.modTime.Unix()), nil
	}
	return fmt.Sprintf(`"%s-%d"`, v.id, v.size), nil
}

type virtualDir struct {
	mgr *RelayManager
	pos int
}

func (d *virtualDir) Close() error                   { return nil }
func (d *virtualDir) Read([]byte) (int, error)       { return 0, io.EOF }
func (d *virtualDir) Write([]byte) (int, error)      { return 0, os.ErrPermission }
func (d *virtualDir) Seek(int64, int) (int64, error) { return 0, nil }
func (d *virtualDir) Stat() (os.FileInfo, error) {
	return &virtualInfo{id: "root", name: "/", isDir: true, modTime: time.Now()}, nil
}
func (d *virtualDir) Readdir(count int) ([]fs.FileInfo, error) {
	items := d.mgr.ListActiveDAVItems()
	if d.pos >= len(items) {
		if count > 0 {
			return nil, io.EOF
		}
		return nil, nil
	}
	end := len(items)
	if count > 0 && d.pos+count < end {
		end = d.pos + count
	}
	infos := make([]fs.FileInfo, 0, end-d.pos)
	for _, it := range items[d.pos:end] {
		infos = append(infos, &virtualInfo{
			id:      it.ID,
			name:    it.VirtualName,
			size:    it.Size,
			modTime: parseModTime(it.FileCreatedAt),
		})
	}
	d.pos = end
	return infos, nil
}

type discardWriteFile struct {
	id      string
	name    string
	size    int64
	modTime time.Time
}

func (w *discardWriteFile) Close() error                   { return nil }
func (w *discardWriteFile) Read([]byte) (int, error)       { return 0, io.EOF }
func (w *discardWriteFile) Seek(int64, int) (int64, error) { return 0, nil }
func (w *discardWriteFile) Readdir(int) ([]fs.FileInfo, error) {
	return nil, os.ErrInvalid
}
func (w *discardWriteFile) Stat() (os.FileInfo, error) {
	return &virtualInfo{id: w.id, name: w.name, size: w.size, modTime: w.modTime}, nil
}
func (w *discardWriteFile) Write(p []byte) (int, error) {
	w.size += int64(len(p))
	return len(p), nil
}

type immichStreamFile struct {
	ctx        context.Context
	item       RelayItem
	mgr        *RelayManager
	immich     *plugin.ImmichClient
	offset     int64
	body       io.ReadCloser
	streamOpen bool
}

func (s *immichStreamFile) Close() error {
	if s.streamOpen {
		s.mgr.meter.EndStream()
		s.streamOpen = false
	}
	if s.body != nil {
		err := s.body.Close()
		s.body = nil
		return err
	}
	return nil
}

func (s *immichStreamFile) Write([]byte) (int, error)          { return 0, os.ErrPermission }
func (s *immichStreamFile) Readdir(int) ([]fs.FileInfo, error) { return nil, os.ErrInvalid }
func (s *immichStreamFile) Stat() (os.FileInfo, error) {
	return &virtualInfo{
		id:      s.item.ID,
		name:    s.item.VirtualName,
		size:    s.item.Size,
		modTime: parseModTime(s.item.FileCreatedAt),
	}, nil
}

func (s *immichStreamFile) Seek(off int64, whence int) (int64, error) {
	var target int64
	switch whence {
	case io.SeekStart:
		target = off
	case io.SeekCurrent:
		target = s.offset + off
	case io.SeekEnd:
		target = s.item.Size + off
	default:
		return 0, os.ErrInvalid
	}
	if target < 0 {
		return 0, os.ErrInvalid
	}
	if target != s.offset && s.body != nil {
		_ = s.body.Close()
		s.body = nil
	}
	s.offset = target
	return s.offset, nil
}

func (s *immichStreamFile) Read(p []byte) (int, error) {
	if s.offset >= s.item.Size && s.item.Size > 0 {
		return 0, io.EOF
	}
	if s.body == nil {
		resp, err := s.immich.OpenAssetOriginal(s.ctx, s.item.ID, s.offset)
		if err != nil {
			if errors.Is(err, plugin.ErrAssetNotFound) {
				s.mgr.MarkSourceDeletedByRow(s.item.RowID, s.item.BatchSeq, s.item.ID, "webdav")
				return 0, os.ErrNotExist
			}
			return 0, err
		}
		if resp.StatusCode == http.StatusOK && s.offset > 0 {
			if _, err := io.CopyN(io.Discard, resp.Body, s.offset); err != nil {
				resp.Body.Close()
				return 0, err
			}
		}
		s.body = resp.Body
		if !s.streamOpen {
			s.mgr.meter.BeginStream()
			s.streamOpen = true
		}
	}

	n, err := s.body.Read(p)
	if n > 0 {
		s.mgr.meter.Record(n)
	}
	s.offset += int64(n)
	if err == io.EOF || (s.item.Size > 0 && s.offset >= s.item.Size) {
		s.mgr.MarkPulled(s.item.BatchSeq, s.item.ID)
	}
	return n, err
}

type localCacheStreamFile struct {
	file       *os.File
	item       RelayItem
	mgr        *RelayManager
	streamOpen bool
}

func (l *localCacheStreamFile) Close() error {
	if l.streamOpen {
		l.mgr.meter.EndStream()
		l.streamOpen = false
	}
	return l.file.Close()
}

func (l *localCacheStreamFile) Write([]byte) (int, error)          { return 0, os.ErrPermission }
func (l *localCacheStreamFile) Readdir(int) ([]fs.FileInfo, error) { return nil, os.ErrInvalid }
func (l *localCacheStreamFile) Stat() (os.FileInfo, error) {
	return &virtualInfo{
		id:      l.item.ID,
		name:    l.item.VirtualName,
		size:    l.item.Size,
		modTime: parseModTime(l.item.FileCreatedAt),
	}, nil
}
func (l *localCacheStreamFile) Seek(off int64, whence int) (int64, error) {
	return l.file.Seek(off, whence)
}
func (l *localCacheStreamFile) Read(p []byte) (int, error) {
	if !l.streamOpen {
		l.mgr.meter.BeginStream()
		l.streamOpen = true
	}
	n, err := l.file.Read(p)
	if n > 0 {
		l.mgr.meter.Record(n)
	}
	if err == io.EOF {
		l.mgr.MarkPulled(l.item.BatchSeq, l.item.ID)
	}
	return n, err
}
