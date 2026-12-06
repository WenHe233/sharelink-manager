// SPDX-License-Identifier: AGPL-3.0-only
package onedrive_personal

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/quickxorhash"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const (
	downloadChunkSize int64 = 16 << 20
	syncInterval      int64 = 64 << 20
)

func localFileError(action string, err error) error {
	return cloud.LocalError(err, action+"失败")
}

func (c *Client) fetchItemMetadata(ctx context.Context, n cloud.Node) (driveItem, remoteData, error) {
	var rd remoteData
	if err := json.Unmarshal([]byte(n.RemoteData), &rd); err != nil || rd.ItemID == "" {
		return driveItem{}, rd, errors.New("下载定位信息无效，请重新扫描来源")
	}
	if rd.ShareToken == "" {
		rd.ShareToken = EncodeShareToken(c.Link.URL)
	}
	if rd.Backend == "" {
		rd.Backend = "badger"
	}
	_, useBadger := c.activeBase(rd.Backend)
	endpoint := c.itemEndpoint(rd.Backend, rd.ShareToken, rd.DriveID, rd.ItemID, rd.AuthKey)

	var item driveItem
	if err := c.doJSON(ctx, endpoint, useBadger, &item); err != nil {
		return driveItem{}, rd, err
	}
	if item.Size != n.Size {
		return item, rd, &cloud.TransferError{Kind: "changed", Message: fmt.Sprintf("远端文件大小已变化（索引 %d 字节，远端 %d 字节），请更新索引后重新加入下载", n.Size, item.Size)}
	}
	if n.Version != "" {
		latestVer := contentVersion(item.CTag, item.ETag, item.primaryHash(), item.LastModifiedDateTime, item.Size)
		if latestVer != n.Version {
			return item, rd, &cloud.TransferError{Kind: "changed", Message: "远端文件内容已变化，请更新索引后重新加入下载"}
		}
	}
	dlURL := item.downloadURL()
	u, err := url.Parse(dlURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return item, rd, errors.New("OneDrive 个人版未返回有效的 HTTPS 下载地址")
	}
	return item, rd, nil
}

