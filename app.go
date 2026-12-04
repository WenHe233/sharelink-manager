package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/library"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type sseEvent struct {
	Name string
	Data []byte
}

type App struct {
	desktopMu                                     sync.Mutex
	shutdownOnce                                  sync.Once
	tray                                          desktopTray
	desktopEnabled                                bool
	closeBehavior                                 string
	closePending                                  bool
	quitting                                      bool
	trayError                                     string
	startMinimized                                bool
	dataDir                                       string
	geomStop                                      chan struct{}
	showWindow, hideWindow, quitWindow, emitClose func()
	ctx                                           context.Context
	service                                       *library.Service
	ready                                         chan struct{}

	sseMu      sync.Mutex
	sseClients map[chan sseEvent]struct{}
}

//go:embed LICENSE
var projectLicense string

//go:embed THIRD_PARTY_NOTICES.txt
var dependencyNotices string

func (a *App) handleServiceEvent(event string, payload any) {
	if p, ok := payload.(library.DownloadProgressPayload); ok {
		a.updateTrayTooltip(p)
	}
	if a.ctx != nil {
		if payload != nil {
			runtime.EventsEmit(a.ctx, event, payload)
		} else {
			runtime.EventsEmit(a.ctx, event)
		}
	}
	a.broadcastSSE(event, payload)
}

func (a *App) broadcastSSE(event string, payload any) {
	a.sseMu.Lock()
	if len(a.sseClients) == 0 {
		a.sseMu.Unlock()
		return
	}
	data, err := json.Marshal(payload)
	if err != nil {
		data = []byte("null")
	}
	msg := sseEvent{Name: event, Data: data}
	for ch := range a.sseClients {
		select {
		case ch <- msg:
		default:
			// Drop if client is slow so backend never blocks.
		}
	}
	a.sseMu.Unlock()
}

func (a *App) registerSSEClient() chan sseEvent {
	ch := make(chan sseEvent, 32)
	a.sseMu.Lock()
	if a.sseClients == nil {
		a.sseClients = map[chan sseEvent]struct{}{}
	}
	a.sseClients[ch] = struct{}{}
	a.sseMu.Unlock()
	return ch
}

func (a *App) unregisterSSEClient(ch chan sseEvent) {
	a.sseMu.Lock()
	delete(a.sseClients, ch)
	a.sseMu.Unlock()
}

func (a *App) handleSSE(port int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Host != fmt.Sprintf("127.0.0.1:%d", port) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")

		ch := a.registerSSEClient()
		defer a.unregisterSSEClient(ch)

		_, _ = fmt.Fprint(w, ": connected\n\n")
		flusher.Flush()

		keepalive := time.NewTicker(20 * time.Second)
		defer keepalive.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case msg := <-ch:
				_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", msg.Name, msg.Data)
				flusher.Flush()
			case <-keepalive.C:
				_, _ = fmt.Fprint(w, ": keepalive\n\n")
				flusher.Flush()
			}
		}
	}
}

func (a *App) GetLicenses() string {
	return "sharelink-manager contributors\nAGPL-3.0\n\n" + projectLicense + "\n\n" + dependencyNotices
}

func (a *App) GetSnapshot() (library.Snapshot, error) {
	if a.ready != nil {
		select {
		case <-a.ready:
		case <-time.After(5 * time.Second):
			return library.Snapshot{}, errors.New("资料库正在初始化，请稍候")
		}
	}
	if a.service == nil {
		return library.Snapshot{}, errors.New("资料库尚未准备完成")
	}
	snapshot, err := a.service.Snapshot()
	snapshot.Desktop = a.desktopState()
	return snapshot, err
}

func (a *App) ListProviders() []library.ProviderInfo {
	if a.service != nil {
		return a.service.Providers()
	}
	return library.Providers()
}

