package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type AppConfig struct {
	DownloadDir    string `json:"downloadDir"`
	Concurrency    int    `json:"concurrency"`
	ProxyMode      string `json:"proxyMode"` // "system" | "direct" | "custom"
	CustomProxy    string `json:"customProxy"`
	DefaultSubMode string `json:"defaultSubMode"` // "mkv" | "mp4_soft" | "mp4_burn" | "ts_srt"
	MaxActiveTasks int    `json:"maxActiveTasks"`
}

type CreateTaskRequest struct {
	URL        string `json:"url"`
	Kind       string `json:"kind"` // "hls" | "mp4"
	Code       string `json:"code"`
	Label      string `json:"label"`
	Title      string `json:"title"`
	Referer    string `json:"referer"`
	SRTContent string `json:"srtContent"`
	SubMode    string `json:"subMode"`
}

type DownloadTask struct {
	ID              string  `json:"id"`
	URL             string  `json:"url"`
	Kind            string  `json:"kind"`
	Code            string  `json:"code"`
	Label           string  `json:"label"`
	Title           string  `json:"title"`
	Referer         string  `json:"referer"`
	SubMode         string  `json:"subMode"`
	HasSubtitle     bool    `json:"hasSubtitle"`
	Status          string  `json:"status"` // "queued" | "downloading" | "muxing" | "paused" | "completed" | "failed" | "cancelled"
	StatusText      string  `json:"statusText"`
	Error           string  `json:"error,omitempty"`
	DoneSegments    int     `json:"doneSegments"`
	TotalSegments   int     `json:"totalSegments"`
	SkippedAds      int     `json:"skippedAds"`
	DownloadedBytes int64   `json:"downloadedBytes"`
	TotalBytes      int64   `json:"totalBytes"`
	Percent         float64 `json:"percent"`
	SpeedMBs        float64 `json:"speedMBs"`
	ETASeconds      int     `json:"etaSeconds"`
	Host            string  `json:"host"`
	ProxyUsed       string  `json:"proxyUsed"`
	Concurrency     int     `json:"concurrency"`
	OutputPath      string  `json:"outputPath,omitempty"`
	SubtitlePath    string  `json:"subtitlePath,omitempty"`
	CreatedAt       int64   `json:"createdAt"`
	UpdatedAt       int64   `json:"updatedAt"`

	// internal runtime fields (not serialized)
	srtContent string
	tmpDir     string
	cancel     context.CancelFunc
}

type speedSample struct {
	at    time.Time
	bytes int64
}

type m3u8Key struct {
	Method string
	URI    string
	IV     string
}

type m3u8Segment struct {
	URL       string
	Host      string
	Root      string
	Duration  float64
	Seq       uint64
	DiscGroup int
	Key       *m3u8Key
}

type m3u8Media struct {
	Segments       []m3u8Segment
	TotalDuration  float64
	InitSegmentURL string
	SkippedAds     int
}

type m3u8Variant struct {
	URL       string
	Width     int
	Height    int
	Bandwidth int
}

var (
	adHostRegex = regexp.MustCompile(`(?i)(?:^|\.)(?:exoclick|tsyndicate|trafficjunky|juicyads|popads|doubleclick|googlesyndication|magsrv|realsrv|stripchat|chaturbate|myavlive|livejasmin|bongacams|adtng|adsco|adskeeper|mgid|taboola|outbrain|propellerads|adsterra|hilltopads|clickadu|adxadserve|betteradsystem|a-ads)\.`)
	adPathRegex = regexp.MustCompile(`(?i)(?:/ads?/|/adserver/|/vast/|/vpaid/|preview(?:[-_.]|$)|trailer(?:[-_.]|$)|teaser(?:[-_.]|$)|banner(?:[-_.]|$)|preroll|midroll|sprite|thumb(?:nail)?s?/)`)
	attrRegex   = regexp.MustCompile(`([A-Za-z0-9-]+)=("([^"]*)"|[^,]*)`)
	resRegex    = regexp.MustCompile(`(?i)^(\d+)x(\d+)$`)
	invalidName = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)
)

type DownloadManager struct {
	mu           sync.RWMutex
	baseDir      string
	configPath   string
	tasksPath    string
	config       AppConfig
	tasks        map[string]*DownloadTask
	order        []string
	activeCount  int
	ffmpegPath   string
	shutdownOnce sync.Once
}

func NewDownloadManager(baseDir string) *DownloadManager {
	home, _ := os.UserHomeDir()
	defaultDir := filepath.Join(home, "Downloads", "MissAV")
	if home == "" {
		defaultDir = filepath.Join(baseDir, "Downloads")
	}
	ffmpegPath, _ := exec.LookPath("ffmpeg")
	dm := &DownloadManager{
		baseDir:    baseDir,
		configPath: filepath.Join(baseDir, "downloader-config.json"),
		tasksPath:  filepath.Join(baseDir, "downloader-tasks.json"),
		ffmpegPath: ffmpegPath,
		config: AppConfig{
			DownloadDir:    defaultDir,
			Concurrency:    24,
			ProxyMode:      "system",
			CustomProxy:    "http://127.0.0.1:7890",
			DefaultSubMode: "mkv",
			MaxActiveTasks: 2,
		},
		tasks: make(map[string]*DownloadTask),
	}
	dm.loadConfig()
	dm.loadTasks()
	return dm
}

func (dm *DownloadManager) loadConfig() {
	raw, err := os.ReadFile(dm.configPath)
	if err != nil {
		return
	}
	var cfg AppConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return
	}
	dm.applyConfigLocked(cfg)
}

func (dm *DownloadManager) saveConfigLocked() {
	raw, err := json.MarshalIndent(dm.config, "", "  ")
	if err == nil {
		_ = os.WriteFile(dm.configPath, raw, 0o644)
	}
}

