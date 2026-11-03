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
	"time"
)

type item struct {
	Kind        string `json:"FSObjType"`
	Name        string `json:"FileLeafRef"`
	Modified    string `json:"Modified."`
	Size        string `json:"File_x0020_Size"`
	ID          string `json:"UniqueId"`
	MetadataURL string `json:".spItemUrl"`
	CTag        string `json:".ctag"`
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
	err := c.requestJSON(ctx, func(s *session) (string, any) {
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
				n.Version = contentVersion(row.CTag, "", row.Modified, n.Size)
				if row.CTag == "" {
					m, e := c.Metadata(ctx, n)
					if e != nil {
						return nil, e
					}
					n.Version = contentVersion(m.CTag, m.File.Hashes.QuickXor, m.Modified, m.Size)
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

func (c *Client) Scan(ctx context.Context) (cloud.Folder, error) {
	s, err := c.getSession(ctx)
	if err != nil {
		return cloud.Folder{}, err
	}
	result := cloud.Folder{ID: "root", Name: path.Base(s.root), Nodes: []cloud.Node{}}
	type job struct{ id, path string }
	type answer struct {
		job   job
		nodes []cloud.Node
		err   error
	}
	pending := []job{{"root", ""}}
	seen := map[string]bool{"root": true}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for len(pending) > 0 {
		count := min(2, len(pending))
		batch := append([]job(nil), pending[:count]...)
		pending = pending[count:]
		answers := make(chan answer, count)
		for _, j := range batch {
			go func(j job) { n, e := c.List(ctx, j.path, j.id); answers <- answer{j, n, e} }(j)
		}
		var failure error
		for i := 0; i < count; i++ {
			a := <-answers
			if a.err != nil {
				if failure == nil {
					location := "/" + a.job.path
					failure = &cloud.ScanError{Message: location + "：" + a.err.Error(), Cause: a.err, Issue: cloud.NodeIssue{NodeID: a.job.id, ParentPath: location, Path: location, Directory: true, LocationID: a.job.id, Kind: "read", Message: a.err.Error()}}
					cancel()
				}
				continue
			}
			for _, n := range a.nodes {
				if seen[n.ID] {
					if failure == nil {
						failure = errors.New("目录包含重复节点，扫描结果未保存")
						cancel()
					}
					continue
				}
				seen[n.ID] = true
				result.Nodes = append(result.Nodes, n)
				if n.Directory {
					pending = append(pending, job{n.ID, n.Path})
				}
			}
		}
		if failure != nil {
			return cloud.Folder{}, failure
		}
		if len(result.Nodes) > 1000000 {
			return cloud.Folder{}, errors.New("来源项目数超过一百万，请缩小分享范围")
		}
	}
	sort.Slice(result.Nodes, func(i, j int) bool { return result.Nodes[i].Path < result.Nodes[j].Path })
	return result, nil
}
