package tray

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestBuildMenuEntriesOrderAndState(t *testing.T) {
	noop := func() {}
	entries := buildMenuEntries(Callbacks{
		OnShow:          noop,
		OnPauseAll:      noop,
		OnResumeAll:     nil,
		OnCheckWatches:  noop,
		OnOpenDownloads: noop,
		OnExit:          noop,
	})

	type expected struct {
		label     string
		separator bool
		enabled   bool
	}
	want := []expected{
		{label: "显示窗口", enabled: true},
		{separator: true},
		{label: "全部暂停", enabled: true},
		{label: "全部继续", enabled: false},
		{label: "立即检查监控", enabled: true},
		{separator: true},
		{label: "打开下载目录", enabled: true},
		{separator: true},
		{label: "退出", enabled: true},
	}

	if len(entries) != len(want) {
		t.Fatalf("menu entry count = %d, want %d", len(entries), len(want))
	}
	for i, w := range want {
		got := entries[i]
		if got.separator != w.separator || got.label != w.label || (!w.separator && got.enabled != w.enabled) {
			t.Fatalf("entry[%d] = %+v, want %+v", i, got, w)
		}
	}
}

func TestCallbacksLegacyAndExtendedPrecedence(t *testing.T) {
	var hit string
	legacy := Callbacks{
		Show:          func() { hit = "legacy-show" },
		OpenDownloads: func() { hit = "legacy-open" },
		Exit:          func() { hit = "legacy-exit" },
	}
	legacy.show()()
	if hit != "legacy-show" {
		t.Fatalf("legacy show got %q", hit)
	}
	legacy.openDownloads()()
	if hit != "legacy-open" {
		t.Fatalf("legacy open got %q", hit)
	}
	legacy.exit()()
	if hit != "legacy-exit" {
		t.Fatalf("legacy exit got %q", hit)
	}

	both := Callbacks{
		Show:            func() { hit = "legacy-show" },
		OnShow:          func() { hit = "new-show" },
		OpenDownloads:   func() { hit = "legacy-open" },
		OnOpenDownloads: func() { hit = "new-open" },
		Exit:            func() { hit = "legacy-exit" },
		OnExit:          func() { hit = "new-exit" },
	}
	both.show()()
	if hit != "new-show" {
		t.Fatalf("OnShow should take precedence, got %q", hit)
	}
	both.openDownloads()()
	if hit != "new-open" {
		t.Fatalf("OnOpenDownloads should take precedence, got %q", hit)
	}
	both.exit()()
	if hit != "new-exit" {
		t.Fatalf("OnExit should take precedence, got %q", hit)
	}
}

func TestUTF16TruncationAndSurrogateSafety(t *testing.T) {
	// ASCII truncation at exact limit (127 code units for [128]uint16).
	var tipBuf [128]uint16
	longASCII := strings.Repeat("a", 200)
	n := copyUTF16Into(tipBuf[:], longASCII)
	if n != maxTooltipUnits {
		t.Fatalf("copied %d units, want %d", n, maxTooltipUnits)
	}
	if tipBuf[127] != 0 {
		t.Fatalf("buffer not NUL terminated: tipBuf[127]=%d", tipBuf[127])
	}

	// Surrogate pair boundary: 62 ASCII chars + 1 emoji (2 UTF-16 code units = 64 > 63).
	// Must NOT leave a dangling high surrogate at index 62.
	var titleBuf [64]uint16
	s := strings.Repeat("x", 62) + "🚀tail"
	n = copyUTF16Into(titleBuf[:], s)
	if n != 62 {
		t.Fatalf("surrogate boundary copied %d units, want 62", n)
	}
	if titleBuf[62] != 0 || titleBuf[63] != 0 {
		t.Fatalf("titleBuf not properly NUL-terminated after surrogate trim")
	}
	if decoded := string(utf16.Decode(titleBuf[:n])); decoded != strings.Repeat("x", 62) {
		t.Fatalf("unexpected decoded string %q", decoded)
	}

	// Embedded NUL removal and Chinese truncation at 255 code units.
	var infoBuf [256]uint16
	chinese := "下载\x00完成：" + strings.Repeat("中", 300)
	n = copyUTF16Into(infoBuf[:], chinese)
	if n != maxInfoUnits {
		t.Fatalf("info copied %d units, want %d", n, maxInfoUnits)
	}
	if infoBuf[255] != 0 {
		t.Fatal("infoBuf not NUL terminated")
	}
	decoded := string(utf16.Decode(infoBuf[:n]))
	if strings.ContainsRune(decoded, '\x00') {
		t.Fatal("embedded NUL was not stripped")
	}
	if !strings.HasPrefix(decoded, "下载完成：") {
		t.Fatalf("unexpected decoded prefix: %q", decoded[:15])
	}
}