func (dm *DownloadManager) applyConfigLocked(cfg AppConfig) {
	if strings.TrimSpace(cfg.DownloadDir) != "" {
		dm.config.DownloadDir = strings.TrimSpace(cfg.DownloadDir)
	}
	if cfg.Concurrency >= 4 && cfg.Concurrency <= 64 {
		dm.config.Concurrency = cfg.Concurrency
	}
	switch cfg.ProxyMode {
	case "system", "direct", "custom":
		dm.config.ProxyMode = cfg.ProxyMode
	}
	if strings.TrimSpace(cfg.CustomProxy) != "" {
		dm.config.CustomProxy = strings.TrimSpace(cfg.CustomProxy)
	}
	switch cfg.DefaultSubMode {
	case "mkv", "mp4_soft", "mp4_burn", "ts_srt":
		dm.config.DefaultSubMode = cfg.DefaultSubMode
	}
	if cfg.MaxActiveTasks >= 1 && cfg.MaxActiveTasks <= 4 {
		dm.config.MaxActiveTasks = cfg.MaxActiveTasks
	}
}

func (dm *DownloadManager) GetConfig() AppConfig {
	dm.mu.RLock()
	defer dm.mu.RUnlock()
	return dm.config
}

func (dm *DownloadManager) UpdateConfig(cfg AppConfig) AppConfig {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	dm.applyConfigLocked(cfg)
	dm.saveConfigLocked()
	return dm.config
}

func (dm *DownloadManager) loadTasks() {
	raw, err := os.ReadFile(dm.tasksPath)
	if err != nil {
		return
	}
	var list []*DownloadTask
	if err := json.Unmarshal(raw, &list); err != nil {
		return
	}
	for _, t := range list {
		if t.ID == "" {
			continue
		}
		if t.Status == "downloading" || t.Status == "muxing" || t.Status == "queued" {
			t.Status = "paused"
			t.StatusText = "已暂停（点击继续即可断点续传）"
			t.SpeedMBs = 0
		}
		t.tmpDir = filepath.Join(dm.config.DownloadDir, ".missav_tmp", t.ID)
		dm.tasks[t.ID] = t
		dm.order = append(dm.order, t.ID)
	}
}

func (dm *DownloadManager) saveTasksLocked() {
	list := make([]*DownloadTask, 0, len(dm.order))
	for _, id := range dm.order {
		if t, ok := dm.tasks[id]; ok {
			list = append(list, t)
		}
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err == nil {
		_ = os.WriteFile(dm.tasksPath, raw, 0o644)
	}
}

func (dm *DownloadManager) ListTasks() []DownloadTask {
	dm.mu.RLock()
	defer dm.mu.RUnlock()
	out := make([]DownloadTask, 0, len(dm.order))
	for i := len(dm.order) - 1; i >= 0; i-- {
		if t, ok := dm.tasks[dm.order[i]]; ok {
			out = append(out, *t)
		}
	}
	return out
}

func (dm *DownloadManager) GetTask(id string) (DownloadTask, bool) {
	dm.mu.RLock()
	defer dm.mu.RUnlock()
	t, ok := dm.tasks[id]
	if !ok {
		return DownloadTask{}, false
	}
	return *t, true
}

func (dm *DownloadManager) resolveProxyURL(cfg AppConfig) (*url.URL, string) {
	switch cfg.ProxyMode {
	case "direct":
		return nil, "直连(无代理)"
	case "custom":
		raw := strings.TrimSpace(cfg.CustomProxy)
		if raw != "" {
			if !strings.Contains(raw, "://") {
				raw = "http://" + raw
			}
			if u, err := url.Parse(raw); err == nil {
				return u, "自定义代理 " + u.Host
			}
		}
		return nil, "直连"
	default:
		if sys := detectWindowsSystemProxy(); sys != "" {
			if u, err := url.Parse(sys); err == nil {
				return u, "跟随Clash/系统代理 " + u.Host
			}
		}
		for _, envKey := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
			if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
				if u, err := url.Parse(v); err == nil {
					return u, "环境变量代理 " + u.Host
				}
			}
		}
		return nil, "系统直连(未开系统代理)"
	}
}

