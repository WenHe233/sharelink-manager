package main

import (
	"context"
	"errors"

	"github.com/WenHe233/sharelink-manager/internal/library"
	"github.com/WenHe233/sharelink-manager/internal/tray"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type desktopTray interface {
	Available() bool
	Close()
}

func (a *App) prepareDesktop(ctx context.Context) {
	a.desktopMu.Lock()
	a.desktopEnabled = true
	a.closeBehavior = "ask"
	a.showWindow = func() { runtime.WindowUnminimise(ctx); runtime.WindowShow(ctx) }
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
		Show: a.restoreWindow,
		OpenDownloads: func() {
			if err := a.OpenDownloadFolder(""); err != nil {
				a.trayStateChanged(err)
			}
		},
		Exit:         a.exitApplication,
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
		a.desktopMu.Lock()
		a.quitting = true
		t := a.tray
		a.desktopMu.Unlock()
		if a.service != nil {
			a.service.Close()
		}
		if t != nil {
			t.Close()
		}
	})
}
