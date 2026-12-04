// SPDX-License-Identifier: AGPL-3.0-only
package gdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"golang.org/x/net/html"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var _ cloud.SubtreeScanner = (*Client)(nil)

const scanWorkers = 4

type remoteData struct {
	FileID      string `json:"fileId"`
	ResourceKey string `json:"resourceKey,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	SHA1        string `json:"sha1,omitempty"`
	MD5         string `json:"md5,omitempty"`
}

type apiFile struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	MimeType       string `json:"mimeType"`
	Size           string `json:"size"`
	ModifiedTime   string `json:"modifiedTime"`
	MD5Checksum    string `json:"md5Checksum"`
	SHA1Checksum   string `json:"sha1Checksum"`
	SHA256Checksum string `json:"sha256Checksum"`
	WebViewLink    string `json:"webViewLink"`
}

func (c *Client) listFolderAPI(ctx context.Context, folderID, relPath string) ([]cloud.Node, error) {
	headers := map[string]string{
		"Accept":                    "application/json",
		"X-Goog-Drive-Resource-Keys": c.resourceKeyHeader(folderID),
	}
	nodes := []cloud.Node{}
	seenPages := map[string]bool{}
	pageToken := ""
	for page := 0; ; page++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if page >= 10000 {
			return nil, errors.New("Google Drive 目录分页超过限制")
		}
		q := url.Values{}
		q.Set("q", fmt.Sprintf("'%s' in parents and trashed = false", folderID))
		q.Set("fields", "nextPageToken,files(id,name,mimeType,size,modifiedTime,md5Checksum,sha1Checksum,sha256Checksum,webViewLink)")
		q.Set("pageSize", "1000")
		q.Set("supportsAllDrives", "true")
		q.Set("includeItemsFromAllDrives", "true")
		q.Set("key", c.APIKey)
		if pageToken != "" {
			q.Set("pageToken", pageToken)
		}
		endpoint := c.apiBase() + "/drive/v3/files?" + q.Encode()
		_, _, raw, err := c.doGet(ctx, endpoint, headers)
		if err != nil {
			return nil, err
		}
		var resp struct {
			NextPageToken string    `json:"nextPageToken"`
			Files         []apiFile `json:"files"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, errors.New("无法解析 Google Drive API 返回的目录数据")
		}
		for _, f := range resp.Files {
			if f.ID == "" || f.Name == "" || f.Name == "." || f.Name == ".." || strings.ContainsAny(f.Name, "/\\") {
				continue
			}
			isDir := f.MimeType == folderMimeType
			// Skip non-downloadable virtual Google Docs/Sheets/Shortcuts.
			if !isDir && strings.HasPrefix(f.MimeType, "application/vnd.google-apps.") {
				continue
			}
			fullPath := f.Name
			if relPath != "" {
				fullPath = relPath + "/" + f.Name
			}
			var modified int64
			if f.ModifiedTime != "" {
				if t, err := time.Parse(time.RFC3339Nano, f.ModifiedTime); err == nil {
					modified = t.Unix()
				}
			}
			var size int64
			if !isDir && f.Size != "" {
				parsed, err := strconv.ParseInt(f.Size, 10, 64)
				if err != nil || parsed < 0 {
					return nil, errors.New("文件大小无效")
				}
				size = parsed
			}
			itemURL := f.WebViewLink
			if itemURL == "" {
				itemURL = NodeURL(c.Link.URL, cloud.Node{ID: f.ID, Directory: isDir})
			}
			node := cloud.Node{
				ID:        f.ID,
				Parent:    folderID,
				Name:      f.Name,
				Path:      fullPath,
				Directory: isDir,
				Size:      size,
				Modified:  modified,
				URL:       itemURL,
			}
			if !isDir {
				primaryHash := strings.ToLower(f.SHA256Checksum)
				if primaryHash == "" {
					primaryHash = strings.ToLower(f.SHA1Checksum)
				}
				if primaryHash == "" {
					primaryHash = strings.ToLower(f.MD5Checksum)
				}
				node.Hash = primaryHash
				if primaryHash != "" {
					node.Version = "hash:" + primaryHash
				} else {
					node.Version = fmt.Sprintf("mtime:%d:%d", modified, size)
				}
				rd, _ := json.Marshal(remoteData{
					FileID:      f.ID,
					ResourceKey: c.Link.ResourceKey,
					SHA256:      strings.ToLower(f.SHA256Checksum),
					SHA1:        strings.ToLower(f.SHA1Checksum),
					MD5:         strings.ToLower(f.MD5Checksum),
				})
				node.RemoteData = string(rd)
			}
			nodes = append(nodes, node)
		}
		if resp.NextPageToken == "" {
			return nodes, nil
		}
		if seenPages[resp.NextPageToken] {
			return nil, errors.New("Google Drive 返回了重复的分页游标")
		}
		seenPages[resp.NextPageToken] = true
		pageToken = resp.NextPageToken
	}
}