func (dm *DownloadManager) buildHTTPClient(cfg AppConfig) (*http.Client, string) {
	proxyURL, proxyLabel := dm.resolveProxyURL(cfg)
	tr := &http.Transport{
		// Force independent HTTP/1.1 TCP connections so multiple workers never stall behind one HTTP/2 socket!
		ForceAttemptHTTP2:   false,
		TLSNextProto:        make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 64,
		MaxConnsPerHost:     64,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 12 * time.Second,
		ResponseHeaderTimeout: 18 * time.Second,
		DialContext: (&net.Dialer{
			Timeout:   12 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}
	if proxyURL != nil {
		tr.Proxy = http.ProxyURL(proxyURL)
	}
	return &http.Client{Transport: tr}, proxyLabel
}

func sanitizeBaseName(code, label, title string) string {
	code = strings.TrimSpace(code)
	label = strings.TrimSpace(label)
	if code == "" {
		code = strings.TrimSpace(title)
	}
	if code == "" {
		code = fmt.Sprintf("video_%d", time.Now().Unix())
	}
	base := code
	if label != "" {
		cleanLabel := regexp.MustCompile(`[^\w]+`).ReplaceAllString(label, "")
		if cleanLabel != "" && !strings.Contains(strings.ToLower(base), strings.ToLower(cleanLabel)) {
			base = base + "-" + cleanLabel
		}
	}
	base = invalidName.ReplaceAllString(base, "_")
	base = strings.Trim(base, " ._-")
	if len(base) > 90 {
		base = base[:90]
	}
	if base == "" {
		base = fmt.Sprintf("video_%d", time.Now().Unix())
	}
	return base
}

func uniqueOutputPath(dir, baseName, ext string) string {
	cand := filepath.Join(dir, baseName+ext)
	if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
		return cand
	}
	for i := 2; i < 1000; i++ {
		cand = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", baseName, i, ext))
		if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
			return cand
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s_%d%s", baseName, time.Now().Unix(), ext))
}

func (dm *DownloadManager) CreateTask(req CreateTaskRequest) (*DownloadTask, error) {
	rawURL := strings.TrimSpace(req.URL)
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("无效的视频下载链接")
	}
	dm.mu.Lock()
	cfg := dm.config
	subMode := req.SubMode
	if subMode == "" {
		subMode = cfg.DefaultSubMode
	}
	switch subMode {
	case "mkv", "mp4_soft", "mp4_burn", "ts_srt":
	default:
		subMode = "mkv"
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != "mp4" {
		if strings.HasSuffix(strings.ToLower(u.Path), ".mp4") {
			kind = "mp4"
		} else {
			kind = "hls"
		}
	}
	now := time.Now().UnixMilli()
	id := fmt.Sprintf("t%d", now)
	for _, exists := dm.tasks[id]; exists; _, exists = dm.tasks[id] {
		now++
		id = fmt.Sprintf("t%d", now)
	}
	tmpDir := filepath.Join(cfg.DownloadDir, ".missav_tmp", id)
	srtTrim := strings.TrimSpace(req.SRTContent)
	task := &DownloadTask{
		ID:          id,
		URL:         rawURL,
		Kind:        kind,
		Code:        strings.TrimSpace(req.Code),
		Label:       strings.TrimSpace(req.Label),
		Title:       strings.TrimSpace(req.Title),
		Referer:     strings.TrimSpace(req.Referer),
		SubMode:     subMode,
		HasSubtitle: srtTrim != "",
		Status:      "queued",
		StatusText:  "排队等待中…",
		Host:        strings.ToLower(u.Hostname()),
		Concurrency: cfg.Concurrency,
		CreatedAt:   now,
		UpdatedAt:   now,
		srtContent:  srtTrim,
		tmpDir:      tmpDir,
	}
	if srtTrim != "" {
		_ = os.MkdirAll(tmpDir, 0o755)
		_ = os.WriteFile(filepath.Join(tmpDir, "sub.srt"), append([]byte{0xEF, 0xBB, 0xBF}, []byte(srtTrim)...), 0o644)
	}
	dm.tasks[id] = task
	dm.order = append(dm.order, id)
	dm.saveTasksLocked()
	dm.scheduleLocked()
	copyTask := *task
	dm.mu.Unlock()
	return &copyTask, nil
}

func (dm *DownloadManager) scheduleLocked() {
	for dm.activeCount < dm.config.MaxActiveTasks {
		var next *DownloadTask
		for _, id := range dm.order {
			t := dm.tasks[id]
			if t != nil && t.Status == "queued" {
				next = t
				break
			}
		}
		if next == nil {
			break
		}
		ctx, cancel := context.WithCancel(context.Background())
		next.cancel = cancel
		next.Status = "downloading"
		next.Error = ""
		next.StatusText = "正在解析分片并建立多线程连接…"
		next.UpdatedAt = time.Now().UnixMilli()
		dm.activeCount++
		go dm.runTask(ctx, next)
	}
}

func (dm *DownloadManager) PauseTask(id string) error {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	t, ok := dm.tasks[id]
	if !ok {
		return errors.New("任务不存在")
	}
	if t.Status == "downloading" || t.Status == "queued" {
		if t.cancel != nil {
			t.cancel()
			t.cancel = nil
		}
		t.Status = "paused"
		t.SpeedMBs = 0
		t.ETASeconds = 0
		t.StatusText = "已暂停（保留已下载分片，可随时继续）"
		t.UpdatedAt = time.Now().UnixMilli()
		dm.saveTasksLocked()
	}
	return nil
}

func (dm *DownloadManager) ResumeTask(id string) error {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	t, ok := dm.tasks[id]
	if !ok {
		return errors.New("任务不存在")
	}
	if t.Status == "paused" || t.Status == "failed" || t.Status == "cancelled" {
		t.Status = "queued"
		t.Error = ""
		t.StatusText = "已重新排队（断点续传）…"
		t.UpdatedAt = time.Now().UnixMilli()
		dm.saveTasksLocked()
		dm.scheduleLocked()
	}
	return nil
}

func (dm *DownloadManager) CancelOrDeleteTask(id string, removeRecord bool) error {
	dm.mu.Lock()
	t, ok := dm.tasks[id]
	if !ok {
		dm.mu.Unlock()
		return errors.New("任务不存在")
	}
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
	tmpDir := t.tmpDir
	if removeRecord {
		delete(dm.tasks, id)
		nextOrder := dm.order[:0]
		for _, oid := range dm.order {
			if oid != id {
				nextOrder = append(nextOrder, oid)
			}
		}
		dm.order = nextOrder
	} else {
		t.Status = "cancelled"
		t.SpeedMBs = 0
		t.ETASeconds = 0
		t.StatusText = "已取消"
		t.UpdatedAt = time.Now().UnixMilli()
	}
	dm.saveTasksLocked()
	dm.mu.Unlock()
	if tmpDir != "" {
		_ = os.RemoveAll(tmpDir)
	}
	return nil
}

func (dm *DownloadManager) runTask(ctx context.Context, task *DownloadTask) {
	defer func() {
		dm.mu.Lock()
		if dm.activeCount > 0 {
			dm.activeCount--
		}
		task.cancel = nil
		dm.saveTasksLocked()
		dm.scheduleLocked()
		dm.mu.Unlock()
	}()

	dm.mu.RLock()
	cfg := dm.config
	dm.mu.RUnlock()

	if err := os.MkdirAll(cfg.DownloadDir, 0o755); err != nil {
		dm.failTask(task, fmt.Errorf("无法创建下载目录: %w", err))
		return
	}
	if err := os.MkdirAll(task.tmpDir, 0o755); err != nil {
		dm.failTask(task, fmt.Errorf("无法创建临时目录: %w", err))
		return
	}

	client, proxyLabel := dm.buildHTTPClient(cfg)
	dm.mu.Lock()
	task.ProxyUsed = proxyLabel
	task.Concurrency = cfg.Concurrency
	dm.mu.Unlock()

	var err error
	if task.Kind == "mp4" {
		err = dm.runMP4Task(ctx, client, cfg, task)
	} else {
		err = dm.runHLSTask(ctx, client, cfg, task)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			dm.mu.Lock()
			if task.Status != "paused" && task.Status != "cancelled" {
				task.Status = "paused"
				task.StatusText = "已暂停"
			}
			task.SpeedMBs = 0
			task.UpdatedAt = time.Now().UnixMilli()
			dm.mu.Unlock()
			return
		}
		dm.failTask(task, err)
	}
}

func (dm *DownloadManager) failTask(task *DownloadTask, err error) {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	task.Status = "failed"
	task.Error = err.Error()
	task.SpeedMBs = 0
	task.ETASeconds = 0
	task.StatusText = "下载失败: " + err.Error()
	task.UpdatedAt = time.Now().UnixMilli()
}

func (dm *DownloadManager) httpGetBytes(ctx context.Context, client *http.Client, targetURL, referer string, timeout time.Duration) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "*/*")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func (dm *DownloadManager) fetchWithRetry(ctx context.Context, client *http.Client, targetURL, referer string) ([]byte, error) {
	timeouts := []time.Duration{12 * time.Second, 16 * time.Second, 20 * time.Second, 25 * time.Second, 30 * time.Second}
	var lastErr error
	for attempt := 0; attempt < len(timeouts); attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		data, err := dm.httpGetBytes(ctx, client, targetURL, referer, timeouts[attempt])
		if err == nil && len(data) > 0 {
			return data, nil
		}
		if err == nil {
			err = errors.New("空响应")
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 350 * time.Millisecond):
		}
	}
	return nil, lastErr
}

