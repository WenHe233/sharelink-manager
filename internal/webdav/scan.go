// SPDX-License-Identifier: AGPL-3.0-only
package webdav

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"io"
	"net/http"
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

var propfindBody = []byte(`<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:">
  <d:prop>
    <d:displayname/>
    <d:resourcetype/>
    <d:getcontentlength/>
    <d:getlastmodified/>
    <d:getetag/>
  </d:prop>
</d:propfind>`)

type multistatusXML struct {
	Responses []responseXML `xml:"response"`
}

type responseXML struct {
	Href      string        `xml:"href"`
	Propstats []propstatXML `xml:"propstat"`
}

type propstatXML struct {
	Status string  `xml:"status"`
	Prop   propXML `xml:"prop"`
}

type propXML struct {
	DisplayName   string          `xml:"displayname"`
	ResourceType  resourceTypeXML `xml:"resourcetype"`
	ContentLength string          `xml:"getcontentlength"`
	LastModified  string          `xml:"getlastmodified"`
	ETag          string          `xml:"getetag"`
}

type resourceTypeXML struct {
	Inner []byte `xml:",innerxml"`
}

func (r resourceTypeXML) isCollection() bool {
	if len(bytes.TrimSpace(r.Inner)) == 0 {
		return false
	}
	dec := xml.NewDecoder(bytes.NewReader(r.Inner))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && strings.EqualFold(se.Name.Local, "collection") {
			return true
		}
	}
	return false
}

type remoteData struct {
	RelPath string `json:"relPath"`
	ETag    string `json:"etag,omitempty"`
}

func NodeIDForPath(relPath string) string {
	clean := strings.Trim(relPath, "/")
	if clean == "" {
		return "root"
	}
	sum := sha256.Sum256([]byte(clean))
	return fmt.Sprintf("dav_%x", sum[:12])
}

func cleanETag(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "W/")
	s = strings.TrimPrefix(s, "w/")
	return strings.Trim(s, "\"")
}

func parseModTime(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if t, err := http.ParseTime(raw); err == nil {
		return t.Unix()
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.Unix()
	}
	if t, err := time.Parse(time.RFC1123Z, raw); err == nil {
		return t.Unix()
	}
	return 0
}

func normalizeDecodedPath(rawPath string) string {
	unescaped, err := url.PathUnescape(rawPath)
	if err != nil {
		unescaped = rawPath
	}
	clean := path.Clean("/" + unescaped)
	return strings.TrimRight(clean, "/")
}

func propstatOK(status string) bool {
	s := strings.TrimSpace(status)
	if s == "" {
		return true
	}
	return strings.Contains(s, " 200 ") || strings.HasSuffix(s, " 200")
}

// List performs a Depth:1 PROPFIND on relPath and returns direct children.
func (c *Client) List(ctx context.Context, relPath, parentID string) ([]cloud.Node, error) {
	cleanRel := strings.Trim(relPath, "/")
	targetURL, err := c.buildURL(cleanRel, true)
	if err != nil {
		return nil, err
	}
	reqURL, err := url.Parse(targetURL)
	if err != nil {
		return nil, errors.New("WebDAV 目录地址无效")
	}
	reqNormPath := normalizeDecodedPath(reqURL.Path)

	rawXML, err := c.doPropfind(ctx, targetURL, propfindBody)
	if err != nil {
		return nil, err
	}

	var ms multistatusXML
	dec := xml.NewDecoder(bytes.NewReader(rawXML))
	dec.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		return input, nil
	}
	if err := dec.Decode(&ms); err != nil {
		return nil, errors.New("无法解析 WebDAV 返回的目录 XML 数据")
	}

	nodes := make([]cloud.Node, 0, len(ms.Responses))
	seenNames := map[string]bool{}
	for _, r := range ms.Responses {
		href := strings.TrimSpace(r.Href)
		if href == "" {
			continue
		}
		resolved, err := reqURL.Parse(href)
		if err != nil {
			continue
		}
		itemNormPath := normalizeDecodedPath(resolved.Path)
		if itemNormPath == reqNormPath {
			// Skip the queried directory itself.
			continue
		}
		// Ensure child lies directly under the queried directory.
		prefix := reqNormPath + "/"
		if reqNormPath == "" {
			prefix = "/"
		}
		if !strings.HasPrefix(itemNormPath, prefix) {
			continue
		}
		rem := strings.TrimPrefix(itemNormPath, prefix)
		if rem == "" || strings.Contains(rem, "/") {
			continue
		}

		// Merge properties from OK propstats.
		var isDir bool
		var size int64
		var modified int64
		var etag string
		var displayName string
		hasOK := false
		for _, ps := range r.Propstats {
			if !propstatOK(ps.Status) {
				continue
			}
			hasOK = true
			if ps.Prop.ResourceType.isCollection() {
				isDir = true
			}
			if ps.Prop.DisplayName != "" && displayName == "" {
				displayName = strings.TrimSpace(ps.Prop.DisplayName)
			}
			if ps.Prop.ContentLength != "" {
				if v, err := strconv.ParseInt(strings.TrimSpace(ps.Prop.ContentLength), 10, 64); err == nil && v >= 0 {
					size = v
				}
			}
			if ps.Prop.LastModified != "" {
				if ts := parseModTime(ps.Prop.LastModified); ts > 0 {
					modified = ts
				}
			}
			if ps.Prop.ETag != "" && etag == "" {
				etag = cleanETag(ps.Prop.ETag)
			}
		}
		if !hasOK {
			continue
		}
		if !isDir && strings.HasSuffix(href, "/") {
			isDir = true
		}

		name := rem
		if name == "" {
			name = displayName
		}
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || seenNames[name] {
			continue
		}
		seenNames[name] = true

		nodeRel := name
		if cleanRel != "" {
			nodeRel = cleanRel + "/" + name
		}
		nodeURL, _ := c.buildURL(nodeRel, isDir)
		n := cloud.Node{
			ID:        NodeIDForPath(nodeRel),
			Parent:    parentID,
			Name:      name,
			Path:      nodeRel,
			Directory: isDir,
			Size:      size,
			Modified:  modified,
			URL:       nodeURL,
		}
		if !isDir {
			n.Hash = etag
			if etag != "" {
				n.Version = "etag:" + etag
			} else {
				n.Version = fmt.Sprintf("mtime:%d:%d", modified, size)
			}
			rd, _ := json.Marshal(remoteData{RelPath: nodeRel, ETag: etag})
			n.RemoteData = string(rd)
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}

func isDegradableSubdirError(err error) bool {
	kind, _, _ := cloud.Failure(err)
	return kind == "auth" || kind == "missing"
}

func (c *Client) rootDisplayName(startPath string) string {
	if startPath != "" {
		return path.Base(startPath)
	}
	u, err := url.Parse(c.BaseURL)
	if err == nil {
		p := strings.Trim(u.Path, "/")
		if p != "" {
			if unesc, e := url.PathUnescape(path.Base(p)); e == nil && unesc != "" {
				return unesc
			}
			return path.Base(p)
		}
		if u.Hostname() != "" {
			return u.Hostname()
		}
	}
	return "WebDAV 分享"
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
	result := cloud.Folder{ID: startID, Name: c.rootDisplayName(startPath), Nodes: []cloud.Node{}}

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