func (c *Client) fetchFolderNameAPI(ctx context.Context, folderID string) string {
	q := url.Values{}
	q.Set("fields", "id,name,mimeType")
	q.Set("supportsAllDrives", "true")
	q.Set("includeItemsFromAllDrives", "true")
	q.Set("key", c.APIKey)
	headers := map[string]string{
		"Accept":                    "application/json",
		"X-Goog-Drive-Resource-Keys": c.resourceKeyHeader(folderID),
	}
	_, _, raw, err := c.doGet(ctx, c.apiBase()+"/drive/v3/files/"+url.PathEscape(folderID)+"?"+q.Encode(), headers)
	if err != nil {
		return ""
	}
	var info struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &info) == nil {
		return strings.TrimSpace(info.Name)
	}
	return ""
}

// --- Unauthenticated public folder HTML / _DRIVE_ivd / embeddedfolderview fallback ---

var (
	driveIVDPattern = regexp.MustCompile(`window\s*\[\s*['"]_DRIVE_ivd['"]\s*\]\s*=\s*'((?:\\.|[^'\\])*)'`)
	hexEscapeRe     = regexp.MustCompile(`\\x([0-9a-fA-F]{2})`)
	titlePattern    = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
)

func unescapeJSString(s string) string {
	s = hexEscapeRe.ReplaceAllStringFunc(s, func(m string) string {
		v, err := strconv.ParseUint(m[2:], 16, 8)
		if err != nil {
			return m
		}
		return string([]byte{byte(v)})
	})
	s = strings.ReplaceAll(s, `\/`, `/`)
	s = strings.ReplaceAll(s, `\'`, `'`)
	return s
}

func extractHTMLTitle(body []byte) string {
	m := titlePattern.FindSubmatch(body)
	if len(m) < 2 {
		return ""
	}
	t := strings.TrimSpace(html.UnescapeString(string(m[1])))
	t = strings.TrimSuffix(t, " - Google Drive")
	t = strings.TrimSuffix(t, " - Google 云端硬盘")
	return strings.TrimSpace(t)
}

