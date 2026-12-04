package mega

import (
	"context"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	downloadChunkSize int64 = 16 * 1024 * 1024
	syncInterval      int64 = 64 * 1024 * 1024
)

type Progress func(done int64, verifying bool)

type QuotaError struct {
	RetryAfter int
	NotBefore  int64
}

func (e *QuotaError) Unwrap() error {
	return &cloud.TransferError{Kind: "quota", Message: e.Error(), NotBefore: e.NotBefore}
}

func (e *QuotaError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("MEGA 传输配额不足，约 %d 分钟后可重试", (e.RetryAfter+59)/60)
	}
	return "MEGA 传输配额不足，请稍后继续下载"
}

func localFileError(action string, err error) error {
	return &cloud.TransferError{
		Kind:    "local",
		Message: fmt.Sprintf("%s失败，请检查下载目录权限与磁盘空间：%v", action, err),
		Cause:   err,
	}
}

// Download writes only into an opened directory root. Existing partial plaintext
// is resumed on an AES block boundary and the entire file is verified before use.
func (c *Client) Download(ctx context.Context, folderID string, node Node, root *os.Root, partial string, progress Progress, options ...cloud.DownloadOptions) error {
	if progress == nil {
		progress = func(int64, bool) {}
	}
	limiter := cloud.DownloadLimiter(options)
	verifyProgress := cloud.DownloadVerifyProgress(options)
	key, err := base64.RawURLEncoding.DecodeString(node.Key)
	if err != nil || len(key) != 32 {
		return errors.New("文件解密密钥无效，请重新扫描来源")
	}
	f, err := root.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return localFileError("打开下载临时文件", err)
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return localFileError("读取下载临时文件信息", err)
	}
	if !stat.Mode().IsRegular() {
		return errors.New("下载临时路径不是普通文件")
	}
	offset := stat.Size()
	if offset > node.Size {
		return errors.New("临时文件大于目标文件，请删除临时文件后重试")
	}
	if offset < node.Size {
		offset -= offset % 16
		if err := f.Truncate(offset); err != nil {
			return localFileError("调整下载临时文件断点位置", err)
		}
	}
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return localFileError("定位下载临时文件写入位置", err)
	}
	progress(offset, false)
	var downloadURL string
	if offset < node.Size || node.Size == 0 {
		var remoteSize int64
		downloadURL, remoteSize, err = c.DownloadURL(ctx, folderID, node.ID)
		if err != nil {
			return err
		}
		if remoteSize != node.Size {
			return &cloud.TransferError{Kind: "changed", Message: "远端文件大小已变化，请重新扫描并加入下载"}
		}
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
	for offset < node.Size {
		if err := ctx.Err(); err != nil {
			_ = flushIfDirty()
			return err
		}
		// A failed streamed response can leave a partial AES block. Re-read that
		// block on retry, using the same alignment rule as a restarted download.
		aligned := offset - offset%16
		if aligned != offset {
			if err = f.Truncate(aligned); err != nil {
				return localFileError("回退下载临时文件加密块边界", err)
			}
			offset = aligned
			if lastSynced > offset {
				lastSynced = offset
			}
			if _, err = f.Seek(offset, io.SeekStart); err != nil {
				return localFileError("定位下载临时文件写入位置", err)
			}
			progress(offset, false)
		}
		stream, streamErr := streamAt(key, offset)
		if streamErr != nil {
			return streamErr
		}
		end := min(offset+downloadChunkSize, node.Size) - 1
		err = c.receiveRange(ctx, downloadURL, offset, end, &cipher.StreamWriter{S: stream, W: f}, limiter, func(n int64) { offset += n; progress(offset, false) })
		if err == nil {
			if offset-lastSynced >= syncInterval {
				if syncErr := flushIfDirty(); syncErr != nil {
					return syncErr
				}
			}
			failures = 0
			continue
		}
		if ctx.Err() != nil {
			_ = flushIfDirty()
			return ctx.Err()
		}
		kind, retryable, notBefore := cloud.Failure(err)
		if !retryable || kind == "quota" || notBefore > time.Now().Unix() || failures >= 2 || offset == node.Size {
			_ = flushIfDirty()
			return err
		}
		failures++
		timer := time.NewTimer(time.Duration(failures) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = flushIfDirty()
			return ctx.Err()
		case <-timer.C:
		}
		var size int64
		downloadURL, size, err = c.DownloadURL(ctx, folderID, node.ID)
		if err != nil {
			_ = flushIfDirty()
			return err
		}
		if size != node.Size {
			_ = flushIfDirty()
			return &cloud.TransferError{Kind: "changed", Message: "远端文件已变化，请重新扫描"}
		}
	}
	progress(offset, true)
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return localFileError("读取下载临时文件进行校验", err)
	}
	if err = VerifyWithProgress(ctx, f, key, node.Size, verifyProgress); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &cloud.TransferError{Kind: "integrity", Message: err.Error(), Cause: err}
	}
	if err := f.Sync(); err != nil {
		return localFileError("写入最终校验文件到磁盘", err)
	}
	return nil
}

func (c *Client) receiveRange(ctx context.Context, downloadURL string, start, end int64, destination io.Writer, limiter *cloud.BandwidthLimiter, progress func(int64)) error {
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, strings.TrimRight(downloadURL, "/")+fmt.Sprintf("/%d-%d", start, end), nil)
	if err != nil {
		return errors.New("无效的下载地址")
	}
	h := *c.HTTP
	h.Timeout = 0
	headerTimer := time.AfterFunc(2*time.Minute, cancel)
	resp, err := h.Do(req)
	headerTimer.Stop()
	if err != nil {
		return cloud.NetworkError(ctx, err, "下载连接中断，请检查网络后继续")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 509 || resp.StatusCode == 429 {
		seconds, _ := strconv.Atoi(resp.Header.Get("X-Mega-Time-Left"))
		deadline := cloud.RetryAfter(resp.Header.Get("Retry-After"), time.Now())
		if seconds > 0 {
			deadline = max(deadline, cloud.RetryAfter(strconv.Itoa(seconds), time.Now()))
		}
		return &QuotaError{RetryAfter: seconds, NotBefore: deadline}
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return cloud.HTTPError(resp.StatusCode, resp.Header.Get("Retry-After"), fmt.Sprintf("下载服务器返回 HTTP %d", resp.StatusCode))
	}
	return cloud.CopyPayload(ctx, resp.Body, destination, end-start+1, limiter, cancel, progress)
}
