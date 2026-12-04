package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/library"
)

type fakeTray struct {
	available     bool
	closes        atomic.Int32
	lastTooltip   atomic.Value
	notifications atomic.Int32
	lastNotifErr  atomic.Bool
}

func (t *fakeTray) Available() bool           { return t.available }
func (t *fakeTray) SetTooltip(text string)    { t.lastTooltip.Store(text) }
func (t *fakeTray) ShowNotification(_, _ string, isError bool) {
	t.notifications.Add(1)
	t.lastNotifErr.Store(isError)
}
func (t *fakeTray) Close() { t.closes.Add(1) }

func TestClosePromptRememberAndExplicitExit(t *testing.T) {
	service, err := library.NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	tray := &fakeTray{available: true}
	prompts, hidden, exits := make(chan struct{}, 3), make(chan struct{}, 3), make(chan struct{}, 3)
	a := &App{service: service, desktopEnabled: true, closeBehavior: "ask", tray: tray,
		emitClose: func() { prompts <- struct{}{} }, hideWindow: func() { hidden <- struct{}{} }, quitWindow: func() { exits <- struct{}{} }}
	if !a.beforeClose(context.Background()) || !a.beforeClose(context.Background()) {
		t.Fatal("close prompt did not prevent exit")
	}
	select {
	case <-prompts:
	case <-time.After(time.Second):
		t.Fatal("missing close event")
	}
	select {
	case <-prompts:
		t.Fatal("duplicate close dialog")
	default:
	}
	if err = a.ResolveClose("cancel", true); err != nil || a.desktopState().CloseRequested {
		t.Fatal(err)
	}
	a.beforeClose(context.Background())
	if err = a.ResolveClose("tray", true); err != nil {
		t.Fatal(err)
	}
	<-hidden
	settings, _ := service.GetSettings()
	if settings.CloseBehavior != "tray" {
		t.Fatal("close choice not saved")
	}
	if !a.beforeClose(context.Background()) {
		t.Fatal("tray close exited")
	}
	select {
	case <-hidden:
	case <-time.After(time.Second):
		t.Fatal("remembered close did not hide")
	}
	a.exitApplication()
	if a.beforeClose(context.Background()) {
		t.Fatal("explicit tray exit reopened close prompt")
	}
	select {
	case <-exits:
	default:
		t.Fatal("exit not requested")
	}
	a.shutdown()
	a.shutdown()
	if tray.closes.Load() != 1 {
		t.Fatal("tray shutdown not idempotent")
	}
}

func TestTrayFailureLeavesWindowAccessible(t *testing.T) {
	var hidden, shown atomic.Int32
	a := &App{desktopEnabled: true, closeBehavior: "tray", tray: &fakeTray{}, hideWindow: func() { hidden.Add(1) }, showWindow: func() { shown.Add(1) }}
	if !a.beforeClose(context.Background()) {
		t.Fatal("tray failure exited unexpectedly")
	}
	if !a.desktopState().CloseRequested || a.desktopState().Error == "" || hidden.Load() != 0 {
		t.Fatal("tray failure hid the window")
	}
	if err := a.ResolveClose("tray", true); err == nil {
		t.Fatal("accepted unavailable tray")
	}
	a.restoreWindow()
	if shown.Load() != 1 {
		t.Fatal("second instance could not restore window")
	}
	if err := a.ResolveClose("cancel", false); err != nil {
		t.Fatal(err)
	}
}

func TestRememberDisabledAndBrowserMode(t *testing.T) {
	a := &App{desktopEnabled: true, closeBehavior: "ask", tray: &fakeTray{available: true}, hideWindow: func() {}}
	if err := a.ResolveClose("tray", false); err != nil {
		t.Fatal(err)
	}
	if a.closeBehavior != "ask" {
		t.Fatal("unchecked remember changed preference")
	}
	if err := (&App{}).ResolveClose("exit", true); err == nil {
		t.Fatal("browser mode exposed desktop exit")
	}
	if err := a.ResolveClose("unknown", true); err == nil {
		t.Fatal("invalid close action accepted")
	}
}

func TestTrayTooltipAndNotificationWiring(t *testing.T) {
	ft := &fakeTray{available: true}
	a := &App{desktopEnabled: true, tray: ft}
	a.handleServiceEvent("downloads:progress", library.DownloadProgressPayload{
		Active:     2,
		TotalSpeed: 5 * 1024 * 1024,
	})
	if got, _ := ft.lastTooltip.Load().(string); got != "sharelink-manager — 2 个下载中 · 5.0 MB/s" {
		t.Fatalf("unexpected active tray tooltip: %q", got)
	}
	a.handleServiceEvent("downloads:progress", library.DownloadProgressPayload{Active: 0, TotalSpeed: 0})
	if got, _ := ft.lastTooltip.Load().(string); got != "sharelink-manager" {
		t.Fatalf("unexpected idle tray tooltip: %q", got)
	}
	a.handleNotification(library.NotificationEvent{Kind: "error", Title: "错误", Body: "失败", IsError: true})
	if ft.notifications.Load() != 1 || !ft.lastNotifErr.Load() {
		t.Fatal("notification not forwarded to tray")
	}
}