func (dm *DownloadManager) runHLSTask(ctx context.Context, client *http.Client, cfg AppConfig, task *DownloadTask) error {
	manifestURL := task.URL
	rawText, err := dm.fetchWithRetry(ctx, client, manifestURL, task.Referer)
	if err != nil {
		return fmt.Errorf("拉取 M3U8 清单失败: %w", err)
	}
	text := string(rawText)
	if !strings.Contains(text, "#EXTM3U") {
		return errors.New("返回的清单不是有效的 M3U8")
	}
	if strings.Contains(strings.ToUpper(text), "#EXT-X-STREAM-INF:") {
		variants := parseM3u8Master(text, manifestURL)
		if len(variants) == 0 {
			return errors.New("主清单未解析到可用清晰度流")
		}
		manifestURL = variants[0].URL
		rawText, err = dm.fetchWithRetry(ctx, client, manifestURL, task.Referer)
		if err != nil {
			return fmt.Errorf("拉取子清单失败: %w", err)
		}
		text = string(rawText)
	}

	media := parseM3u8Media(text, manifestURL)
	if len(media.Segments) == 0 {
		return errors.New("未解析到有效视频分片")
	}

	segHost := task.Host
	if media.Segments[0].Host != "" {
		segHost = media.Segments[0].Host
	}

	dm.mu.Lock()
	task.TotalSegments = len(media.Segments)
	task.SkippedAds = media.SkippedAds
	task.Host = segHost
	task.StatusText = fmt.Sprintf("%s · %d 独立线程下载中（%s）", segHost, cfg.Concurrency, task.ProxyUsed)
	dm.mu.Unlock()

	// Optional init segment (fMP4 HLS)
	initPath := filepath.Join(task.tmpDir, "init.bin")
	if media.InitSegmentURL != "" {
		if _, statErr := os.Stat(initPath); errors.Is(statErr, os.ErrNotExist) {
			initData, initErr := dm.fetchWithRetry(ctx, client, media.InitSegmentURL, task.Referer)
			if initErr != nil {
				return fmt.Errorf("下载初始化分片失败: %w", initErr)
			}
			if writeErr := writeFileAtomic(initPath, initData); writeErr != nil {
				return writeErr
			}
		}
	}

	// AES-128 key cache
	var keyMu sync.Mutex
	keyCache := make(map[string][]byte)
	getKey := func(uri string) ([]byte, error) {
		keyMu.Lock()
		if k, ok := keyCache[uri]; ok {
			keyMu.Unlock()
			return k, nil
		}
		keyMu.Unlock()
		kData, kErr := dm.fetchWithRetry(ctx, client, uri, task.Referer)
		if kErr != nil {
			return nil, kErr
		}
		keyMu.Lock()
		keyCache[uri] = kData
		keyMu.Unlock()
		return kData, nil
	}

	var doneCount atomic.Int64
	var totalBytes atomic.Int64
	var newlyDownloadedBytes atomic.Int64
	pendingIdx := make([]int, 0, len(media.Segments))

	// Check already-downloaded segments on disk for instant resume
	for i := range media.Segments {
		segFile := filepath.Join(task.tmpDir, fmt.Sprintf("seg_%06d.ts", i))
		if info, statErr := os.Stat(segFile); statErr == nil && info.Size() > 0 {
			doneCount.Add(1)
			totalBytes.Add(info.Size())
		} else {
			pendingIdx = append(pendingIdx, i)
		}
	}

	// Speed sampler goroutine
	var speedMu sync.Mutex
	samples := []speedSample{{at: time.Now(), bytes: 0}}
	tickerStop := make(chan struct{})
	go func() {
		tk := time.NewTicker(400 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-tickerStop:
				return
			case <-ctx.Done():
				return
			case now := <-tk.C:
				curNew := newlyDownloadedBytes.Load()
				curDone := int(doneCount.Load())
				curTotal := len(media.Segments)
				curBytes := totalBytes.Load()

				speedMu.Lock()
				samples = append(samples, speedSample{at: now, bytes: curNew})
				for len(samples) > 2 && now.Sub(samples[0].at) > 2500*time.Millisecond {
					samples = samples[1:]
				}
				var speedMBs float64
				if len(samples) >= 2 {
					dt := now.Sub(samples[0].at).Seconds()
					if dt < 0.25 {
						dt = 0.25
					}
					db := curNew - samples[0].bytes
					if db < 0 {
						db = 0
					}
					speedMBs = float64(db) / 1048576.0 / dt
				}
				speedMu.Unlock()

				eta := 0
				if curDone > 0 && curDone < curTotal && speedMBs > 0.05 {
					avgSegBytes := float64(curBytes) / float64(curDone)
					remBytes := avgSegBytes * float64(curTotal-curDone)
					eta = int(remBytes / (speedMBs * 1048576.0))
				}

				dm.mu.Lock()
				task.DoneSegments = curDone
				task.DownloadedBytes = curBytes
				if curTotal > 0 {
					pct := float64(curDone) / float64(curTotal) * 100.0
					if pct > 99.5 && curDone < curTotal {
						pct = 99.5
					}
					task.Percent = float64(int(pct*10)) / 10.0
				}
				task.SpeedMBs = float64(int(speedMBs*10)) / 10.0
				task.ETASeconds = eta
				task.UpdatedAt = now.UnixMilli()
				dm.mu.Unlock()
			}
		}
	}()

	jobs := make(chan int, len(pendingIdx))
	for _, idx := range pendingIdx {
		jobs <- idx
	}
	close(jobs)

	workers := cfg.Concurrency
	if workers < 1 {
		workers = 16
	}
	if workers > len(pendingIdx) && len(pendingIdx) > 0 {
		workers = len(pendingIdx)
	}

	var firstErr error
	var errOnce sync.Once
	workCtx, workCancel := context.WithCancel(ctx)
	defer workCancel()

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if workCtx.Err() != nil {
					return
				}
				seg := media.Segments[idx]
				data, dlErr := dm.fetchWithRetry(workCtx, client, seg.URL, task.Referer)
				if dlErr != nil {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("分片 #%d 下载失败: %w", idx+1, dlErr)
						workCancel()
					})
					return
				}
				if seg.Key != nil && seg.Key.Method == "AES-128" && seg.Key.URI != "" {
					keyBytes, kErr := getKey(seg.Key.URI)
					if kErr != nil {
						errOnce.Do(func() {
							firstErr = fmt.Errorf("获取解密密钥失败: %w", kErr)
							workCancel()
						})
						return
					}
					dec, decErr := decryptAES128(data, keyBytes, seg.Key.IV, seg.Seq)
					if decErr != nil {
						errOnce.Do(func() {
							firstErr = fmt.Errorf("解密分片 #%d 失败: %w", idx+1, decErr)
							workCancel()
						})
						return
					}
					data = dec
				}
				segFile := filepath.Join(task.tmpDir, fmt.Sprintf("seg_%06d.ts", idx))
				if wErr := writeFileAtomic(segFile, data); wErr != nil {
					errOnce.Do(func() {
						firstErr = wErr
						workCancel()
					})
					return
				}
				n := int64(len(data))
				doneCount.Add(1)
				totalBytes.Add(n)
				newlyDownloadedBytes.Add(n)
			}
		}()
	}
	wg.Wait()
	close(tickerStop)

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if firstErr != nil {
		return firstErr
	}

	// Merge segments sequentially on disk
	dm.mu.Lock()
	task.Status = "muxing"
	task.DoneSegments = len(media.Segments)
	task.DownloadedBytes = totalBytes.Load()
	task.Percent = 99.6
	task.SpeedMBs = 0
	task.ETASeconds = 0
	task.StatusText = "分片下载完成，正在极速合并与封装字幕…"
	task.UpdatedAt = time.Now().UnixMilli()
	dm.mu.Unlock()

	mergedPath := filepath.Join(task.tmpDir, "merged.ts")
	outFile, err := os.Create(mergedPath)
	if err != nil {
		return fmt.Errorf("创建合并文件失败: %w", err)
	}
	bufWriter := bufio.NewWriterSize(outFile, 2*1024*1024)
	if media.InitSegmentURL != "" {
		if err := appendFileToWriter(bufWriter, initPath); err != nil {
			outFile.Close()
			return err
		}
	}
	for i := range media.Segments {
		segFile := filepath.Join(task.tmpDir, fmt.Sprintf("seg_%06d.ts", i))
		if err := appendFileToWriter(bufWriter, segFile); err != nil {
			outFile.Close()
			return fmt.Errorf("合并分片 #%d 失败: %w", i+1, err)
		}
	}
	if err := bufWriter.Flush(); err != nil {
		outFile.Close()
		return err
	}
	if err := outFile.Close(); err != nil {
		return err
	}

	return dm.finalizeVideo(ctx, cfg, task, mergedPath)
}

