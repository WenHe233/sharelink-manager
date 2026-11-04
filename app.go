package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/library"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type App struct {
	desktopMu                                     sync.Mutex
	shutdownOnce                                  sync.Once
	tray                                          desktopTray
	desktopEnabled                                bool
	closeBehavior                                 string
	closePending                                  bool
	quitting                                      bool
	trayError                                     string
	showWindow, hideWindow, quitWindow, emitClose func()
	ctx                                           context.Context
	service                                       *library.Service
	ready                                         chan struct{}
}

//go:embed LICENSE
var projectLicense string

//go:embed THIRD_PARTY_NOTICES.txt
var dependencyNotices string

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
func (a *App) Search(o library.SearchOptions) (library.SearchResult, error) {
	return a.service.Search(o)
}
func (a *App) ImportSources(text, name string) (library.ImportResult, error) {
	return a.service.Import(text, name)
}
func (a *App) ScanSource(id string) error { return a.service.Scan(id) }
func (a *App) SetSourcePassword(id, password string) error {
	return a.service.SetSourcePassword(id, password)
}
func (a *App) UpdateSource(id, name, link string, auto bool) error {
	return a.service.UpdateSource(id, name, link, auto)
}
func (a *App) RemoveSource(id string) error                            { return a.service.RemoveSource(id) }
func (a *App) QueueDownloads(ids []int64) (library.QueueResult, error) { return a.service.Queue(ids) }
func (a *App) DownloadAction(id, action string) error                  { return a.service.DownloadAction(id, action) }
func (a *App) PauseAll() error                                         { return a.service.PauseAll() }
func (a *App) SaveSettings(settings library.Settings) error {
	if err := a.service.SaveSettings(settings); err != nil {
		return err
	}
	a.desktopMu.Lock()
	a.closeBehavior = settings.CloseBehavior
	a.desktopMu.Unlock()
	return a.SetWindowTheme(settings.Theme)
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
	snapshot, err := a.service.Snapshot()
	if err != nil {
		return "", err
	}
	defaultDir := snapshot.Settings.DownloadDir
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
	snap, err := a.service.Snapshot()
	if err != nil {
		return err
	}
	for _, s := range snap.Sources {
		if s.ID == id {
			return openExternal(s.URL)
		}
	}
	return errors.New("来源不存在")
}
func (a *App) OpenDownloadFolder(id string) error {
	if id == "" {
		snap, err := a.service.Snapshot()
		if err != nil {
			return err
		}
		if err = os.MkdirAll(snap.Settings.DownloadDir, 0700); err != nil {
			return err
		}
		return openFolder(snap.Settings.DownloadDir)
	}
	d, err := a.service.GetDownload(id)
	if err != nil {
		return err
	}
	dir := filepath.Dir(filepath.Join(d.Directory, d.RelativePath))
	if _, err = os.Stat(dir); err != nil {
		dir = d.Directory
	}
	return openFolder(dir)
}
func (a *App) OpenDataFolder() error {
	snap, err := a.service.Snapshot()
	if err != nil {
		return err
	}
	return openFolder(snap.DataDir)
}
func (a *App) ExportSources() (string, error) {
	if a.ctx == nil {
		return "", errors.New("请在桌面版导出来源")
	}
	data, err := a.service.ExportSources()
	if err != nil {
		return "", err
	}
	path, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{Title: "导出分享链接", DefaultFilename: "MEGA来源.txt", Filters: []runtime.FileFilter{{DisplayName: "文本文件", Pattern: "*.txt"}}})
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
	case "ImportSources":
		var text, name string
		if err := read(0, &text); err != nil {
			return nil, err
		}
		if err := read(1, &name); err != nil {
			return nil, err
		}
		return a.ImportSources(text, name)
	case "ScanSource", "RemoveSource", "OpenSource", "OpenDownloadFolder":
		var id string
		if err := read(0, &id); err != nil {
			return nil, err
		}
		switch method {
		case "ScanSource":
			return nil, a.ScanSource(id)
		case "RemoveSource":
			return nil, a.RemoveSource(id)
		case "OpenSource":
			return nil, a.OpenSource(id)
		default:
			return nil, a.OpenDownloadFolder(id)
		}
	case "QueueDownloads":
		var ids []int64
		if err := read(0, &ids); err != nil {
			return nil, err
		}
		return a.QueueDownloads(ids)
	case "DownloadAction":
		var id, action string
		if err := read(0, &id); err != nil {
			return nil, err
		}
		if err := read(1, &action); err != nil {
			return nil, err
		}
		return nil, a.DownloadAction(id, action)
	case "UpdateSource":
		var id, name, link string
		var auto bool
		for i, target := range []any{&id, &name, &link, &auto} {
			if err := read(i, target); err != nil {
				return nil, err
			}
		}
		return nil, a.UpdateSource(id, name, link, auto)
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
	case "PauseAll":
		return nil, a.PauseAll()
	case "OpenDataFolder":
		return nil, a.OpenDataFolder()
	case "ChooseDownloadDirectory":
		return a.ChooseDownloadDirectory()
	case "ExportSources":
		return a.ExportSources()
	case "ImportSourceFile":
		return a.ImportSourceFile()
	default:
		return nil, fmt.Errorf("不支持的方法：%s", method)
	}
}