func (a *App) Search(o library.SearchOptions) (library.SearchResult, error) {
	return a.service.Search(o)
}
func (a *App) FindDuplicates(minSize int64) ([]library.DuplicateGroup, error) {
	return a.service.FindDuplicates(minSize)
}
func (a *App) ImportSources(text, name string) (library.ImportResult, error) {
	return a.service.Import(text, name)
}
func (a *App) ImportWithOptions(text, provider, password string) (library.ImportResult, error) {
	return a.service.ImportWithOptions(text, provider, password)
}
func (a *App) ScanSource(id string) error   { return a.service.Scan(id) }
func (a *App) CancelScan(id string) error   { return a.service.CancelScan(id) }
func (a *App) RetryFailedSources() (int, error) { return a.service.RetryFailedSources() }
func (a *App) SetSourcePassword(id, password string) error {
	return a.service.SetSourcePassword(id, password)
}
func (a *App) UpdateSource(id, name, link string, auto bool) error {
	return a.service.UpdateSource(id, name, link, auto)
}
func (a *App) UpdateSourceMeta(id string, tags []string, notes string, pinned bool) error {
	return a.service.UpdateSourceMeta(id, tags, notes, pinned)
}
func (a *App) RemoveSource(id string) error { return a.service.RemoveSource(id) }

func (a *App) QueueDownloads(ids []int64) (library.QueueResult, error) { return a.service.Queue(ids) }
func (a *App) QueueDownloadsWithOptions(sourceID string, nodeIDs []string, overrideDir, overrideTemplate, conflictPolicy string) (library.QueueResult, error) {
	return a.service.QueueDownloadsWithOptions(sourceID, nodeIDs, overrideDir, overrideTemplate, conflictPolicy)
}
func (a *App) ListDownloads(filter library.DownloadFilter) (library.DownloadPage, error) {
	return a.service.ListDownloads(filter)
}
func (a *App) DownloadAction(id, action string) error { return a.service.DownloadAction(id, action) }
func (a *App) BatchDownloadAction(ids []string, action string) error {
	return a.service.BatchDownloadAction(ids, action)
}
func (a *App) SetDownloadPriority(id string, priority int) error {
	return a.service.SetDownloadPriority(id, priority)
}
func (a *App) PauseAll() error       { return a.service.PauseAll() }
func (a *App) ResumeAll() error      { return a.service.ResumeAll() }
func (a *App) RetryAllFailed() error { return a.service.RetryAllFailed() }
func (a *App) ClearDownloads(statuses []string) (int64, error) {
	return a.service.ClearDownloads(statuses)
}

func (a *App) ListActivities(filter library.ActivityFilter) (library.ActivityPage, error) {
	return a.service.ListActivities(filter)
}

func (a *App) SaveSettings(settings library.Settings) error {
	prev, prevErr := a.service.GetSettings()
	if err := a.service.SaveSettings(settings); err != nil {
		return err
	}
	a.desktopMu.Lock()
	a.closeBehavior = settings.CloseBehavior
	dataDir := a.dataDir
	a.desktopMu.Unlock()

	if dataDir != "" {
		_, _ = UpdateWindowState(dataDir, func(s *WindowState) {
			s.Theme = settings.Theme
			if settings.Density != "" {
				s.Density = settings.Density
			}
		})
	}
	if prevErr == nil && prev.LaunchAtStartup != settings.LaunchAtStartup {
		_ = SetLaunchAtStartup(settings.LaunchAtStartup, a.effectiveDataDir())
	}
	return a.SetWindowTheme(settings.Theme)
}

func (a *App) effectiveDataDir() string {
	a.desktopMu.Lock()
	dir := a.dataDir
	a.desktopMu.Unlock()
	if dir != "" {
		return dir
	}
	if a.service != nil {
		return a.service.DataDir()
	}
	return ""
}

func (a *App) GetWindowState() WindowState {
	return LoadWindowState(a.effectiveDataDir())
}

func (a *App) SetTheme(theme string) error {
	if theme != "light" && theme != "dark" && theme != "system" {
		return errors.New("无效的主题")
	}
	if dir := a.effectiveDataDir(); dir != "" {
		if _, err := UpdateWindowState(dir, func(s *WindowState) { s.Theme = theme }); err != nil {
			return err
		}
	}
	if a.service != nil {
		if settings, err := a.service.GetSettings(); err == nil && settings.Theme != theme {
			settings.Theme = theme
			_ = a.service.SaveSettings(settings)
		}
	}
	return a.SetWindowTheme(theme)
}

