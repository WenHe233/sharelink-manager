// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

const (
	backupFormatVersion = 1
	maxBackupJSONBytes  = 10 * 1024 * 1024
)

type backupSource struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	URL      string   `json:"url"`
	Provider string   `json:"provider"`
	AutoScan bool     `json:"autoScan"`
	Tags     []string `json:"tags"`
	Notes    string   `json:"notes"`
	Pinned   bool     `json:"pinned"`
}

type backupWatch struct {
	Name            string   `json:"name"`
	SourceID        string   `json:"sourceId"`
	NodeID          string   `json:"nodeId"`
	Path            string   `json:"path"`
	DownloadDir     string   `json:"downloadDir"`
	IntervalMinutes int      `json:"intervalMinutes"`
	Enabled         bool     `json:"enabled"`
	IncludeExisting bool     `json:"includeExisting"`
	Pattern         string   `json:"pattern"`
	ExcludePattern  string   `json:"excludePattern"`
	UseRegex        bool     `json:"useRegex"`
	MatchTarget     string   `json:"matchTarget"`
	PathTemplate    string   `json:"pathTemplate"`
	MinSize         int64    `json:"minSize"`
	MaxSize         int64    `json:"maxSize"`
	Categories      []string `json:"categories"`
}

type backupSettings struct {
	AutoRetry             bool   `json:"autoRetry"`
	RetryLimit            int    `json:"retryLimit"`
	DownloadLimitKiBps    int64  `json:"downloadLimitKiBps"`
	CloseBehavior         string `json:"closeBehavior"`
	ResumeOnStartup       bool   `json:"resumeOnStartup"`
	DownloadDir           string `json:"downloadDir"`
	PathTemplate          string `json:"pathTemplate"`
	ScanHours             int    `json:"scanHours"`
	Concurrent            int    `json:"concurrent"`
	ScanOnStartup         bool   `json:"scanOnStartup"`
	ProxyURL              string `json:"proxyUrl"` // only exported when credential-free
	Theme                 string `json:"theme"`
	Density               string `json:"density"`
	SkipSingleFileConfirm bool   `json:"skipSingleFileConfirm"`
	NotifyOnComplete      bool   `json:"notifyOnComplete"`
	NotifyOnWatch         bool   `json:"notifyOnWatch"`
	NotifyOnError         bool   `json:"notifyOnError"`
}

type backupPayload struct {
	Version    int             `json:"version"`
	ExportedAt int64           `json:"exportedAt"`
	Sources    []backupSource  `json:"sources"`
	Watches    []backupWatch   `json:"watches"`
	Settings   *backupSettings `json:"settings,omitempty"`
}

