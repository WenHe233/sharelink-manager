// SPDX-License-Identifier: AGPL-3.0-only
package openlist

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

var _ cloud.SubtreeScanner = (*Client)(nil)

const (
	scanWorkers = 4
	pageSize    = 200
)

type hashInfo struct {
	SHA256 string `json:"sha256"`
	SHA1   string `json:"sha1"`
	MD5    string `json:"md5"`
}

type fsObject struct {
	Name       string          `json:"name"`
	Size       int64           `json:"size"`
	IsDir      bool            `json:"is_dir"`
	Modified   string          `json:"modified"`
	Sign       string          `json:"sign"`
	RawURL     string          `json:"raw_url"`
	HashInfo   *hashInfo       `json:"hash_info"`
	HashLegacy json.RawMessage `json:"hashinfo"`
}

func (o *fsObject) hashes() hashInfo {
	if o.HashInfo != nil {
		return *o.HashInfo
	}
	if len(o.HashLegacy) == 0 || string(o.HashLegacy) == "null" {
		return hashInfo{}
	}
	var h hashInfo
	if json.Unmarshal(o.HashLegacy, &h) == nil {
		return h
	}
	var asStr string
	if json.Unmarshal(o.HashLegacy, &asStr) == nil && asStr != "" {
		_ = json.Unmarshal([]byte(asStr), &h)
	}
	return h
}

func (h hashInfo) primary() string {
	if h.SHA256 != "" {
		return strings.ToLower(h.SHA256)
	}
	if h.SHA1 != "" {
		return strings.ToLower(h.SHA1)
	}
	if h.MD5 != "" {
		return strings.ToLower(h.MD5)
	}
	return ""
}

