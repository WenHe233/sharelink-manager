package mega

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

func nodeCipher(key []byte) (cipher.Block, error) {
	if len(key) != 16 && len(key) != 32 {
		return nil, errors.New("无效的节点密钥")
	}
	k := append([]byte(nil), key[:16]...)
	if len(key) == 32 {
		for i := range k {
			k[i] ^= key[i+16]
		}
	}
	return aes.NewCipher(k)
}

func decodeNode(share cipher.Block, encryptedKey, attributes string, directory bool) ([]byte, string, error) {
	key, err := base64.RawURLEncoding.DecodeString(stringsTrimPadding(encryptedKey))
	want := 32
	if directory {
		want = 16
	}
	if err != nil || len(key) != want {
		return nil, "", errors.New("无效的节点密钥")
	}
	for i := 0; i < len(key); i += aes.BlockSize {
		share.Decrypt(key[i:i+16], key[i:i+16])
	}
	block, err := nodeCipher(key)
	if err != nil {
		return nil, "", err
	}
	attrs, err := base64.RawURLEncoding.DecodeString(stringsTrimPadding(attributes))
	if err != nil || len(attrs) == 0 || len(attrs)%16 != 0 {
		return nil, "", errors.New("无效的节点属性")
	}
	cipher.NewCBCDecrypter(block, make([]byte, 16)).CryptBlocks(attrs, attrs)
	attrs = bytes.TrimRight(attrs, "\x00")
	if !bytes.HasPrefix(attrs, []byte(`MEGA{"`)) {
		return nil, "", errors.New("解密密钥不匹配")
	}
	var value struct {
		Name string `json:"n"`
	}
	if json.Unmarshal(attrs[4:], &value) != nil || value.Name == "" {
		return nil, "", errors.New("无法解析文件名")
	}
	return key, value.Name, nil
}

func stringsTrimPadding(s string) string {
	for len(s) > 0 && s[len(s)-1] == '=' {
		s = s[:len(s)-1]
	}
	return s
}

func streamAt(key []byte, offset int64) (cipher.Stream, error) {
	if len(key) != 32 || offset < 0 || offset%16 != 0 {
		return nil, errors.New("无效的下载偏移或密钥")
	}
	block, err := nodeCipher(key)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, 16)
	copy(iv, key[16:24])
	binary.BigEndian.PutUint64(iv[8:], uint64(offset/16))
	return cipher.NewCTR(block, iv), nil
}

// Verify reads plaintext and checks MEGA's chunk MAC and condensed file MAC.
// Re-reading a partial download also authenticates bytes saved by a previous run.
func Verify(ctx context.Context, reader io.Reader, key []byte, size int64) error {
	return VerifyWithProgress(ctx, reader, key, size, nil)
}

// VerifyWithProgress checks MEGA's chunk MAC and condensed file MAC while
// reporting verification progress bytes to onProgress.
func VerifyWithProgress(ctx context.Context, reader io.Reader, key []byte, size int64, onProgress func(done, total int64)) error {
	if len(key) != 32 || size < 0 {
		return errors.New("无效的文件密钥或大小")
	}
	block, err := nodeCipher(key)
	if err != nil {
		return err
	}
	if onProgress != nil {
		onProgress(0, size)
	}
	var aggregate [16]byte
	chunkSize := int64(128 * 1024)
	buf := make([]byte, 1024*1024)
	left := size
	var verified, lastReported int64
	const reportStep = 4 * 1024 * 1024
	for left > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(left, chunkSize)
		if _, err := io.ReadFull(reader, buf[:n]); err != nil {
			return fmt.Errorf("文件长度与索引不一致（已校验 %d/%d 字节）：%w", verified, size, err)
		}
		var mac [16]byte
		copy(mac[:8], key[16:24])
		copy(mac[8:], key[16:24])
		for offset := int64(0); offset < n; offset += 16 {
			for j := int64(0); j < 16 && offset+j < n; j++ {
				mac[j] ^= buf[offset+j]
			}
			block.Encrypt(mac[:], mac[:])
		}
		for i := range aggregate {
			aggregate[i] ^= mac[i]
		}
		block.Encrypt(aggregate[:], aggregate[:])
		left -= n
		verified += n
		if onProgress != nil && (verified-lastReported >= reportStep || left == 0) {
			onProgress(verified, size)
			lastReported = verified
		}
		chunkSize = min(chunkSize+128*1024, 1024*1024)
	}
	// MEGA represents an empty file using an all-zero file MAC.
	var expected [8]byte
	binary.BigEndian.PutUint32(expected[:4], binary.BigEndian.Uint32(aggregate[:4])^binary.BigEndian.Uint32(aggregate[4:8]))
	binary.BigEndian.PutUint32(expected[4:], binary.BigEndian.Uint32(aggregate[8:12])^binary.BigEndian.Uint32(aggregate[12:16]))
	if subtle.ConstantTimeCompare(expected[:], key[24:32]) != 1 {
		return fmt.Errorf("文件完整性校验失败（MAC 预期 %x，实际 %x），请删除临时文件后重新下载", key[24:32], expected[:])
	}
	return nil
}
