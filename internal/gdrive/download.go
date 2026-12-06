// SPDX-License-Identifier: AGPL-3.0-only
package gdrive

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
	"hash"
	"io"
	"net/http"
	"net/http/cookiejar"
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

func (c *Client) buildDownloadURL(fileID, resourceKey string) string {
	if c.APIKey != "" {
		q := url.Values{
			"alt":               {"media"},
			"acknowledgeAbuse":  {"true"},
			"supportsAllDrives": {"true"},
			"key":               {c.APIKey},
		}
		return c.apiBase() + "/drive/v3/files/" + url.PathEscape(fileID) + "?" + q.Encode()
	}
	q := url.Values{
		"id":      {fileID},
		"export":  {"download"},
		"confirm": {"t"},
	}
	if resourceKey != "" {
		q.Set("resourcekey", resourceKey)
	}
	return c.downloadBase() + "/download?" + q.Encode()
}

// parseConfirmForm extracts Google Drive's large-file virus-scan confirmation form URL.
func parseConfirmForm(pageURL string, data []byte) (string, error) {
	lower := strings.ToLower(string(data))
	if strings.Contains(lower, "quota exceeded") || strings.Contains(lower, "too many users have viewed or downloaded") || strings.Contains(lower, "download quota") {
		return "", &cloud.TransferError{Kind: "quota", Message: "Google Drive 文件下载配额已用尽，请稍后重试"}
	}
	if strings.Contains(lower, "accounts.google.com") || strings.Contains(lower, "you need access") || strings.Contains(lower, "request access") {
		return "", &cloud.TransferError{Kind: "auth", Message: "没有权限下载此 Google Drive 文件，请确认链接已设为公开访问"}
	}

	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("无法解析 Google Drive 确认下载页面")
	}
	attr := func(n *html.Node, key string) string {
		for _, a := range n.Attr {
			if a.Key == key {
				return a.Val
			}
		}
		return ""
	}
	var action string
	values := url.Values{}
	foundForm := false
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "form" {
			id := attr(n, "id")
			act := attr(n, "action")
			if id == "download-form" || strings.Contains(act, "download") {
				foundForm = true
				action = act
				var scanInputs func(*html.Node)
				scanInputs = func(in *html.Node) {
					if in.Type == html.ElementNode && in.Data == "input" {
						name := attr(in, "name")
						if name != "" {
							values.Set(name, attr(in, "value"))
						}
					}
					for ch := in.FirstChild; ch != nil; ch = ch.NextSibling {
						scanInputs(ch)
					}
				}
				scanInputs(n)
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	if !foundForm || action == "" {
		return "", &cloud.TransferError{Kind: "protocol", Message: "Google Drive 返回了网页而非文件内容，可能已触发配额或需要登录"}
	}
	base, err := url.Parse(pageURL)
	if err != nil {
		return "", errors.New("Google Drive 下载地址无效")
	}
	target, err := base.Parse(action)
	if err != nil || target.Scheme != "https" || target.User != nil {
		return "", errors.New("Google Drive 确认下载表单地址无效")
	}
	q := target.Query()
	for k, vals := range values {
		if len(vals) > 0 {
			q.Set(k, vals[0])
		}
	}
	target.RawQuery = q.Encode()
	return target.String(), nil
}

func (c *Client) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	limiter := cloud.DownloadLimiter(options)
	verifyProgress := cloud.DownloadVerifyProgress(options)
	if progress == nil {
		progress = func(int64, bool) {}
	}

	var rd remoteData
	if n.RemoteData != "" {
		_ = json.Unmarshal([]byte(n.RemoteData), &rd)
	}
	fileID := rd.FileID
	if fileID == "" {
		fileID = n.ID
	}
	if fileID == "" {
		return "", errors.New("文件缺少 Google Drive ID，请重新扫描来源")
	}
	resKey := rd.ResourceKey
	if resKey == "" {
		resKey = c.Link.ResourceKey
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
	if !stat.Mode().IsRegular() || (n.Size > 0 && stat.Size() > n.Size) {
		return "", &cloud.TransferError{Kind: "local", Message: fmt.Sprintf("下载临时文件无效（本地 %d 字节，索引 %d 字节），请移除任务后重新添加", stat.Size(), n.Size)}
	}
	offset := stat.Size()
	progress(offset, false)
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return "", localFileError("定位下载临时文件写入位置", err)
	}

	jar, _ := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	h := *c.HTTP
	h.Jar = jar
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

	dlURL := c.buildDownloadURL(fileID, resKey)
	targetSize := n.Size
	confirmed := false
	failures := 0

	for offset < targetSize || (targetSize == 0 && offset == 0) {
		start := offset
		var end int64
		useRange := targetSize > 0
		if useRange {
			end = min(offset+downloadChunkSize, targetSize) - 1
		}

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
		if useRange {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		}
		req.Header.Set("User-Agent", userAgent)
		if c.APIKey != "" && resKey != "" {
			req.Header.Set("X-Goog-Drive-Resource-Keys", fileID+"/"+resKey)
		}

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
			continue
		}
		if resp.Request != nil && resp.Request.URL != nil {
			if rh := cloud.URLHost(resp.Request.URL.String()); rh != "" {
				host = rh
			}
		}
		status := resp.StatusCode
		retryAfter := resp.Header.Get("Retry-After")
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		idle.Stop()

		if status == http.StatusTooManyRequests || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout {
			bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			cancel()
			if deadline := cloud.RetryAfter(retryAfter, time.Now()); deadline > time.Now().Unix() {
				_ = flushIfDirty()
				return "", parseGoogleAPIErrorWithHost(status, retryAfter, host, bodySnippet)
			}
			if failures >= 2 {
				_ = flushIfDirty()
				return "", parseGoogleAPIErrorWithHost(status, retryAfter, host, bodySnippet)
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

		if status < 200 || status >= 300 {
			bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
			resp.Body.Close()
			cancel()
			_ = flushIfDirty()
			return "", parseGoogleAPIErrorWithHost(status, retryAfter, host, bodySnippet)
		}

		// Handle Google Drive virus-scan confirmation / quota HTML page for large public files.
		if strings.Contains(ct, "text/html") {
			pageBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
			resp.Body.Close()
			cancel()
			if readErr != nil {
				_ = flushIfDirty()
				return "", cloud.NetworkErrorWithHost(ctx, readErr, host, "读取 Google Drive 确认页面中断")
			}
			if confirmed {
				_ = flushIfDirty()
				_, parseErr := parseConfirmForm(dlURL, pageBytes)
				if parseErr != nil {
					return "", parseErr
				}
				return "", &cloud.TransferError{Kind: "protocol", Message: fmt.Sprintf("Google Drive 确认下载后仍返回网页（节点 %s），请稍后重试", host)}
			}
			nextURL, parseErr := parseConfirmForm(dlURL, pageBytes)
			if parseErr != nil {
				_ = flushIfDirty()
				return "", parseErr
			}
			dlURL = nextURL
			confirmed = true
			continue
		}

		var want int64
		switch status {
		case http.StatusPartialContent:
			expectedFull := fmt.Sprintf("bytes %d-%d/%d", start, end, targetSize)
			expectedWild := fmt.Sprintf("bytes %d-%d/*", start, end)
			cr := resp.Header.Get("Content-Range")
			if cr != expectedFull && cr != expectedWild {
				resp.Body.Close()
				cancel()
				_ = flushIfDirty()
				return "", &cloud.TransferError{Kind: "protocol", Message: fmt.Sprintf("Google Drive 返回了错误的续传范围（节点 %s，预期 %s，实际 %q）", host, expectedFull, cr)}
			}
			want = end - start + 1
		case http.StatusOK:
			if targetSize > 0 && resp.ContentLength >= 0 && resp.ContentLength != targetSize {
				resp.Body.Close()
				cancel()
				_ = flushIfDirty()
				return "", &cloud.TransferError{Kind: "changed", Message: fmt.Sprintf("远端文件大小已变化（索引 %d 字节，远端 %d 字节），请更新索引后重新加入下载", targetSize, resp.ContentLength)}
			}
			if targetSize == 0 && resp.ContentLength >= 0 {
				targetSize = resp.ContentLength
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
			want = targetSize
			progress(0, false)
		default:
			resp.Body.Close()
			cancel()
			_ = flushIfDirty()
			return "", parseGoogleAPIErrorWithHost(status, retryAfter, host, nil)
		}

		var readErr error
		if want == 0 && targetSize == 0 {
			// Unknown total size and server didn't provide Content-Length (empty file or chunked stream).
			r := &cloud.PayloadReader{Context: ctx, Body: resp.Body, Limiter: limiter, Cancel: cancel, Host: host}
			buf := make([]byte, cloud.BandwidthBurst)
			for {
				nr, re := r.Read(buf)
				if nr > 0 {
					nw, we := f.Write(buf[:nr])
					if nw > 0 {
						offset += int64(nw)
						progress(offset, false)
					}
					if we != nil {
						readErr = localFileError("保存文件", we)
						break
					}
				}
				if re == io.EOF {
					targetSize = offset
					break
				}
				if re != nil {
					readErr = re
					break
				}
			}
		} else {
			readErr = cloud.CopyPayloadForHost(ctx, host, resp.Body, f, want, limiter, cancel, func(nread int64) { offset += nread; progress(offset, false) })
		}
		resp.Body.Close()
		cancel()

		if readErr != nil {
			if ctx.Err() != nil {
				_ = flushIfDirty()
				return "", ctx.Err()
			}
			if targetSize > 0 && offset == targetSize {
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
		if targetSize == 0 {
			break
		}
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
	if targetSize > 0 && stat.Size() != targetSize {
		return "", &cloud.TransferError{Kind: "integrity", Message: fmt.Sprintf("下载文件长度不匹配（预期 %d 字节，实际 %d 字节）", targetSize, stat.Size())}
	}

	verification, err := verifyFileHash(ctx, f, stat.Size(), rd, verifyProgress)
	if err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", localFileError("写入最终文件到磁盘", err)
	}
	return verification, nil
}

func verifyFileHash(ctx context.Context, f *os.File, size int64, rd remoteData, verifyProgress func(done, total int64)) (string, error) {
	var hasher hash.Hash
	var algo, label, expected string
	switch {
	case rd.SHA256 != "":
		hasher = sha256.New()
		algo = "SHA-256"
		label = "SHA-256 与长度"
		expected = strings.ToLower(rd.SHA256)
	case rd.SHA1 != "":
		hasher = sha1.New()
		algo = "SHA-1"
		label = "SHA-1 与长度"
		expected = strings.ToLower(rd.SHA1)
	case rd.MD5 != "":
		hasher = md5.New()
		algo = "MD5"
		label = "MD5 与长度"
		expected = strings.ToLower(rd.MD5)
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
	if actual := strings.ToLower(hex.EncodeToString(hasher.Sum(nil))); actual != expected {
		return "", &cloud.TransferError{Kind: "integrity", Message: fmt.Sprintf("%s 校验失败（预期 %s，实际 %s），请移除任务后重新下载", algo, cloud.ShortDigest(expected), cloud.ShortDigest(actual))}
	}
	return label, nil
}
