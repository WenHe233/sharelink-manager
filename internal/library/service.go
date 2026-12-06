package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/mega"
)

type transfer struct {
	lastSample  time.Time
	lastDBFlush time.Time
	cancel      context.CancelFunc
	doneCh      chan struct{}
	next        string
	pauseReason string
	sourceID    string
	status      string
	done        int64
	size        int64
	speed       int64
	verifyDone  int64
	verifyTotal int64
}

type scanRun struct {
	cancel         context.CancelFunc
	canceledByUser atomic.Bool
}

type Service struct {
	limiter       *cloud.BandwidthLimiter
	clock         func() time.Time
	closeOnce     sync.Once
	store         *Store
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	wg            sync.WaitGroup
	running       map[string]*transfer
	scans         map[string]*scanRun
	watchScans    map[string]*scanRun
	scanSlots     chan struct{}
	wakeup        chan struct{}
	clientMu      sync.Mutex
	clientCache   map[clientCacheKey]cloud.Provider
	eventMu       sync.RWMutex
	onEvent       func(event string, payload any)
	onNotify      func(NotificationEvent)
	diskFreeSpace func(dir string) (uint64, error)
	proxyTestURL  string
	newProvider   func(cloud.ClientConfig) (cloud.Provider, error)
	newClient     func(string) (*mega.Client, error)
	newOneDrive   func(cloud.Link, string, string) (cloud.Provider, error)
}

func NewService(dir string) (*Service, error) {
	return newService(dir, nil)
}

func newService(dir string, factory func(string) (*mega.Client, error)) (*Service, error) {
	store, err := OpenStore(dir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		store:       store,
		ctx:         ctx,
		cancel:      cancel,
		running:     map[string]*transfer{},
		scans:       map[string]*scanRun{},
		watchScans:  map[string]*scanRun{},
		scanSlots:   make(chan struct{}, 2),
		wakeup:      make(chan struct{}, 1),
		clientCache: map[clientCacheKey]cloud.Provider{},
		newClient:   factory,
	}
	settings, err := store.RawSettings()
	if err != nil {
		cancel()
		store.Close()
		return nil, err
	}
	s.limiter = cloud.NewBandwidthLimiter(settings.DownloadLimitKiBps * 1024)
	s.wg.Add(1)
	go s.loop()
	return s, nil
}

func (s *Service) SetEventHandler(fn func(event string, payload any)) {
	s.eventMu.Lock()
	s.onEvent = fn
	s.eventMu.Unlock()
}

func (s *Service) SetNotificationHandler(fn func(NotificationEvent)) {
	s.eventMu.Lock()
	s.onNotify = fn
	s.eventMu.Unlock()
}

func (s *Service) SetDiskSpaceChecker(fn func(dir string) (uint64, error)) {
	s.mu.Lock()
	s.diskFreeSpace = fn
	s.mu.Unlock()
}

func (s *Service) emit(event string, payload any) {
	s.eventMu.RLock()
	fn := s.onEvent
	s.eventMu.RUnlock()
	if fn != nil {
		fn(event, payload)
	}
}

func (s *Service) notify(ev NotificationEvent) {
	if s.store != nil {
		settings, err := s.store.RawSettings()
		if err == nil {
			switch ev.Kind {
			case "complete":
				if !settings.NotifyOnComplete {
					return
				}
			case "watch":
				if !settings.NotifyOnWatch {
					return
				}
			case "error":
				if !settings.NotifyOnError {
					return
				}
			}
		}
	}
	s.eventMu.RLock()
	fn := s.onNotify
	s.eventMu.RUnlock()
	if fn != nil {
		fn(ev)
	}
}

func (s *Service) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.cancel()
		_, _ = s.store.DB.Exec("UPDATE downloads SET status='paused',pause_reason='shutdown' WHERE status IN ('queued','retry_wait')")
		s.mu.Unlock()
		s.wg.Wait()
		s.invalidateClientCache("")
		_ = s.store.Close()
	})
}

