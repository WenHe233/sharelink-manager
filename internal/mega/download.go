package mega

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type Progress func(done int64, verifying bool)

type QuotaError struct{ RetryAfter int }

func (e *QuotaError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("MEGA 传输配额不足，约 %d 分钟后可重试", (e.RetryAfter+59)/60)
	}
	return "MEGA 传输配额不足，请稍后继续下载"
}

// Download writes only into an opened directory root. Existing partial plaintext
// is resumed on an AES block boundary and the entire file is verified before use.
func (c *Client) Download(ctx context.Context, folderID string, node Node, root *os.Root, partial string, progress Progress) error {
	key, err := base64.RawURLEncoding.DecodeString(node.Key)
	if err != nil || len(key) != 32 {
		return errors.New("文件解密密钥无效，请重新扫描来源")
	}
	f, err := root.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return fmt.Errorf("无法写入下载目录：%w", err)
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return err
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
			return err
		}
	}
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return err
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
			return errors.New("远端文件大小已变化，请重新扫描并加入下载")
		}
	}
	for offset < node.Size {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := min(offset+4*1024*1024, node.Size) - 1
		var ciphertext []byte
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Duration(attempt) * time.Second):
				}
			}
			ciphertext, err = c.fetchRange(ctx, downloadURL, offset, end)
			if err == nil {
				break
			}
			var quota *QuotaError
			if errors.As(err, &quota) || ctx.Err() != nil {
				return err
			}
			if attempt < 2 {
				var size int64
				downloadURL, size, err = c.DownloadURL(ctx, folderID, node.ID)
				if err != nil {
					return err
				}
				if size != node.Size {
					return errors.New("远端文件已变化，请重新扫描")
				}
			}
		}
		if err != nil {
			return err
		}
		stream, err := streamAt(key, offset)
		if err != nil {
			return err
		}
		stream.XORKeyStream(ciphertext, ciphertext)
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err = f.Write(ciphertext); err != nil {
			return fmt.Errorf("保存文件失败，请检查磁盘空间：%w", err)
		}
		if err = f.Sync(); err != nil {
			return err
		}
		offset += int64(len(ciphertext))
		progress(offset, false)
	}
	progress(offset, true)
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err = Verify(ctx, f, key, node.Size); err != nil {
		return err
	}
	return f.Sync()
}

func (c *Client) fetchRange(ctx context.Context, downloadURL string, start, end int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(downloadURL, "/")+fmt.Sprintf("/%d-%d", start, end), nil)
	if err != nil {
		return nil, errors.New("无效的下载地址")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("下载连接中断，请检查网络后继续")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 509 || resp.StatusCode == 429 {
		seconds, _ := strconv.Atoi(resp.Header.Get("X-Mega-Time-Left"))
		return nil, &QuotaError{RetryAfter: seconds}
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, fmt.Errorf("下载服务器返回 HTTP %d", resp.StatusCode)
	}
	want := end - start + 1
	data, err := io.ReadAll(io.LimitReader(resp.Body, want+1))
	if err != nil || int64(len(data)) != want {
		return nil, errors.New("下载数据长度不完整，请重试")
	}
	return data, nil
}