func (dm *DownloadManager) runMP4Task(ctx context.Context, client *http.Client, cfg AppConfig, task *DownloadTask) error {
	// Probe Content-Length and Range support
	headReq, err := http.NewRequestWithContext(ctx, http.MethodHead, task.URL, nil)
	if err != nil {
		return err
	}
	headReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36")
	if task.Referer != "" {
		headReq.Header.Set("Referer", task.Referer)
	}
	var contentLen int64
	acceptRanges := false
	if resp, headErr := client.Do(headReq); headErr == nil {
		contentLen = resp.ContentLength
		acceptRanges = strings.Contains(strings.ToLower(resp.Header.Get("Accept-Ranges")), "bytes")
		resp.Body.Close()
	}

	rawPath := filepath.Join(task.tmpDir, "merged.mp4")
	if acceptRanges && contentLen > 4*1024*1024 {
		// Split into 2MB chunks across independent TCP workers
		const chunkSize int64 = 2 * 1024 * 1024
		numChunks := int((contentLen + chunkSize - 1) / chunkSize)
		dm.mu.Lock()
		task.TotalSegments = numChunks
		task.TotalBytes = contentLen
		task.StatusText = fmt.Sprintf("%s · %d 独立线程分段下载 MP4（%s）", task.Host, cfg.Concurrency, task.ProxyUsed)
		dm.mu.Unlock()

		var done atomic.Int64
		var dlBytes atomic.Int64
		jobs := make(chan int, numChunks)
		for i := 0; i < numChunks; i++ {
			jobs <- i
		}
		close(jobs)

		workCtx, workCancel := context.WithCancel(ctx)
		defer workCancel()
		var firstErr error
		var errOnce sync.Once
		var wg sync.WaitGroup
		workers := cfg.Concurrency
		if workers > 16 {
			workers = 16
		}
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					if workCtx.Err() != nil {
						return
					}
					partFile := filepath.Join(task.tmpDir, fmt.Sprintf("part_%06d.bin", idx))
					start := int64(idx) * chunkSize
					end := start + chunkSize - 1
					if end >= contentLen {
						end = contentLen - 1
					}
					expectedLen := end - start + 1
					if info, stErr := os.Stat(partFile); stErr == nil && info.Size() == expectedLen {
						done.Add(1)
						dlBytes.Add(expectedLen)
						continue
					}
					var data []byte
					var reqErr error
					for attempt := 0; attempt < 4; attempt++ {
						rCtx, rCancel := context.WithTimeout(workCtx, 25*time.Second)
						req, _ := http.NewRequestWithContext(rCtx, http.MethodGet, task.URL, nil)
						req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36")
						req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
						if task.Referer != "" {
							req.Header.Set("Referer", task.Referer)
						}
						resp, doErr := client.Do(req)
						if doErr == nil {
							data, reqErr = io.ReadAll(resp.Body)
							resp.Body.Close()
							if resp.StatusCode == 206 || resp.StatusCode == 200 {
								if int64(len(data)) == expectedLen {
									rCancel()
									reqErr = nil
									break
								}
								reqErr = fmt.Errorf("分块长度不匹配")
							} else {
								reqErr = fmt.Errorf("HTTP %d", resp.StatusCode)
							}
						} else {
							reqErr = doErr
						}
						rCancel()
						time.Sleep(400 * time.Millisecond)
					}
					if reqErr != nil {
						errOnce.Do(func() {
							firstErr = reqErr
							workCancel()
						})
						return
					}
					if wErr := writeFileAtomic(partFile, data); wErr != nil {
						errOnce.Do(func() {
							firstErr = wErr
							workCancel()
						})
						return
					}
					d := done.Add(1)
					b := dlBytes.Add(int64(len(data)))
					dm.mu.Lock()
					task.DoneSegments = int(d)
					task.DownloadedBytes = b
					task.Percent = float64(int(float64(b)/float64(contentLen)*1000)) / 10.0
					task.UpdatedAt = time.Now().UnixMilli()
					dm.mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if firstErr != nil {
			return firstErr
		}
		outF, err := os.Create(rawPath)
		if err != nil {
			return err
		}
		bw := bufio.NewWriterSize(outF, 2*1024*1024)
		for i := 0; i < numChunks; i++ {
			if err := appendFileToWriter(bw, filepath.Join(task.tmpDir, fmt.Sprintf("part_%06d.bin", i))); err != nil {
				outF.Close()
				return err
			}
		}
		bw.Flush()
		outF.Close()
	} else {
		// Single stream fallback
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, task.URL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36")
		if task.Referer != "" {
			req.Header.Set("Referer", task.Referer)
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		outF, err := os.Create(rawPath)
		if err != nil {
			return err
		}
		buf := make([]byte, 256*1024)
		var written int64
		for {
			n, rErr := resp.Body.Read(buf)
			if n > 0 {
				if _, wErr := outF.Write(buf[:n]); wErr != nil {
					outF.Close()
					return wErr
				}
				written += int64(n)
				dm.mu.Lock()
				task.DownloadedBytes = written
				if contentLen > 0 {
					task.Percent = float64(int(float64(written)/float64(contentLen)*1000)) / 10.0
				}
				dm.mu.Unlock()
			}
			if rErr == io.EOF {
				break
			}
			if rErr != nil {
				outF.Close()
				return rErr
			}
		}
		outF.Close()
	}
	return dm.finalizeVideo(ctx, cfg, task, rawPath)
}

func (dm *DownloadManager) finalizeVideo(ctx context.Context, cfg AppConfig, task *DownloadTask, mergedPath string) error {
	baseName := sanitizeBaseName(task.Code, task.Label, task.Title)
	subTmpPath := filepath.Join(task.tmpDir, "sub.srt")
	hasSRT := false
	if info, err := os.Stat(subTmpPath); err == nil && info.Size() > 0 {
		hasSRT = true
	} else if task.srtContent != "" {
		if err := os.WriteFile(subTmpPath, append([]byte{0xEF, 0xBB, 0xBF}, []byte(task.srtContent)...), 0o644); err == nil {
			hasSRT = true
		}
	}

	var finalVideoPath string
	var finalSubPath string
	subMode := task.SubMode
	if subMode == "" {
		subMode = "mkv"
	}

	// Always save standalone .srt alongside video for ts_srt or fallback, and also keep a copy for mkv/mp4_soft if requested?
	// If muxed inside mkv/mp4_soft/mp4_burn, subtitles are already welded inside the video file!
	if hasSRT && (subMode == "ts_srt" || dm.ffmpegPath == "") {
		finalSubPath = uniqueOutputPath(cfg.DownloadDir, baseName, ".srt")
		if raw, err := os.ReadFile(subTmpPath); err == nil {
			_ = os.WriteFile(finalSubPath, raw, 0o644)
		}
	}

	if dm.ffmpegPath != "" && subMode != "ts_srt" {
		switch subMode {
		case "mkv":
			finalVideoPath = uniqueOutputPath(cfg.DownloadDir, baseName, ".mkv")
			args := []string{"-y", "-hide_banner", "-loglevel", "error", "-i", mergedPath}
			if hasSRT {
				args = append(args, "-i", subTmpPath, "-map", "0:v", "-map", "0:a?", "-map", "1:0", "-c", "copy", "-c:s", "srt", "-metadata:s:s:0", "language=chi", "-metadata:s:s:0", "title=中文字幕", "-disposition:s:0", "default", finalVideoPath)
			} else {
				args = append(args, "-c", "copy", finalVideoPath)
			}
			if err := runFFmpeg(ctx, dm.ffmpegPath, task.tmpDir, args); err != nil {
				// Graceful fallback to raw .ts + .srt
				finalVideoPath = ""
			}
		case "mp4_soft":
			finalVideoPath = uniqueOutputPath(cfg.DownloadDir, baseName, ".mp4")
			args := []string{"-y", "-hide_banner", "-loglevel", "error", "-i", mergedPath}
			if hasSRT {
				args = append(args, "-i", subTmpPath, "-map", "0:v", "-map", "0:a?", "-map", "1:0", "-c", "copy", "-c:s", "mov_text", "-metadata:s:s:0", "language=chi", "-metadata:s:s:0", "title=中文字幕", "-disposition:s:0", "default", "-movflags", "+faststart", finalVideoPath)
			} else {
				args = append(args, "-c", "copy", "-movflags", "+faststart", finalVideoPath)
			}
			if err := runFFmpeg(ctx, dm.ffmpegPath, task.tmpDir, args); err != nil {
				finalVideoPath = ""
			}
		case "mp4_burn":
			if hasSRT {
				dm.mu.Lock()
				task.StatusText = "正在硬烧焊死中文字幕进视频画面（可能需要几分钟）…"
				dm.mu.Unlock()
				finalVideoPath = uniqueOutputPath(cfg.DownloadDir, baseName+"_硬字幕", ".mp4")
				args := []string{
					"-y", "-hide_banner", "-loglevel", "error",
					"-i", filepath.Base(mergedPath),
					"-vf", "subtitles='sub.srt':force_style='FontName=Microsoft YaHei,FontSize=22,Outline=1.5'",
					"-c:v", "libx264", "-preset", "veryfast", "-crf", "20",
					"-c:a", "copy", "-movflags", "+faststart",
					finalVideoPath,
				}
				if err := runFFmpeg(ctx, dm.ffmpegPath, task.tmpDir, args); err != nil {
					finalVideoPath = ""
				}
			} else {
				finalVideoPath = uniqueOutputPath(cfg.DownloadDir, baseName, ".mp4")
				args := []string{"-y", "-hide_banner", "-loglevel", "error", "-i", mergedPath, "-c", "copy", "-movflags", "+faststart", finalVideoPath}
				if err := runFFmpeg(ctx, dm.ffmpegPath, task.tmpDir, args); err != nil {
					finalVideoPath = ""
				}
			}
		}
	}

	// Fallback if ffmpeg unavailable or mux failed
	if finalVideoPath == "" {
		ext := ".ts"
		if task.Kind == "mp4" {
			ext = ".mp4"
		}
		finalVideoPath = uniqueOutputPath(cfg.DownloadDir, baseName, ext)
		if err := moveOrCopyFile(mergedPath, finalVideoPath); err != nil {
			return fmt.Errorf("保存最终视频文件失败: %w", err)
		}
		if hasSRT && finalSubPath == "" {
			finalSubPath = strings.TrimSuffix(finalVideoPath, ext) + ".srt"
			if raw, err := os.ReadFile(subTmpPath); err == nil {
				_ = os.WriteFile(finalSubPath, raw, 0o644)
			}
		}
	}

	var finalSize int64
	if info, err := os.Stat(finalVideoPath); err == nil {
		finalSize = info.Size()
	}

	_ = os.RemoveAll(task.tmpDir)

	modeNote := ""
	switch {
	case strings.HasSuffix(finalVideoPath, "_硬字幕.mp4"):
		modeNote = "（已硬烧焊死中文字幕）"
	case strings.HasSuffix(finalVideoPath, ".mkv") && hasSRT:
		modeNote = "（已无损内封中文字幕）"
	case strings.HasSuffix(finalVideoPath, ".mp4") && hasSRT:
		modeNote = "（已内封 MP4 软字幕）"
	case finalSubPath != "":
		modeNote = "（已附带同名 .srt 字幕）"
	}

	dm.mu.Lock()
	task.Status = "completed"
	task.Percent = 100
	task.SpeedMBs = 0
	task.ETASeconds = 0
	if finalSize > 0 {
		task.DownloadedBytes = finalSize
		task.TotalBytes = finalSize
	}
	task.OutputPath = finalVideoPath
	task.SubtitlePath = finalSubPath
	task.StatusText = fmt.Sprintf("完成 · %.1f MB %s", float64(task.DownloadedBytes)/1048576.0, modeNote)
	task.UpdatedAt = time.Now().UnixMilli()
	dm.mu.Unlock()
	return nil
}

func runFFmpeg(ctx context.Context, ffmpegPath, workDir string, args []string) error {
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	cmd.Dir = workDir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func writeFileAtomic(dst string, data []byte) error {
	tmp := dst + ".part"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func appendFileToWriter(w io.Writer, srcPath string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

func moveOrCopyFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func isAdMediaURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return true
	}
	if adHostRegex.MatchString(u.Hostname()) {
		return true
	}
	if adPathRegex.MatchString(u.Path + "?" + u.RawQuery) {
		return true
	}
	return false
}

func extractRootDomain(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return host
	}
	return strings.Join(parts[len(parts)-2:], ".")
}

func parseM3u8Attributes(s string) map[string]string {
	attrs := make(map[string]string)
	for _, m := range attrRegex.FindAllStringSubmatch(s, -1) {
		k := strings.ToUpper(m[1])
		if m[3] != "" {
			attrs[k] = m[3]
		} else {
			attrs[k] = strings.Trim(m[2], `"`)
		}
	}
	return attrs
}

func resolveURL(ref, base string) (string, error) {
	bu, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	ru, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return "", err
	}
	return bu.ResolveReference(ru).String(), nil
}

