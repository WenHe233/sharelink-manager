package mega

import (
	"bytes"
	"context"
	"crypto/aes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type Node = cloud.Node
type Folder = cloud.Folder
type NodeIssue = cloud.NodeIssue

type Client struct {
	HTTP      *http.Client
	Endpoint  string
	requestID atomic.Uint64
}

func NewClient(proxy string) (*Client, error) {
	return NewClientWithPool(proxy, cloud.DefaultHTTPPool)
}

func NewClientWithPool(proxy string, pool *cloud.HTTPClientPool) (*Client, error) {
	h, err := pool.Client(proxy, 2*time.Minute)
	if err != nil {
		return nil, err
	}
	c := &Client{HTTP: h, Endpoint: "https://g.api.mega.co.nz/cs"}
	c.requestID.Store(uint64(time.Now().UnixMilli()))
	return c, nil
}

type APIError int

func (e APIError) Unwrap() error {
	kind := "protocol"
	switch int(e) {
	case -3, -18:
		kind = "server"
	case -4, -19:
		kind = "throttled"
	case -17, -24, -29, -401:
		kind = "quota"
	case -9:
		kind = "missing"
	case -11, -16:
		kind = "auth"
	}
	return &cloud.TransferError{Kind: kind, Message: e.Error()}
}

func (e APIError) Error() string {
	messages := map[int]string{-2: "MEGA 拒绝了请求参数", -3: "MEGA 暂时繁忙，请稍后重试", -4: "请求过于频繁，请稍后重试", -9: "分享链接已失效或文件已删除", -11: "无法访问此分享链接", -16: "分享内容已被 MEGA 停用", -17: "MEGA 传输配额不足，请稍后继续", -18: "文件暂时不可用，请稍后重试", -19: "连接数过多，请减少同时下载数", -24: "MEGA 传输配额不足", -29: "分享者的账户超出配额", -401: "分享者的传输配额不足"}
	if msg, ok := messages[int(e)]; ok {
		return fmt.Sprintf("%s（%d）", msg, e)
	}
	return fmt.Sprintf("MEGA 返回错误 %d", e)
}

func (c *Client) request(ctx context.Context, folder string, command any, result any) error {
	body, err := json.Marshal([]any{command})
	if err != nil {
		return errors.New("无法构造 MEGA 请求数据")
	}
	q := url.Values{"id": {strconv.FormatUint(c.requestID.Add(1), 10)}, "n": {folder}}
	hashcash := ""
	hashcashSolved := 0
	skipBackoff := false
	for attempt := 0; attempt < 4; {
		if attempt > 0 && !skipBackoff {
			timer := time.NewTimer(time.Duration(1<<attempt) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		skipBackoff = false
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint+"?"+q.Encode(), bytes.NewReader(body))
		if err != nil {
			return errors.New("MEGA 接口地址无效")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "sharelink-manager/1.2")
		if hashcash != "" {
			req.Header.Set("X-Hashcash", hashcash)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return cloud.NetworkErrorWithHost(ctx, err, cloud.URLHost(c.Endpoint), "无法连接 MEGA，请检查网络或在设置中配置代理")
		}
		if challenge := resp.Header.Get("X-Hashcash"); challenge != "" {
			resp.Body.Close()
			if hashcashSolved >= 2 {
				return &cloud.TransferError{Kind: "throttled", Message: "MEGA 连续要求网络验证，请稍后重试或更换网络"}
			}
			hashcash, err = solveHashcash(ctx, challenge)
			if err != nil {
				return err
			}
			hashcashSolved++
			skipBackoff = true
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024*1024+1))
		resp.Body.Close()
		if readErr != nil {
			return cloud.NetworkErrorWithHost(ctx, readErr, cloud.URLHost(c.Endpoint), "读取 MEGA 响应失败，请重试")
		}
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			retryAfter := resp.Header.Get("Retry-After")
			waited, notBefore, waitErr := cloud.WaitRetryAfter(ctx, retryAfter, time.Now())
			if waitErr != nil {
				return waitErr
			}
			if waited && attempt < 3 {
				attempt++
				skipBackoff = true
				continue
			}
			if notBefore > 0 || attempt >= 3 {
				return cloud.HTTPErrorWithHost(resp.StatusCode, retryAfter, cloud.URLHost(c.Endpoint), fmt.Sprintf("MEGA 服务暂时不可用（HTTP %d）", resp.StatusCode))
			}
			attempt++
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return cloud.HTTPErrorWithHost(resp.StatusCode, resp.Header.Get("Retry-After"), cloud.URLHost(c.Endpoint), fmt.Sprintf("MEGA 请求失败（HTTP %d）", resp.StatusCode))
		}
		if len(data) > 256*1024*1024 {
			return errors.New("目录响应超过 256 MiB，无法处理")
		}
		var parts []json.RawMessage
		if len(data) > 0 && data[0] == '[' {
			if json.Unmarshal(data, &parts) != nil || len(parts) != 1 {
				return errors.New("MEGA 返回了无效的数据")
			}
			data = parts[0]
		}
		var code int
		if json.Unmarshal(data, &code) == nil && code < 0 {
			if (code == -3 || code == -4 || code == -18) && attempt < 3 {
				attempt++
				continue
			}
			return APIError(code)
		}
		if err := json.Unmarshal(data, result); err != nil {
			return errors.New("无法解析 MEGA 响应")
		}
		return nil
	}
	return errors.New("MEGA 请求失败")
}

