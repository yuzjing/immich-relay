// internal/plugin/immich.go
package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var ErrAssetNotFound = errors.New("immich asset not found")

type ImmichClient struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

func NewImmichClient(baseURL, apiKey string) *ImmichClient {
	return &ImmichClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		// 保持 Client.Timeout = 0 以免截断大视频流式拉取；由 Transport 控制建连与响应头超时
		http: &http.Client{
			Transport: &http.Transport{
				DialContext: (&net.Dialer{
					Timeout:   10 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				ResponseHeaderTimeout: 25 * time.Second,
				MaxIdleConns:          32,
				MaxIdleConnsPerHost:   16,
				IdleConnTimeout:       90 * time.Second,
			},
		},
	}
}

type UserMe struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

type Tag struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

type ExifInfo struct {
	FileSizeInByte  int64  `json:"fileSizeInByte"`
	Make            string `json:"make"`
	Model           string `json:"model"`
	City            string `json:"city"`
	Country         string `json:"country"`
	ExifImageWidth  int    `json:"exifImageWidth"`
	ExifImageHeight int    `json:"exifImageHeight"`
}

type Asset struct {
	ID               string    `json:"id"`
	OwnerID          string    `json:"ownerId"`
	Type             string    `json:"type"`
	Visibility       string    `json:"visibility"`       // timeline | archive | hidden | locked
	LivePhotoVideoID *string   `json:"livePhotoVideoId"` // iPhone Live Photo 伴生 MOV UUID
	OriginalFileName string    `json:"originalFileName"`
	FileCreatedAt    time.Time `json:"fileCreatedAt"`
	IsTrashed        bool      `json:"isTrashed"`
	IsOffline        bool      `json:"isOffline"`
	ExifInfo         ExifInfo  `json:"exifInfo"`
}

type AssetDetail struct {
	ID               string   `json:"id"`
	OwnerID          string   `json:"ownerId"`
	Type             string   `json:"type"`
	Visibility       string   `json:"visibility"`
	IsTrashed        bool     `json:"isTrashed"`
	IsOffline        bool     `json:"isOffline"`
	LivePhotoVideoID *string  `json:"livePhotoVideoId"`
	OriginalFileName string   `json:"originalFileName"`
	OriginalPath     string   `json:"originalPath"`
	LocalDateTime    string   `json:"localDateTime"`
	FileCreatedAt    string   `json:"fileCreatedAt"`
	ExifInfo         ExifInfo `json:"exifInfo"`
}

type ExtStat struct {
	Ext   string `json:"ext"`
	Count int    `json:"count"`
	Bytes int64  `json:"bytes"`
}

type StatsBreakdown struct {
	Total       int                `json:"total"`
	Images      int                `json:"images"`
	Videos      int                `json:"videos"`
	LiveCount   int                `json:"live_count"`
	LockedCount int                `json:"locked_count"`
	Bytes       int64              `json:"bytes"`
	ByYear      map[int]int        `json:"by_year"`
	ByExt       map[string]ExtStat `json:"by_ext"`
	BySize      map[string]int     `json:"by_size"`
}

type searchRequest struct {
	Cursor   string        `json:"cursor,omitempty"`
	Size     int           `json:"size"`
	WithExif bool          `json:"withExif"`
	Filter   *searchFilter `json:"filter"`
}

type searchFilter struct {
	TagIDs    *idsFilter      `json:"tagIds,omitempty"`
	TrashedAt *nullableFilter `json:"trashedAt,omitempty"`
	IsOffline *boolFilter     `json:"isOffline,omitempty"`
	CreatedAt *dateFilter     `json:"createdAt,omitempty"`
}

type idsFilter struct {
	None []string `json:"none,omitempty"`
	Any  []string `json:"any,omitempty"`
}

type nullableFilter struct {
	Eq *string `json:"eq"`
}

type boolFilter struct {
	Eq bool `json:"eq"`
}

type dateFilter struct {
	Gte string `json:"gte,omitempty"`
}

type searchResponse struct {
	Assets struct {
		Count      int     `json:"count"`
		NextCursor *string `json:"nextCursor"`
		Items      []Asset `json:"items"`
	} `json:"assets"`
}

func withTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

func (c *ImmichClient) doJSON(ctx context.Context, method, path string, reqBody, respOut any) error {
	reqCtx, cancel := withTimeout(ctx, 45*time.Second)
	defer cancel()

	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(reqCtx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("%w: %s %s (%s)", ErrAssetNotFound, method, path, string(msg))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("immich %s %s 返回 %d: %s", method, path, resp.StatusCode, string(msg))
	}

	if respOut != nil {
		return json.NewDecoder(resp.Body).Decode(respOut)
	}
	return nil
}

func (c *ImmichClient) GetMe(ctx context.Context) (*UserMe, error) {
	var me UserMe
	if err := c.doJSON(ctx, http.MethodGet, "/api/users/me", nil, &me); err != nil {
		return nil, err
	}
	return &me, nil
}

func (c *ImmichClient) GetAssetDetail(ctx context.Context, assetID string) (*AssetDetail, error) {
	var d AssetDetail
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/api/assets/%s", assetID), nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (c *ImmichClient) EnsureTag(ctx context.Context, name string) (Tag, error) {
	var tags []Tag
	if err := c.doJSON(ctx, http.MethodGet, "/api/tags", nil, &tags); err != nil {
		return Tag{}, err
	}
	for _, t := range tags {
		if t.Name == name || t.Value == name {
			return t, nil
		}
	}
	var created Tag
	err := c.doJSON(ctx, http.MethodPost, "/api/tags", map[string]string{"name": name}, &created)
	return created, err
}

func buildBaseFilter(sinceDate string) *searchFilter {
	f := &searchFilter{
		TrashedAt: &nullableFilter{Eq: nil},
		IsOffline: &boolFilter{Eq: false},
	}
	if sinceDate != "" {
		f.CreatedAt = &dateFilter{Gte: sinceDate}
	}
	return f
}

func sizeBucketLabel(bytes int64) string {
	const mb = 1024 * 1024
	switch {
	case bytes < 2*mb:
		return "<2MB"
	case bytes < 10*mb:
		return "2-10MB"
	case bytes < 50*mb:
		return "10-50MB"
	case bytes < 200*mb:
		return "50-200MB"
	default:
		return ">200MB"
	}
}

func (c *ImmichClient) collectStats(ctx context.Context, ownerID string, filter *searchFilter, includeLocked bool) (StatsBreakdown, error) {
	stats := StatsBreakdown{
		ByYear: make(map[int]int),
		ByExt:  make(map[string]ExtStat),
		BySize: make(map[string]int),
	}
	cursor := ""
	for {
		req := searchRequest{
			Cursor:   cursor,
			Size:     1000,
			WithExif: true,
			Filter:   filter,
		}
		var res searchResponse
		if err := c.doJSON(ctx, http.MethodPost, "/api/search/metadata", req, &res); err != nil {
			return stats, err
		}
		for _, it := range res.Assets.Items {
			if ownerID != "" && it.OwnerID != ownerID {
				continue
			}
			if it.Visibility == "hidden" {
				continue
			}
			if it.Visibility == "locked" {
				stats.LockedCount++
				if !includeLocked {
					continue
				}
			}
			if it.LivePhotoVideoID != nil && *it.LivePhotoVideoID != "" {
				stats.LiveCount++
			}
			sz := it.ExifInfo.FileSizeInByte
			stats.Total++
			stats.Bytes += sz
			if it.Type == "VIDEO" {
				stats.Videos++
			} else {
				stats.Images++
			}
			if y := it.FileCreatedAt.Local().Year(); y >= 1970 && y <= 2100 {
				stats.ByYear[y]++
			}
			ext := strings.ToLower(filepath.Ext(it.OriginalFileName))
			if ext == "" {
				ext = "(none)"
			}
			es := stats.ByExt[ext]
			es.Ext = ext
			es.Count++
			es.Bytes += sz
			stats.ByExt[ext] = es
			stats.BySize[sizeBucketLabel(sz)]++
		}
		if res.Assets.NextCursor == nil || *res.Assets.NextCursor == "" {
			break
		}
		cursor = *res.Assets.NextCursor
	}
	return stats, nil
}

func (c *ImmichClient) StatsByTag(ctx context.Context, ownerID, tagID string, includeLocked bool) (StatsBreakdown, error) {
	f := buildBaseFilter("")
	f.TagIDs = &idsFilter{Any: []string{tagID}}
	return c.collectStats(ctx, ownerID, f, includeLocked)
}

func (c *ImmichClient) StatsPending(ctx context.Context, ownerID string, excludeTagIDs []string, sinceDate string, includeLocked bool) (StatsBreakdown, error) {
	f := buildBaseFilter(sinceDate)
	f.TagIDs = &idsFilter{None: excludeTagIDs}
	return c.collectStats(ctx, ownerID, f, includeLocked)
}

func (c *ImmichClient) ListAssetsByTag(ctx context.Context, ownerID, tagID string) ([]Asset, error) {
	f := buildBaseFilter("")
	f.TagIDs = &idsFilter{Any: []string{tagID}}
	var out []Asset
	cursor := ""
	for {
		req := searchRequest{
			Cursor:   cursor,
			Size:     1000,
			WithExif: true,
			Filter:   f,
		}
		var res searchResponse
		if err := c.doJSON(ctx, http.MethodPost, "/api/search/metadata", req, &res); err != nil {
			return nil, err
		}
		for _, it := range res.Assets.Items {
			if ownerID != "" && it.OwnerID != ownerID {
				continue
			}
			if it.IsTrashed || it.IsOffline || it.Visibility == "hidden" {
				continue
			}
			out = append(out, it)
		}
		if res.Assets.NextCursor == nil || *res.Assets.NextCursor == "" {
			break
		}
		cursor = *res.Assets.NextCursor
	}
	return out, nil
}

func (c *ImmichClient) SearchPendingChunk(ctx context.Context, excludeTagIDs []string, sinceDate, cursor string, size int) ([]Asset, string, error) {
	f := buildBaseFilter(sinceDate)
	f.TagIDs = &idsFilter{None: excludeTagIDs}
	req := searchRequest{
		Cursor:   cursor,
		Size:     size,
		WithExif: true,
		Filter:   f,
	}
	var res searchResponse
	if err := c.doJSON(ctx, http.MethodPost, "/api/search/metadata", req, &res); err != nil {
		return nil, "", err
	}
	next := ""
	if res.Assets.NextCursor != nil {
		next = *res.Assets.NextCursor
	}
	return res.Assets.Items, next, nil
}

func (c *ImmichClient) HeadAssetOriginalSize(ctx context.Context, assetID string) (int64, error) {
	reqCtx, cancel := withTimeout(ctx, 20*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodHead, fmt.Sprintf("%s/api/assets/%s/original", c.baseURL, assetID), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("x-api-key", c.apiKey)
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return 0, fmt.Errorf("%w: HEAD %s", ErrAssetNotFound, assetID)
	}
	if resp.StatusCode >= 300 {
		return 0, fmt.Errorf("HEAD original %s 返回 %d", assetID, resp.StatusCode)
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		return strconv.ParseInt(cl, 10, 64)
	}
	return 0, nil
}

func (c *ImmichClient) OpenAssetOriginal(ctx context.Context, assetID string, offset int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/assets/%s/original", c.baseURL, assetID), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", c.apiKey)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, fmt.Errorf("%w: GET original %s", ErrAssetNotFound, assetID)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, fmt.Errorf("下载原片 %s 失败: %d", assetID, resp.StatusCode)
	}
	return resp, nil
}

