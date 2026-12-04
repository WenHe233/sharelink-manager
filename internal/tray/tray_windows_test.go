//go:build windows

package tray

import (
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"
)

func TestWindowsTrayStructLayout(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("Windows x64 release")
	}
	if unsafe.Sizeof(iconData{}) != 976 || unsafe.Sizeof(windowClass{}) != 80 || unsafe.Sizeof(message{}) != 48 {
		t.Fatal("Win32 structure layout mismatch")
	}
}

func TestNativeTrayRestoresAfterTaskbarCreated(t *testing.T) {
	if os.Getenv("SHARELINK_TEST_TRAY") != "1" {
		t.Skip("set SHARELINK_TEST_TRAY=1 in a Windows desktop session")
	}
	states := make(chan error, 1)
	shown := make(chan struct{}, 1)
	taskTray, err := New(Callbacks{StateChanged: func(err error) { states <- err }, Show: func() { shown <- struct{}{} }})
	if err != nil {
		t.Fatal(err)
	}
	defer taskTray.Close()
	if !taskTray.Available() {
		t.Fatal("tray not registered")
	}
	// Remove only this test's icon, then send the broadcast Explorer uses. Other
	// applications and the user's Explorer windows are left untouched.
	data := taskTray.data()
	_, _, _ = notifyIcon.Call(2, uintptr(unsafe.Pointer(&data)))
	_, _, _ = postMessage.Call(taskTray.window.Load(), uintptr(taskTray.taskbarCreated), 0, 0)
	select {
	case err = <-states:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tray did not handle TaskbarCreated")
	}
	if !taskTray.Available() {
		t.Fatal("tray icon was not restored")
	}
	_, _, _ = postMessage.Call(taskTray.window.Load(), trayMessage, 0, 1<<16|0x0400)
	select {
	case <-shown:
	case <-time.After(3 * time.Second):
		t.Fatal("tray activation did not request the main window")
	}
	taskTray.Close()
	if taskTray.Available() || taskTray.window.Load() != 0 {
		t.Fatal("tray resources were not released")
	}
}

func decodeCString(buf []uint16) string {
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	return string(utf16.Decode(buf[:n]))
}