type rawNode struct {
	H  string `json:"h"`
	P  string `json:"p"`
	T  int    `json:"t"`
	S  int64  `json:"s"`
	TS int64  `json:"ts"`
	K  string `json:"k"`
	A  string `json:"a"`
}

func (c *Client) scEndpoint(folder, sn string) (string, error) {
	u, err := url.Parse(c.Endpoint)
	if err != nil {
		return "", errors.New("MEGA 接口地址无效")
	}
	if strings.HasSuffix(u.Path, "/cs") {
		u.Path = strings.TrimSuffix(u.Path, "/cs") + "/sc"
	} else {
		u.Path = strings.TrimRight(u.Path, "/") + "/sc"
	}
	q := u.Query()
	q.Set("sn", sn)
	q.Set("n", folder)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (c *Client) catchUpDeltas(ctx context.Context, folder, sn string, rawByID map[string]rawNode) (int, error) {
	const maxPages = 20
	deleted := 0
	for page := 0; page < maxPages && sn != ""; page++ {
		scURL, err := c.scEndpoint(folder, sn)
		if err != nil {
			return deleted, err
		}
		var data []byte
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 {
				timer := time.NewTimer(time.Duration(1<<attempt) * time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return deleted, ctx.Err()
				case <-timer.C:
				}
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, scURL, nil)
			if err != nil {
				return deleted, errors.New("MEGA 接口地址无效")
			}
			req.Header.Set("User-Agent", "sharelink-manager/1.2")
			resp, err := c.HTTP.Do(req)
			if err != nil {
				if ctx.Err() != nil {
					return deleted, ctx.Err()
				}
				return deleted, cloud.NetworkErrorWithHost(ctx, err, cloud.URLHost(scURL), "无法同步 MEGA 最新目录变更，请稍后重试")
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64*1024*1024+1))
			resp.Body.Close()
			if readErr != nil {
				return deleted, cloud.NetworkErrorWithHost(ctx, readErr, cloud.URLHost(scURL), "读取 MEGA 目录变更响应失败，请重试")
			}
			if resp.StatusCode == 429 || resp.StatusCode >= 500 {
				if attempt < 2 {
					continue
				}
				return deleted, cloud.HTTPErrorWithHost(resp.StatusCode, resp.Header.Get("Retry-After"), cloud.URLHost(scURL), fmt.Sprintf("MEGA 服务暂时不可用（HTTP %d）", resp.StatusCode))
			}
			if resp.StatusCode != http.StatusOK {
				return deleted, cloud.HTTPErrorWithHost(resp.StatusCode, resp.Header.Get("Retry-After"), cloud.URLHost(scURL), fmt.Sprintf("MEGA 目录变更同步失败（HTTP %d）", resp.StatusCode))
			}
			if len(body) > 64*1024*1024 {
				return deleted, errors.New("目录变更响应超过 64 MiB，无法处理")
			}
			var code int
			if json.Unmarshal(body, &code) == nil && code < 0 {
				if (code == -3 || code == -4 || code == -18) && attempt < 2 {
					continue
				}
				return deleted, APIError(code)
			}
			data = body
			break
		}
		var packet struct {
			Wait    string            `json:"w"`
			SN      string            `json:"sn"`
			Actions []json.RawMessage `json:"a"`
		}
		if err := json.Unmarshal(data, &packet); err != nil {
			return deleted, errors.New("无法解析 MEGA 目录变更响应")
		}
		for _, item := range packet.Actions {
			var head struct {
				A string `json:"a"`
			}
			if json.Unmarshal(item, &head) != nil {
				continue
			}
			switch head.A {
			case "t":
				var add struct {
					T struct {
						F []rawNode `json:"f"`
					} `json:"t"`
				}
				if json.Unmarshal(item, &add) != nil {
					continue
				}
				for _, rn := range add.T.F {
					if rn.T != 0 && rn.T != 1 {
						continue
					}
					if !handlePattern.MatchString(rn.H) || rn.S < 0 {
						continue
					}
					rawByID[rn.H] = rn
				}
			case "u":
				var upd struct {
					N  string `json:"n"`
					At string `json:"at"`
					TS int64  `json:"ts"`
					K  string `json:"k"`
				}
				if json.Unmarshal(item, &upd) != nil || upd.N == "" {
					continue
				}
				if rn, ok := rawByID[upd.N]; ok {
					if upd.At != "" {
						rn.A = upd.At
					}
					if upd.TS > 0 {
						rn.TS = upd.TS
					}
					if upd.K != "" {
						rn.K = upd.K
					}
					rawByID[upd.N] = rn
				}
			case "d":
				var del struct {
					N string `json:"n"`
				}
				if json.Unmarshal(item, &del) != nil || del.N == "" {
					continue
				}
				if _, ok := rawByID[del.N]; ok {
					delete(rawByID, del.N)
					deleted++
				}
			}
		}
		if packet.Wait != "" || packet.SN == "" || packet.SN == sn || len(packet.Actions) == 0 {
			break
		}
		sn = packet.SN
	}
	return deleted, nil
}

