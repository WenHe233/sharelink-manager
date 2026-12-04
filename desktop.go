package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/library"
	"github.com/WenHe233/sharelink-manager/internal/tray"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type desktopTray interface {
	Available() bool
	SetTooltip(text string)
	ShowNotification(title, body string, isError bool)
	Close()
}

func (a *App) prepareDesktop(ctx context.Context) {
	a.desktopMu.Lock()
	a.desktopEnabled = true
	a.closeBehavior = "ask"
	a.showWindow = func() {
		runtime.WindowSetAlwaysOnTop(ctx, true)
		runtime.WindowUnminimise(ctx)
		runtime.WindowShow(ctx)
		runtime.WindowSetAlwaysOnTop(ctx, false)
	}
	a.hideWindow = func() { runtime.WindowHide(ctx) }
	a.quitWindow = func() { runtime.Quit(ctx) }
	a.emitClose = func() { runtime.EventsEmit(ctx, "window:close-request") }
	a.desktopMu.Unlock()
}

func (a *App) startTray() {
	settings, err := a.service.GetSettings()
	if err == nil {
		a.desktopMu.Lock()
		a.closeBehavior = settings.CloseBehavior
		a.desktopMu.Unlock()
	}
	t, err := tray.New(tray.Callbacks{
		OnShow: a.restoreWindow,
		OnPauseAll: func() {
			if a.service != nil {
				_ = a.service.PauseAll()
			}
		},
		OnResumeAll: func() {
			if a.service != nil {
				_ = a.service.ResumeAll()
			}
		},
		OnCheckWatches: func() {
			if a.service != nil {
				_ = a.service.CheckAllWatches()
			}
		},
		OnOpenDownloads: func() {
			if err := a.OpenDownloadFolder(""); err != nil {
				a.trayStateChanged(err)
			}
		},
		OnExit:       a.exitApplication,
		StateChanged: a.trayStateChanged,
	})
	a.desktopMu.Lock()
	if err != nil {
		a.trayError = err.Error()
	} else {
		a.tray = t
	}
	a.desktopMu.Unlock()
}

func (a *App) startGeometryTracker(ctx context.Context) {
	if a.dataDir == "" || ctx == nil {
		return
	}
	stop := make(chan struct{})
	a.desktopMu.Lock()
	a.geomStop = stop
	a.desktopMu.Unlock()

	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.saveCurrentWindowGeometry()
			}
		}
	}()
}

func (a *App) saveCurrentWindowGeometry() {
	a.desktopMu.Lock()
	ctx := a.ctx
	dataDir := a.dataDir
	enabled := a.desktopEnabled
	a.desktopMu.Unlock()
	if !enabled || ctx == nil || dataDir == "" {
		return
	}
	if runtime.WindowIsMinimised(ctx) {
		return
	}
	maximized := runtime.WindowIsMaximised(ctx)
	w, h := runtime.WindowGetSize(ctx)
	x, y := runtime.WindowGetPosition(ctx)
	if w < MinWindowWidth || h < MinWindowHeight {
		return
	}
	current := LoadWindowState(dataDir)
	if maximized {
		if current.Maximized {
			return
		}
		_, _ = UpdateWindowState(dataDir, func(s *WindowState) {
			s.Maximized = true
		})
		return
	}
	if !current.Maximized && current.Width == w && current.Height == h && current.HasPos && current.X == x && current.Y == y {
		return
	}
	_, _ = UpdateWindowState(dataDir, func(s *WindowState) {
		s.Width = w
		s.Height = h
		s.X = x
		s.Y = y
		s.HasPos = true
		s.Maximized = false
	})
}

func formatTraySpeed(bytesPerSec int64) string {
	if bytesPerSec < 1024 {
		return fmt.Sprintf("%d B/s", bytesPerSec)
	}
	kb := float64(bytesPerSec) / 1024
	if kb < 1024 {
		return fmt.Sprintf("%.1f KB/s", kb)
	}
	mb := kb / 1024
	if mb < 1024 {
		return fmt.Sprintf("%.1f MB/s", mb)
	}
	return fmt.Sprintf("%.2f GB/s", mb/1024)
}