func (s *Service) wake() {
	select {
	case s.wakeup <- struct{}{}:
	default:
	}
}

func (s *Service) buildDownloadProgressPayload() DownloadProgressPayload {
	s.mu.Lock()
	defer s.mu.Unlock()
	payload := DownloadProgressPayload{
		Items: make([]DownloadProgressItem, 0, len(s.running)),
	}
	now := time.Now()
	for id, run := range s.running {
		speed := int64(0)
		if now.Sub(run.lastSample) < 2*time.Second && run.status == "downloading" {
			speed = run.speed
		}
		payload.Items = append(payload.Items, DownloadProgressItem{
			ID:          id,
			Status:      run.status,
			Done:        run.done,
			Size:        run.size,
			Speed:       speed,
			VerifyDone:  run.verifyDone,
			VerifyTotal: run.verifyTotal,
		})
		payload.TotalSpeed += speed
	}
	payload.Active = len(payload.Items)
	return payload
}

func (s *Service) loop() {
	defer s.wg.Done()
	settings, err := s.store.RawSettings()
	s.scanDueWithSources(err == nil && settings.ScanOnStartup)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	progressTicker := time.NewTicker(500 * time.Millisecond)
	defer progressTicker.Stop()
	retryTimer := time.NewTimer(time.Hour)
	retryTimer.Stop()
	defer retryTimer.Stop()
	hadActive := false
	for {
		s.pump()
		retryTimer.Stop()
		var retryWake <-chan time.Time
		if delay, ok := s.nextRetryDelay(); ok {
			retryTimer.Reset(delay)
			retryWake = retryTimer.C
		}
		select {
		case <-s.ctx.Done():
			return
		case <-s.wakeup:
		case <-retryWake:
		case <-progressTicker.C:
			payload := s.buildDownloadProgressPayload()
			if payload.Active > 0 || hadActive {
				hadActive = payload.Active > 0
				s.emit("downloads:progress", payload)
			}
		case <-ticker.C:
			s.scanDue()
		}
	}
}

func (s *Service) scanDue() {
	s.scanDueWithSources(true)
}

func isPermanentSourceFailure(kind string) bool {
	return kind == "missing" || kind == "auth"
}

func sourceRetryBackoff(failures int) time.Duration {
	if failures <= 0 {
		return 5 * time.Minute
	}
	shift := min(failures-1, 6)
	return min(6*time.Hour, 5*time.Minute*time.Duration(1<<shift))
}

func (s *Service) scanDueWithSources(includeSources bool) {
	settings, err := s.store.RawSettings()
	if err != nil {
		return
	}
	sources, err := s.store.Sources()
	if err != nil {
		return
	}
	now := s.currentTime().Unix()
	sourceByID := make(map[string]Source, len(sources))
	for _, source := range sources {
		sourceByID[source.ID] = source
		if !includeSources || settings.ScanHours <= 0 || !source.AutoScan {
			continue
		}
		if isPermanentSourceFailure(source.FailureKind) || source.NextAutoScanAt < 0 {
			continue
		}
		if source.NextAutoScanAt > 0 && now < source.NextAutoScanAt {
			continue
		}
		if now-source.LastAttempt >= int64(settings.ScanHours)*3600 {
			_ = s.Scan(source.ID)
		}
	}
	watches, err := s.store.Watches()
	if err != nil {
		return
	}
	for _, watch := range watches {
		if !watch.Enabled {
			continue
		}
		if src, ok := sourceByID[watch.SourceID]; ok && (isPermanentSourceFailure(src.FailureKind) || src.NextAutoScanAt < 0) {
			continue
		}
		if now-watch.LastAttempt >= int64(watch.IntervalMinutes)*60 {
			_ = s.triggerWatchScan(watch)
		}
	}
}

func (s *Service) triggerWatchScan(w Watch) error {
	source, err := s.store.Source(w.SourceID)
	if err != nil {
		return err
	}
	spec, ok := cloud.DefaultRegistry.Spec(source.Provider)
	if ok && spec.SupportsSubtree && w.NodeID != "" && source.RootID != "" && w.NodeID != source.RootID {
		return s.scanWatchSubtree(source, w)
	}
	return s.Scan(w.SourceID)
}