func (a *App) SetDensity(density string) error {
	if density != "compact" && density != "comfortable" {
		return errors.New("无效的界面密度")
	}
	if dir := a.effectiveDataDir(); dir != "" {
		if _, err := UpdateWindowState(dir, func(s *WindowState) { s.Density = density }); err != nil {
			return err
		}
	}
	if a.service != nil {
		if settings, err := a.service.GetSettings(); err == nil && settings.Density != density {
			settings.Density = density
			_ = a.service.SaveSettings(settings)
		}
	}
	return nil
}

func (a *App) SetSidebarWidth(width int) error {
	dir := a.effectiveDataDir()
	if dir == "" {
		return nil
	}
	_, err := UpdateWindowState(dir, func(s *WindowState) {
		s.SidebarWidth = width
	})
	return err
}

func (a *App) GetLaunchAtStartup() (bool, error) {
	return GetLaunchAtStartup()
}

func (a *App) SetLaunchAtStartup(enabled bool) error {
	if err := SetLaunchAtStartup(enabled, a.effectiveDataDir()); err != nil {
		return err
	}
	if a.service != nil {
		if settings, err := a.service.GetSettings(); err == nil && settings.LaunchAtStartup != enabled {
			settings.LaunchAtStartup = enabled
			_ = a.service.SaveSettings(settings)
		}
	}
	return nil
}

func (a *App) SetWindowTheme(theme string) error {
	if theme != "light" && theme != "dark" && theme != "system" {
		return errors.New("无效的主题")
	}
	if a.ctx == nil {
		return nil
	}
	switch theme {
	case "dark":
		runtime.WindowSetDarkTheme(a.ctx)
	case "light":
		runtime.WindowSetLightTheme(a.ctx)
	default:
		runtime.WindowSetSystemDefaultTheme(a.ctx)
	}
	return nil
}

func (a *App) IgnoreSourceError(id string, ignore bool) error {
	return a.service.IgnoreSourceError(id, ignore)
}
func (a *App) SaveWatch(w library.Watch) (library.Watch, error) { return a.service.SaveWatch(w) }
func (a *App) PreviewWatch(w library.Watch) (library.WatchPreview, error) {
	return a.service.PreviewWatch(w)
}
func (a *App) PreviewDownloadPath(template string, entryID int64, watchName string) (string, error) {
	return a.service.PreviewDownloadPath(template, entryID, watchName)
}
func (a *App) WatchAction(id, action string) error { return a.service.WatchAction(id, action) }
func (a *App) BatchWatchAction(ids []string, action string) error {
	return a.service.BatchWatchAction(ids, action)
}
func (a *App) DuplicateWatch(id string) (library.Watch, error) {
	return a.service.DuplicateWatch(id)
}
func (a *App) CheckAllWatches() error {
	return a.service.CheckAllWatches()
}
func (a *App) ListDirectories(sourceID, parentID string) ([]library.Directory, error) {
	return a.service.ListDirectories(sourceID, parentID)
}
func (a *App) DirectoryPath(sourceID, nodeID string) ([]library.Directory, error) {
	return a.service.DirectoryPath(sourceID, nodeID)
}

func (a *App) ChooseDownloadDirectory() (string, error) {
	if a.ctx == nil {
		return "", errors.New("请在桌面版选择目录，浏览器测试模式可直接填写路径")
	}
	settings, err := a.service.GetSettings()
	if err != nil {
		return "", err
	}
	defaultDir := settings.DownloadDir
	if _, err = os.Stat(defaultDir); err != nil {
		defaultDir = ""
	}
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "选择下载目录", DefaultDirectory: defaultDir, CanCreateDirectories: true})
}

func (a *App) OpenEntry(id int64) error {
	e, err := a.service.GetEntry(id)
	if err != nil {
		return err
	}
	return openExternal(e.URL)
}

