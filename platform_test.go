//go:build windows

package main

import (
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenExternalValidation(t *testing.T) {
	origShellOpen := shellOpenFunc
	defer func() { shellOpenFunc = origShellOpen }()

	var opened []string
	shellOpenFunc = func(target string) error {
		opened = append(opened, target)
		return nil
	}

	allowed := []string{
		"https://mega.nz/folder/abc#key",
		"https://contoso.sharepoint.com/:f:/g/personal/user/abc",
		"https://1drv.ms/f/s!AkTestLink123",
		"https://drive.google.com/drive/folders/1AbCdEfGhIjK",
		"https://cloud.example.com/s/token123",
		"http://192.168.1.10:5244/share/folder",
		"http://localhost:8080/dav/",
		"  HTTPS://Example.COM:443/path?a=1#frag  ",
	}
	for _, raw := range allowed {
		if err := openExternal(raw); err != nil {
			t.Fatalf("openExternal(%q) unexpectedly failed: %v", raw, err)
		}
	}
	if len(opened) != len(allowed) {
		t.Fatalf("expected %d shellOpen calls, got %d", len(allowed), len(opened))
	}
	if opened[len(opened)-1] != "HTTPS://Example.COM:443/path?a=1#frag" {
		t.Fatalf("expected trimmed URL, got %q", opened[len(opened)-1])
	}

	opened = nil
	rejected := []string{
		"",
		"   ",
		"file:///C:/Windows/System32/calc.exe",
		"javascript:alert(1)",
		"cmd:/c calc",
		"data:text/html,<script>alert(1)</script>",
		"ms-msdt:/id PCWDiagnostic",
		"ftp://example.com/file.zip",
		"http:opaque-no-slashes",
		"https://",
		"https:///only-path",
		"https://user:pass@example.com/secret",
		`C:\Windows\System32\calc.exe`,
		`\\server\share\evil.exe`,
		"https://example.com/bad\nline",
		`https://example.com/"quote"`,
		"https://example.com:99999/badport",
	}
	for _, raw := range rejected {
		if err := openExternal(raw); err == nil {
			t.Fatalf("openExternal(%q) should have been rejected", raw)
		}
	}
	if len(opened) != 0 {
		t.Fatalf("rejected URLs triggered shellOpen: %v", opened)
	}
}

func TestRevealInExplorerPathsAndFallback(t *testing.T) {
	origStart := startCommandFunc
	origShellOpen := shellOpenFunc
	defer func() {
		startCommandFunc = origStart
		shellOpenFunc = origShellOpen
	}()

	var launchedExe, launchedCmd string
	var openedFolders []string
	startCommandFunc = func(exePath, cmdLine string) error {
		launchedExe, launchedCmd = exePath, cmdLine
		return nil
	}
	shellOpenFunc = func(target string) error {
		openedFolders = append(openedFolders, target)
		return nil
	}

	root := t.TempDir()
	// Edge case: spaces, brackets [qa111abc], commas, parentheses, and Chinese characters.
	specialDir := filepath.Join(root, "[qa111abc] 测试 合集 (1)")
	if err := os.MkdirAll(specialDir, 0o700); err != nil {
		t.Fatal(err)
	}
	specialFile := filepath.Join(specialDir, "第01集, [1080p] 示例.mp4")
	if err := os.WriteFile(specialFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Pass forward slashes to confirm normalization to Windows backslashes.
	forwardPath := strings.ReplaceAll(specialFile, `\`, `/`)
	if err := RevealInExplorer(forwardPath); err != nil {
		t.Fatalf("RevealInExplorer existing file failed: %v", err)
	}
	if !strings.HasSuffix(strings.ToLower(launchedExe), "explorer.exe") {
		t.Fatalf("unexpected explorer executable: %q", launchedExe)
	}
	wantSuffix := ` /select,"` + filepath.Clean(specialFile) + `"`
	if !strings.HasSuffix(launchedCmd, wantSuffix) {
		t.Fatalf("cmdLine %q does not end with %q", launchedCmd, wantSuffix)
	}
	if len(openedFolders) != 0 {
		t.Fatalf("unexpected fallback openFolder calls: %v", openedFolders)
	}

	// Missing file should fall back to opening its existing parent folder.
	launchedExe, launchedCmd = "", ""
	missingFile := filepath.Join(specialDir, "does-not-exist.mp4")
	if err := RevealInExplorer(missingFile); err != nil {
		t.Fatalf("RevealInExplorer fallback failed: %v", err)
	}
	if launchedCmd != "" {
		t.Fatalf("missing file should not invoke /select, got %q", launchedCmd)
	}
	if len(openedFolders) != 1 || openedFolders[0] != specialDir {
		t.Fatalf("expected fallback openFolder(%q), got %v", specialDir, openedFolders)
	}

	// Missing both file and parent should fail cleanly.
	missingBoth := filepath.Join(root, "no-such-dir", "no-such-file.txt")
	if err := RevealInExplorer(missingBoth); err == nil {
		t.Fatal("expected error when both file and parent directory are missing")
	}

	// Relative path or embedded quote must be rejected.
	if err := RevealInExplorer(`relative\file.txt`); err == nil {
		t.Fatal("expected error for relative path")
	}
	if err := RevealInExplorer(`C:\bad"quote\file.txt`); err == nil {
		t.Fatal("expected error for embedded quote")
	}
}

func TestOpenLocalFile(t *testing.T) {
	origOpen := openLocalFileFunc
	defer func() { openLocalFileFunc = origOpen }()

	var openedPath string
	openLocalFileFunc = func(cleanPath string) error {
		openedPath = cleanPath
		return nil
	}

	root := t.TempDir()
	filePath := filepath.Join(root, "[qa111abc] 文档.pdf")
	if err := os.WriteFile(filePath, []byte("%PDF"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := OpenLocalFile(filePath); err != nil {
		t.Fatalf("OpenLocalFile failed: %v", err)
	}
	if openedPath != filepath.Clean(filePath) {
		t.Fatalf("expected %q, got %q", filepath.Clean(filePath), openedPath)
	}

	// Reject directory, missing file, and relative path.
	if err := OpenLocalFile(root); err == nil {
		t.Fatal("OpenLocalFile should reject a directory")
	}
	if err := OpenLocalFile(filepath.Join(root, "missing.pdf")); err == nil {
		t.Fatal("OpenLocalFile should reject missing file")
	}
	if err := OpenLocalFile("relative.pdf"); err == nil {
		t.Fatal("OpenLocalFile should reject relative path")
	}
}

func TestDiskFreeSpace(t *testing.T) {
	root := t.TempDir()
	freeExisting, err := DiskFreeSpace(root)
	if err != nil {
		t.Fatalf("DiskFreeSpace(%q) failed: %v", root, err)
	}
	if freeExisting == 0 {
		t.Fatal("expected non-zero free bytes on temp volume")
	}

	// Nonexistent nested path should walk up to existing ancestor.
	nested := filepath.Join(root, "not-created", "sub", "leaf")
	freeNested, err := DiskFreeSpace(nested)
	if err != nil {
		t.Fatalf("DiskFreeSpace(%q) failed: %v", nested, err)
	}
	if freeNested == 0 {
		t.Fatal("expected non-zero free bytes for nested nonexistent path")
	}

	if _, err := DiskFreeSpace(""); err == nil {
		t.Fatal("expected error for empty path")
	}
}

func TestDetectSystemProxyFormats(t *testing.T) {
	origRead := readSystemProxyFunc
	defer func() { readSystemProxyFunc = origRead }()

	cases := []struct {
		name    string
		enabled bool
		server  string
		readErr error
		want    string
		wantErr bool
	}{
		{name: "disabled", enabled: false, server: "127.0.0.1:7890", want: ""},
		{name: "enabled empty", enabled: true, server: "   ", want: ""},
		{name: "host port", enabled: true, server: "127.0.0.1:7890", want: "http://127.0.0.1:7890"},
		{name: "ipv6 host port", enabled: true, server: "[::1]:7890", want: "http://[::1]:7890"},
		{name: "trailing semicolon", enabled: true, server: "127.0.0.1:7890;", want: "http://127.0.0.1:7890"},
		{name: "explicit http", enabled: true, server: "http://127.0.0.1:7890", want: "http://127.0.0.1:7890"},
		{name: "explicit https", enabled: true, server: "https://proxy.corp:8443", want: "https://proxy.corp:8443"},
		{name: "explicit socks5", enabled: true, server: "socks5://127.0.0.1:1080", want: "socks5://127.0.0.1:1080"},
		{name: "socks normalized to socks5", enabled: true, server: "socks://127.0.0.1:1080", want: "socks5://127.0.0.1:1080"},
		{
			name:    "per-protocol prefers https as http connect",
			enabled: true,
			server:  "http=127.0.0.1:7890;https=127.0.0.1:7891;ftp=127.0.0.1:21",
			want:    "http://127.0.0.1:7891",
		},
		{
			name:    "per-protocol preserves explicit https scheme",
			enabled: true,
			server:  "https=https://proxy.corp:8443;http=http://proxy.corp:8080",
			want:    "https://proxy.corp:8443",
		},
		{
			name:    "per-protocol http only",
			enabled: true,
			server:  "http=127.0.0.1:8080;ftp=127.0.0.1:21",
			want:    "http://127.0.0.1:8080",
		},
		{
			name:    "per-protocol socks only",
			enabled: true,
			server:  "socks=127.0.0.1:1080",
			want:    "socks5://127.0.0.1:1080",
		},
		{
			name:    "per-protocol ftp only ignored",
			enabled: true,
			server:  "ftp=127.0.0.1:21",
			want:    "",
		},
		{name: "invalid scheme", enabled: true, server: "ftp://127.0.0.1:21", wantErr: true},
		{name: "invalid port", enabled: true, server: "127.0.0.1:99999", wantErr: true},
		{name: "registry read error", readErr: errors.New("access denied"), wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			readSystemProxyFunc = func() (bool, string, error) {
				return tc.enabled, tc.server, tc.readErr
			}
			got, err := DetectSystemProxy()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWindowsManifestHasLongPathAware(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("build", "windows", "wails.exe.manifest"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	type windowsSettings struct {
		LongPathAware string `xml:"longPathAware"`
	}
	type application struct {
		Settings windowsSettings `xml:"windowsSettings"`
	}
	type assembly struct {
		App application `xml:"application"`
	}
	var parsed assembly
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("manifest is not valid XML: %v", err)
	}
	if strings.TrimSpace(parsed.App.Settings.LongPathAware) != "true" {
		t.Fatalf("expected longPathAware=true, got %q", parsed.App.Settings.LongPathAware)
	}
}