func (s *Service) scanWatchSubtree(source Source, w Watch) error {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return errors.New("软件正在退出")
	}
	if _, scanningFull := s.scans[source.ID]; scanningFull {
		s.mu.Unlock()
		return nil
	}
	if s.watchScans == nil {
		s.watchScans = map[string]*scanRun{}
	}
	if _, exists := s.watchScans[w.ID]; exists {
		s.mu.Unlock()
		return nil
	}
	settings, err := s.store.RawSettings()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	timeout := 15 * time.Minute
	if spec, ok := cloud.DefaultRegistry.Spec(source.Provider); ok && spec.ScanTimeout > 0 {
		timeout = spec.ScanTimeout
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	ctx = cloud.WithInlineRetryBudget(ctx, cloud.DefaultScanInlineRetryBudget)
	run := &scanRun{cancel: cancel}
	s.watchScans[w.ID] = run
	_, _ = s.store.DB.Exec("UPDATE watches SET last_attempt=? WHERE id=?", s.currentTime().Unix(), w.ID)
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer func() {
			s.mu.Lock()
			if s.watchScans[w.ID] == run {
				delete(s.watchScans, w.ID)
			}
			s.mu.Unlock()
		}()
		select {
		case s.scanSlots <- struct{}{}:
			defer func() { <-s.scanSlots }()
		case <-ctx.Done():
			return
		}
		driver, err := s.providerWithAPIKey(source, settings.ProxyURL, settings.GoogleDriveAPIKey)
		if err != nil {
			s.recordWatchScanError(w, err)
			return
		}
		subtree, ok := driver.(cloud.SubtreeScanner)
		if !ok {
			_ = s.Scan(source.ID)
			return
		}
		relPath := strings.Trim(w.Path, "/")
		sub, err := subtree.ScanSubtree(ctx, w.NodeID, relPath)
		if err != nil {
			s.recordWatchScanError(w, err)
			return
		}
		if _, _, _, err = s.store.ApplySubtreeScan(source, w.NodeID, sub); err != nil {
			s.recordWatchScanError(w, err)
			return
		}
		fresh := map[string]cloud.Node{
			w.NodeID: {ID: w.NodeID, Directory: true, Path: w.Path},
		}
		for _, n := range sub.Nodes {
			fresh[n.ID] = n
		}
		s.mu.Lock()
		latestWatch, wErr := s.store.Watch(w.ID)
		if wErr == nil && latestWatch.Enabled {
			if pErr := s.processWatchLocked(latestWatch, latestWatch.Path, fresh); pErr != nil {
				_, _ = s.store.DB.Exec("UPDATE watches SET error=? WHERE id=?", pErr.Error(), latestWatch.ID)
				_ = s.store.Activity(source.ID, latestWatch.SourceName, "error", "自动下载失败："+pErr.Error())
				s.notify(NotificationEvent{Kind: "error", Title: "目录监控失败", Body: latestWatch.SourceName + "：" + pErr.Error(), IsError: true})
			}
		}
		s.mu.Unlock()
		s.emit("watches:changed", nil)
		s.emit("sources:changed", nil)
	}()
	return nil
}

func (s *Service) recordWatchScanError(w Watch, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	msg := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		msg = "监控扫描超时，请检查网络或稍后重试"
	}
	_, _ = s.store.DB.Exec("UPDATE watches SET error=? WHERE id=?", msg, w.ID)
	_ = s.store.Activity(w.SourceID, w.SourceName, "error", "目录监控扫描失败："+msg)
	s.emit("watches:changed", nil)
	s.emit("activities:changed", nil)
	kind, _, _ := cloud.Failure(err)
	if isPermanentSourceFailure(kind) {
		s.notify(NotificationEvent{Kind: "error", Title: "目录监控异常", Body: w.SourceName + "：" + msg, IsError: true})
	}
}