func (c *Client) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	limiter := cloud.DownloadLimiter(options)
	verifyProgress := cloud.DownloadVerifyProgress(options)
	if progress == nil {
		progress = func(int64, bool) {}
	}

	item, rd, err := c.fetchItemMetadata(ctx, n)
	if err != nil {
		return "", err
	}
	dlURL := item.downloadURL()

	f, err := root.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", localFileError("打开下载临时文件", err)
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		return "", localFileError("读取下载临时文件信息", err)
	}
	if !stat.Mode().IsRegular() || stat.Size() > n.Size {
		return "", &cloud.TransferError{Kind: "local", Message: fmt.Sprintf("下载临时文件无效（本地 %d 字节，索引 %d 字节），请移除任务后重新添加", stat.Size(), n.Size)}
	}
	offset := stat.Size()
	progress(offset, false)
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return "", localFileError("定位下载临时文件写入位置", err)
	}

	h := *c.HTTP
	h.Jar = nil
	h.Timeout = 0
	h.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 8 || req.URL.Scheme != "https" || req.URL.User != nil {
			return errors.New("下载重定向无效")
		}
		return nil
	}

	lastSynced := offset
	flushIfDirty := func() error {
		if offset > lastSynced {
			if err := f.Sync(); err != nil {
				return localFileError("落盘保存下载进度", err)
			}
			lastSynced = offset
		}
		return nil
	}

	failures := 0
	authRefresh := false
	for offset < n.Size {
		start := offset
		end := min(offset+downloadChunkSize, n.Size) - 1
		host := cloud.URLHost(dlURL)
		requestCtx, cancel := context.WithCancel(ctx)
		var headerTimedOut atomic.Bool
		idle := time.AfterFunc(2*time.Minute, func() { headerTimedOut.Store(true); cancel() })
		req, e := http.NewRequestWithContext(requestCtx, http.MethodGet, dlURL, nil)
		if e != nil {
			idle.Stop()
			cancel()
			_ = flushIfDirty()
			return "", &cloud.TransferError{Kind: "protocol", Message: "下载地址无效"}
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		req.Header.Set("User-Agent", userAgent)

		resp, e := h.Do(req)
		if e != nil {
			idle.Stop()
			cancel()
			if ctx.Err() != nil {
				_ = flushIfDirty()
				return "", ctx.Err()
			}
			if failures >= 2 {
				_ = flushIfDirty()
				if headerTimedOut.Load() {
					return "", cloud.HeaderTimeoutError(host, 2*time.Minute)
				}
				return "", cloud.NetworkErrorWithHost(ctx, e, host, "下载连接中断，请稍后继续")
			}
			failures++
			timer := time.NewTimer(time.Duration(failures) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				_ = flushIfDirty()
				return "", ctx.Err()
			case <-timer.C:
			}
			item, rd, e = c.fetchItemMetadata(ctx, n)
			if e != nil {
				_ = flushIfDirty()
				return "", e
			}
			dlURL = item.downloadURL()
			continue
		}
		if resp.Request != nil && resp.Request.URL != nil {
			if rh := cloud.URLHost(resp.Request.URL.String()); rh != "" {
				host = rh
			}
		}
		status := resp.StatusCode
		idle.Stop()
		if status == 401 || status == 403 || status == 404 {
			resp.Body.Close()
			cancel()
			if authRefresh {
				_ = flushIfDirty()
				return "", statusToErrorWithHost(status, resp.Header.Get("Retry-After"), host)
			}
			authRefresh = true
			item, rd, err = c.fetchItemMetadata(ctx, n)
			if err != nil {
				_ = flushIfDirty()
				return "", err
			}
			dlURL = item.downloadURL()
			continue
		}
		if status == 429 || status == 502 || status == 503 || status == 504 {
			delay := resp.Header.Get("Retry-After")
			resp.Body.Close()
			cancel()
			if deadline := cloud.RetryAfter(delay, time.Now()); deadline > time.Now().Unix() {
				_ = flushIfDirty()
				return "", statusToErrorWithHost(status, delay, host)
			}
			if failures >= 2 {
				_ = flushIfDirty()
				return "", statusToErrorWithHost(status, delay, host)
			}
			failures++
			timer := time.NewTimer(time.Duration(failures) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				_ = flushIfDirty()
				return "", ctx.Err()
			case <-timer.C:
			}
			continue
		}

		want := end - start + 1
		switch status {
		case http.StatusPartialContent:
			expected := fmt.Sprintf("bytes %d-%d/%d", start, end, n.Size)
			if got := resp.Header.Get("Content-Range"); got != expected {
				resp.Body.Close()
				cancel()
				_ = flushIfDirty()
				return "", &cloud.TransferError{Kind: "protocol", Message: fmt.Sprintf("下载服务器返回了错误的续传范围（节点 %s，预期 %s，实际 %q）", host, expected, got)}
			}
		case http.StatusOK:
			if err = f.Truncate(0); err == nil {
				_, err = f.Seek(0, io.SeekStart)
			}
			if err != nil {
				resp.Body.Close()
				cancel()
				return "", localFileError("重置下载临时文件", err)
			}
			offset = 0
			lastSynced = 0
			want = n.Size
			progress(0, false)
		default:
			retryAfter := resp.Header.Get("Retry-After")
			resp.Body.Close()
			cancel()
			_ = flushIfDirty()
			return "", statusToErrorWithHost(status, retryAfter, host)
		}

		readErr := cloud.CopyPayloadForHost(ctx, host, resp.Body, f, want, limiter, cancel, func(nread int64) { offset += nread; progress(offset, false) })
		resp.Body.Close()
		cancel()
		if readErr != nil {
			if ctx.Err() != nil {
				_ = flushIfDirty()
				return "", ctx.Err()
			}
			if offset == n.Size {
				_ = flushIfDirty()
				return "", readErr
			}
			if _, retryable, _ := cloud.Failure(readErr); !retryable || failures >= 2 {
				_ = flushIfDirty()
				return "", readErr
			}
			failures++
			timer := time.NewTimer(time.Duration(failures) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				_ = flushIfDirty()
				return "", ctx.Err()
			case <-timer.C:
			}
			item, rd, err = c.fetchItemMetadata(ctx, n)
			if err != nil {
				_ = flushIfDirty()
				return "", err
			}
			dlURL = item.downloadURL()
			continue
		}
		if offset-lastSynced >= syncInterval {
			if err = flushIfDirty(); err != nil {
				return "", err
			}
		}
		failures = 0
		authRefresh = false
	}

	progress(offset, true)
	if ctx.Err() != nil {
		_ = flushIfDirty()
		return "", ctx.Err()
	}
	stat, err = f.Stat()
	if err != nil {
		return "", localFileError("读取下载临时文件大小", err)
	}
	if stat.Size() != n.Size {
		return "", &cloud.TransferError{Kind: "integrity", Message: fmt.Sprintf("下载文件长度不匹配（预期 %d 字节，实际 %d 字节）", n.Size, stat.Size())}
	}

	qx := rd.QuickXorHash
	sha1Expected := rd.Sha1Hash
	sha256Expected := rd.Sha256Hash
	if item.File != nil {
		if item.File.Hashes.QuickXorHash != "" {
			qx = item.File.Hashes.QuickXorHash
		}
		if item.File.Hashes.Sha1Hash != "" {
			sha1Expected = item.File.Hashes.Sha1Hash
		}
		if item.File.Hashes.Sha256Hash != "" {
			sha256Expected = item.File.Hashes.Sha256Hash
		}
	}

	verification, err := verifyFileHash(ctx, f, n.Size, qx, sha256Expected, sha1Expected, verifyProgress)
	if err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", localFileError("写入最终校验文件到磁盘", err)
	}
	return verification, nil
}