func parseM3u8Master(text, baseURL string) []m3u8Variant {
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		if t := strings.TrimSpace(l); t != "" {
			lines = append(lines, t)
		}
	}
	seen := make(map[string]bool)
	var out []m3u8Variant
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "#EXT-X-STREAM-INF:") {
			continue
		}
		attrs := parseM3u8Attributes(lines[i][18:])
		uriLine := ""
		for j := i + 1; j < len(lines); j++ {
			if !strings.HasPrefix(lines[j], "#") {
				uriLine = lines[j]
				i = j
				break
			}
		}
		if uriLine == "" {
			continue
		}
		absURL, err := resolveURL(uriLine, baseURL)
		if err != nil || isAdMediaURL(absURL) || seen[absURL] {
			continue
		}
		seen[absURL] = true
		w, h := 0, 0
		if rm := resRegex.FindStringSubmatch(attrs["RESOLUTION"]); len(rm) == 3 {
			w, _ = strconv.Atoi(rm[1])
			h, _ = strconv.Atoi(rm[2])
		}
		bw, _ := strconv.Atoi(attrs["BANDWIDTH"])
		if bw == 0 {
			bw, _ = strconv.Atoi(attrs["AVERAGE-BANDWIDTH"])
		}
		out = append(out, m3u8Variant{URL: absURL, Width: w, Height: h, Bandwidth: bw})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Height != out[j].Height {
			return out[i].Height > out[j].Height
		}
		return out[i].Bandwidth > out[j].Bandwidth
	})
	return out
}