// ExportBackupJSON serializes sources (with tags/notes/pinned), watches, and
// non-sensitive settings to JSON. Passwords, proxy credentials, and API keys are NEVER exported.
func (s *Service) ExportBackupJSON() (string, error) {
	sources, err := s.store.Sources()
	if err != nil {
		return "", err
	}
	watches, err := s.store.Watches()
	if err != nil {
		return "", err
	}
	rawSettings, err := s.store.RawSettings()
	if err != nil {
		return "", err
	}

	bSources := make([]backupSource, 0, len(sources))
	for _, src := range sources {
		tags := src.Tags
		if tags == nil {
			tags = []string{}
		}
		bSources = append(bSources, backupSource{
			ID:       src.ID,
			Name:     src.Name,
			URL:      src.URL,
			Provider: src.Provider,
			AutoScan: src.AutoScan,
			Tags:     tags,
			Notes:    src.Notes,
			Pinned:   src.Pinned,
		})
	}
	bWatches := make([]backupWatch, 0, len(watches))
	for _, w := range watches {
		cats := w.Categories
		if cats == nil {
			cats = []string{}
		}
		bWatches = append(bWatches, backupWatch{
			Name:            w.Name,
			SourceID:        w.SourceID,
			NodeID:          w.NodeID,
			Path:            w.Path,
			DownloadDir:     w.DownloadDir,
			IntervalMinutes: w.IntervalMinutes,
			Enabled:         w.Enabled,
			IncludeExisting: w.IncludeExisting,
			Pattern:         w.Pattern,
			ExcludePattern:  w.ExcludePattern,
			UseRegex:        w.UseRegex,
			MatchTarget:     w.MatchTarget,
			PathTemplate:    w.PathTemplate,
			MinSize:         w.MinSize,
			MaxSize:         w.MaxSize,
			Categories:      cats,
		})
	}

	safeProxy := rawSettings.ProxyURL
	if hasProxyCredentials(safeProxy) {
		safeProxy = ""
	}
	bSettings := &backupSettings{
		AutoRetry:             rawSettings.AutoRetry,
		RetryLimit:            rawSettings.RetryLimit,
		DownloadLimitKiBps:    rawSettings.DownloadLimitKiBps,
		CloseBehavior:         rawSettings.CloseBehavior,
		ResumeOnStartup:       rawSettings.ResumeOnStartup,
		DownloadDir:           rawSettings.DownloadDir,
		PathTemplate:          rawSettings.PathTemplate,
		ScanHours:             rawSettings.ScanHours,
		Concurrent:            rawSettings.Concurrent,
		ScanOnStartup:         rawSettings.ScanOnStartup,
		ProxyURL:              safeProxy,
		Theme:                 rawSettings.Theme,
		Density:               rawSettings.Density,
		SkipSingleFileConfirm: rawSettings.SkipSingleFileConfirm,
		NotifyOnComplete:      rawSettings.NotifyOnComplete,
		NotifyOnWatch:         rawSettings.NotifyOnWatch,
		NotifyOnError:         rawSettings.NotifyOnError,
	}

	payload := backupPayload{
		Version:    backupFormatVersion,
		ExportedAt: s.currentTime().Unix(),
		Sources:    bSources,
		Watches:    bWatches,
		Settings:   bSettings,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data) + "\n", nil
}