func (a *App) OpenSource(id string) error {
	src, err := a.service.GetSource(id)
	if err != nil {
		return errors.New("来源不存在")
	}
	return openExternal(src.URL)
}

func resolveDownloadLocalPath(d library.Download) (string, error) {
	if strings.TrimSpace(d.Directory) == "" || !filepath.IsLocal(d.RelativePath) {
		return "", errors.New("下载文件路径无效")
	}
	base := filepath.Clean(d.Directory)
	fullPath := filepath.Clean(filepath.Join(base, d.RelativePath))
	rel, err := filepath.Rel(base, fullPath)
	if err != nil || !filepath.IsLocal(rel) {
		return "", errors.New("下载路径超出下载目录")
	}
	return fullPath, nil
}

func (a *App) OpenDownloadFolder(id string) error {
	if id == "" {
		settings, err := a.service.GetSettings()
		if err != nil {
			return err
		}
		if err = os.MkdirAll(settings.DownloadDir, 0700); err != nil {
			return err
		}
		return openFolder(settings.DownloadDir)
	}
	d, err := a.service.GetDownload(id)
	if err != nil {
		return err
	}
	fullPath, err := resolveDownloadLocalPath(d)
	if err != nil {
		return err
	}
	dir := filepath.Dir(fullPath)
	if _, err = os.Stat(dir); err != nil {
		dir = d.Directory
	}
	return openFolder(dir)
}

func (a *App) RevealDownloadFile(id string) error {
	d, err := a.service.GetDownload(id)
	if err != nil {
		return errors.New("下载任务不存在")
	}
	fullPath, err := resolveDownloadLocalPath(d)
	if err != nil {
		return err
	}
	return RevealInExplorer(fullPath)
}

func (a *App) OpenDownloadedFile(id string) error {
	d, err := a.service.GetDownload(id)
	if err != nil {
		return errors.New("下载任务不存在")
	}
	if d.Status != "completed" {
		return errors.New("仅可打开已完成的下载文件")
	}
	fullPath, err := resolveDownloadLocalPath(d)
	if err != nil {
		return err
	}
	return OpenLocalFile(fullPath)
}

func (a *App) OpenDataFolder() error {
	return openFolder(a.service.DataDir())
}

func (a *App) ExportSources() (string, error) {
	if a.ctx == nil {
		return "", errors.New("请在桌面版导出来源")
	}
	data, err := a.service.ExportSources()
	if err != nil {
		return "", err
	}
	path, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "导出分享链接",
		DefaultFilename: "sharelink-sources.txt",
		Filters:         []runtime.FileFilter{{DisplayName: "文本文件", Pattern: "*.txt"}},
	})
	if err != nil || path == "" {
		return "", err
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		return "", err
	}
	return path, nil
}

func (a *App) ImportSourceFile() (library.ImportResult, error) {
	if a.ctx == nil {
		return library.ImportResult{}, errors.New("请在桌面版选择文件")
	}
	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{Title: "从文本文件导入链接", Filters: []runtime.FileFilter{{DisplayName: "文本文件", Pattern: "*.txt"}}})
	if err != nil || path == "" {
		return library.ImportResult{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return library.ImportResult{}, err
	}
	if info.Size() > 1024*1024 {
		return library.ImportResult{}, errors.New("文本文件不能超过 1 MiB")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return library.ImportResult{}, err
	}
	return a.service.Import(string(data), "")
}

func (a *App) ExportBackupJSON() (string, error) {
	return a.service.ExportBackupJSON()
}

func (a *App) ExportBackupToFile(destPath string) error {
	destPath = strings.TrimSpace(destPath)
	if destPath == "" || !filepath.IsAbs(destPath) || strings.ContainsAny(destPath, "\r\n\x00") {
		return errors.New("请选择有效的备份保存路径")
	}
	raw, err := a.service.ExportBackupJSON()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(destPath), 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Clean(destPath), []byte(raw), 0600)
}

func (a *App) ImportBackupJSON(raw string) (library.BackupImportResult, error) {
	return a.service.ImportBackupJSON(raw)
}

