package library

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"encoding/json"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/mega"
)

type transfer struct {
	lastSample  time.Time
	cancel      context.CancelFunc
	next        string
	pauseReason string
	speed       int64
}
type scanRun struct{ cancel context.CancelFunc }
type Service struct {
	limiter     *cloud.BandwidthLimiter
	clock       func() time.Time
	closeOnce   sync.Once
	store       *Store
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	wg          sync.WaitGroup
	running     map[string]*transfer
	scans       map[string]*scanRun
	scanSlots   chan struct{}
	wakeup      chan struct{}
	newClient   func(string) (*mega.Client, error)
	newOneDrive func(cloud.Link, string, string) (cloud.Provider, error)
}

func NewService(dir string) (*Service, error) {
	return newService(dir, mega.NewClient)
}

func newService(dir string, factory func(string) (*mega.Client, error)) (*Service, error) {
	store, err := OpenStore(dir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{store: store, ctx: ctx, cancel: cancel, running: map[string]*transfer{}, scans: map[string]*scanRun{}, scanSlots: make(chan struct{}, 2), wakeup: make(chan struct{}, 1), newClient: factory}
	settings, err := store.Settings()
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
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.cancel()
		_, _ = s.store.DB.Exec("UPDATE downloads SET status='paused',pause_reason='shutdown' WHERE status IN ('queued','retry_wait')")
		s.mu.Unlock()
		s.wg.Wait()
		_ = s.store.Close()
	})
}
func (s *Service) wake() {
	select {
	case s.wakeup <- struct{}{}:
	default:
	}
}
func (s *Service) loop() {
	defer s.wg.Done()
	settings, err := s.store.Settings()
	s.scanDueWithSources(err == nil && settings.ScanOnStartup)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	retryTimer := time.NewTimer(time.Hour)
	retryTimer.Stop()
	defer retryTimer.Stop()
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
		case <-ticker.C:
			s.scanDue()
		}
	}
}
func (s *Service) scanDue() {
	s.scanDueWithSources(true)
}
func (s *Service) scanDueWithSources(includeSources bool) {
	settings, err := s.store.Settings()
	if err != nil {
		return
	}
	sources, err := s.store.Sources()
	if err != nil {
		return
	}
	for _, source := range sources {
		if includeSources && settings.ScanHours > 0 && source.AutoScan && time.Now().Unix()-source.LastAttempt >= int64(settings.ScanHours)*3600 {
			_ = s.Scan(source.ID)
		}
	}
	watches, err := s.store.Watches()
	if err != nil {
		return
	}
	for _, watch := range watches {
		if watch.Enabled && time.Now().Unix()-watch.LastAttempt >= int64(watch.IntervalMinutes)*60 {
			_ = s.Scan(watch.SourceID)
		}
	}
}

func (s *Service) Import(text, name string) (ImportResult, error) {
	result := ImportResult{Errors: []string{}}
	text = strings.TrimSpace(text)
	if text == "" {
		return result, errors.New("请粘贴至少一个分享文件夹链接")
	}
	if len(text) > 1024*1024 {
		return result, errors.New("一次导入的文本不能超过 1 MiB")
	}
	lines := strings.Fields(text)
	if len(lines) > 1000 {
		return result, errors.New("一次最多导入 1000 个链接")
	}
	added := []string{}
	s.mu.Lock()
	for i, line := range lines {
		link, err := parseSourceLink(strings.Trim(line, "<>\""))
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("第 %d 项：%s", i+1, err))
			continue
		}
		var count int
		if err = s.store.DB.QueryRow("SELECT count(*) FROM sources WHERE id=?", link.ID).Scan(&count); err != nil {
			s.mu.Unlock()
			return result, err
		}
		if count > 0 {
			result.Duplicates++
			continue
		}
		label := "分享 " + link.ID
		if len(lines) == 1 && strings.TrimSpace(name) != "" {
			label = strings.TrimSpace(name)
		}
		_, err = s.store.DB.Exec("INSERT INTO sources(id,name,url,added,provider) VALUES(?,?,?,?,?)", link.ID, label, link.URL, time.Now().Unix(), link.Provider)
		if err != nil {
			s.mu.Unlock()
			return result, err
		}
		added = append(added, link.ID)
		result.Added++
	}
	s.mu.Unlock()
	for _, id := range added {
		_ = s.Scan(id)
	}
	return result, nil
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
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return errors.New("软件正在退出")
	}
	if _, exists := s.scans[id]; exists {
		return nil
	}
	source, err := s.store.Source(id)
	if err != nil {
		return errors.New("分享来源不存在")
	}
	settings, err := s.store.Settings()
	if err != nil {
		return err
	}
	timeout := 10 * time.Minute
	if source.Provider == cloud.OneDrive {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	run := &scanRun{cancel: cancel}
	s.scans[id] = run
	_, err = s.store.DB.Exec("UPDATE sources SET status='scanning',error='',last_attempt=? WHERE id=?", time.Now().Unix(), id)
	if err != nil {
		delete(s.scans, id)
		cancel()
		return err
	}
	_, _ = s.store.DB.Exec("UPDATE watches SET last_attempt=? WHERE source_id=? AND enabled=1", time.Now().Unix(), id)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		select {
		case s.scanSlots <- struct{}{}:
			defer func() { <-s.scanSlots }()
		case <-ctx.Done():
			s.finishScan(run, source, mega.Folder{}, ctx.Err())
			return
		}
		driver, err := s.provider(source, settings.ProxyURL)
		var folder cloud.Folder
		if err == nil {
			folder, err = driver.Scan(ctx)
		}
		s.finishScan(run, source, folder, err)
	}()
	return nil
}

