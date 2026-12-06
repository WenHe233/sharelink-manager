package mega

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParsePublicFolderLinks(t *testing.T) {
	canonical := "https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA"
	for _, input := range []string{canonical, "mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA", canonical + "/file/ijklmnop", "https://mega.co.nz/#F!abcdefgh!AAAAAAAAAAAAAAAAAAAAAA!ijklmnop"} {
		link, err := ParseLink(input)
		if err != nil || link.URL != canonical {
			t.Fatalf("%s: %+v %v", input, link, err)
		}
	}
	for _, input := range []string{"https://evil.example/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA", "https://mega.nz/file/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA", "https://mega.nz/folder/abcdefgh", "https://mega.nz/folder/abcdefgh#wrong", "https://mega.nz@evil.example/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA", "https://mega.nz:444/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA", "javascript:alert(1)"} {
		if _, err := ParseLink(input); err == nil {
			t.Fatalf("accepted invalid link: %s", input)
		}
	}
}

func TestStreamedRetryRewindsToAESBlock(t *testing.T) {
	plain, key := fixture()
	block, _ := nodeCipher(key)
	ciphertext := make([]byte, len(plain))
	cipher.NewCTR(block, make([]byte, 16)).XORKeyStream(ciphertext, plain)
	starts := make(chan int64, 4)
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"g": server.URL + "/data", "s": len(plain)}})
			return
		}
		var start, end int64
		_, _ = fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/data/"), "%d-%d", &start, &end)
		starts <- start
		if start == 0 {
			_, _ = w.Write(ciphertext[:60007])
			return
		}
		_, _ = w.Write(ciphertext[start : end+1])
	}))
	defer server.Close()
	client, _ := NewClient("")
	client.HTTP, client.Endpoint = server.Client(), server.URL
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	node := Node{ID: "file0001", Size: int64(len(plain)), Key: base64.RawURLEncoding.EncodeToString(key)}
	progress := []int64{}
	err = client.Download(context.Background(), "abcdefgh", node, root, "stream.part", func(n int64, _ bool) { progress = append(progress, n) })
	if err != nil {
		t.Fatal(err)
	}
	if <-starts != 0 || <-starts != 60000 {
		t.Fatal("streamed retry ignored AES alignment")
	}
	data, _ := root.ReadFile("stream.part")
	if !bytes.Equal(data, plain) || len(progress) < 6 {
		t.Fatal("stream output or incremental progress differs")
	}
}

func TestMEGALimitWaitCanBeCanceled(t *testing.T) {
	plain, key := fixture()
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"g": server.URL + "/data", "s": len(plain)}})
			return
		}
		_, _ = w.Write(make([]byte, len(plain)))
	}))
	defer server.Close()
	client, _ := NewClient("")
	client.HTTP, client.Endpoint = server.Client(), server.URL
	root, _ := os.OpenRoot(t.TempDir())
	defer root.Close()
	limit := cloud.NewBandwidthLimiter(1)
	_ = limit.WaitN(context.Background(), cloud.BandwidthBurst)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- client.Download(ctx, "abcdefgh", Node{ID: "file0001", Size: int64(len(plain)), Key: base64.RawURLEncoding.EncodeToString(key)}, root, "limit.part", nil, cloud.DownloadOptions{Limiter: limit})
	}()
	select {
	case err := <-done:
		t.Fatal("download did not use limiter", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("MEGA limiter ignored pause")
	}
}