func pruneDetachedRawNodes(rawByID map[string]rawNode, rootID string) {
	if rootID == "" {
		return
	}
	reachable := map[string]bool{rootID: true}
	changed := true
	for changed {
		changed = false
		for id, rn := range rawByID {
			if !reachable[id] && reachable[rn.P] {
				reachable[id] = true
				changed = true
			}
		}
	}
	for id := range rawByID {
		if !reachable[id] {
			delete(rawByID, id)
		}
	}
}

func (c *Client) Scan(ctx context.Context, link Link) (Folder, error) {
	ctx = cloud.EnsureInlineRetryBudget(ctx, cloud.DefaultScanInlineRetryBudget)
	var response struct {
		Nodes []rawNode `json:"f"`
		SN    string    `json:"sn"`
		Gen   string    `json:"gen"`
		Noc   any       `json:"noc"`
	}
	// Deliberately omit "ca": 1 so MEGA returns a live uncached tree ("noc": 1)
	// instead of a stale pre-cached snapshot that requires /sc delta replay.
	if err := c.request(ctx, link.ID, map[string]any{"a": "f", "c": 1, "r": 1}, &response); err != nil {
		return Folder{}, err
	}
	if len(response.Nodes) == 0 {
		return Folder{}, errors.New("分享文件夹没有返回目录信息")
	}
	rawByID := make(map[string]rawNode, len(response.Nodes))
	for _, raw := range response.Nodes {
		if raw.T != 0 && raw.T != 1 {
			continue
		}
		if !handlePattern.MatchString(raw.H) || raw.S < 0 {
			return Folder{}, errors.New("MEGA 返回了无效的节点信息")
		}
		if _, exists := rawByID[raw.H]; exists {
			return Folder{}, errors.New("MEGA 返回了重复节点")
		}
		rawByID[raw.H] = raw
	}
	var rootID string
	for _, raw := range rawByID {
		if _, exists := rawByID[raw.P]; !exists && raw.T == 1 {
			if rootID == "" {
				rootID = raw.H
			}
		}
	}
	// Fallback safety net: if MEGA still serves a pre-cached snapshot ("gen" set without "noc"),
	// replay pending /sc actionpackets so newly added/updated/deleted nodes are never missed.
	if strings.TrimSpace(response.Gen) != "" && response.SN != "" && response.Noc == nil {
		deleted, err := c.catchUpDeltas(ctx, link.ID, response.SN, rawByID)
		if err != nil {
			return Folder{}, err
		}
		if deleted > 0 {
			pruneDetachedRawNodes(rawByID, rootID)
		}
	}
	share, _ := aes.NewCipher(link.Key)
	nodes := make(map[string]Node, len(rawByID))
	for _, raw := range rawByID {
		var key []byte
		var name string
		for _, alternative := range strings.Split(raw.K, "/") {
			parts := strings.Split(alternative, ":")
			if len(parts) != 2 {
				continue
			}
			var err error
			key, name, err = decodeNode(share, parts[1], raw.A, raw.T == 1)
			if err == nil {
				break
			}
		}
		nodeURL := ""
		if link.URL != "" {
			nodeURL = NodeURL(link.URL, raw.H, raw.T == 1)
		}
		nodes[raw.H] = Node{
			ID:        raw.H,
			Parent:    raw.P,
			Name:      name,
			Directory: raw.T == 1,
			Size:      raw.S,
			Modified:  raw.TS,
			URL:       nodeURL,
			Key:       base64.RawURLEncoding.EncodeToString(key),
		}
	}
	var root Node
	for _, node := range nodes {
		if _, exists := nodes[node.Parent]; !exists {
			if root.ID != "" || !node.Directory {
				return Folder{}, errors.New("分享目录结构不完整，原有索引已保留")
			}
			root = node
		}
	}
	if root.ID == "" {
		return Folder{}, errors.New("找不到分享文件夹根目录")
	}
	if root.Name == "" {
		return Folder{}, errors.New("无法解密分享根目录，请核对链接密钥；原有索引已保留")
	}
	result := Folder{ID: root.ID, Name: root.Name, Nodes: make([]Node, 0, len(nodes)-1)}
	for _, node := range nodes {
		if node.ID == root.ID {
			continue
		}
		if node.Name == "" {
			result.Unreadable++
			result.UnreadableIDs = append(result.UnreadableIDs, node.ID)
			issue, err := describeUnreadable(node, root, nodes)
			if err != nil {
				return Folder{}, err
			}
			result.Issues = append(result.Issues, issue)
			continue
		}
		path := []string{node.Name}
		parent := node.Parent
		seen := map[string]bool{node.ID: true}
		readable := true
		for parent != root.ID {
			p, ok := nodes[parent]
			if !ok || !p.Directory || seen[parent] || len(path) > 256 {
				return Folder{}, errors.New("分享目录存在无效层级，原有索引已保留")
			}
			if p.Name == "" {
				readable = false
				break
			}
			seen[parent] = true
			path = append(path, p.Name)
			parent = p.Parent
		}
		if !readable {
			result.Unreadable++
			result.UnreadableIDs = append(result.UnreadableIDs, node.ID)
			continue
		}
		for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
			path[i], path[j] = path[j], path[i]
		}
		node.Path = strings.Join(path, "/")
		result.Nodes = append(result.Nodes, node)
	}
	sort.Slice(result.Nodes, func(i, j int) bool { return result.Nodes[i].Path < result.Nodes[j].Path })
	sort.Slice(result.Issues, func(i, j int) bool { return result.Issues[i].Path < result.Issues[j].Path })
	return result, nil
}