func parseDriveIVD(body []byte, folderID, relPath, resourceKey string) ([]cloud.Node, bool) {
	m := driveIVDPattern.FindSubmatch(body)
	if len(m) < 2 {
		return nil, false
	}
	unescaped := unescapeJSString(string(m[1]))
	// _DRIVE_ivd decodes as a JSON array whose element [0] is an array of file entries (or null if empty).
	var root []json.RawMessage
	if err := json.Unmarshal([]byte(unescaped), &root); err != nil || len(root) == 0 {
		return nil, false
	}
	if string(bytes.TrimSpace(root[0])) == "null" {
		return []cloud.Node{}, true
	}
	var entries [][]json.RawMessage
	if err := json.Unmarshal(root[0], &entries); err != nil {
		return nil, false
	}

	nodes := make([]cloud.Node, 0, len(entries))
	for _, entry := range entries {
		if len(entry) < 4 {
			continue
		}
		var id, name, mime string
		_ = json.Unmarshal(entry[0], &id)
		_ = json.Unmarshal(entry[2], &name)
		_ = json.Unmarshal(entry[3], &mime)
		if id == "" || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
			continue
		}
		isDir := mime == folderMimeType
		if !isDir && strings.HasPrefix(mime, "application/vnd.google-apps.") {
			continue
		}
		var size int64
		if !isDir && len(entry) > 13 {
			var sizeVal any
			if json.Unmarshal(entry[13], &sizeVal) == nil {
				switch v := sizeVal.(type) {
				case float64:
					size = int64(v)
				case string:
					size, _ = strconv.ParseInt(v, 10, 64)
				}
			}
		}
		var modified int64
		if len(entry) > 9 {
			var modVal any
			if json.Unmarshal(entry[9], &modVal) == nil {
				if f, ok := modVal.(float64); ok && f > 0 {
					if f > 1e12 {
						modified = int64(f / 1000)
					} else {
						modified = int64(f)
					}
				}
			}
		}
		fullPath := name
		if relPath != "" {
			fullPath = relPath + "/" + name
		}
		node := cloud.Node{
			ID:        id,
			Parent:    folderID,
			Name:      name,
			Path:      fullPath,
			Directory: isDir,
			Size:      size,
			Modified:  modified,
			URL:       NodeURL("", cloud.Node{ID: id, Directory: isDir}),
		}
		if !isDir {
			node.Version = fmt.Sprintf("mtime:%d:%d", modified, size)
			rd, _ := json.Marshal(remoteData{FileID: id, ResourceKey: resourceKey})
			node.RemoteData = string(rd)
		}
		nodes = append(nodes, node)
	}
	return nodes, true
}