// Published interoperability vector from MEGAJS test/verify.test.mjs.
func fixture() ([]byte, []byte) {
	data := make([]byte, 151511)
	for i := range data {
		data[i] = byte(i % 255)
	}
	key, _ := base64.RawURLEncoding.DecodeString("AAAAAAAAAABnFCfbJFwAxwAAAAAAAAAAZxQn2yRcAMc")
	return data, key
}
func TestVerifyInteroperabilityAndCorruption(t *testing.T) {
	data, key := fixture()
	if err := Verify(context.Background(), bytes.NewReader(data), key, int64(len(data))); err != nil {
		t.Fatal(err)
	}
	data[51000] ^= 1
	if err := Verify(context.Background(), bytes.NewReader(data), key, int64(len(data))); err == nil {
		t.Fatal("corruption not detected")
	}
	if err := Verify(context.Background(), bytes.NewReader(data[:100]), key, int64(len(data))); err == nil {
		t.Fatal("truncated file accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(Verify(ctx, bytes.NewReader(data), key, int64(len(data))), context.Canceled) {
		t.Fatal("verification ignored cancellation")
	}
}

func encryptedNode(id, parent, name string, directory bool, shareKey []byte) map[string]any {
	key := make([]byte, 32)
	kind := 0
	if directory {
		key = key[:16]
		kind = 1
	}
	attrs, _ := json.Marshal(map[string]string{"n": name})
	attrs = append([]byte("MEGA"), attrs...)
	attrs = append(attrs, make([]byte, (16-len(attrs)%16)%16)...)
	block, _ := aes.NewCipher(make([]byte, 16))
	cipher.NewCBCEncrypter(block, make([]byte, 16)).CryptBlocks(attrs, attrs)
	share, _ := aes.NewCipher(shareKey)
	for i := 0; i < len(key); i += 16 {
		share.Encrypt(key[i:i+16], key[i:i+16])
	}
	return map[string]any{"h": id, "p": parent, "a": base64.RawURLEncoding.EncodeToString(attrs), "k": "rootnode:" + base64.RawURLEncoding.EncodeToString(key), "t": kind, "s": int64(12), "ts": 12345}
}

func TestScanEncryptedFolderTree(t *testing.T) {
	share := make([]byte, 16)
	nodes := []map[string]any{encryptedNode("rootnode", "external", "学习资料", true, share), encryptedNode("subfoldr", "rootnode", "中文目录", true, share), encryptedNode("file0001", "subfoldr", "教程.pdf", false, share)}
	nodes[2]["k"] = "someone:AAAAAAAAAAAAAAAAAAAAAA/" + nodes[2]["k"].(string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("n") != "abcdefgh" {
			t.Error("missing public folder handle")
		}
		_ = json.NewEncoder(w).Encode([]any{map[string]any{"f": nodes}})
	}))
	defer server.Close()
	c, _ := NewClient("")
	c.Endpoint = server.URL
	link, _ := ParseLink("https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA")
	folder, err := c.Scan(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	if folder.Name != "学习资料" || len(folder.Nodes) != 2 || folder.Nodes[1].Path != "中文目录/教程.pdf" {
		t.Fatalf("unexpected tree: %+v", folder)
	}
	savedAttrs := nodes[1]["a"]
	nodes[1]["a"] = "bad-attributes"
	partial, err := c.Scan(context.Background(), link)
	if err != nil || partial.Unreadable != 2 || len(partial.Nodes) != 0 {
		t.Fatalf("partial tree handling: %+v %v", partial, err)
	}
	nodes[1]["a"] = savedAttrs
	link.Key[0] = 1
	if _, err = c.Scan(context.Background(), link); err == nil {
		t.Fatal("accepted incorrect share key")
	}
	link.Key[0] = 0
	nodes[1]["p"] = "file0001"
	if _, err = c.Scan(context.Background(), link); err == nil {
		t.Fatal("accepted cyclic/invalid tree")
	}
}