func describeUnreadable(node, root Node, nodes map[string]Node) (NodeIssue, error) {
	ancestors := []Node{}
	seen := map[string]bool{node.ID: true}
	parent := node.Parent
	for parent != root.ID {
		p, ok := nodes[parent]
		if !ok || !p.Directory || seen[parent] || len(ancestors) > 256 {
			return NodeIssue{}, errors.New("分享目录存在无效层级，原有索引已保留")
		}
		seen[parent] = true
		ancestors = append(ancestors, p)
		parent = p.Parent
	}
	parts := []string{}
	location := root.ID
	unknown := false
	for i := len(ancestors) - 1; i >= 0; i-- {
		p := ancestors[i]
		name := p.Name
		if name == "" {
			name = "名称无法解密（" + p.ID + "）"
			unknown = true
		}
		parts = append(parts, name)
		if !unknown {
			location = p.ID
		}
	}
	parentPath := "/" + strings.Join(parts, "/")
	name := "名称无法解密（" + node.ID + "）"
	path := strings.TrimRight(parentPath, "/") + "/" + name
	return NodeIssue{NodeID: node.ID, ParentID: node.Parent, ParentPath: parentPath, Path: path, Directory: node.Directory, LocationID: location}, nil
}

func (c *Client) DownloadURL(ctx context.Context, folderID, nodeID string) (string, int64, error) {
	var result struct {
		URL  string `json:"g"`
		Size int64  `json:"s"`
	}
	if err := c.request(ctx, folderID, map[string]any{"a": "g", "g": 1, "n": nodeID, "ssl": 2}, &result); err != nil {
		return "", 0, err
	}
	u, err := url.Parse(result.URL)
	if err != nil || u.Hostname() == "" || u.Scheme != "https" || u.User != nil {
		return "", 0, errors.New("MEGA 未返回有效的 HTTPS 下载地址")
	}
	return result.URL, result.Size, nil
}
