package mega

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"strconv"
	"strings"
	"time"
)

var hashcashTimeout = 45 * time.Second

// MEGA's version-one proof-of-work challenge, as documented by its clients.
func solveHashcash(ctx context.Context, challenge string) (string, error) {
	parts := strings.Split(challenge, ":")
	if len(parts) != 4 || parts[0] != "1" {
		return "", errors.New("MEGA 返回了不支持的网络验证，请稍后重试")
	}
	easiness, err := strconv.Atoi(parts[1])
	if err != nil || easiness < 0 || easiness > 255 {
		return "", errors.New("MEGA 网络验证参数无效")
	}
	token, err := base64.RawURLEncoding.DecodeString(stringsTrimPadding(parts[3]))
	if err != nil || len(token) != 48 {
		return "", errors.New("MEGA 网络验证令牌无效")
	}
	threshold := uint32(((easiness&63)<<1)+1) << uint((easiness>>6)*7+3)
	buf := make([]byte, 4+262144*48)
	for i := 4; i < len(buf); i += 48 {
		copy(buf[i:], token)
	}
	deadline := time.Now().Add(hashcashTimeout)
	for nonce := uint32(0); ; nonce++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if time.Now().After(deadline) {
			return "", &cloud.TransferError{Kind: "timeout", Message: "MEGA 网络验证超时，请稍后重试或更换网络"}
		}
		binary.LittleEndian.PutUint32(buf[:4], nonce)
		sum := sha256.Sum256(buf)
		if binary.BigEndian.Uint32(sum[:4]) <= threshold {
			return "1:" + parts[3] + ":" + base64.RawURLEncoding.EncodeToString(buf[:4]), nil
		}
	}
}