func TestDownloadResumesAndVerifies(t *testing.T) {
	plain, key := fixture()
	block, _ := nodeCipher(key)
	ciphertext := make([]byte, len(plain))
	cipher.NewCTR(block, make([]byte, 16)).XORKeyStream(ciphertext, plain)
	for _, scenario := range []string{"resume", "corrupt", "quota", "short"} {
		t.Run(scenario, func(t *testing.T) {
			var server *httptest.Server
			var firstOffset int64 = -1
			server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					_ = json.NewEncoder(w).Encode([]any{map[string]any{"g": server.URL + "/data", "s": len(plain)}})
					return
				}
				if scenario == "quota" {
					w.Header().Set("X-Mega-Time-Left", "120")
					w.WriteHeader(509)
					return
				}
				var start, end int64
				_, _ = fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/data/"), "%d-%d", &start, &end)
				if firstOffset < 0 {
					firstOffset = start
				}
				out := append([]byte(nil), ciphertext[start:end+1]...)
				if scenario == "corrupt" {
					out[len(out)-1] ^= 1
				}
				if scenario == "short" {
					out = out[:len(out)/2]
				}
				_, _ = w.Write(out)
			}))
			defer server.Close()
			client, _ := NewClient("")
			client.HTTP = server.Client()
			client.Endpoint = server.URL
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if scenario == "resume" {
				f, _ := root.Create("test.part")
				_, _ = f.Write(plain[:60007])
				f.Close()
			}
			node := Node{ID: "file0001", Size: int64(len(plain)), Key: base64.RawURLEncoding.EncodeToString(key)}
			var done int64
			var verifying bool
			err = client.Download(context.Background(), "abcdefgh", node, root, "test.part", func(n int64, v bool) { done = n; verifying = v })
			if scenario != "resume" {
				if err == nil {
					t.Fatal("expected failure")
				}
				if scenario == "quota" {
					var quota *QuotaError
					if !errors.As(err, &quota) || quota.RetryAfter != 120 {
						t.Fatal(err)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if firstOffset != 60000 {
				t.Fatalf("resume offset=%d", firstOffset)
			}
			f, _ := root.Open("test.part")
			data, _ := io.ReadAll(f)
			f.Close()
			if !bytes.Equal(data, plain) || done != int64(len(plain)) || !verifying {
				t.Fatal("download verification mismatch")
			}
		})
	}
}

func TestAPIErrorsAndCancellation(t *testing.T) {
	for _, code := range []int{-9, -17, -401} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, code) }))
			defer server.Close()
			c, _ := NewClient("")
			c.Endpoint = server.URL
			var result any
			err := c.request(context.Background(), "abcdefgh", map[string]string{"a": "f"}, &result)
			var apiErr APIError
			if !errors.As(err, &apiErr) || int(apiErr) != code {
				t.Fatal(err)
			}
		})
	}
}

func TestHashcashChallenge(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 48))
	answer, err := solveHashcash(context.Background(), "1:255:0:"+token)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(answer, ":")
	if len(parts) != 3 || parts[1] != token {
		t.Fatal("invalid response")
	}
	nonce, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(nonce) != 4 {
		t.Fatal("invalid nonce")
	}
	message := make([]byte, 4+48*262144)
	copy(message, nonce)
	sum := sha256.Sum256(message)
	if binary.BigEndian.Uint32(sum[:4]) > uint32(127<<24) {
		t.Fatal("proof does not meet threshold")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = solveHashcash(ctx, "1:255:0:"+token); !errors.Is(err, context.Canceled) {
		t.Fatal("proof ignored cancellation")
	}
	if _, err = solveHashcash(context.Background(), "1:999:0:"+token); err == nil {
		t.Fatal("accepted invalid challenge")
	}
}

func TestHashcashTimeoutIsRetryableAndRequestDoesNotSleepAfterSolve(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 48))
	origTimeout := hashcashTimeout
	hashcashTimeout = 1 * time.Nanosecond
	_, err := solveHashcash(context.Background(), "1:0:0:"+token)
	hashcashTimeout = origTimeout
	kind, retryable, _ := cloud.Failure(err)
	if kind != "timeout" || !retryable {
		t.Fatalf("expected retryable timeout TransferError, got kind=%s retryable=%v err=%v", kind, retryable, err)
	}

	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("X-Hashcash", "1:255:0:"+token)
			w.WriteHeader(http.StatusPaymentRequired)
			return
		}
		if r.Header.Get("X-Hashcash") == "" {
			t.Error("missing solved X-Hashcash header on follow-up request")
		}
		_ = json.NewEncoder(w).Encode([]any{map[string]any{"g": "https://example.com/file", "s": 10}})
	}))
	defer server.Close()

	c, err := NewClient("")
	if err != nil {
		t.Fatal(err)
	}
	c.Endpoint = server.URL
	start := time.Now()
	u, sz, err := c.DownloadURL(context.Background(), "abcdefgh", "file0001")
	elapsed := time.Since(start)
	if err != nil || u != "https://example.com/file" || sz != 10 {
		t.Fatalf("hashcash follow-up failed: u=%s sz=%d err=%v", u, sz, err)
	}
	if calls != 2 || elapsed >= 1500*time.Millisecond {
		t.Fatalf("expected fast follow-up without 2s retry sleep: calls=%d elapsed=%v", calls, elapsed)
	}
}