func (s *Service) Scan(id string) error {
	if id == "" {
		sources, err := s.store.Sources()
		if err != nil {
			return err
		}
		for _, source := range sources {
			if err = s.Scan(source.ID); err != nil {
				return err
			}
		}
		return nil
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return errors.New("软件正在退出")
	}
	if _, exists := s.scans[id]; exists {
		s.mu.Unlock()
		return nil
	}
	source, err := s.store.Source(id)
	if err != nil {
		s.mu.Unlock()
		return errors.New("分享来源不存在")
	}
	settings, err := s.store.RawSettings()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	timeout := 15 * time.Minute
	if spec, ok := cloud.DefaultRegistry.Spec(source.Provider); ok && spec.ScanTimeout > 0 {
		timeout = spec.ScanTimeout
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	ctx = cloud.WithInlineRetryBudget(ctx, cloud.DefaultScanInlineRetryBudget)
	run := &scanRun{cancel: cancel}
	s.scans[id] = run
	now := s.currentTime().Unix()
	_, err = s.store.DB.Exec("UPDATE sources SET status='scanning',error='',last_attempt=? WHERE id=?", now, id)
	if err != nil {
		delete(s.scans, id)
		cancel()
		s.mu.Unlock()
		return err
	}
	_, _ = s.store.DB.Exec("UPDATE watches SET last_attempt=? WHERE source_id=? AND enabled=1", now, id)
	s.mu.Unlock()

	s.emit("sources:changed", nil)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		select {
		case s.scanSlots <- struct{}{}:
			defer func() { <-s.scanSlots }()
		case <-ctx.Done():
			s.finishScan(run, source, cloud.Folder{}, ctx.Err())
			return
		}
		driver, err := s.providerWithAPIKey(source, settings.ProxyURL, settings.GoogleDriveAPIKey)
		var folder cloud.Folder
		if err == nil {
			folder, err = driver.Scan(ctx)
		}
		s.finishScan(run, source, folder, err)
	}()
	return nil
}

func (s *Service) CancelScan(sourceID string) error {
	s.mu.Lock()
	var canceled []*scanRun
	if sourceID == "" {
		for _, run := range s.scans {
			run.canceledByUser.Store(true)
			canceled = append(canceled, run)
		}
		for _, run := range s.watchScans {
			run.canceledByUser.Store(true)
			canceled = append(canceled, run)
		}
	} else {
		if run := s.scans[sourceID]; run != nil {
			run.canceledByUser.Store(true)
			canceled = append(canceled, run)
		}
	}
	s.mu.Unlock()
	for _, run := range canceled {
		run.cancel()
	}
	return nil
}

func (s *Service) RetryFailedSources() (int, error) {
	sources, err := s.store.Sources()
	if err != nil {
		return 0, err
	}
	started := 0
	for _, src := range sources {
		if src.Status == "error" || src.FailureKind != "" {
			_, _ = s.store.DB.Exec("UPDATE sources SET failure_kind='',consecutive_failures=0,next_auto_scan_at=0 WHERE id=?", src.ID)
			if err := s.Scan(src.ID); err == nil {
				started++
			}
		}
	}
	return started, nil
}

