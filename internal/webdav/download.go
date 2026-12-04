// SPDX-License-Identifier: AGPL-3.0-only
package webdav

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"io"
	"net/http"
	"os"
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

func (c *Client) resolveDownloadTarget(n cloud.Node) (targetURL, expectedETag string, err error) {
	var rd remoteData
	if n.RemoteData != "" {
		_ = json.Unmarshal([]byte(n.RemoteData), &rd)
	}
	rel := rd.RelPath
	if rel == "" {
		rel = n.Path
	}
	if rel == "" {
		return "", "", errors.New("文件缺少 WebDAV 相对路径信息，请重新扫描来源")
	}
	u, err := c.buildURL(rel, false)
	if err != nil {
		return "", "", err
	}
	expectedETag = rd.ETag
	if expectedETag == "" {
		expectedETag = n.Hash
	}
	return u, expectedETag, nil
}

func (c *Client) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	limiter := cloud.DownloadLimiter(options)
	verifyProgress := cloud.DownloadVerifyProgress(options)
	if progress == nil {
		progress = func(int64, bool) {}
	}

	targetURL, expectedETag, err := c.resolveDownloadTarget(n)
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

	var observedETag string
	failures := 0
	for offset < n.Size {
		start := offset
		end := min(offset+downloadChunkSize, n.Size) - 1
		requestCtx, cancel := context.WithCancel(ctx)
		idle := time.AfterFunc(2*time.Minute, cancel)
		req, e := http.NewRequestWithContext(requestCtx, http.MethodGet, targetURL, nil)
		if e != nil {
			idle.Stop()
			cancel()
			_ = flushIfDirty()
			return "", errors.New("下载地址无效")
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		req.Header.Set("User-Agent", userAgent)
		c.applyAuth(req)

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
			continue
		}
		status := resp.StatusCode
		retryAfter := resp.Header.Get("Retry-After")
		idle.Stop()

		if status == http.StatusTooManyRequests || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout {
			resp.Body.Close()
			cancel()
			if deadline := cloud.RetryAfter(retryAfter, time.Now()); deadline > time.Now().Unix() {
				_ = flushIfDirty()
				return "", c.statusError(status, retryAfter)
			}
			if failures >= 2 {
				_ = flushIfDirty()
				return "", c.statusError(status, retryAfter)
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

		if gotETag := cleanETag(resp.Header.Get("ETag")); gotETag != "" {
			if expectedETag != "" && gotETag != expectedETag {
				resp.Body.Close()
				cancel()
				_ = flushIfDirty()
				return "", &cloud.TransferError{Kind: "changed", Message: "远端文件内容已变化，请更新索引后重新加入下载"}
			}
			if observedETag != "" && gotETag != observedETag {
				resp.Body.Close()
				cancel()
				_ = flushIfDirty()
				return "", &cloud.TransferError{Kind: "changed", Message: "下载期间远端文件已变化，请更新索引后重新下载"}
			}
			observedETag = gotETag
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
				return "", errors.New("WebDAV 服务器返回了错误的续传范围")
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
			return "", c.statusError(status, retryAfter)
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
			continue
		}
		if offset-lastSynced >= syncInterval {
			if err = flushIfDirty(); err != nil {
				return "", err
			}
		}
		failures = 0
	}

	progress(offset, true)
	if ctx.Err() != nil {
		_ = flushIfDirty()
		return "", ctx.Err()
	}
	if verifyProgress != nil {
		verifyProgress(0, n.Size)
	}
	stat, err = f.Stat()
	if err != nil {
		return "", localFileError("读取下载临时文件大小", err)
	}
	if stat.Size() != n.Size {
		return "", errors.New("下载文件长度不匹配")
	}
	if verifyProgress != nil {
		verifyProgress(n.Size, n.Size)
	}
	if err := f.Sync(); err != nil {
		return "", localFileError("写入最终文件到磁盘", err)
	}
	if observedETag != "" || expectedETag != "" {
		return "长度与 ETag 一致性校验", nil
	}
	return "长度校验（WebDAV 服务端未提供散列）", nil
}