func (a *App) BackupDatabase(destPath string) error {
	return a.service.BackupDatabase(destPath)
}

func (a *App) ChooseBackupPath(kind string) (string, error) {
	if a.ctx == nil {
		return "", errors.New("请在桌面版选择保存路径，浏览器测试模式可直接填写路径")
	}
	stamp := time.Now().Format("20060102-150405")
	if strings.EqualFold(strings.TrimSpace(kind), "db") {
		return runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
			Title:           "备份数据库文件",
			DefaultFilename: "sharelink-backup-" + stamp + ".db",
			Filters:         []runtime.FileFilter{{DisplayName: "SQLite 数据库", Pattern: "*.db"}},
		})
	}
	return runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "导出配置备份（JSON）",
		DefaultFilename: "sharelink-backup-" + stamp + ".json",
		Filters:         []runtime.FileFilter{{DisplayName: "JSON 备份文件", Pattern: "*.json"}},
	})
}

func (a *App) ChooseJSONImportFile() (string, error) {
	if a.ctx == nil {
		return "", errors.New("请在桌面版选择备份文件")
	}
	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:   "选择配置备份文件（JSON）",
		Filters: []runtime.FileFilter{{DisplayName: "JSON 备份文件", Pattern: "*.json"}},
	})
	if err != nil || path == "" {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.Size() > 10*1024*1024 {
		return "", errors.New("备份文件不能超过 10 MiB")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (a *App) DetectSystemProxy() (string, error) {
	return DetectSystemProxy()
}

func (a *App) TestProxy(proxyURL string) (library.ProxyTestResult, error) {
	return a.service.TestProxy(proxyURL)
}

func (a *App) CopyText(text string) error {
	if a.ctx == nil {
		return errors.New("浏览器模式请使用剪贴板")
	}
	return runtime.ClipboardSetText(a.ctx, text)
}

// The loopback adapter is available only with an explicit --serve flag.
// Desktop builds call the same methods through Wails' native binding bridge.
func (a *App) dispatch(method string, args []json.RawMessage) (any, error) {
	read := func(i int, target any) error {
		if i >= len(args) {
			return errors.New("缺少参数")
		}
		return json.Unmarshal(args[i], target)
	}
	switch method {
	case "ResolveClose":
		var action string
		var remember bool
		if err := read(0, &action); err != nil {
			return nil, err
		}
		if err := read(1, &remember); err != nil {
			return nil, err
		}
		return nil, a.ResolveClose(action, remember)
	case "GetSnapshot":
		return a.GetSnapshot()
	case "GetLicenses":
		return a.GetLicenses(), nil
	case "ListProviders":
		return a.ListProviders(), nil
	case "SetSourcePassword":
		var id, password string
		if len(args) != 2 {
			return nil, errors.New("参数数量无效")
		}
		if err := json.Unmarshal(args[0], &id); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(args[1], &password); err != nil {
			return nil, err
		}
		return nil, a.SetSourcePassword(id, password)
	case "Search":
		var o library.SearchOptions
		if err := read(0, &o); err != nil {
			return nil, err
		}
		return a.Search(o)
	case "FindDuplicates":
		var minSize int64
		if len(args) > 0 {
			if err := read(0, &minSize); err != nil {
				return nil, err
			}
		}
		return a.FindDuplicates(minSize)
	case "ImportSources":
		var text, name string
		if err := read(0, &text); err != nil {
			return nil, err
		}
		if err := read(1, &name); err != nil {
			return nil, err
		}
		return a.ImportSources(text, name)
	case "ImportWithOptions":
		var text, provider, password string
		for i, target := range []any{&text, &provider, &password} {
			if err := read(i, target); err != nil {
				return nil, err
			}
		}
		return a.ImportWithOptions(text, provider, password)
	case "ScanSource", "CancelScan", "RemoveSource", "OpenSource", "OpenDownloadFolder", "RevealDownloadFile", "OpenDownloadedFile":
		var id string
		if err := read(0, &id); err != nil {
			return nil, err
		}
		switch method {
		case "ScanSource":
			return nil, a.ScanSource(id)
		case "CancelScan":
			return nil, a.CancelScan(id)
		case "RemoveSource":
			return nil, a.RemoveSource(id)
		case "OpenSource":
			return nil, a.OpenSource(id)
		case "OpenDownloadFolder":
			return nil, a.OpenDownloadFolder(id)
		case "RevealDownloadFile":
			return nil, a.RevealDownloadFile(id)
		default:
			return nil, a.OpenDownloadedFile(id)
		}
	case "RetryFailedSources":
		return a.RetryFailedSources()
	case "UpdateSource":
		var id, name, link string
		var auto bool
		for i, target := range []any{&id, &name, &link, &auto} {
			if err := read(i, target); err != nil {
				return nil, err
			}
		}
		return nil, a.UpdateSource(id, name, link, auto)
	case "UpdateSourceMeta":
		var id, notes string
		var tags []string
		var pinned bool
		for i, target := range []any{&id, &tags, &notes, &pinned} {
			if err := read(i, target); err != nil {
				return nil, err
			}
		}
		return nil, a.UpdateSourceMeta(id, tags, notes, pinned)
	case "QueueDownloads":
		var ids []int64
		if err := read(0, &ids); err != nil {
			return nil, err
		}
		return a.QueueDownloads(ids)
	case "QueueDownloadsWithOptions":
		var sourceID, overrideDir, overrideTemplate, conflictPolicy string
		var nodeIDs []string
		for i, target := range []any{&sourceID, &nodeIDs, &overrideDir, &overrideTemplate, &conflictPolicy} {
			if err := read(i, target); err != nil {
				return nil, err
			}
		}
		return a.QueueDownloadsWithOptions(sourceID, nodeIDs, overrideDir, overrideTemplate, conflictPolicy)
	case "ListDownloads":
		var filter library.DownloadFilter
		if len(args) > 0 {
			if err := read(0, &filter); err != nil {
				return nil, err
			}
		}
		return a.ListDownloads(filter)
	case "ListActivities":
		var filter library.ActivityFilter
		if len(args) > 0 {
			if err := read(0, &filter); err != nil {
				return nil, err
			}
		}
		return a.ListActivities(filter)
	case "DownloadAction":
		var id, action string
		if err := read(0, &id); err != nil {
			return nil, err
		}
		if err := read(1, &action); err != nil {
			return nil, err
		}
		return nil, a.DownloadAction(id, action)
	case "BatchDownloadAction":
		var ids []string
		var action string
		if err := read(0, &ids); err != nil {
			return nil, err
		}
		if err := read(1, &action); err != nil {
			return nil, err
		}
		return nil, a.BatchDownloadAction(ids, action)
	case "SetDownloadPriority":
		var id string
		var priority int
		if err := read(0, &id); err != nil {
			return nil, err
		}
		if err := read(1, &priority); err != nil {
			return nil, err
		}
		return nil, a.SetDownloadPriority(id, priority)
	case "ClearDownloads":
		var statuses []string
		if len(args) > 0 {
			if err := read(0, &statuses); err != nil {
				return nil, err
			}
		}
		return a.ClearDownloads(statuses)
	case "PauseAll":
		return nil, a.PauseAll()
	case "ResumeAll":
		return nil, a.ResumeAll()
	case "RetryAllFailed":
		return nil, a.RetryAllFailed()
	case "SaveSettings":
		var settings library.Settings
		if err := read(0, &settings); err != nil {
			return nil, err
		}
		return nil, a.SaveSettings(settings)
	case "SetWindowTheme":
		var theme string
		if err := read(0, &theme); err != nil {
			return nil, err
		}
		return nil, a.SetWindowTheme(theme)
	case "SetTheme":
		var theme string
		if err := read(0, &theme); err != nil {
			return nil, err
		}
		return nil, a.SetTheme(theme)
	case "SetDensity":
		var density string
		if err := read(0, &density); err != nil {
			return nil, err
		}
		return nil, a.SetDensity(density)
	case "SetSidebarWidth":
		var width int
		if err := read(0, &width); err != nil {
			return nil, err
		}
		return nil, a.SetSidebarWidth(width)
	case "GetWindowState":
		return a.GetWindowState(), nil
	case "GetLaunchAtStartup":
		return a.GetLaunchAtStartup()
	case "SetLaunchAtStartup":
		var enabled bool
		if err := read(0, &enabled); err != nil {
			return nil, err
		}
		return nil, a.SetLaunchAtStartup(enabled)
	case "IgnoreSourceError":
		var id string
		var ignore bool
		if err := read(0, &id); err != nil {
			return nil, err
		}
		if err := read(1, &ignore); err != nil {
			return nil, err
		}
		return nil, a.IgnoreSourceError(id, ignore)
	case "PreviewDownloadPath":
		var template, watchName string
		var entryID int64
		for i, target := range []any{&template, &entryID, &watchName} {
			if err := read(i, target); err != nil {
				return nil, err
			}
		}
		return a.PreviewDownloadPath(template, entryID, watchName)
	case "SaveWatch", "PreviewWatch":
		var w library.Watch
		if err := read(0, &w); err != nil {
			return nil, err
		}
		if method == "PreviewWatch" {
			return a.PreviewWatch(w)
		}
		return a.SaveWatch(w)
	case "WatchAction":
		var id, action string
		if err := read(0, &id); err != nil {
			return nil, err
		}
		if err := read(1, &action); err != nil {
			return nil, err
		}
		return nil, a.WatchAction(id, action)
	case "BatchWatchAction":
		var ids []string
		var action string
		if err := read(0, &ids); err != nil {
			return nil, err
		}
		if err := read(1, &action); err != nil {
			return nil, err
		}
		return nil, a.BatchWatchAction(ids, action)
	case "DuplicateWatch":
		var id string
		if err := read(0, &id); err != nil {
			return nil, err
		}
		return a.DuplicateWatch(id)
	case "CheckAllWatches":
		return nil, a.CheckAllWatches()
	case "ListDirectories", "DirectoryPath":
		var source, parent string
		if err := read(0, &source); err != nil {
			return nil, err
		}
		if err := read(1, &parent); err != nil {
			return nil, err
		}
		if method == "DirectoryPath" {
			return a.DirectoryPath(source, parent)
		}
		return a.ListDirectories(source, parent)
	case "OpenEntry":
		var id int64
		if err := read(0, &id); err != nil {
			return nil, err
		}
		return nil, a.OpenEntry(id)
	case "OpenDataFolder":
		return nil, a.OpenDataFolder()
	case "ChooseDownloadDirectory":
		return a.ChooseDownloadDirectory()
	case "ExportSources":
		return a.ExportSources()
	case "ImportSourceFile":
		return a.ImportSourceFile()
	case "ExportBackupJSON":
		return a.ExportBackupJSON()
	case "ExportBackupToFile":
		var destPath string
		if err := read(0, &destPath); err != nil {
			return nil, err
		}
		return nil, a.ExportBackupToFile(destPath)
	case "ImportBackupJSON":
		var raw string
		if err := read(0, &raw); err != nil {
			return nil, err
		}
		return a.ImportBackupJSON(raw)
	case "BackupDatabase":
		var destPath string
		if err := read(0, &destPath); err != nil {
			return nil, err
		}
		return nil, a.BackupDatabase(destPath)
	case "ChooseBackupPath":
		var kind string
		if len(args) > 0 {
			if err := read(0, &kind); err != nil {
				return nil, err
			}
		}
		return a.ChooseBackupPath(kind)
	case "ChooseJSONImportFile":
		return a.ChooseJSONImportFile()
	case "DetectSystemProxy":
		return a.DetectSystemProxy()
	case "TestProxy":
		var proxyURL string
		if len(args) > 0 {
			if err := read(0, &proxyURL); err != nil {
				return nil, err
			}
		}
		return a.TestProxy(proxyURL)
	case "CopyText":
		var text string
		if err := read(0, &text); err != nil {
			return nil, err
		}
		return nil, a.CopyText(text)
	default:
		return nil, fmt.Errorf("不支持的方法：%s", method)
	}
}