func (s *Service) finishScan(run *scanRun, source Source, folder cloud.Folder, scanErr error) {
	// Check whether this scan run is still current before touching SQLite.
	s.mu.Lock()
	if s.scans[source.ID] != run {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	current, err := s.store.Source(source.ID)
	if err != nil {
		s.mu.Lock()
		if s.scans[source.ID] == run {
			delete(s.scans, source.ID)
		}
		s.mu.Unlock()
		return
	}

	// Run ApplyScan OUTSIDE Service.mu so SQLite indexing does not block UI/API operations.
	if scanErr == nil {
		_, _, _, scanErr = s.store.ApplyScan(current, folder)
	}

	s.mu.Lock()
	if s.scans[source.ID] != run {
		s.mu.Unlock()
		return
	}
	delete(s.scans, source.ID)

	if scanErr == nil {
		s.processWatchesLocked(current.ID, folder)
		s.mu.Unlock()
		s.emit("sources:changed", nil)
		s.emit("watches:changed", nil)
		s.emit("activities:changed", nil)
		return
	}

	// User explicitly canceled scan -> restore prior ready/pending state cleanly.
	if errors.Is(scanErr, context.Canceled) && run.canceledByUser.Load() {
		restoredStatus := "pending"
		if current.LastScan > 0 {
			restoredStatus = "ready"
		}
		_, _ = s.store.DB.Exec("UPDATE sources SET status=?,error='' WHERE id=?", restoredStatus, source.ID)
		_ = s.store.Activity(source.ID, current.Name, "scan", "已取消扫描")
		s.mu.Unlock()
		s.emit("sources:changed", nil)
		s.emit("activities:changed", nil)
		return
	}

	message := scanErr.Error()
	issues := []cloud.NodeIssue{}
	var detail *cloud.ScanError
	if errors.As(scanErr, &detail) {
		if _, pathErr := s.store.DirectoryPath(source.ID, detail.Issue.LocationID); pathErr != nil {
			detail.Issue.LocationID = current.RootID
		}
		issues = append(issues, detail.Issue)
	}
	rawIssues, _ := json.Marshal(issues)
	kind, _, notBefore := cloud.Failure(scanErr)
	if errors.Is(scanErr, context.Canceled) {
		message = "扫描已停止，可稍后重新扫描"
		kind = "canceled"
	}
	if errors.Is(scanErr, context.DeadlineExceeded) {
		message = "扫描超时，请检查网络或稍后重试"
		kind = "timeout"
	}
	failures := current.ConsecutiveFailures
	var nextAutoScan int64
	if kind != "canceled" {
		failures++
		if isPermanentSourceFailure(kind) {
			// Pause periodic auto-scan until user updates link/password or retries manually.
			nextAutoScan = -1
		} else {
			now := s.currentTime()
			nextAutoScan = max(now.Add(sourceRetryBackoff(failures)).Unix(), notBefore)
		}
	}

	_, _ = s.store.DB.Exec(`UPDATE sources SET status='error',error=?,error_key=?,issues=?,
ignored_error=CASE WHEN ignored_error=error_key AND error_key GLOB 'legacy:*' AND error=? THEN ? ELSE ignored_error END,
failure_kind=?,consecutive_failures=?,next_auto_scan_at=? WHERE id=?`,
		message, errorFingerprint(message), string(rawIssues), message, errorFingerprint(message),
		kind, failures, nextAutoScan, source.ID,
	)
	_, _ = s.store.DB.Exec("UPDATE watches SET error=? WHERE source_id=? AND enabled=1", message, source.ID)
	_ = s.store.Activity(source.ID, current.Name, "error", message)
	s.mu.Unlock()

	s.emit("sources:changed", nil)
	s.emit("watches:changed", nil)
	s.emit("activities:changed", nil)
	if isPermanentSourceFailure(kind) {
		s.notify(NotificationEvent{Kind: "error", Title: "分享来源失效或需要密码", Body: current.Name + "：" + message, IsError: true})
	}
}

func (s *Service) UpdateSource(id, name, linkText string, auto bool) error {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 120 {
		return errors.New("来源名称需要 1 至 120 个字符")
	}
	s.mu.Lock()
	existing, err := s.store.Source(id)
	if err != nil {
		s.mu.Unlock()
		return errors.New("分享来源不存在")
	}
	if _, scanning := s.scans[id]; scanning {
		s.mu.Unlock()
		return errors.New("请等待当前扫描结束后再编辑")
	}
	parsed, err := parseSourceLinkFor(existing.Provider, linkText)
	if err != nil {
		parsed, err = parseSourceLink(linkText)
	}
	if err != nil {
		s.mu.Unlock()
		return err
	}
	canonicalKey := strings.TrimSpace(parsed.CanonicalKey)
	if canonicalKey == "" {
		canonicalKey = cloud.DefaultRegistry.CanonicalKey(parsed.Provider, parsed.URL)
	}
	sameSource := parsed.ID == existing.ID || (existing.CanonicalKey != "" && canonicalKey != "" && canonicalKey == existing.CanonicalKey)
	if !sameSource {
		s.mu.Unlock()
		return errors.New("其他分享链接请添加新来源；同一分享可更新链接参数或 MEGA 密钥")
	}
	urlChanged := existing.URL != parsed.URL
	tx, err := s.store.DB.Begin()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(
		"UPDATE sources SET name=?,url=?,canonical_key=?,auto_scan=?,failure_kind=CASE WHEN ? THEN '' ELSE failure_kind END,consecutive_failures=CASE WHEN ? THEN 0 ELSE consecutive_failures END,next_auto_scan_at=CASE WHEN ? THEN 0 ELSE next_auto_scan_at END WHERE id=?",
		name, parsed.URL, canonicalKey, auto, urlChanged, urlChanged, urlChanged, id,
	)
	if err == nil {
		_, err = tx.Exec("UPDATE downloads SET source_url=?,source_name=? WHERE source_id=?", parsed.URL, name, id)
	}
	if err == nil {
		err = tx.Commit()
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.invalidateClientCache(id)
	s.emit("sources:changed", nil)
	s.emit("downloads:changed", nil)
	if existing.Provider == cloud.ProviderMEGA && urlChanged {
		_ = s.Scan(id)
	}
	return nil
}

func (s *Service) UpdateSourceMeta(id string, tags []string, notes string, pinned bool) error {
	notes = strings.TrimSpace(notes)
	if len([]rune(notes)) > 4000 {
		return errors.New("备注不能超过 4000 个字符")
	}
	cleanTags := []string{}
	seen := map[string]bool{}
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if tag == "" {
			continue
		}
		if len([]rune(tag)) > 40 {
			return errors.New("单个标签不能超过 40 个字符")
		}
		lower := strings.ToLower(tag)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		cleanTags = append(cleanTags, tag)
		if len(cleanTags) > 20 {
			return errors.New("单个来源最多添加 20 个标签")
		}
	}
	tagsJSON, err := json.Marshal(cleanTags)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if _, err = s.store.Source(id); err != nil {
		s.mu.Unlock()
		return errors.New("分享来源不存在")
	}
	_, err = s.store.DB.Exec("UPDATE sources SET tags=?,notes=?,pinned=? WHERE id=?", string(tagsJSON), notes, pinned, id)
	s.mu.Unlock()
	if err == nil {
		s.emit("sources:changed", nil)
	}
	return err
}

func (s *Service) RemoveSource(id string) error {
	s.mu.Lock()
	if run := s.scans[id]; run != nil {
		run.cancel()
		delete(s.scans, id)
	}
	for wid, run := range s.watchScans {
		if w, err := s.store.Watch(wid); err == nil && w.SourceID == id {
			run.cancel()
			delete(s.watchScans, wid)
		}
	}
	var waitChs []chan struct{}
	for dlID, run := range s.running {
		if run.sourceID == id {
			run.next = "canceled"
			run.pauseReason = ""
			run.cancel()
			if run.doneCh != nil {
				waitChs = append(waitChs, run.doneCh)
			}
			_, _ = s.store.DB.Exec("UPDATE downloads SET status='canceled',pause_reason='',next_retry_at=0 WHERE id=?", dlID)
		}
	}
	s.mu.Unlock()

	// Wait briefly for canceled download goroutines belonging to this source to close file handles.
	if len(waitChs) > 0 {
		deadline := time.NewTimer(5 * time.Second)
		for _, ch := range waitChs {
			select {
			case <-ch:
			case <-deadline.C:
			}
		}
		deadline.Stop()
	}

	// Best-effort cleanup of .part files for non-completed downloads of this source.
	if rows, err := s.store.readDB().Query("SELECT directory,partial FROM downloads WHERE source_id=? AND status<>'completed'", id); err == nil {
		type partTarget struct{ dir, partial string }
		var parts []partTarget
		for rows.Next() {
			var p partTarget
			if scanErr := rows.Scan(&p.dir, &p.partial); scanErr == nil && p.dir != "" && p.partial != "" {
				parts = append(parts, p)
			}
		}
		rows.Close()
		for _, p := range parts {
			if root, openErr := os.OpenRoot(p.dir); openErr == nil {
				_ = root.Remove(p.partial)
				root.Close()
			}
		}
	}

	s.mu.Lock()
	tx, err := s.store.DB.Begin()
	if err == nil {
		_, err = tx.Exec("UPDATE downloads SET status='canceled',pause_reason='',next_retry_at=0 WHERE source_id=? AND status NOT IN ('completed','canceled')", id)
		if err == nil {
			_, err = tx.Exec("UPDATE downloads SET password='' WHERE source_id=?", id)
		}
		if err == nil {
			_, err = tx.Exec("DELETE FROM sources WHERE id=?", id)
		}
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
	}
	s.mu.Unlock()

	s.invalidateClientCache(id)
	if err == nil {
		s.emit("sources:changed", nil)
		s.emit("watches:changed", nil)
		s.emit("downloads:changed", nil)
	}
	return err
}

func (s *Service) DataDir() string                                      { return s.store.Dir }
func (s *Service) GetSource(id string) (Source, error)                  { return s.store.Source(id) }
func (s *Service) Search(o SearchOptions) (SearchResult, error)         { return s.store.Search(o) }
func (s *Service) FindDuplicates(minSize int64) ([]DuplicateGroup, error) {
	return s.store.FindDuplicates(minSize)
}
func (s *Service) ListDownloads(filter DownloadFilter) (DownloadPage, error) {
	page, err := s.store.ListDownloads(filter)
	if err != nil {
		return page, err
	}
	s.overlayLiveTransfers(page.Items)
	progress := s.buildDownloadProgressPayload()
	page.TotalSpeed = progress.TotalSpeed
	return page, nil
}
func (s *Service) ListActivities(filter ActivityFilter) (ActivityPage, error) {
	return s.store.ListActivities(filter)
}
func (s *Service) GetEntry(id int64) (Entry, error)        { return s.store.Entry(id) }
func (s *Service) GetDownload(id string) (Download, error) { return s.store.Download(id) }
func (s *Service) GetSettings() (Settings, error)          { return s.store.Settings() }

func (s *Service) IgnoreSourceError(id string, ignore bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	source, err := s.store.Source(id)
	if err != nil {
		return err
	}
	if ignore && source.Error == "" {
		return errors.New("此来源当前没有需要忽略的提示")
	}
	if ignore {
		_, err = s.store.DB.Exec("UPDATE sources SET ignored_error=error_key WHERE id=?", id)
	} else {
		_, err = s.store.DB.Exec("UPDATE sources SET ignored_error='' WHERE id=?", id)
	}
	if err == nil {
		s.emit("sources:changed", nil)
	}
	return err
}

func (s *Service) overlayLiveTransfers(items []Download) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range items {
		if run := s.running[items[i].ID]; run != nil {
			if run.status != "" {
				items[i].Status = run.status
			}
			if run.done > items[i].Done {
				items[i].Done = run.done
			}
			if time.Since(run.lastSample) < 2*time.Second {
				items[i].Speed = run.speed
			}
			items[i].VerifyDone = run.verifyDone
			items[i].VerifyTotal = run.verifyTotal
		}
	}
}