func parseM3u8Media(text, baseURL string) m3u8Media {
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var mediaSeq uint64
	var curKey *m3u8Key
	initURL := ""
	pendingDur := 0.0
	discGroup := 0
	var rawSegs []m3u8Segment

	for _, raw := range rawLines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"):
			mediaSeq, _ = strconv.ParseUint(strings.TrimSpace(line[22:]), 10, 64)
		case strings.HasPrefix(line, "#EXT-X-DISCONTINUITY"):
			discGroup++
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			attrs := parseM3u8Attributes(line[11:])
			if attrs["URI"] != "" && initURL == "" {
				if resolved, err := resolveURL(attrs["URI"], baseURL); err == nil {
					initURL = resolved
				}
			}
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			attrs := parseM3u8Attributes(line[11:])
			method := strings.ToUpper(attrs["METHOD"])
			if method == "NONE" || method == "" {
				curKey = nil
			} else if method == "AES-128" && attrs["URI"] != "" {
				if resolved, err := resolveURL(attrs["URI"], baseURL); err == nil {
					curKey = &m3u8Key{Method: method, URI: resolved, IV: attrs["IV"]}
				}
			}
		case strings.HasPrefix(line, "#EXTINF:"):
			part := strings.SplitN(line[8:], ",", 2)[0]
			pendingDur, _ = strconv.ParseFloat(strings.TrimSpace(part), 64)
		case !strings.HasPrefix(line, "#"):
			absURL, err := resolveURL(line, baseURL)
			if err != nil {
				pendingDur = 0
				continue
			}
			u, _ := url.Parse(absURL)
			host := ""
			if u != nil {
				host = strings.ToLower(u.Hostname())
			}
			var keyCopy *m3u8Key
			if curKey != nil {
				k := *curKey
				keyCopy = &k
			}
			rawSegs = append(rawSegs, m3u8Segment{
				URL:       absURL,
				Host:      host,
				Root:      extractRootDomain(host),
				Duration:  pendingDur,
				Seq:       mediaSeq + uint64(len(rawSegs)),
				DiscGroup: discGroup,
				Key:       keyCopy,
			})
			pendingDur = 0
		}
	}

	rootCounts := make(map[string]int)
	groupDurs := make(map[int]float64)
	for _, s := range rawSegs {
		rootCounts[s.Root]++
		groupDurs[s.DiscGroup] += s.Duration
	}
	mainRoot := ""
	mainCount := 0
	for r, c := range rootCounts {
		if c > mainCount {
			mainRoot = r
			mainCount = c
		}
	}

	var kept []m3u8Segment
	skipped := 0
	totalDur := 0.0
	for _, s := range rawSegs {
		if isAdMediaURL(s.URL) {
			skipped++
			continue
		}
		if discGroup > 0 && mainRoot != "" && s.Root != mainRoot && groupDurs[s.DiscGroup] <= 45.0 {
			skipped++
			continue
		}
		kept = append(kept, s)
		totalDur += s.Duration
	}
	return m3u8Media{
		Segments:       kept,
		TotalDuration:  totalDur,
		InitSegmentURL: initURL,
		SkippedAds:     skipped,
	}
}

