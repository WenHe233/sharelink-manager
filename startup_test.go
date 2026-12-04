//go:build windows

package main

import (
	"errors"
	"testing"
)

type fakeStartupStore struct {
	values map[string]string
	getErr error
	setErr error
	delErr error
}

func (f *fakeStartupStore) get(name string) (string, bool, error) {
	if f.getErr != nil {
		return "", false, f.getErr
	}
	v, ok := f.values[name]
	return v, ok, nil
}

func (f *fakeStartupStore) set(name, value string) error {
	if f.setErr != nil {
		return f.setErr
	}
	if f.values == nil {
		f.values = map[string]string{}
	}
	f.values[name] = value
	return nil
}

func (f *fakeStartupStore) del(name string) error {
	if f.delErr != nil {
		return f.delErr
	}
	delete(f.values, name)
	return nil
}

func TestFormatStartupCommand(t *testing.T) {
	defaultDir := `C:\Users\Tester\AppData\Roaming\sharelink-manager`
	exe := `C:\Program Files\ShareLink Manager\sharelink-manager.exe`

	// Empty dataDir -> omits --data-dir.
	got, err := formatStartupCommand(exe, "", defaultDir)
	if err != nil {
		t.Fatalf("formatStartupCommand empty dataDir failed: %v", err)
	}
	want := `"C:\Program Files\ShareLink Manager\sharelink-manager.exe" --minimized`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	// Default dataDir (different case and trailing slash) -> omits --data-dir.
	got, err = formatStartupCommand(exe, `c:\users\tester\appdata\roaming\sharelink-manager\`, defaultDir)
	if err != nil {
		t.Fatalf("formatStartupCommand default dataDir failed: %v", err)
	}
	if got != want {
		t.Fatalf("default dataDir should omit --data-dir: got %q, want %q", got, want)
	}

	// Custom dataDir with spaces, brackets, and Chinese -> includes --data-dir.
	customDir := `D:\Portable Tools\[qa111abc] 资料库\数据`
	got, err = formatStartupCommand(exe, customDir, defaultDir)
	if err != nil {
		t.Fatalf("formatStartupCommand custom dataDir failed: %v", err)
	}
	wantCustom := `"C:\Program Files\ShareLink Manager\sharelink-manager.exe" --minimized --data-dir "D:\Portable Tools\[qa111abc] 资料库\数据"`
	if got != wantCustom {
		t.Fatalf("got %q, want %q", got, wantCustom)
	}

	// Drive root dataDir escapes trailing backslash before closing quote.
	got, err = formatStartupCommand(exe, `D:\`, defaultDir)
	if err != nil {
		t.Fatalf("formatStartupCommand drive root failed: %v", err)
	}
	wantRoot := `"C:\Program Files\ShareLink Manager\sharelink-manager.exe" --minimized --data-dir "D:\\"`
	if got != wantRoot {
		t.Fatalf("got %q, want %q", got, wantRoot)
	}

	// Rejects relative exe, empty exe, and embedded quotes.
	if _, err := formatStartupCommand(`relative\app.exe`, "", defaultDir); err == nil {
		t.Fatal("expected error for relative executable path")
	}
	if _, err := formatStartupCommand(`C:\bad"path\app.exe`, "", defaultDir); err == nil {
		t.Fatal("expected error for embedded quote in exe path")
	}
	if _, err := formatStartupCommand(exe, `D:\bad"dir`, defaultDir); err == nil {
		t.Fatal("expected error for embedded quote in dataDir")
	}
}

func TestLaunchAtStartupLifecycleWithFakeStore(t *testing.T) {
	origStore := startupStore
	origExe := startupExePath
	origDefDir := startupDefaultDataDir
	defer func() {
		startupStore = origStore
		startupExePath = origExe
		startupDefaultDataDir = origDefDir
	}()

	store := &fakeStartupStore{}
	startupStore = store
	startupExePath = func() (string, error) {
		return `C:\Apps\ShareLink\sharelink-manager.exe`, nil
	}
	startupDefaultDataDir = func() string {
		return `C:\Users\Tester\AppData\Roaming\sharelink-manager`
	}

	// Verify registry constants match Windows Run specification.
	if startupRunKeyPath != `Software\Microsoft\Windows\CurrentVersion\Run` || startupValueName != "ShareLinkManager" {
		t.Fatalf("unexpected registry target: %q / %q", startupRunKeyPath, startupValueName)
	}

	// Initially disabled.
	enabled, err := GetLaunchAtStartup()
	if err != nil || enabled {
		t.Fatalf("initial GetLaunchAtStartup = (%v, %v), want (false, nil)", enabled, err)
	}

	// Enable with default data dir.
	if err := SetLaunchAtStartup(true, `C:\Users\Tester\AppData\Roaming\sharelink-manager`); err != nil {
		t.Fatalf("SetLaunchAtStartup(true, default) failed: %v", err)
	}
	enabled, err = GetLaunchAtStartup()
	if err != nil || !enabled {
		t.Fatalf("GetLaunchAtStartup after enable = (%v, %v), want (true, nil)", enabled, err)
	}
	if got := store.values[startupValueName]; got != `"C:\Apps\ShareLink\sharelink-manager.exe" --minimized` {
		t.Fatalf("unexpected registry value: %q", got)
	}

	// Update with custom data dir.
	if err := SetLaunchAtStartup(true, `E:\Custom Data\sharelink`); err != nil {
		t.Fatalf("SetLaunchAtStartup(true, custom) failed: %v", err)
	}
	if got := store.values[startupValueName]; got != `"C:\Apps\ShareLink\sharelink-manager.exe" --minimized --data-dir "E:\Custom Data\sharelink"` {
		t.Fatalf("unexpected custom registry value: %q", got)
	}

	// Disable and confirm idempotency.
	if err := SetLaunchAtStartup(false, ""); err != nil {
		t.Fatalf("SetLaunchAtStartup(false) failed: %v", err)
	}
	if err := SetLaunchAtStartup(false, ""); err != nil {
		t.Fatalf("second SetLaunchAtStartup(false) failed: %v", err)
	}
	enabled, err = GetLaunchAtStartup()
	if err != nil || enabled {
		t.Fatalf("GetLaunchAtStartup after disable = (%v, %v), want (false, nil)", enabled, err)
	}

	// Error propagation.
	store.getErr = errors.New("read failed")
	if _, err := GetLaunchAtStartup(); err == nil {
		t.Fatal("expected GetLaunchAtStartup to propagate store error")
	}
	store.getErr = nil

	store.setErr = errors.New("write failed")
	if err := SetLaunchAtStartup(true, ""); err == nil {
		t.Fatal("expected SetLaunchAtStartup(true) to propagate store error")
	}
	store.setErr = nil

	store.delErr = errors.New("delete failed")
	if err := SetLaunchAtStartup(false, ""); err == nil {
		t.Fatal("expected SetLaunchAtStartup(false) to propagate store error")
	}
}