func TestScanInlineRetryAfterAndDownloadImmediateCooldown(t *testing.T) {
	share := make([]byte, 16)
	nodes := []map[string]any{
		encryptedNode("rootnode", "external", "测试目录", true, share),
		encryptedNode("file0001", "rootnode", "a.txt", false, share),
	}
	var attempts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			// Short Retry-After (~1s)
			target := time.Now().UTC().Truncate(time.Second).Add(1 * time.Second)
			if !target.After(time.Now()) {
				target = target.Add(time.Second)
			}
			w.Header().Set("Retry-After", target.Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode([]any{map[string]any{"f": nodes}})
	}))
	defer server.Close()

	c, _ := NewClient("")
	c.Endpoint = server.URL
	link, _ := ParseLink("https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA")
	folder, err := c.Scan(context.Background(), link)
	if err != nil || len(folder.Nodes) != 1 || attempts != 2 {
		t.Fatalf("expected Scan to wait out short Retry-After inline: attempts=%d nodes=%d err=%v", attempts, len(folder.Nodes), err)
	}
	if folder.Nodes[0].URL != "https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA/file/file0001" {
		t.Fatalf("unexpected node URL: %s", folder.Nodes[0].URL)
	}

	// DownloadURL has no inline retry budget -> returns TransferError{NotBefore} immediately!
	attempts = 0
	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server2.Close()
	c.Endpoint = server2.URL
	_, _, err = c.DownloadURL(context.Background(), "abcdefgh", "file0001")
	kind, retryable, notBefore := cloud.Failure(err)
	if kind != "throttled" || !retryable || notBefore <= time.Now().Unix() || attempts != 1 {
		t.Fatalf("expected immediate throttled cooldown on DownloadURL: kind=%s retry=%v notBefore=%d attempts=%d err=%v", kind, retryable, notBefore, attempts, err)
	}
}