func decryptAES128(cipherData, key []byte, ivHex string, seq uint64) ([]byte, error) {
	if len(cipherData) == 0 || len(cipherData)%aes.BlockSize != 0 {
		return nil, errors.New("AES 密文长度非法")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, aes.BlockSize)
	cleanHex := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ivHex)), "0x")
	if cleanHex != "" {
		if len(cleanHex) < 32 {
			cleanHex = strings.Repeat("0", 32-len(cleanHex)) + cleanHex
		} else if len(cleanHex) > 32 {
			cleanHex = cleanHex[len(cleanHex)-32:]
		}
		if decoded, err := hex.DecodeString(cleanHex); err == nil && len(decoded) == 16 {
			copy(iv, decoded)
		}
	} else {
		binary.BigEndian.PutUint64(iv[8:], seq)
	}
	out := make([]byte, len(cipherData))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, cipherData)
	// Safe PKCS7 unpadding
	padLen := int(out[len(out)-1])
	if padLen > 0 && padLen <= aes.BlockSize && padLen <= len(out) {
		validPad := true
		for i := len(out) - padLen; i < len(out); i++ {
			if int(out[i]) != padLen {
				validPad = false
				break
			}
		}
		if validPad {
			out = out[:len(out)-padLen]
		}
	}
	return out, nil
}