type remoteData struct {
	FullPath string `json:"fullPath"`
	Sign     string `json:"sign,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	SHA1     string `json:"sha1,omitempty"`
	MD5      string `json:"md5,omitempty"`
}

func NodeIDForPath(relPath string) string {
	clean := strings.Trim(relPath, "/")
	if clean == "" {
		return "root"
	}
	sum := sha256.Sum256([]byte(clean))
	return fmt.Sprintf("ol_%x", sum[:12])
}

func (c *Client) fullRemotePath(relPath string) string {
	rel := strings.Trim(relPath, "/")
	if rel == "" {
		return c.Link.RootPath
	}
	if c.Link.RootPath == "/" {
		return "/" + rel
	}
	return strings.TrimRight(c.Link.RootPath, "/") + "/" + rel
}

func (c *Client) List(ctx context.Context, relPath, parentID string) ([]cloud.Node, error) {
	cleanRel := strings.Trim(relPath, "/")
	remoteDir := c.fullRemotePath(cleanRel)

	nodes := []cloud.Node{}
	seenNames := map[string]bool{}
	fetched := 0
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if page > 10000 {
			return nil, errors.New("OpenList 目录分页超过限制")
		}
		var data struct {
			Content []fsObject `json:"content"`
			Total   int        `json:"total"`
		}
		reqBody := map[string]any{
			"path":     remoteDir,
			"password": c.Password,
			"page":     page,
			"per_page": pageSize,
			"refresh":  false,
		}
		if err := c.postJSON(ctx, "/api/fs/list", reqBody, &data); err != nil {
			return nil, err
		}
		for _, obj := range data.Content {
			if obj.Name == "" || obj.Name == "." || obj.Name == ".." || strings.ContainsAny(obj.Name, "/\\") || seenNames[obj.Name] {
				continue
			}
			seenNames[obj.Name] = true
			nodeRel := obj.Name
			if cleanRel != "" {
				nodeRel = cleanRel + "/" + obj.Name
			}
			fullPath := c.fullRemotePath(nodeRel)
			var modified int64
			if obj.Modified != "" {
				if t, err := time.Parse(time.RFC3339Nano, obj.Modified); err == nil {
					modified = t.Unix()
				}
			}
			n := cloud.Node{
				ID:        NodeIDForPath(nodeRel),
				Parent:    parentID,
				Name:      obj.Name,
				Path:      nodeRel,
				Directory: obj.IsDir,
				Size:      obj.Size,
				Modified:  modified,
				URL:       c.Link.Origin + escapePathSegments(fullPath),
			}
			if !obj.IsDir {
				if obj.Size < 0 {
					return nil, errors.New("文件大小无效")
				}
				h := obj.hashes()
				n.Hash = h.primary()
				if n.Hash != "" {
					n.Version = "hash:" + n.Hash
				} else {
					n.Version = fmt.Sprintf("mtime:%d:%d", modified, obj.Size)
				}
				rd, _ := json.Marshal(remoteData{
					FullPath: fullPath,
					Sign:     obj.Sign,
					SHA256:   strings.ToLower(h.SHA256),
					SHA1:     strings.ToLower(h.SHA1),
					MD5:      strings.ToLower(h.MD5),
				})
				n.RemoteData = string(rd)
			}
			nodes = append(nodes, n)
		}
		fetched += len(data.Content)
		if len(data.Content) == 0 || fetched >= data.Total || len(data.Content) < pageSize {
			break
		}
	}
	return nodes, nil
}

func isDegradableSubdirError(err error) bool {
	kind, _, _ := cloud.Failure(err)
	return kind == "auth" || kind == "missing"
}

func (c *Client) Scan(ctx context.Context) (cloud.Folder, error) {
	return c.scanFrom(ctx, "root", "")
}

func (c *Client) ScanSubtree(ctx context.Context, nodeID, relPath string) (cloud.ScanResult, error) {
	cleanRel := strings.Trim(relPath, "/")
	if nodeID == "" {
		nodeID = NodeIDForPath(cleanRel)
	}
	return c.scanFrom(ctx, nodeID, cleanRel)
}

func (c *Client) scanFrom(ctx context.Context, startID, startPath string) (cloud.Folder, error) {
	ctx = cloud.EnsureInlineRetryBudget(ctx, cloud.DefaultScanInlineRetryBudget)
	rootName := path.Base(c.Link.RootPath)
	if startPath != "" {
		rootName = path.Base(startPath)
	} else if rootName == "/" || rootName == "." || rootName == "" {
		rootName = "OpenList 分享"
	}
	result := cloud.Folder{ID: startID, Name: rootName, Nodes: []cloud.Node{}}

	type job struct {
		id         string
		parentID   string
		path       string
		parentPath string
		isRoot     bool
	}
	type answer struct {
		job   job
		nodes []cloud.Node
		err   error
	}

	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobsCh := make(chan job)
	resultsCh := make(chan answer, scanWorkers)

	var wg sync.WaitGroup
	for range scanWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobsCh {
				n, e := c.List(scanCtx, j.path, j.id)
				resultsCh <- answer{job: j, nodes: n, err: e}
			}
		}()
	}

	queue := []job{{id: startID, path: startPath, parentPath: "/", isRoot: true}}
	seen := map[string]bool{startID: true}
	inflight := 0
	var failure error

	for len(queue) > 0 || inflight > 0 {
		var sendCh chan job
		var nextJob job
		if len(queue) > 0 && failure == nil {
			sendCh = jobsCh
			nextJob = queue[0]
		}
		select {
		case sendCh <- nextJob:
			queue = queue[1:]
			inflight++
		case a := <-resultsCh:
			inflight--
			if failure != nil {
				continue
			}
			if a.err != nil {
				location := "/" + a.job.path
				if a.job.path == "" {
					location = "/"
				}
				if !a.job.isRoot && ctx.Err() == nil && isDegradableSubdirError(a.err) {
					result.Unreadable++
					result.UnreadableIDs = append(result.UnreadableIDs, a.job.id)
					result.Issues = append(result.Issues, cloud.NodeIssue{
						NodeID:     a.job.id,
						ParentID:   a.job.parentID,
						ParentPath: a.job.parentPath,
						Path:       location,
						Directory:  true,
						LocationID: a.job.id,
						Kind:       "read",
						Message:    a.err.Error(),
					})
					continue
				}
				failure = &cloud.ScanError{
					Message: location + "：" + a.err.Error(),
					Cause:   a.err,
					Issue: cloud.NodeIssue{
						NodeID:     a.job.id,
						ParentID:   a.job.parentID,
						ParentPath: a.job.parentPath,
						Path:       location,
						Directory:  true,
						LocationID: a.job.id,
						Kind:       "read",
						Message:    a.err.Error(),
					},
				}
				queue = nil
				cancel()
				continue
			}
			for _, n := range a.nodes {
				if seen[n.ID] {
					continue
				}
				seen[n.ID] = true
				result.Nodes = append(result.Nodes, n)
				if n.Directory {
					parentLoc := "/" + a.job.path
					if a.job.path == "" {
						parentLoc = "/"
					}
					queue = append(queue, job{
						id:         n.ID,
						parentID:   a.job.id,
						path:       n.Path,
						parentPath: parentLoc,
					})
				}
			}
			if len(result.Nodes) > 1000000 {
				failure = errors.New("来源项目数超过一百万，请缩小分享范围")
				queue = nil
				cancel()
			}
		}
	}

	close(jobsCh)
	wg.Wait()

	if failure != nil {
		return cloud.Folder{}, failure
	}
	sort.Slice(result.Nodes, func(i, j int) bool { return result.Nodes[i].Path < result.Nodes[j].Path })
	sort.Slice(result.Issues, func(i, j int) bool { return result.Issues[i].Path < result.Issues[j].Path })
	sort.Strings(result.UnreadableIDs)
	return result, nil
}
