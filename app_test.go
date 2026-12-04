package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/library"
)

func TestInitialSnapshotWaitsForDatabase(t *testing.T) {
	a := &App{ready: make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, err := a.GetSnapshot(); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("snapshot returned before initialization: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	service, err := library.NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	a.service = service
	close(a.ready)
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("snapshot did not resume after initialization")
	}
}

func TestSSEBroadcastAndEventFormat(t *testing.T) {
	a := &App{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:34115/api/events", nil).WithContext(ctx)
	req.Host = "127.0.0.1:34115"

	done := make(chan struct{})
	go func() {
		defer close(done)
		a.handleSSE(34115)(rec, req)
	}()

	// Wait until client is registered
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		a.sseMu.Lock()
		n := len(a.sseClients)
		a.sseMu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	a.handleServiceEvent("downloads:progress", library.DownloadProgressPayload{
		Active:     1,
		TotalSpeed: 2048,
		Items:      []library.DownloadProgressItem{{ID: "dl1", Status: "downloading", Done: 100, Size: 1000, Speed: 2048}},
	})
	a.handleServiceEvent("sources:changed", nil)
	time.Sleep(25 * time.Millisecond)
	cancel()
	<-done

	body := rec.Body.String()
	if !strings.Contains(body, "event: downloads:progress\n") || !strings.Contains(body, `"totalSpeed":2048`) {
		t.Fatalf("missing downloads:progress SSE event: %s", body)
	}
	if !strings.Contains(body, "event: sources:changed\n") {
		t.Fatalf("missing sources:changed SSE event: %s", body)
	}

	// Verify Host/Origin protection
	badRec := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodGet, "http://evil.example/api/events", nil)
	badReq.Host = "evil.example"
	a.handleSSE(34115)(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback host, got %d", badRec.Code)
	}
	_ = bufio.NewReader(strings.NewReader(body))
}

func TestDispatchParityCoversAllExportedAppMethods(t *testing.T) {
	dir := t.TempDir()
	service, err := library.NewService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	a := &App{service: service, dataDir: dir, ready: make(chan struct{})}
	close(a.ready)

	// Verify EVERY exported method on *App is handled by dispatch() (never hits "不支持的方法").
	appType := reflect.TypeOf(a)
	for i := 0; i < appType.NumMethod(); i++ {
		name := appType.Method(i).Name
		// Pass empty args: dispatch should either succeed or fail with arg validation, NEVER "不支持的方法".
		_, callErr := a.dispatch(name, []json.RawMessage{})
		if callErr != nil && strings.HasPrefix(callErr.Error(), "不支持的方法：") {
			t.Errorf("exported App method %q is missing from dispatch() (--serve parity broken!)", name)
		}
	}

	// Smoke-test key new RPC methods via dispatch()
	res, err := a.dispatch("ListProviders", nil)
	if err != nil {
		t.Fatal(err)
	}
	if provs, ok := res.([]library.ProviderInfo); !ok || len(provs) != 7 {
		t.Fatalf("ListProviders via dispatch failed: %#v", res)
	}

	if _, err = a.dispatch("SetTheme", []json.RawMessage{json.RawMessage(`"dark"`)}); err != nil {
		t.Fatal(err)
	}
	if _, err = a.dispatch("SetDensity", []json.RawMessage{json.RawMessage(`"comfortable"`)}); err != nil {
		t.Fatal(err)
	}
	if _, err = a.dispatch("SetSidebarWidth", []json.RawMessage{json.RawMessage(`260`)}); err != nil {
		t.Fatal(err)
	}
	wsRes, err := a.dispatch("GetWindowState", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws := wsRes.(WindowState)
	if ws.Theme != "dark" || ws.Density != "comfortable" || ws.SidebarWidth != 260 {
		t.Fatalf("WindowState not updated via dispatch: %+v", ws)
	}

	if _, err = a.dispatch("FindDuplicates", []json.RawMessage{json.RawMessage(`1024`)}); err != nil {
		t.Fatal(err)
	}
	if _, err = a.dispatch("ListDownloads", []json.RawMessage{json.RawMessage(`{"status":"all","limit":20}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err = a.dispatch("ListActivities", []json.RawMessage{json.RawMessage(`{"limit":20}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err = a.dispatch("ExportBackupJSON", nil); err != nil {
		t.Fatal(err)
	}
}