func verifyFileHash(ctx context.Context, f *os.File, size int64, qx, sha256Hex, sha1Hex string, verifyProgress func(done, total int64)) (string, error) {
	var hasher hash.Hash
	var algo, mode, expected string
	var encode func([]byte) string

	switch {
	case qx != "":
		hasher = quickxorhash.New()
		algo = "QuickXorHash"
		mode = "QuickXorHash 与长度"
		expected = qx
		encode = func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	case sha256Hex != "":
		hasher = sha256.New()
		algo = "SHA-256"
		mode = "SHA-256 与长度"
		expected = strings.ToLower(sha256Hex)
		encode = func(b []byte) string { return strings.ToLower(hex.EncodeToString(b)) }
	case sha1Hex != "":
		hasher = sha1.New()
		algo = "SHA-1"
		mode = "SHA-1 与长度"
		expected = strings.ToLower(sha1Hex)
		encode = func(b []byte) string { return strings.ToLower(hex.EncodeToString(b)) }
	default:
		if verifyProgress != nil {
			verifyProgress(size, size)
		}
		return "长度与内容版本（服务端未提供散列）", nil
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", localFileError("读取下载临时文件进行校验", err)
	}
	if verifyProgress != nil {
		verifyProgress(0, size)
	}
	buf := make([]byte, 256<<10)
	var verified, lastReported int64
	const reportStep int64 = 4 << 20
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		nread, e := f.Read(buf)
		if nread > 0 {
			_, _ = hasher.Write(buf[:nread])
			verified += int64(nread)
			if verifyProgress != nil && (verified-lastReported >= reportStep || verified >= size) {
				verifyProgress(verified, size)
				lastReported = verified
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", localFileError("读取下载临时文件进行校验", e)
		}
	}
	if verifyProgress != nil && lastReported < size {
		verifyProgress(size, size)
	}
	if actual := encode(hasher.Sum(nil)); actual != expected {
		return "", &cloud.TransferError{Kind: "integrity", Message: fmt.Sprintf("%s 校验失败（预期 %s，实际 %s），请移除任务后重新下载", algo, cloud.ShortDigest(expected), cloud.ShortDigest(actual))}
	}
	return mode, nil
}
