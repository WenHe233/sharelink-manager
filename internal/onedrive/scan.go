// SPDX-License-Identifier: AGPL-3.0-only
// Directory query and paging adapted from OpenListTeam/OpenList, commit
// 31ae0f5bc93e2a6d80a808ebc718a4235dfd24e2. See UPSTREAM.md.
package onedrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var _ cloud.SubtreeScanner = (*Client)(nil)

const scanWorkers = 4

type item struct {
	Kind            string `json:"FSObjType"`
	Name            string `json:"FileLeafRef"`
	Modified        string `json:"Modified."`
	Size            string `json:"File_x0020_Size"`
	ID              string `json:"UniqueId"`
	MetadataURL     string `json:".spItemUrl"`
	CTag            string `json:".ctag"`
	QuickXorHash    string `json:"QuickXorHash"`
	DotQuickXorHash string `json:".quickXorHash"`
}
type listData struct {
	Row  json.RawMessage `json:"Row"`
	Next string          `json:"NextHref"`
}
type listResult struct {
	Data listData `json:"ListData"`
	View struct {
		XML string `json:"ListViewXml"`
	} `json:"ViewMetadata"`
}
type remoteData struct {
	MetadataURL string `json:"metadataUrl"`
	ParentPath  string `json:"parentPath"`
}
type metadata struct {
	ID       string `json:"id"`
	Size     int64  `json:"size"`
	Modified string `json:"lastModifiedDateTime"`
	CTag     string `json:"cTag"`
	URL      string `json:"@content.downloadUrl"`
	GraphURL string `json:"@microsoft.graph.downloadUrl"`
	File     *struct {
		Hashes struct {
			QuickXor string `json:"quickXorHash"`
		} `json:"hashes"`
	} `json:"file"`
}

func normalID(id string) string { return strings.ToLower(strings.Trim(id, "{}")) }

func contentVersion(ctag, hash, modified string, size int64) string {
	if ctag != "" {
		return "ctag:" + strings.Trim(ctag, "\"")
	}
	if hash != "" {
		return "qx:" + hash
	}
	return fmt.Sprintf("mtime:%s:%d", modified, size)
}

