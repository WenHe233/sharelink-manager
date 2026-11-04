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
	"time"
)

func (c *Client) checkedMetadata(ctx context.Context, n cloud.Node) (metadata, error) {
	m, err := c.Metadata(ctx, n)
	if err != nil {
		return m, err
	}
	if m.Size != n.Size || n.Version == "" || contentVersion(m.CTag, m.File.Hashes.QuickXor, m.Modified, m.Size) != n.Version {
		return m, &cloud.TransferError{Kind: "changed", Message: "远端文件内容已变化，请更新索引后重新加入下载"}
	}
	u, err := url.Parse(m.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return m, errors.New("OneDrive 未返回有效的下载地址")
	}
	return m, nil
}

func (c *Client) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	limiter := cloud.DownloadLimiter(options)
	m, err := c.checkedMetadata(ctx, n)
	if err != nil {
		return "", err
	}
	f, err := root.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !stat.Mode().IsRegular() || stat.Size() > n.Size {
		return "", errors.New("下载临时文件无效，请移除任务后重新添加")
	}
	offset := stat.Size()
	if progress == nil {
		progress = func(int64, bool) {}
	}
	progress(offset, false)
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return "", err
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
	failures := 0
	authRefresh := false
	for offset < n.Size {
		start := offset
		end := min(offset+(4<<20), n.Size) - 1
		requestCtx, cancel := context.WithCancel(ctx)
		idle := time.AfterFunc(2*time.Minute, cancel)
		req, e := http.NewRequestWithContext(requestCtx, http.MethodGet, m.URL, nil)
		if e != nil {
			idle.Stop()
			cancel()
			return "", errors.New("下载地址无效")
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		req.Header.Set("User-Agent", userAgent)
		resp, e := h.Do(req)
		if e != nil {
			idle.Stop()
			cancel()
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if failures >= 2 {
				return "", cloud.NetworkError(ctx, e, "下载连接中断，请稍后继续")
			}
			failures++
			if e = waitRetry(ctx, "", failures); e != nil {
				return "", e
			}
			m, e = c.checkedMetadata(ctx, n)
			if e != nil {
				return "", e
			}
			continue
		}
		status := resp.StatusCode
		idle.Stop()
		if status == 401 || status == 403 || status == 404 || (status >= 200 && status < 300 && strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html")) {
			resp.Body.Close()
			idle.Stop()
			cancel()
			if authRefresh {
				return "", access("expired", "下载地址无法访问，请稍后继续")
			}
			authRefresh = true
			m, err = c.checkedMetadata(ctx, n)
			if err != nil {
				return "", err
			}
			continue
		}
		if status == 429 || status == 503 || status == 502 || status == 504 {
			delay := resp.Header.Get("Retry-After")
			resp.Body.Close()
			idle.Stop()
			cancel()
			if failures >= 2 {
				return "", responseError(status, delay)
			}
			failures++
			if err = waitRetry(ctx, delay, failures); err != nil {
				return "", err
			}
			continue
		}
		want := end - start + 1
		switch status {
		case http.StatusPartialContent:
			expected := fmt.Sprintf("bytes %d-%d/%d", start, end, n.Size)
			if resp.Header.Get("Content-Range") != expected {
				resp.Body.Close()
				idle.Stop()
				cancel()
				return "", errors.New("下载服务器返回了错误的续传范围")
			}
		case http.StatusOK:
			// Range was ignored: discard the prefix instead of appending a full file.
			if err = f.Truncate(0); err == nil {
				_, err = f.Seek(0, io.SeekStart)
			}
			if err != nil {
				resp.Body.Close()
				idle.Stop()
				cancel()
				return "", err
			}
			offset = 0
			want = n.Size
			progress(0, false)
		default:
			resp.Body.Close()
			idle.Stop()
			cancel()
			return "", responseError(status, resp.Header.Get("Retry-After"))
		}
		readErr := cloud.CopyPayload(ctx, resp.Body, f, want, limiter, cancel, func(nread int64) { offset += nread; progress(offset, false) })
		resp.Body.Close()
		idle.Stop()
		cancel()
		if readErr != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if offset == n.Size {
				return "", readErr
			}
			if _, retryable, _ := cloud.Failure(readErr); !retryable {
				return "", readErr
			}
			if failures >= 2 {
				return "", readErr
			}
			failures++
			if err = waitRetry(ctx, "", failures); err != nil {
				return "", err
			}
			m, err = c.checkedMetadata(ctx, n)
			if err != nil {
				return "", err
			}
			continue
		}
		if err = f.Sync(); err != nil {
			return "", err
		}
		failures = 0
		authRefresh = false
	}
	progress(offset, true)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	stat, err = f.Stat()
	if err != nil {
		return "", err
	}
	if stat.Size() != n.Size {
		return "", errors.New("下载文件长度不匹配")
	}
	verification := "长度与内容版本（服务端未提供散列）"
	if m.File.Hashes.QuickXor != "" {
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
		hash := quickxorhash.New()
		buf := make([]byte, 256<<10)
		for {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			nread, e := f.Read(buf)
			if nread > 0 {
				_, _ = hash.Write(buf[:nread])
			}
			if e == io.EOF {
				break
			}
			if e != nil {
				return "", e
			}
		}
		if base64.StdEncoding.EncodeToString(hash.Sum(nil)) != m.File.Hashes.QuickXor {
			return "", &cloud.TransferError{Kind: "integrity", Message: "QuickXorHash 校验失败，请移除任务后重新下载"}
		}
		verification = "QuickXorHash 与长度"
	}
	latest, err := c.checkedMetadata(ctx, n)
	if err != nil {
		return "", err
	}
	if latest.File.Hashes.QuickXor != m.File.Hashes.QuickXor {
		return "", errors.New("校验期间远端内容已变化，请重新加入下载")
	}
	return verification, f.Sync()
}