func (s *Service) Snapshot() (Snapshot, error) {
	result := Snapshot{DataDir: s.store.Dir, Version: "1.2.1"}
	var err error
	if result.Sources, err = s.store.Sources(); err != nil {
		return result, err
	}
	if result.Downloads, err = s.store.Downloads(); err != nil {
		return result, err
	}
	if result.Activities, err = s.store.Activities(); err != nil {
		return result, err
	}
	if result.Stats, err = s.store.Stats(); err != nil {
		return result, err
	}
	if result.Settings, err = s.store.Settings(); err != nil {
		return result, err
	}
	if result.Watches, err = s.store.Watches(); err != nil {
		return result, err
	}
	s.overlayLiveTransfers(result.Downloads)
	return result, nil
}

func (s *Service) SaveSettings(settings Settings) error {
	if settings.RetryLimit < 1 || settings.RetryLimit > 20 {
		return errors.New("自动重试次数必须为 1 至 20")
	}
	if settings.DownloadLimitKiBps < 0 || settings.DownloadLimitKiBps > math.MaxInt64/1024 {
		return errors.New("总限速必须是有效的非负整数，0 表示不限速")
	}
	if settings.CloseBehavior == "" {
		settings.CloseBehavior = "ask"
	}
	if settings.CloseBehavior != "ask" && settings.CloseBehavior != "tray" && settings.CloseBehavior != "exit" {
		return errors.New("无效的关闭窗口行为")
	}
	settings.PathTemplate = normalizePathTemplate(settings.PathTemplate)
	if err := validatePathTemplate(settings.PathTemplate); err != nil {
		return err
	}
	settings.DownloadDir = strings.TrimSpace(settings.DownloadDir)
	if !filepath.IsAbs(settings.DownloadDir) {
		return errors.New("请选择完整的下载目录路径")
	}
	settings.DownloadDir = filepath.Clean(settings.DownloadDir)
	if settings.Concurrent < 1 || settings.Concurrent > 4 {
		return errors.New("同时下载数必须为 1 至 4")
	}
	if settings.ScanHours < 0 || settings.ScanHours > 168 {
		return errors.New("扫描间隔需要在 0 至 168 小时之间")
	}
	if settings.Theme != "light" && settings.Theme != "dark" && settings.Theme != "system" {
		return errors.New("无效的主题")
	}
	if settings.Density == "" {
		settings.Density = "compact"
	}
	if settings.Density != "compact" && settings.Density != "comfortable" {
		return errors.New("无效的界面密度")
	}
	prevRaw, _ := s.store.RawSettings()
	raw, resolved, err := s.store.marshalSettingsForStorage(settings)
	if err != nil {
		return err
	}
	if _, err := cloud.NewHTTP(resolved.ProxyURL); err != nil {
		return err
	}
	if err := os.MkdirAll(settings.DownloadDir, 0700); err != nil {
		return fmt.Errorf("无法访问下载目录：%w", err)
	}
	probe, err := os.CreateTemp(settings.DownloadDir, ".sharelink-write-check-*")
	if err != nil {
		return errors.New("下载目录不可写，请选择其他目录")
	}
	probe.Close()
	_ = os.Remove(probe.Name())
	s.mu.Lock()
	tx, err := s.store.DB.Begin()
	if err == nil {
		_, err = tx.Exec("INSERT INTO settings(id,value) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET value=excluded.value", raw)
		if err == nil && !settings.AutoRetry {
			_, err = tx.Exec("UPDATE downloads SET status='failed',next_retry_at=0 WHERE status='retry_wait' AND retry_count>0")
		}
		if err == nil {
			_, err = tx.Exec("UPDATE downloads SET status='failed',next_retry_at=0 WHERE status='retry_wait' AND retry_count>?", settings.RetryLimit)
		}
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
	}
	if err == nil {
		if s.limiter == nil {
			s.limiter = cloud.NewBandwidthLimiter(settings.DownloadLimitKiBps * 1024)
		} else {
			s.limiter.Update(settings.DownloadLimitKiBps * 1024)
		}
	}
	s.mu.Unlock()
	if err == nil && (prevRaw.ProxyURL != resolved.ProxyURL || prevRaw.GoogleDriveAPIKey != resolved.GoogleDriveAPIKey) {
		s.invalidateClientCache("")
	}
	s.wake()
	return err
}

func (s *Service) ExportSources() ([]byte, error) {
	sources, err := s.store.Sources()
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, source := range sources {
		lines = append(lines, source.URL)
	}
	return []byte(strings.Join(lines, "\r\n") + "\r\n"), nil
}