func TestDownloadReportsVerifyProgressAndTransportPool(t *testing.T) {
	c1, err := NewClient("http://127.0.0.1:7890")
	if err != nil {
		t.Fatal(err)
	}
	c2, err := NewClient("http://127.0.0.1:7890")
	if err != nil {
		t.Fatal(err)
	}
	if c1.HTTP.Transport != c2.HTTP.Transport {
		t.Fatal("expected MEGA clients with same proxy to share pooled transport")
	}

	plain, key := fixture()
	block, _ := nodeCipher(key)
	ciphertext := make([]byte, len(plain))
	cipher.NewCTR(block, make([]byte, 16)).XORKeyStream(ciphertext, plain)
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"g": server.URL + "/data", "s": len(plain)}})
			return
		}
		var start, end int64
		_, _ = fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/data/"), "%d-%d", &start, &end)
		_, _ = w.Write(ciphertext[start : end+1])
	}))
	defer server.Close()

	c, _ := NewClient("")
	c.HTTP, c.Endpoint = server.Client(), server.URL
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	node := Node{ID: "file0001", Size: int64(len(plain)), Key: base64.RawURLEncoding.EncodeToString(key)}
	var vCalls int
	var lastDone, lastTotal int64
	err = c.Download(context.Background(), "abcdefgh", node, root, "vp.part", nil, cloud.DownloadOptions{
		VerifyProgress: func(done, total int64) {
			vCalls++
			lastDone, lastTotal = done, total
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if vCalls < 2 || lastDone != int64(len(plain)) || lastTotal != int64(len(plain)) {
		t.Fatalf("unexpected verify progress callbacks: calls=%d done=%d total=%d", vCalls, lastDone, lastTotal)
	}
}

func TestScanOmitsCacheFlagAndCatchesUpSC(t *testing.T) {
	share := make([]byte, 16)
	root := encryptedNode("rootnode", "external", "书库", true, share)
	oldDir := encryptedNode("olddir01", "rootnode", "待删目录", true, share)
	oldChild := encryptedNode("oldfile1", "olddir01", "将被级联删除.epub", false, share)
	renameFile := encryptedNode("renfile1", "rootnode", "旧名称.epub", false, share)
	renamedNode := encryptedNode("renfile1", "rootnode", "新名称.epub", false, share)
	addedDir := encryptedNode("newdir01", "rootnode", "谁是我的命定百合！？", true, share)
	addedFile := encryptedNode("newfile1", "newdir01", "谁是我的命定百合！？ 01.epub", false, share)

	var gotCSPayload map[string]any
	var scCalls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cs":
			var reqs []map[string]any
			if err := json.NewDecoder(r.Body).Decode(&reqs); err != nil || len(reqs) != 1 {
				t.Errorf("invalid /cs body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			gotCSPayload = reqs[0]
			_ = json.NewEncoder(w).Encode([]any{map[string]any{
				"gen": "p       ",
				"sn":  "sn-page-1",
				"f":   []map[string]any{root, oldDir, oldChild, renameFile},
			}})
		case "/sc":
			sn := r.URL.Query().Get("sn")
			scCalls = append(scCalls, sn)
			if r.URL.Query().Get("n") != "abcdefgh" {
				t.Errorf("missing folder handle on /sc: %s", r.URL.RawQuery)
			}
			switch sn {
			case "sn-page-1":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"sn": "sn-page-2",
					"a": []map[string]any{
						{"a": "t", "t": map[string]any{"f": []map[string]any{addedDir, addedFile}}},
						{"a": "u", "n": "renfile1", "at": renamedNode["a"], "ts": 1796000000},
						{"a": "d", "n": "olddir01"},
					},
				})
			case "sn-page-2":
				_ = json.NewEncoder(w).Encode(map[string]any{"w": "http://w.api.mega.co.nz/done"})
			default:
				t.Errorf("unexpected sn: %s", sn)
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	c, err := NewClient("")
	if err != nil {
		t.Fatal(err)
	}
	c.Endpoint = server.URL + "/cs"
	link, _ := ParseLink("https://mega.nz/folder/abcdefgh#AAAAAAAAAAAAAAAAAAAAAA")
	folder, err := c.Scan(context.Background(), link)
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if _, hasCA := gotCSPayload["ca"]; hasCA {
		t.Fatalf("expected /cs scan request to omit ca flag, got: %#v", gotCSPayload)
	}
	if gotCSPayload["a"] != "f" || gotCSPayload["c"] != float64(1) || gotCSPayload["r"] != float64(1) {
		t.Fatalf("unexpected /cs payload: %#v", gotCSPayload)
	}
	if len(scCalls) != 2 || scCalls[0] != "sn-page-1" || scCalls[1] != "sn-page-2" {
		t.Fatalf("unexpected /sc sequence: %#v", scCalls)
	}
	paths := make([]string, 0, len(folder.Nodes))
	var renamedTS int64
	for _, n := range folder.Nodes {
		paths = append(paths, n.Path)
		if n.ID == "renfile1" {
			renamedTS = n.Modified
		}
	}
	want := []string{"新名称.epub", "谁是我的命定百合！？", "谁是我的命定百合！？/谁是我的命定百合！？ 01.epub"}
	if strings.Join(paths, "|") != strings.Join(want, "|") {
		t.Fatalf("unexpected nodes after /sc catch-up:\ngot:  %#v\nwant: %#v", paths, want)
	}
	if renamedTS != 1796000000 {
		t.Fatalf("expected updated ts=1796000000, got %d", renamedTS)
	}
}