func (s *Service) finishScan(run *scanRun, source Source, folder cloud.Folder, scanErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scans[source.ID] != run {
		return
	}
	delete(s.scans, source.ID)
	current, err := s.store.Source(source.ID)
	if err != nil {
		return
	}
	if scanErr == nil {
		_, _, _, scanErr = s.store.ApplyScan(current, folder)
		if scanErr == nil {
			s.processWatchesLocked(current.ID, folder)
		}
	}
	if scanErr != nil {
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
		if errors.Is(scanErr, context.Canceled) {
			message = "扫描已停止，可稍后重新扫描"
		}
		if errors.Is(scanErr, context.DeadlineExceeded) {
			message = "扫描超时，请检查网络或稍后重试"
		}
		_, _ = s.store.DB.Exec("UPDATE sources SET status='error',error=?,error_key=?,issues=?,ignored_error=CASE WHEN ignored_error=error_key AND error_key GLOB 'legacy:*' AND error=? THEN ? ELSE ignored_error END WHERE id=?", message, errorFingerprint(message), string(rawIssues), message, errorFingerprint(message), source.ID)
		_, _ = s.store.DB.Exec("UPDATE watches SET error=? WHERE source_id=? AND enabled=1", message, source.ID)
		_ = s.store.Activity(source.ID, current.Name, "error", message)
	}
}

func (s *Service) UpdateSource(id, name, linkText string, auto bool) error {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 120 {
		return errors.New("来源名称需要 1 至 120 个字符")
	}
	link, err := parseSourceLink(linkText)
	if err != nil {
		return err
	}
	if link.ID != id {
		return errors.New("其他分享链接请添加新来源；MEGA 可更新同一文件夹的密钥")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, scanning := s.scans[id]; scanning {
		return errors.New("请等待当前扫描结束后再编辑")
	}
	_, err = s.store.DB.Exec("UPDATE sources SET name=?,url=?,auto_scan=? WHERE id=?", name, link.URL, auto, id)
	return err
}
func (s *Service) RemoveSource(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run := s.scans[id]; run != nil {
		run.cancel()
		delete(s.scans, id)
	}
	_, err := s.store.DB.Exec("DELETE FROM sources WHERE id=?", id)
	return err
}
func (s *Service) Search(o SearchOptions) (SearchResult, error) { return s.store.Search(o) }
func (s *Service) GetEntry(id int64) (Entry, error)             { return s.store.Entry(id) }
func (s *Service) GetDownload(id string) (Download, error)      { return s.store.Download(id) }
func (s *Service) GetSettings() (Settings, error)               { return s.store.Settings() }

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
	return err
}

func (s *Service) Snapshot() (Snapshot, error) {
	result := Snapshot{DataDir: s.store.Dir, Version: "1.1.1"}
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
	s.mu.Lock()
	for i := range result.Downloads {
		if run := s.running[result.Downloads[i].ID]; run != nil {
			if time.Since(run.lastSample) < 2*time.Second {
				result.Downloads[i].Speed = run.speed
			}
		}
	}
	s.mu.Unlock()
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