func buildNodeURL(pageURL, rootServerRel, nodeRelPath string, directory bool) string {
	u, err := url.Parse(pageURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return ""
	}
	target := strings.TrimRight(rootServerRel, "/")
	if nodeRelPath != "" {
		target += "/" + strings.TrimLeft(nodeRelPath, "/")
	}
	q := u.Query()
	q.Set("id", target)
	if !directory {
		parent := strings.TrimRight(rootServerRel, "/")
		if dir := path.Dir(nodeRelPath); dir != "." && dir != "/" && dir != "" {
			parent += "/" + strings.TrimLeft(dir, "/")
		}
		q.Set("parent", parent)
	} else {
		q.Del("parent")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (c *Client) Metadata(ctx context.Context, n cloud.Node) (metadata, error) {
	var remote remoteData
	if err := json.Unmarshal([]byte(n.RemoteData), &remote); err != nil {
		return metadata{}, errors.New("下载定位信息无效，请重新扫描来源")
	}
	if remote.MetadataURL == "" {
		return metadata{}, errors.New("文件缺少下载定位信息，请重新扫描来源")
	}
	var m metadata
	err := c.requestJSON(ctx, func(*session) (string, any) { return remote.MetadataURL, nil }, &m)
	if err != nil {
		return m, err
	}
	if m.File == nil || m.ID == "" || m.Size < 0 {
		return m, errors.New("OneDrive 未返回有效的文件元数据")
	}
	if m.URL == "" {
		m.URL = m.GraphURL
	}
	return m, nil
}

const query = `query ($listServerRelativeUrl: String!,$renderListDataAsStreamParameters: RenderListDataAsStreamParameters!,$renderListDataAsStreamQueryString: String!) { legacy { renderListDataAsStream(listServerRelativeUrl: $listServerRelativeUrl,parameters: $renderListDataAsStreamParameters,queryString: $renderListDataAsStreamQueryString) } }`

func (c *Client) List(ctx context.Context, relative, parent string) ([]cloud.Node, error) {
	var first struct {
		Data struct {
			Legacy struct {
				Result *listResult `json:"renderListDataAsStream"`
			} `json:"legacy"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	var sessPage, sessRoot string
	err := c.requestJSON(ctx, func(s *session) (string, any) {
		sessPage, sessRoot = s.page, s.root
		folder := s.root
		if relative != "" {
			folder += "/" + relative
		}
		args := url.Values{"@a1": {"'" + s.list + "'"}, "RootFolder": {folder}, "TryNewExperienceSingle": {"TRUE"}}
		return s.site + "/_api/v2.1/graphql", map[string]any{"query": query, "variables": map[string]any{
			"listServerRelativeUrl": s.list, "renderListDataAsStreamParameters": map[string]any{"renderOptions": 5707527, "allowMultipleValueFilterForTaxonomyFields": true, "addRequiredFields": true, "folderServerRelativeUrl": folder}, "renderListDataAsStreamQueryString": args.Encode(),
		}}
	}, &first)
	if err != nil {
		return nil, err
	}
	if len(first.Errors) > 0 || first.Data.Legacy.Result == nil {
		return nil, errors.New("OneDrive 未返回有效的目录结果")
	}
	data := first.Data.Legacy.Result.Data
	view := first.Data.Legacy.Result.View.XML
	seenPages := map[string]bool{}
	nodes := []cloud.Node{}
	for page := 0; ; page++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if page >= 10000 {
			return nil, errors.New("目录分页超过限制")
		}
		if len(data.Row) == 0 || string(data.Row) == "null" {
			return nil, errors.New("目录响应缺少项目列表，原索引已保留")
		}
		var rows []item
		if err = json.Unmarshal(data.Row, &rows); err != nil {
			return nil, errors.New("目录项目格式无效")
		}
		for _, row := range rows {
			if row.ID == "" || row.Name == "" || row.Name == "." || row.Name == ".." || strings.ContainsAny(row.Name, "/\\") || (row.Kind != "0" && row.Kind != "1") {
				return nil, errors.New("目录项目缺少有效的标识或名称")
			}
			n := cloud.Node{ID: normalID(row.ID), Parent: parent, Name: row.Name, Directory: row.Kind == "1", Path: row.Name}
			if relative != "" {
				n.Path = relative + "/" + row.Name
			}
			if n.ID == "root" {
				return nil, errors.New("远端项目标识无效")
			}
			if sessPage != "" && sessRoot != "" {
				n.URL = buildNodeURL(sessPage, sessRoot, n.Path, n.Directory)
			}
			if row.Modified != "" {
				t, e := time.Parse(time.RFC3339Nano, row.Modified)
				if e != nil {
					return nil, errors.New("目录项目的修改时间无效")
				}
				n.Modified = t.Unix()
			}
			if !n.Directory {
				n.Size, err = strconv.ParseInt(row.Size, 10, 64)
				if err != nil || n.Size < 0 {
					return nil, errors.New("文件大小无效")
				}
				if row.MetadataURL == "" || !sameOrigin(c.Link.URL, row.MetadataURL) {
					return nil, errors.New("文件缺少有效的元数据地址")
				}
				remote, _ := json.Marshal(remoteData{MetadataURL: safeRemote(row.MetadataURL), ParentPath: relative})
				n.RemoteData = string(remote)
				qx := row.QuickXorHash
				if qx == "" {
					qx = row.DotQuickXorHash
				}
				n.Hash = qx
				n.Version = contentVersion(row.CTag, qx, row.Modified, n.Size)
				if row.CTag == "" {
					m, e := c.Metadata(ctx, n)
					if e != nil {
						return nil, e
					}
					if m.File != nil && m.File.Hashes.QuickXor != "" {
						n.Hash = m.File.Hashes.QuickXor
					}
					n.Version = contentVersion(m.CTag, n.Hash, m.Modified, m.Size)
				}
			}
			nodes = append(nodes, n)
		}
		if data.Next == "" {
			return nodes, nil
		}
		if seenPages[data.Next] || !strings.HasPrefix(data.Next, "?") {
			return nil, errors.New("OneDrive 返回了重复或无效的分页地址")
		}
		seenPages[data.Next] = true
		if view == "" {
			return nil, errors.New("目录分页缺少视图信息")
		}
		next := data.Next
		var nextPage listResult
		err = c.requestJSON(ctx, func(s *session) (string, any) {
			nextURL := s.site + "/_api/web/GetListUsingPath(DecodedUrl=@a1)/RenderListDataAsStream" + next
			u, _ := url.Parse(nextURL)
			q := u.Query()
			q.Set("@a1", "'"+s.list+"'")
			q.Set("TryNewExperienceSingle", "TRUE")
			u.RawQuery = q.Encode()
			return u.String(), map[string]any{"parameters": map[string]any{"__metadata": map[string]string{"type": "SP.RenderListDataParameters"}, "RenderOptions": 1216519, "ViewXml": view, "AllowMultipleValueFilterForTaxonomyFields": true, "AddRequiredFields": true}}
		}, &nextPage)
		if err != nil {
			return nil, err
		}
		data = nextPage.Data
	}
}

func isDegradableSubdirError(err error) bool {
	if err == nil {
		return false
	}
	var ae *accessError
	if errors.As(err, &ae) {
		return ae.code == "expired" || ae.code == "missing"
	}
	kind, _, _ := cloud.Failure(err)
	return kind == "auth" || kind == "missing"
}

func (c *Client) Scan(ctx context.Context) (cloud.Folder, error) {
	return c.scanFrom(ctx, "root", "")
}

// ScanSubtree traverses only the specified subfolder (nodeID, relPath) without
// scanning the rest of the share root.
func (c *Client) ScanSubtree(ctx context.Context, nodeID, relPath string) (cloud.ScanResult, error) {
	if nodeID == "" {
		nodeID = "root"
	}
	return c.scanFrom(ctx, nodeID, strings.Trim(relPath, "/"))
}

func (c *Client) scanFrom(ctx context.Context, startID, startPath string) (cloud.Folder, error) {
	ctx = cloud.EnsureInlineRetryBudget(ctx, cloud.DefaultScanInlineRetryBudget)
	s, err := c.getSession(ctx)
	if err != nil {
		return cloud.Folder{}, err
	}
	rootName := path.Base(s.root)
	if startPath != "" {
		rootName = path.Base(startPath)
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
					failure = errors.New("目录包含重复节点，扫描结果未保存")
					queue = nil
					cancel()
					break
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
			if failure == nil && len(result.Nodes) > 1000000 {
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