func (c *ImmichClient) GetThumbnail(ctx context.Context, assetID, size string) (*http.Response, error) {
	reqCtx, cancel := withTimeout(ctx, 25*time.Second)
	defer cancel()

	if size != "preview" {
		size = "thumbnail"
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("%s/api/assets/%s/thumbnail?size=%s", c.baseURL, assetID, size), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", c.apiKey)
	return c.http.Do(req)
}

func (c *ImmichClient) OpenVideoPlayback(ctx context.Context, assetID, rangeHeader string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/assets/%s/video/playback", c.baseURL, assetID), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", c.apiKey)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	return c.http.Do(req)
}

func (c *ImmichClient) TagAssets(ctx context.Context, tagID string, assetIDs []string) error {
	return c.mutateTagAssets(ctx, http.MethodPut, tagID, assetIDs)
}

func (c *ImmichClient) UntagAssets(ctx context.Context, tagID string, assetIDs []string) error {
	return c.mutateTagAssets(ctx, http.MethodDelete, tagID, assetIDs)
}

func (c *ImmichClient) mutateTagAssets(ctx context.Context, method, tagID string, assetIDs []string) error {
	const chunkSize = 500
	for i := 0; i < len(assetIDs); i += chunkSize {
		end := min(i+chunkSize, len(assetIDs))
		payload := map[string][]string{"ids": assetIDs[i:end]}
		if err := c.doJSON(ctx, method, fmt.Sprintf("/api/tags/%s/assets", tagID), payload, nil); err != nil {
			return err
		}
	}
	return nil
}
