// SPDX-License-Identifier: AGPL-3.0-only
// Download URL refresh follows OpenList's onedrive_sharelink adapter. Transfer
// validation, resumable local writes and content-version checks are specific to Shelf.
package onedrive

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/quickxorhash"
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

func (c *Client) checkedMetadata(ctx context.Context, n cloud.Node) (metadata, error) {
	m, err := c.Metadata(ctx, n)
	if err != nil {
		return m, err
	}
	if m.Size != n.Size {
		return m, &cloud.TransferError{Kind: "changed", Message: fmt.Sprintf("远端文件大小已变化（索引 %d 字节，远端 %d 字节），请更新索引后重新加入下载", n.Size, m.Size)}
	}
	if n.Version == "" || contentVersion(m.CTag, m.File.Hashes.QuickXor, m.Modified, m.Size) != n.Version {
		return m, &cloud.TransferError{Kind: "changed", Message: "远端文件内容版本已变化，请更新索引后重新加入下载"}
	}
	u, err := url.Parse(m.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return m, errors.New("OneDrive 未返回有效的下载地址")
	}
	return m, nil
}

func (c *Client) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	limiter := cloud.DownloadLimiter(options)
	verifyProgress := cloud.DownloadVerifyProgress(options)
	m, err := c.checkedMetadata(ctx, n)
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
		return "", &cloud.TransferError{Kind: "local", Message: fmt.Sprintf("下载临时文件无效（本地 %d 字节，索引 %d 字节），请移除任务后重新添加", stat.Size(), n.Size)}
	}
	offset := stat.Size()
	if progress == nil {
		progress = func(int64, bool) {}
	}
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
		host := cloud.URLHost(m.URL)
		requestCtx, cancel := context.WithCancel(ctx)
		var headerTimedOut atomic.Bool
		idle := time.AfterFunc(2*time.Minute, func() { headerTimedOut.Store(true); cancel() })
		req, e := http.NewRequestWithContext(requestCtx, http.MethodGet, m.URL, nil)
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
			if e = waitRetry(ctx, "", failures); e != nil {
				_ = flushIfDirty()
				return "", e
			}
			m, e = c.checkedMetadata(ctx, n)
			if e != nil {
				_ = flushIfDirty()
				return "", e
			}
			continue
		}
		if resp.Request != nil && resp.Request.URL != nil {
			if rh := cloud.URLHost(resp.Request.URL.String()); rh != "" {
				host = rh
			}
		}
		status := resp.StatusCode
		idle.Stop()
		if status == 401 || status == 403 || status == 404 || (status >= 200 && status < 300 && strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html")) {
			resp.Body.Close()
			cancel()
			if authRefresh {
				_ = flushIfDirty()
				return "", access("expired", fmt.Sprintf("下载地址无法访问（节点 %s，HTTP %d），请稍后继续", host, status))
			}
			authRefresh = true
			m, err = c.checkedMetadata(ctx, n)
			if err != nil {
				_ = flushIfDirty()
				return "", err
			}
			continue
		}
		if status == 429 || status == 503 || status == 502 || status == 504 {
			delay := resp.Header.Get("Retry-After")
			resp.Body.Close()
			cancel()
			if failures >= 2 {
				_ = flushIfDirty()
				return "", responseErrorWithHost(status, delay, host)
			}
			failures++
			if err = waitRetry(ctx, delay, failures); err != nil {
				_ = flushIfDirty()
				return "", err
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
			// Range was ignored: discard the prefix instead of appending a full file.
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
			return "", responseErrorWithHost(status, resp.Header.Get("Retry-After"), host)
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
			if _, retryable, _ := cloud.Failure(readErr); !retryable {
				_ = flushIfDirty()
				return "", readErr
			}
			if failures >= 2 {
				_ = flushIfDirty()
				return "", readErr
			}
			failures++
			if err = waitRetry(ctx, "", failures); err != nil {
				_ = flushIfDirty()
				return "", err
			}
			m, err = c.checkedMetadata(ctx, n)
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
	verification := "长度与内容版本（服务端未提供散列）"
	if m.File.Hashes.QuickXor != "" {
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return "", localFileError("读取下载临时文件进行校验", err)
		}
		if verifyProgress != nil {
			verifyProgress(0, n.Size)
		}
		hash := quickxorhash.New()
		buf := make([]byte, 256<<10)
		var verified, lastReported int64
		const reportStep int64 = 4 << 20
		for {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			nread, e := f.Read(buf)
			if nread > 0 {
				_, _ = hash.Write(buf[:nread])
				verified += int64(nread)
				if verifyProgress != nil && (verified-lastReported >= reportStep || verified >= n.Size) {
					verifyProgress(verified, n.Size)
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
		if verifyProgress != nil && lastReported < n.Size {
			verifyProgress(n.Size, n.Size)
		}
		if actual := base64.StdEncoding.EncodeToString(hash.Sum(nil)); actual != m.File.Hashes.QuickXor {
			return "", &cloud.TransferError{Kind: "integrity", Message: fmt.Sprintf("QuickXorHash 校验失败（预期 %s，实际 %s），请移除任务后重新下载", cloud.ShortDigest(m.File.Hashes.QuickXor), cloud.ShortDigest(actual))}
		}
		verification = "QuickXorHash 与长度"
	} else if verifyProgress != nil {
		verifyProgress(n.Size, n.Size)
	}
	latest, err := c.checkedMetadata(ctx, n)
	if err != nil {
		return "", err
	}
	if latest.File.Hashes.QuickXor != m.File.Hashes.QuickXor {
		return "", &cloud.TransferError{Kind: "changed", Message: "校验期间远端文件内容已变化，请更新索引后重新加入下载"}
	}
	if err := f.Sync(); err != nil {
		return "", localFileError("写入最终校验文件到磁盘", err)
	}
	return verification, nil
}