func parseEmbeddedFolderView(body []byte, folderID, relPath, resourceKey string) ([]cloud.Node, bool) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, false
	}
	attr := func(n *html.Node, key string) string {
		for _, a := range n.Attr {
			if a.Key == key {
				return a.Val
			}
		}
		return ""
	}
	var textOf func(*html.Node) string
	textOf = func(n *html.Node) string {
		if n.Type == html.TextNode {
			return n.Data
		}
		var sb strings.Builder
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			sb.WriteString(textOf(ch))
		}
		return sb.String()
	}

	nodes := []cloud.Node{}
	foundContainer := false
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "div" {
			cls := attr(n, "class")
			if strings.Contains(cls, "flip-entries") {
				foundContainer = true
			}
			idAttr := attr(n, "id")
			if strings.Contains(cls, "flip-entry") && strings.HasPrefix(idAttr, "entry-") {
				foundContainer = true
				itemID := strings.TrimPrefix(idAttr, "entry-")
				var name string
				var href string
				var scanChild func(*html.Node)
				scanChild = func(ch *html.Node) {
					if ch.Type == html.ElementNode {
						if ch.Data == "a" && href == "" {
							href = attr(ch, "href")
						}
						if strings.Contains(attr(ch, "class"), "flip-entry-title") && name == "" {
							name = strings.TrimSpace(textOf(ch))
						}
					}
					for sub := ch.FirstChild; sub != nil; sub = sub.NextSibling {
						scanChild(sub)
					}
				}
				scanChild(n)
				if itemID != "" && name != "" && !strings.ContainsAny(name, "/\\") {
					isDir := strings.Contains(href, "/folders/") || strings.Contains(href, "folderview")
					fullPath := name
					if relPath != "" {
						fullPath = relPath + "/" + name
					}
					node := cloud.Node{
						ID:        itemID,
						Parent:    folderID,
						Name:      name,
						Path:      fullPath,
						Directory: isDir,
						URL:       NodeURL("", cloud.Node{ID: itemID, Directory: isDir}),
					}
					if !isDir {
						rd, _ := json.Marshal(remoteData{FileID: itemID, ResourceKey: resourceKey})
						node.RemoteData = string(rd)
					}
					nodes = append(nodes, node)
				}
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return nodes, foundContainer
}

func (c *Client) listFolderWeb(ctx context.Context, folderID, relPath string) ([]cloud.Node, string, error) {
	q := url.Values{"hl": {"en"}}
	if c.Link.ResourceKey != "" {
		q.Set("resourcekey", c.Link.ResourceKey)
	}
	folderURL := c.webBase() + "/drive/folders/" + url.PathEscape(folderID) + "?" + q.Encode()
	finalURL, _, body, err := c.doGet(ctx, folderURL, map[string]string{"Accept": "text/html"})
	if err != nil {
		return nil, "", err
	}
	if strings.Contains(strings.ToLower(finalURL), "accounts.google.com") {
		return nil, "", &cloud.TransferError{Kind: "auth", Message: "此 Google Drive 文件夹需要登录访问，请确认已设为公开或在设置中配置 API Key"}
	}
	title := extractHTMLTitle(body)
	if nodes, ok := parseDriveIVD(body, folderID, relPath, c.Link.ResourceKey); ok {
		return nodes, title, nil
	}

	// Fallback to embeddedfolderview HTML parsing.
	eq := url.Values{"id": {folderID}}
	if c.Link.ResourceKey != "" {
		eq.Set("resourcekey", c.Link.ResourceKey)
	}
	embedURL := c.webBase() + "/embeddedfolderview?" + eq.Encode()
	finalEmbed, _, embedBody, embedErr := c.doGet(ctx, embedURL, map[string]string{"Accept": "text/html"})
	if embedErr == nil && !strings.Contains(strings.ToLower(finalEmbed), "accounts.google.com") {
		if title == "" {
			title = extractHTMLTitle(embedBody)
		}
		if nodes, ok := parseEmbeddedFolderView(embedBody, folderID, relPath, c.Link.ResourceKey); ok {
			return nodes, title, nil
		}
	}
	return nil, title, &cloud.TransferError{Kind: "auth", Message: "无法匿名解析 Google Drive 目录（可能受限或需要配置 Google Drive API Key）"}
}

func isDegradableSubdirError(err error) bool {
	kind, _, _ := cloud.Failure(err)
	return kind == "auth" || kind == "missing"
}

func (c *Client) Scan(ctx context.Context) (cloud.Folder, error) {
	return c.scanFrom(ctx, c.Link.FolderID, "")
}

func (c *Client) ScanSubtree(ctx context.Context, nodeID, relPath string) (cloud.ScanResult, error) {
	if nodeID == "" {
		nodeID = c.Link.FolderID
	}
	return c.scanFrom(ctx, nodeID, strings.Trim(relPath, "/"))
}

func (c *Client) scanFrom(ctx context.Context, startID, startPath string) (cloud.Folder, error) {
	ctx = cloud.EnsureInlineRetryBudget(ctx, cloud.DefaultScanInlineRetryBudget)
	rootName := "Google Drive 分享 " + startID
	if startPath != "" {
		rootName = path.Base(startPath)
	} else if c.APIKey != "" {
		if n := c.fetchFolderNameAPI(ctx, startID); n != "" {
			rootName = n
		}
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
		title string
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
				if c.APIKey != "" {
					n, e := c.listFolderAPI(scanCtx, j.id, j.path)
					resultsCh <- answer{job: j, nodes: n, err: e}
				} else {
					n, title, e := c.listFolderWeb(scanCtx, j.id, j.path)
					resultsCh <- answer{job: j, nodes: n, title: title, err: e}
				}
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
			if a.job.isRoot && startPath == "" && a.title != "" {
				result.Name = a.title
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