func (a *App) updateTrayTooltip(payload library.DownloadProgressPayload) {
	a.desktopMu.Lock()
	t := a.tray
	a.desktopMu.Unlock()
	if t == nil || !t.Available() {
		return
	}
	if payload.Active <= 0 {
		t.SetTooltip("sharelink-manager")
		return
	}
	text := fmt.Sprintf("sharelink-manager — %d 个下载中", payload.Active)
	if payload.TotalSpeed > 0 {
		text += " · " + formatTraySpeed(payload.TotalSpeed)
	}
	t.SetTooltip(text)
}

func (a *App) handleNotification(ev library.NotificationEvent) {
	a.desktopMu.Lock()
	t := a.tray
	a.desktopMu.Unlock()
	if t != nil && t.Available() {
		t.ShowNotification(ev.Title, ev.Body, ev.IsError)
	}
}

func (a *App) trayStateChanged(err error) {
	a.desktopMu.Lock()
	if err == nil {
		a.trayError = ""
	} else {
		a.trayError = err.Error()
	}
	show := a.showWindow
	quitting := a.quitting
	a.desktopMu.Unlock()
	if err != nil && !quitting && show != nil {
		show()
	}
}

func (a *App) desktopState() library.DesktopState {
	a.desktopMu.Lock()
	defer a.desktopMu.Unlock()
	return library.DesktopState{Available: a.desktopEnabled, TrayAvailable: a.tray != nil && a.tray.Available(), CloseRequested: a.closePending, Error: a.trayError}
}

// Wails invokes this for both the title-bar close button and runtime.Quit.
// Only explicit exits bypass the prompt. Never block its window thread on UI input.
func (a *App) beforeClose(context.Context) bool {
	a.saveCurrentWindowGeometry()
	a.desktopMu.Lock()
	if a.quitting {
		a.desktopMu.Unlock()
		return false
	}
	if a.closeBehavior == "exit" {
		a.quitting = true
		a.desktopMu.Unlock()
		return false
	}
	if a.closeBehavior == "tray" && a.tray != nil && a.tray.Available() {
		hide := a.hideWindow
		a.desktopMu.Unlock()
		if hide != nil {
			go hide()
		}
		return true
	}
	if a.closeBehavior == "tray" {
		a.trayError = "托盘暂时不可用，窗口保持打开。可以选择退出或取消。"
	}
	if a.closePending {
		a.desktopMu.Unlock()
		return true
	}
	a.closePending = true
	emit := a.emitClose
	a.desktopMu.Unlock()
	if emit != nil {
		go emit()
	}
	return true
}

func (a *App) ResolveClose(action string, remember bool) error {
	if action != "tray" && action != "exit" && action != "cancel" {
		return errors.New("未知的关闭窗口操作")
	}
	a.desktopMu.Lock()
	if !a.desktopEnabled {
		a.desktopMu.Unlock()
		return errors.New("请在桌面版使用此操作")
	}
	if action == "cancel" {
		a.closePending = false
		a.desktopMu.Unlock()
		return nil
	}
	if action == "tray" && (a.tray == nil || !a.tray.Available()) {
		a.desktopMu.Unlock()
		return errors.New("托盘暂时不可用，无法后台运行")
	}
	a.desktopMu.Unlock()
	if remember && a.service != nil {
		if err := a.service.SetCloseBehavior(action); err != nil {
			return err
		}
	}
	a.desktopMu.Lock()
	if remember {
		a.closeBehavior = action
	}
	a.closePending = false
	hide := a.hideWindow
	a.desktopMu.Unlock()
	if action == "exit" {
		a.exitApplication()
	} else if hide != nil {
		hide()
	}
	return nil
}

func (a *App) restoreWindow() {
	a.desktopMu.Lock()
	show, quitting := a.showWindow, a.quitting
	a.desktopMu.Unlock()
	if !quitting && show != nil {
		show()
	}
}

func (a *App) exitApplication() {
	a.saveCurrentWindowGeometry()
	a.desktopMu.Lock()
	if a.quitting {
		a.desktopMu.Unlock()
		return
	}
	a.quitting = true
	a.closePending = false
	quit := a.quitWindow
	a.desktopMu.Unlock()
	if quit != nil {
		quit()
	}
}

func (a *App) shutdown() {
	a.shutdownOnce.Do(func() {
		a.saveCurrentWindowGeometry()
		a.desktopMu.Lock()
		a.quitting = true
		t := a.tray
		stop := a.geomStop
		a.geomStop = nil
		a.desktopMu.Unlock()
		if stop != nil {
			close(stop)
		}
		if a.service != nil {
			a.service.Close()
		}
		if t != nil {
			t.Close()
		}
	})
}
