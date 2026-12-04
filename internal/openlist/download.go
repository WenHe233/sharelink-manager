// SPDX-License-Identifier: AGPL-3.0-only
package openlist

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	downloadChunkSize int64 = 16 << 20
	syncInterval      int64 = 64 << 20
)

func localFileError(action string, err error) error {
	return &cloud.TransferError{
		Kind:    "local",
		Message: fmt.Sprintf("%s失败，请检查下载目录权限与磁盘空间：%v", action, err),
		Cause:   err,
	}
}

func (c *Client) fetchFileInfo(ctx context.Context, n cloud.Node) (dlURL string, h hashInfo, err error) {
	var rd remoteData
	if n.RemoteData != "" {
		_ = json.Unmarshal([]byte(n.RemoteData), &rd)
	}
	fullPath := rd.FullPath
	if fullPath == "" {
		fullPath = c.fullRemotePath(n.Path)
	}
	var obj fsObject
	if err := c.postJSON(ctx, "/api/fs/get", map[string]any{
		"path":     fullPath,
		"password": c.Password,
	}, &obj); err != nil {
		return "", hashInfo{}, err
	}
	if obj.IsDir {
		return "", hashInfo{}, errors.New("目标节点是目录而非文件")
	}
	if obj.Size != n.Size {
		return "", hashInfo{}, &cloud.TransferError{Kind: "changed", Message: "远端文件大小已变化，请更新索引后重新加入下载"}
	}
	h = obj.hashes()
	if h.SHA256 == "" {
		h.SHA256 = rd.SHA256
	}
	if h.SHA1 == "" {
		h.SHA1 = rd.SHA1
	}
	if h.MD5 == "" {
		h.MD5 = rd.MD5
	}
	if rd.SHA256 != "" && h.SHA256 != "" && !strings.EqualFold(rd.SHA256, h.SHA256) {
		return "", h, &cloud.TransferError{Kind: "changed", Message: "远端文件内容已变化，请更新索引后重新加入下载"}
	}
	rawURL := strings.TrimSpace(obj.RawURL)
	if rawURL == "" {
		rawURL = c.Link.Origin + "/d" + escapePathSegments(fullPath)
		sign := obj.Sign
		if sign == "" {
			sign = rd.Sign
		}
		if sign != "" {
			rawURL += "?sign=" + url.QueryEscape(sign)
		}
	} else if strings.HasPrefix(rawURL, "/") {
		rawURL = c.Link.Origin + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", h, errors.New("OpenList / AList 未返回有效的下载地址")
	}
	return u.String(), h, nil
}

func (c *Client) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	limiter := cloud.DownloadLimiter(options)
	verifyProgress := cloud.DownloadVerifyProgress(options)
	if progress == nil {
		progress = func(int64, bool) {}
	}

	dlURL, hashes, err := c.fetchFileInfo(ctx, n)
	if err != nil {
		return "", err
	}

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
		return "", errors.New("下载临时文件无效，请移除任务后重新添加")
	}
	offset := stat.Size()
	progress(offset, false)
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return "", localFileError("定位下载临时文件写入位置", err)
	}

	h := *c.HTTP
	h.Timeout = 0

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
	refreshed := false
	for offset < n.Size {
		start := offset
		end := min(offset+downloadChunkSize, n.Size) - 1
		requestCtx, cancel := context.WithCancel(ctx)
		idle := time.AfterFunc(2*time.Minute, cancel)
		req, e := http.NewRequestWithContext(requestCtx, http.MethodGet, dlURL, nil)
		if e != nil {
			idle.Stop()
			cancel()
			_ = flushIfDirty()
			return "", errors.New("下载地址无效")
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
				return "", cloud.NetworkError(ctx, e, "下载连接中断，请稍后继续")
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
			dlURL, hashes, e = c.fetchFileInfo(ctx, n)
			if e != nil {
				_ = flushIfDirty()
				return "", e
			}
			continue
		}
		status := resp.StatusCode
		retryAfter := resp.Header.Get("Retry-After")
		idle.Stop()

		if status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound {
			resp.Body.Close()
			cancel()
			if refreshed {
				_ = flushIfDirty()
				return "", c.apiError(status, "", retryAfter)
			}
			refreshed = true
			dlURL, hashes, err = c.fetchFileInfo(ctx, n)
			if err != nil {
				_ = flushIfDirty()
				return "", err
			}
			continue
		}
		if status == http.StatusTooManyRequests || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout {
			resp.Body.Close()
			cancel()
			if deadline := cloud.RetryAfter(retryAfter, time.Now()); deadline > time.Now().Unix() {
				_ = flushIfDirty()
				return "", c.apiError(status, "", retryAfter)
			}
			if failures >= 2 {
				_ = flushIfDirty()
				return "", c.apiError(status, "", retryAfter)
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
			cr := resp.Header.Get("Content-Range")
			expectedFull := fmt.Sprintf("bytes %d-%d/%d", start, end, n.Size)
			expectedWild := fmt.Sprintf("bytes %d-%d/*", start, end)
			if cr != expectedFull && cr != expectedWild {
				resp.Body.Close()
				cancel()
				_ = flushIfDirty()
				return "", errors.New("下载服务器返回了错误的续传范围")
			}
		case http.StatusOK:
			if resp.ContentLength >= 0 && resp.ContentLength != n.Size {
				resp.Body.Close()
				cancel()
				_ = flushIfDirty()
				return "", &cloud.TransferError{Kind: "changed", Message: "远端文件大小已变化，请更新索引后重新加入下载"}
			}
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
			resp.Body.Close()
			cancel()
			_ = flushIfDirty()
			return "", c.apiError(status, "", retryAfter)
		}

		readErr := cloud.CopyPayload(ctx, resp.Body, f, want, limiter, cancel, func(nread int64) { offset += nread; progress(offset, false) })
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
			dlURL, hashes, err = c.fetchFileInfo(ctx, n)
			if err != nil {
				_ = flushIfDirty()
				return "", err
			}
			continue
		}
		if offset-lastSynced >= syncInterval {
			if err = flushIfDirty(); err != nil {
				return "", err
			}
		}
		failures = 0
		refreshed = false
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
		return "", errors.New("下载文件长度不匹配")
	}

	verification, err := verifyFileHash(ctx, f, n.Size, hashes, verifyProgress)
	if err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", localFileError("写入最终文件到磁盘", err)
	}
	return verification, nil
}

func verifyFileHash(ctx context.Context, f *os.File, size int64, h hashInfo, verifyProgress func(done, total int64)) (string, error) {
	var hasher hash.Hash
	var label, expected string
	switch {
	case h.SHA256 != "":
		hasher = sha256.New()
		label = "SHA-256 与长度"
		expected = strings.ToLower(h.SHA256)
	case h.SHA1 != "":
		hasher = sha1.New()
		label = "SHA-1 与长度"
		expected = strings.ToLower(h.SHA1)
	case h.MD5 != "":
		hasher = md5.New()
		label = "MD5 与长度"
		expected = strings.ToLower(h.MD5)
	default:
		if verifyProgress != nil {
			verifyProgress(size, size)
		}
		return "长度校验（服务端未提供散列）", nil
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
	if strings.ToLower(hex.EncodeToString(hasher.Sum(nil))) != expected {
		return "", &cloud.TransferError{Kind: "integrity", Message: "文件完整性校验失败，请移除任务后重新下载"}
	}
	return label, nil
}