func TestSetTooltipAndShowNotificationPayloadsAndConcurrency(t *testing.T) {
	// Safe no-ops on nil receiver.
	var nilTray *Tray
	nilTray.SetTooltip("ignored")
	nilTray.ShowNotification("title", "body", false)

	var mu sync.Mutex
	type callRecord struct {
		action uintptr
		data   iconData
	}
	var calls []callRecord

	tr := &Tray{
		tooltip: defaultTooltip,
		shellNotify: func(action uintptr, data *iconData) bool {
			mu.Lock()
			calls = append(calls, callRecord{action: action, data: *data})
			mu.Unlock()
			return true
		},
	}
	tr.window.Store(0x1234)
	tr.available.Store(true)

	// SetTooltip with long Chinese + emoji text.
	longTip := "ShareLink Manager - 下载中 3 项 (12.5 MiB/s) " + strings.Repeat("测", 120)
	tr.SetTooltip(longTip)

	// Empty tooltip falls back to defaultTooltip.
	tr.SetTooltip("   ")

	// Info notification with oversized title/body.
	tr.ShowNotification(strings.Repeat("标", 80), strings.Repeat("内", 300), false)
	// Error notification.
	tr.ShowNotification("下载失败", "网络超时，已加入自动重试队列", true)
	// Empty notification is ignored.
	tr.ShowNotification("  ", "  ", false)

	mu.Lock()
	if len(calls) != 4 {
		mu.Unlock()
		t.Fatalf("expected 4 Shell_NotifyIcon calls, got %d", len(calls))
	}

	// 1) Long tooltip call.
	if calls[0].action != nimModify || calls[0].data.Flags != (nifTip|nifShowTip) {
		mu.Unlock()
		t.Fatalf("call[0] action=%d flags=%#x", calls[0].action, calls[0].data.Flags)
	}
	if calls[0].data.Size != uint32(unsafe.Sizeof(iconData{})) {
		mu.Unlock()
		t.Fatalf("call[0] invalid struct size: %d", calls[0].data.Size)
	}
	if calls[0].data.Tip[127] != 0 {
		mu.Unlock()
		t.Fatal("call[0] tip not NUL terminated")
	}
	if len(utf16.Encode([]rune(decodeCString(calls[0].data.Tip[:])))) != maxTooltipUnits {
		mu.Unlock()
		t.Fatalf("call[0] expected %d UTF-16 code units", maxTooltipUnits)
	}

	// 2) Blank tooltip falls back to default.
	if got := decodeCString(calls[1].data.Tip[:]); got != defaultTooltip {
		mu.Unlock()
		t.Fatalf("call[1] tip=%q, want %q", got, defaultTooltip)
	}

	// 3) Info notification truncated safely.
	if calls[2].action != nimModify || calls[2].data.Flags != nifInfo || calls[2].data.InfoFlags != niifInfo {
		mu.Unlock()
		t.Fatalf("call[2] action=%d flags=%#x infoFlags=%#x", calls[2].action, calls[2].data.Flags, calls[2].data.InfoFlags)
	}
	if calls[2].data.Title[63] != 0 || calls[2].data.Info[255] != 0 {
		mu.Unlock()
		t.Fatal("call[2] title or info not NUL terminated")
	}
	if len(utf16.Encode([]rune(decodeCString(calls[2].data.Title[:])))) != maxTitleUnits {
		mu.Unlock()
		t.Fatalf("call[2] title length != %d", maxTitleUnits)
	}
	if len(utf16.Encode([]rune(decodeCString(calls[2].data.Info[:])))) != maxInfoUnits {
		mu.Unlock()
		t.Fatalf("call[2] info length != %d", maxInfoUnits)
	}

	// 4) Error notification uses NIIF_ERROR.
	if calls[3].action != nimModify || calls[3].data.Flags != nifInfo || calls[3].data.InfoFlags != niifError {
		mu.Unlock()
		t.Fatalf("call[3] action=%d flags=%#x infoFlags=%#x", calls[3].action, calls[3].data.Flags, calls[3].data.InfoFlags)
	}
	if decodeCString(calls[3].data.Title[:]) != "下载失败" || decodeCString(calls[3].data.Info[:]) != "网络超时，已加入自动重试队列" {
		mu.Unlock()
		t.Fatalf("call[3] unexpected title/body: %q / %q", decodeCString(calls[3].data.Title[:]), decodeCString(calls[3].data.Info[:]))
	}
	mu.Unlock()

	// Concurrent SetTooltip + ShowNotification safety check.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tr.SetTooltip("下载中...")
			tr.ShowNotification("完成", "文件已完成", i%2 == 1)
		}(i)
	}
	wg.Wait()
}

func TestDispatchMenuChoices(t *testing.T) {
	ch := make(chan string, 6)
	tr := &Tray{
		callbacks: Callbacks{
			OnShow:          func() { ch <- "show" },
			OnPauseAll:      func() { ch <- "pause" },
			OnResumeAll:     func() { ch <- "resume" },
			OnCheckWatches:  func() { ch <- "watches" },
			OnOpenDownloads: func() { ch <- "downloads" },
			OnExit:          func() { ch <- "exit" },
		},
	}

	expected := map[uintptr]string{
		menuIDShow:          "show",
		menuIDPauseAll:      "pause",
		menuIDResumeAll:     "resume",
		menuIDCheckWatches:  "watches",
		menuIDOpenDownloads: "downloads",
		menuIDExit:          "exit",
	}
	for id, want := range expected {
		tr.dispatchMenuChoice(id)
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("choice %d triggered %q, want %q", id, got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("choice %d timed out waiting for %q", id, want)
		}
	}
}