// ImportBackupJSON restores sources (with metadata), watches, and non-sensitive settings
// from a JSON backup exported by ExportBackupJSON.
func (s *Service) ImportBackupJSON(raw string) (BackupImportResult, error) {
	result := BackupImportResult{Warnings: []string{}}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return result, errors.New("备份内容为空")
	}
	if len(trimmed) > maxBackupJSONBytes {
		return result, errors.New("备份文件不能超过 10 MiB")
	}

	var payload backupPayload
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return result, fmt.Errorf("备份 JSON 格式无效：%w", err)
	}
	if payload.Version <= 0 || payload.Version > backupFormatVersion {
		return result, fmt.Errorf("不支持的备份格式版本（v%d）", payload.Version)
	}

	now := s.currentTime().Unix()
	sourceIDMap := map[string]string{} // backup source ID -> active DB source ID
	addedSourceIDs := []string{}

	s.mu.Lock()
	for idx, src := range payload.Sources {
		parsed, err := parseSourceLinkFor(src.Provider, src.URL)
		if err != nil {
			parsed, err = parseSourceLink(src.URL)
		}
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("来源 #%d（%s）链接无效，已跳过：%s", idx+1, src.Name, err))
			result.SourcesSkipped++
			continue
		}
		canonicalKey := strings.TrimSpace(parsed.CanonicalKey)
		if canonicalKey == "" {
			canonicalKey = cloud.DefaultRegistry.CanonicalKey(parsed.Provider, parsed.URL)
		}

		var existingID string
		var dbErr error
		if canonicalKey != "" {
			dbErr = s.store.DB.QueryRow("SELECT id FROM sources WHERE id=? OR canonical_key=? LIMIT 1", parsed.ID, canonicalKey).Scan(&existingID)
		} else {
			dbErr = s.store.DB.QueryRow("SELECT id FROM sources WHERE id=? LIMIT 1", parsed.ID).Scan(&existingID)
		}
		if dbErr == nil {
			sourceIDMap[src.ID] = existingID
			result.SourcesSkipped++
			continue
		}

		name := strings.TrimSpace(src.Name)
		if name == "" {
			name = "分享 " + parsed.ID
		}
		if runes := []rune(name); len(runes) > 120 {
			name = string(runes[:120])
		}
		tags := src.Tags
		if tags == nil {
			tags = []string{}
		}
		tagsJSON, _ := json.Marshal(tags)
		notes := strings.TrimSpace(src.Notes)
		if runes := []rune(notes); len(runes) > 4000 {
			notes = string(runes[:4000])
		}

		_, err = s.store.DB.Exec(
			"INSERT INTO sources(id,name,url,added,provider,canonical_key,auto_scan,tags,notes,pinned) VALUES(?,?,?,?,?,?,?,?,?,?)",
			parsed.ID, name, parsed.URL, now, parsed.Provider, canonicalKey, src.AutoScan, string(tagsJSON), notes, src.Pinned,
		)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("导入来源 %s 失败：%s", name, err))
			result.SourcesSkipped++
			continue
		}
		sourceIDMap[src.ID] = parsed.ID
		addedSourceIDs = append(addedSourceIDs, parsed.ID)
		result.SourcesAdded++
	}

	// Import watches for sources that exist in DB.
	currentSettings, _ := s.store.RawSettings()
	for idx, bw := range payload.Watches {
		targetSourceID := bw.SourceID
		if mapped, ok := sourceIDMap[bw.SourceID]; ok {
			targetSourceID = mapped
		}
		var existsCount int
		if err := s.store.DB.QueryRow("SELECT count(*) FROM sources WHERE id=?", targetSourceID).Scan(&existsCount); err != nil || existsCount == 0 {
			result.Warnings = append(result.Warnings, fmt.Sprintf("监控 #%d 关联的来源不存在，已跳过", idx+1))
			result.WatchesSkipped++
			continue
		}
		interval := bw.IntervalMinutes
		if interval < 1 || interval > 10080 {
			interval = 30
		}
		matchTarget := bw.MatchTarget
		if matchTarget != "name" && matchTarget != "path" {
			matchTarget = "name"
		}
		pathTemplate := strings.TrimSpace(bw.PathTemplate)
		if pathTemplate != "" {
			pathTemplate = normalizePathTemplate(pathTemplate)
			if validatePathTemplate(pathTemplate) != nil {
				pathTemplate = ""
			}
		}
		dlDir := strings.TrimSpace(bw.DownloadDir)
		if dlDir == "" || !filepath.IsAbs(dlDir) {
			dlDir = currentSettings.DownloadDir
		} else {
			dlDir = filepath.Clean(dlDir)
		}
		cleanCats, catErr := normalizeWatchCategories(bw.Categories)
		if catErr != nil {
			cleanCats = []string{}
		}
		candidate := Watch{
			Name:            strings.TrimSpace(bw.Name),
			SourceID:        targetSourceID,
			NodeID:          bw.NodeID,
			Path:            bw.Path,
			DownloadDir:     dlDir,
			IntervalMinutes: interval,
			Enabled:         bw.Enabled,
			IncludeExisting: bw.IncludeExisting,
			Pattern:         strings.TrimSpace(bw.Pattern),
			ExcludePattern:  strings.TrimSpace(bw.ExcludePattern),
			UseRegex:        bw.UseRegex,
			MatchTarget:     matchTarget,
			PathTemplate:    pathTemplate,
			MinSize:         max(0, bw.MinSize),
			MaxSize:         max(0, bw.MaxSize),
			Categories:      cleanCats,
		}
		if _, matchErr := watchMatcher(candidate); matchErr != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("监控 #%d 筛选条件无效，已跳过：%s", idx+1, matchErr))
			result.WatchesSkipped++
			continue
		}
		catJSON, _ := json.Marshal(cleanCats)
		var dupWatch int
		_ = s.store.DB.QueryRow(
			"SELECT count(*) FROM watches WHERE source_id=? AND node_id=? AND download_dir=? COLLATE NOCASE AND pattern=? AND exclude_pattern=? AND categories=?",
			candidate.SourceID, candidate.NodeID, candidate.DownloadDir, candidate.Pattern, candidate.ExcludePattern, string(catJSON),
		).Scan(&dupWatch)
		if dupWatch > 0 {
			result.WatchesSkipped++
			continue
		}
		if candidate.Path == "" {
			candidate.Path = "/"
		}
		_, err := s.store.DB.Exec(
			`INSERT INTO watches(id,source_id,node_id,path,download_dir,interval_minutes,enabled,include_existing,name,pattern,use_regex,match_target,path_template,exclude_pattern,min_size,max_size,categories) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			newID(), candidate.SourceID, candidate.NodeID, candidate.Path, candidate.DownloadDir,
			candidate.IntervalMinutes, candidate.Enabled, candidate.IncludeExisting, candidate.Name,
			candidate.Pattern, candidate.UseRegex, candidate.MatchTarget, candidate.PathTemplate,
			candidate.ExcludePattern, candidate.MinSize, candidate.MaxSize, string(catJSON),
		)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("导入监控 #%d 失败：%s", idx+1, err))
			result.WatchesSkipped++
			continue
		}
		result.WatchesAdded++
	}

	// Merge non-sensitive settings while keeping existing secrets and a valid local download directory.
	if payload.Settings != nil {
		bs := payload.Settings
		merged := currentSettings
		merged.AutoRetry = bs.AutoRetry
		if bs.RetryLimit >= 1 && bs.RetryLimit <= 20 {
			merged.RetryLimit = bs.RetryLimit
		}
		if bs.DownloadLimitKiBps >= 0 {
			merged.DownloadLimitKiBps = bs.DownloadLimitKiBps
		}
		if bs.CloseBehavior == "ask" || bs.CloseBehavior == "tray" || bs.CloseBehavior == "exit" {
			merged.CloseBehavior = bs.CloseBehavior
		}
		merged.ResumeOnStartup = bs.ResumeOnStartup
		if bs.PathTemplate != "" {
			norm := normalizePathTemplate(bs.PathTemplate)
			if validatePathTemplate(norm) == nil {
				merged.PathTemplate = norm
			}
		}
		if bs.ScanHours >= 0 && bs.ScanHours <= 168 {
			merged.ScanHours = bs.ScanHours
		}
		if bs.Concurrent >= 1 && bs.Concurrent <= 4 {
			merged.Concurrent = bs.Concurrent
		}
		merged.ScanOnStartup = bs.ScanOnStartup
		if bs.Theme == "light" || bs.Theme == "dark" || bs.Theme == "system" {
			merged.Theme = bs.Theme
		}
		if bs.Density == "compact" || bs.Density == "comfortable" {
			merged.Density = bs.Density
		}
		merged.SkipSingleFileConfirm = bs.SkipSingleFileConfirm
		merged.NotifyOnComplete = bs.NotifyOnComplete
		merged.NotifyOnWatch = bs.NotifyOnWatch
		merged.NotifyOnError = bs.NotifyOnError
		if bs.ProxyURL != "" && !hasProxyCredentials(bs.ProxyURL) && !hasProxyCredentials(merged.ProxyURL) {
			if _, pErr := cloud.ValidateProxyURL(bs.ProxyURL); pErr == nil {
				merged.ProxyURL = bs.ProxyURL
			}
		}
		if raw, _, mErr := s.store.marshalSettingsForStorage(merged); mErr == nil {
			if _, execErr := s.store.DB.Exec("INSERT INTO settings(id,value) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET value=excluded.value", raw); execErr == nil {
				result.SettingsApplied = true
				if s.limiter != nil {
					s.limiter.Update(merged.DownloadLimitKiBps * 1024)
				}
			}
		}
	}
	s.mu.Unlock()

	if result.SourcesAdded > 0 {
		s.emit("sources:changed", nil)
	}
	if result.WatchesAdded > 0 {
		s.emit("watches:changed", nil)
	}
	for _, id := range addedSourceIDs {
		_ = s.Scan(id)
	}
	return result, nil
}

// BackupDatabase creates a consistent online snapshot of library.db at destPath
// using SQLite's VACUUM INTO into a sibling temp file followed by atomic rename.
func (s *Service) BackupDatabase(destPath string) error {
	destPath = strings.TrimSpace(destPath)
	if destPath == "" || strings.ContainsAny(destPath, "\r\n\x00") || !filepath.IsAbs(destPath) {
		return errors.New("请选择有效的完整备份文件路径")
	}
	destPath = filepath.Clean(destPath)
	liveDB := filepath.Clean(filepath.Join(s.store.Dir, "library.db"))
	if strings.EqualFold(destPath, liveDB) || strings.EqualFold(destPath, liveDB+"-wal") || strings.EqualFold(destPath, liveDB+"-shm") {
		return errors.New("备份路径不能覆盖当前正在使用的数据库文件")
	}
	parentDir := filepath.Dir(destPath)
	if err := os.MkdirAll(parentDir, 0700); err != nil {
		return fmt.Errorf("无法创建备份目录：%w", err)
	}

	tmpPath := filepath.Join(parentDir, ".sharelink-backup-"+newID()+".db")
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := s.store.DB.Exec("VACUUM INTO ?", tmpPath); err != nil {
		return fmt.Errorf("数据库备份失败：%w", err)
	}
	// On Windows os.Rename fails if destPath already exists, so remove pre-existing target after VACUUM INTO succeeds.
	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("保存数据库备份文件失败：%w", err)
	}
	return nil
}

// TestProxy tests network connectivity and latency through proxyURL (empty tests direct/env).
func (s *Service) TestProxy(proxyURL string) (ProxyTestResult, error) {
	effective := strings.TrimSpace(proxyURL)
	if existing, err := s.store.RawSettings(); err == nil && hasProxyCredentials(existing.ProxyURL) {
		if effective == MaskProxyURL(existing.ProxyURL) {
			effective = existing.ProxyURL
		}
	}
	parsed, err := cloud.ValidateProxyURL(effective)
	if err != nil {
		return ProxyTestResult{OK: false, Message: err.Error()}, err
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 8 * time.Second
	if parsed != nil {
		transport.Proxy = http.ProxyURL(parsed)
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   10 * time.Second,
	}

	endpoints := []string{"https://www.gstatic.com/generate_204", "https://cp.cloudflare.com/generate_204"}
	if s.proxyTestURL != "" {
		endpoints = []string{s.proxyTestURL}
	}

	var lastErr error
	for _, ep := range endpoints {
		ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if reqErr != nil {
			cancel()
			return ProxyTestResult{OK: false, Message: reqErr.Error()}, reqErr
		}
		start := time.Now()
		resp, doErr := client.Do(req)
		elapsed := time.Since(start).Milliseconds()
		cancel()
		if doErr != nil {
			lastErr = doErr
			continue
		}
		status := resp.StatusCode
		resp.Body.Close()
		if status >= 200 && status < 400 {
			return ProxyTestResult{
				OK:        true,
				LatencyMs: elapsed,
				Status:    status,
				Message:   fmt.Sprintf("连接成功（HTTP %d，延迟 %d ms）", status, elapsed),
			}, nil
		}
		return ProxyTestResult{
			OK:        false,
			LatencyMs: elapsed,
			Status:    status,
			Message:   fmt.Sprintf("代理返回异常状态码：HTTP %d", status),
		}, nil
	}
	msg := "代理连接失败"
	if lastErr != nil {
		msg = fmt.Sprintf("代理连接失败：%v", lastErr)
	}
	return ProxyTestResult{OK: false, Message: msg}, nil
}
