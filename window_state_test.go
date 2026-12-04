package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestWindowStateDefaultsAndSanitization(t *testing.T) {
	def := DefaultWindowState()
	if def.Theme != "system" || def.Density != "comfortable" || def.SidebarWidth != DefaultSidebarWidth ||
		def.Width != DefaultWindowWidth || def.Height != DefaultWindowHeight || def.HasPos || def.Maximized {
		t.Fatalf("unexpected default WindowState: %+v", def)
	}

	// Out-of-bounds clamping and minimized Win32 sentinel (-32000, -32000).
	clamped := SanitizeWindowState(WindowState{
		Theme:        "invalid",
		Density:      "huge",
		SidebarWidth: 50,
		Width:        640,
		Height:       480,
		X:            -32000,
		Y:            -32000,
		HasPos:       true,
		Maximized:    true,
	})
	if clamped.Theme != "system" {
		t.Fatalf("Theme=%q, want system", clamped.Theme)
	}
	if clamped.Density != "comfortable" {
		t.Fatalf("Density=%q, want comfortable", clamped.Density)
	}
	if clamped.SidebarWidth != MinSidebarWidth {
		t.Fatalf("SidebarWidth=%d, want %d", clamped.SidebarWidth, MinSidebarWidth)
	}
	if clamped.Width != MinWindowWidth || clamped.Height != MinWindowHeight {
		t.Fatalf("size=%dx%d, want %dx%d", clamped.Width, clamped.Height, MinWindowWidth, MinWindowHeight)
	}
	if clamped.HasPos || clamped.X != 0 || clamped.Y != 0 {
		t.Fatalf("minimized sentinel coordinates were not cleared: %+v", clamped)
	}
	if !clamped.Maximized {
		t.Fatal("Maximized flag should be preserved")
	}

	// Upper clamping and valid multi-monitor negative coordinates.
	upper := SanitizeWindowState(WindowState{
		Theme:        " DARK ",
		Density:      " COMPACT ",
		SidebarWidth: 999,
		Width:        99999,
		Height:       99999,
		X:            -1920,
		Y:            120,
		HasPos:       true,
	})
	if upper.Theme != "dark" || upper.Density != "compact" {
		t.Fatalf("theme/density normalization failed: %+v", upper)
	}
	if upper.SidebarWidth != MaxSidebarWidth || upper.Width != MaxWindowWidth || upper.Height != MaxWindowHeight {
		t.Fatalf("upper clamping failed: %+v", upper)
	}
	if !upper.HasPos || upper.X != -1920 || upper.Y != 120 {
		t.Fatalf("valid multi-monitor negative coords should be preserved: %+v", upper)
	}

	// Zero dimensions should fall back to sensible defaults (1320x880, 232).
	zeros := SanitizeWindowState(WindowState{})
	if zeros.Width != DefaultWindowWidth || zeros.Height != DefaultWindowHeight || zeros.SidebarWidth != DefaultSidebarWidth {
		t.Fatalf("zero values should fall back to defaults, got %+v", zeros)
	}
}

func TestWindowStateAtomicSaveLoadAndNoDBTouch(t *testing.T) {
	dir := t.TempDir()

	// Missing file returns defaults without creating library.db.
	if got := LoadWindowState(dir); got != DefaultWindowState() {
		t.Fatalf("missing file returned %+v, want %+v", got, DefaultWindowState())
	}

	want := WindowState{
		Theme:        "dark",
		Density:      "compact",
		SidebarWidth: 260,
		Width:        1440,
		Height:       900,
		X:            120,
		Y:            80,
		HasPos:       true,
		Maximized:    false,
	}
	if err := SaveWindowState(dir, want); err != nil {
		t.Fatalf("SaveWindowState failed: %v", err)
	}
	if got := LoadWindowState(dir); got != want {
		t.Fatalf("loaded %+v, want %+v", got, want)
	}

	// Ensure no leftover temp files and no library.db created.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("stale temp file left behind: %s", e.Name())
		}
		if e.Name() == "library.db" {
			t.Fatal("window state unexpectedly created library.db")
		}
	}

	// Partial update preserves existing geometry while updating theme/density.
	updated, err := UpdateWindowState(dir, func(s *WindowState) {
		s.Theme = "light"
		s.SidebarWidth = 280
	})
	if err != nil {
		t.Fatalf("UpdateWindowState failed: %v", err)
	}
	if updated.Theme != "light" || updated.SidebarWidth != 280 || updated.Width != 1440 || updated.Height != 900 || updated.Density != "compact" {
		t.Fatalf("UpdateWindowState clobbered fields: %+v", updated)
	}

	// Corrupted JSON falls back cleanly to defaults.
	if err := os.WriteFile(filepath.Join(dir, windowStateFile), []byte("{corrupt json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadWindowState(dir); got != DefaultWindowState() {
		t.Fatalf("corrupted JSON should return defaults, got %+v", got)
	}

	// Empty dataDir returns error on save and defaults on load.
	if err := SaveWindowState("", want); err == nil {
		t.Fatal("SaveWindowState should reject empty dataDir")
	}
	if got := LoadWindowState(""); got != DefaultWindowState() {
		t.Fatalf("empty dataDir load returned %+v", got)
	}
}

func TestWindowStateConcurrentUpdates(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := UpdateWindowState(dir, func(s *WindowState) {
				s.Width = 1200 + i*10
				s.Height = 800 + i*10
			})
			if err != nil {
				t.Errorf("concurrent UpdateWindowState failed: %v", err)
			}
			_ = LoadWindowState(dir)
		}(i)
	}
	wg.Wait()

	final := LoadWindowState(dir)
	if final.Width < 1200 || final.Height < 800 {
		t.Fatalf("unexpected final concurrent state: %+v", final)
	}
}

func TestStartupBackgroundColor(t *testing.T) {
	origDetect := detectSystemDarkMode
	defer func() { detectSystemDarkMode = origDetect }()

	detectSystemDarkMode = func() bool { return false }
	r, g, b, dark := StartupBackgroundColor(WindowState{Theme: "dark"})
	if !dark || r != 24 || g != 31 || b != 26 {
		t.Fatalf("dark theme got (%d,%d,%d,%v)", r, g, b, dark)
	}

	detectSystemDarkMode = func() bool { return true }
	r, g, b, dark = StartupBackgroundColor(WindowState{Theme: "light"})
	if dark || r != 250 || g != 250 || b != 248 {
		t.Fatalf("light theme got (%d,%d,%d,%v)", r, g, b, dark)
	}

	// System theme follows OS dark preference.
	detectSystemDarkMode = func() bool { return true }
	r, g, b, dark = StartupBackgroundColor(WindowState{Theme: "system"})
	if !dark || r != 24 || g != 31 || b != 26 {
		t.Fatalf("system dark got (%d,%d,%d,%v)", r, g, b, dark)
	}

	detectSystemDarkMode = func() bool { return false }
	r, g, b, dark = StartupBackgroundColor(WindowState{Theme: "system"})
	if dark || r != 250 || g != 250 || b != 248 {
		t.Fatalf("system light got (%d,%d,%d,%v)", r, g, b, dark)
	}
}
