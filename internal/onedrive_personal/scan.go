// SPDX-License-Identifier: AGPL-3.0-only
package onedrive_personal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

var _ cloud.SubtreeScanner = (*Client)(nil)

const scanWorkers = 4

type driveItem struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	Size                 int64  `json:"size"`
	ETag                 string `json:"eTag"`
	CTag                 string `json:"cTag"`
	WebURL               string `json:"webUrl"`
	LastModifiedDateTime string `json:"lastModifiedDateTime"`
	DownloadURL          string `json:"@content.downloadUrl"`
	GraphDownloadURL     string `json:"@microsoft.graph.downloadUrl"`
	ParentReference      *struct {
		DriveID string `json:"driveId"`
	} `json:"parentReference"`
	Folder *struct {
		ChildCount int `json:"childCount"`
	} `json:"folder"`
	File *struct {
		MimeType string `json:"mimeType"`
		Hashes   struct {
			QuickXorHash string `json:"quickXorHash"`
			Sha1Hash     string `json:"sha1Hash"`
			Sha256Hash   string `json:"sha256Hash"`
		} `json:"hashes"`
	} `json:"file"`
	Children         []driveItem `json:"children"`
	ChildrenNextLink string      `json:"children@odata.nextLink"`
}

func (d *driveItem) downloadURL() string {
	if d.DownloadURL != "" {
		return d.DownloadURL
	}
	return d.GraphDownloadURL
}

func (d *driveItem) primaryHash() string {
	if d.File == nil {
		return ""
	}
	if d.File.Hashes.QuickXorHash != "" {
		return d.File.Hashes.QuickXorHash
	}
	if d.File.Hashes.Sha1Hash != "" {
		return d.File.Hashes.Sha1Hash
	}
	return d.File.Hashes.Sha256Hash
}

type childrenPage struct {
	Value    []driveItem `json:"value"`
	NextLink string      `json:"@odata.nextLink"`
}

type remoteData struct {
	DriveID      string `json:"driveId,omitempty"`
	ItemID       string `json:"itemId"`
	ShareToken   string `json:"shareToken"`
	AuthKey      string `json:"authKey,omitempty"`
	Backend      string `json:"backend"`
	QuickXorHash string `json:"quickXorHash,omitempty"`
	Sha1Hash     string `json:"sha1Hash,omitempty"`
	Sha256Hash   string `json:"sha256Hash,omitempty"`
}

func contentVersion(ctag, etag, hash, modified string, size int64) string {
	if ctag != "" {
		return "ctag:" + strings.Trim(ctag, "\"")
	}
	if etag != "" {
		return "etag:" + strings.Trim(etag, "\"")
	}
	if hash != "" {
		return "hash:" + hash
	}
	return fmt.Sprintf("mtime:%s:%d", modified, size)
}

func (c *Client) activeBase(backend string) (base string, useBadger bool) {
	if backend == "badger" {
		return c.personalAPIBase(), true
	}
	return c.legacyAPIBase(), false
}

func (c *Client) appendAuthKey(rawURL, authKey string) string {
	if authKey == "" {
		return rawURL
	}
	sep := "?"
	if strings.Contains(rawURL, "?") {
		sep = "&"
	}
	return rawURL + sep + "authkey=" + url.QueryEscape(authKey)
}

func (c *Client) fetchRoot(ctx context.Context) (root driveItem, backend, shareToken, driveID, authKey string, err error) {
	resolvedURL, cid, resid, ak, err := c.resolveLink(ctx)
	if err != nil {
		return driveItem{}, "", "", "", "", err
	}
	authKey = ak
	tokens := []string{EncodeShareToken(c.Link.URL)}
	if resolvedURL != "" && resolvedURL != c.Link.URL {
		tokens = append(tokens, EncodeShareToken(resolvedURL))
	}

	var firstErr error
	// Primary flow: Badger token + my.microsoftpersonalcontent.com/_api/v2.0/shares/u!<token>/driveItem
	for _, tok := range tokens {
		var item driveItem
		endpoint := c.personalAPIBase() + "/shares/" + tok + "/driveItem?$expand=children"
		e := c.doJSON(ctx, endpoint, true, &item)
		if e == nil && item.ID != "" {
			if item.ParentReference != nil {
				driveID = item.ParentReference.DriveID
			}
			if driveID == "" {
				driveID = cid
			}
			return item, "badger", tok, driveID, authKey, nil
		}
		if ctx.Err() != nil {
			return driveItem{}, "", "", "", "", ctx.Err()
		}
		if firstErr == nil {
			firstErr = e
		}
	}

	// Fallback 1: Legacy api.onedrive.com/v1.0/shares/u!<token>/root?expand=children
	for _, tok := range tokens {
		var item driveItem
		endpoint := c.appendAuthKey(c.legacyAPIBase()+"/shares/"+tok+"/root?expand=children", authKey)
		e := c.doJSON(ctx, endpoint, false, &item)
		if e == nil && item.ID != "" {
			if item.ParentReference != nil {
				driveID = item.ParentReference.DriveID
			}
			if driveID == "" {
				driveID = cid
			}
			return item, "legacy", tok, driveID, authKey, nil
		}
		if ctx.Err() != nil {
			return driveItem{}, "", "", "", "", ctx.Err()
		}
		if firstErr == nil {
			firstErr = e
		}
	}

	// Fallback 2: Consumer drives/{cid}/items/{resid}?expand=children&authkey=...
	if cid != "" && resid != "" {
		var item driveItem
		endpoint := c.appendAuthKey(c.legacyAPIBase()+"/drives/"+url.PathEscape(cid)+"/items/"+url.PathEscape(resid)+"?expand=children", authKey)
		e := c.doJSON(ctx, endpoint, false, &item)
		if e == nil && item.ID != "" {
			return item, "cid", tokens[0], cid, authKey, nil
		}
		if ctx.Err() != nil {
			return driveItem{}, "", "", "", "", ctx.Err()
		}
		if e != nil {
			firstErr = e
		}
	}

	if firstErr != nil {
		return driveItem{}, "", "", "", "", firstErr
	}
	return driveItem{}, "", "", "", "", errors.New("无法读取 OneDrive 个人版分享目录")
}

func (c *Client) itemEndpoint(backend, shareToken, driveID, itemID, authKey string) string {
	base, _ := c.activeBase(backend)
	if driveID != "" {
		return c.appendAuthKey(base+"/drives/"+url.PathEscape(driveID)+"/items/"+url.PathEscape(itemID), authKey)
	}
	return c.appendAuthKey(base+"/shares/"+shareToken+"/items/"+url.PathEscape(itemID), authKey)
}

func (c *Client) listFolderChildren(ctx context.Context, backend, shareToken, driveID, folderID, authKey, relPath string, initial []driveItem, initialNext string) ([]cloud.Node, error) {
	base, useBadger := c.activeBase(backend)
	var items []driveItem
	nextLink := initialNext

	if initial != nil {
		items = append(items, initial...)
	} else {
		var page childrenPage
		var endpoint string
		if driveID != "" {
			endpoint = c.appendAuthKey(base+"/drives/"+url.PathEscape(driveID)+"/items/"+url.PathEscape(folderID)+"/children?$top=200", authKey)
		} else {
			endpoint = c.appendAuthKey(base+"/shares/"+shareToken+"/items/"+url.PathEscape(folderID)+"/children?$top=200", authKey)
		}
		if err := c.doJSON(ctx, endpoint, useBadger, &page); err != nil {
			return nil, err
		}
		items = append(items, page.Value...)
		nextLink = page.NextLink
	}

	seenPages := map[string]bool{}
	for pageNum := 0; nextLink != ""; pageNum++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if pageNum >= 10000 {
			return nil, errors.New("目录分页超过限制")
		}
		if seenPages[nextLink] {
			return nil, errors.New("OneDrive 个人版返回了重复的分页地址")
		}
		seenPages[nextLink] = true
		var page childrenPage
		if err := c.doJSON(ctx, nextLink, useBadger, &page); err != nil {
			return nil, err
		}
		items = append(items, page.Value...)
		nextLink = page.NextLink
	}

	nodes := make([]cloud.Node, 0, len(items))
	for _, it := range items {
		if it.ID == "" || it.Name == "" || it.Name == "." || it.Name == ".." || strings.ContainsAny(it.Name, "/\\") {
			continue
		}
		isDir := it.Folder != nil
		if !isDir && it.File == nil {
			continue
		}
		fullPath := it.Name
		if relPath != "" {
			fullPath = relPath + "/" + it.Name
		}
		var modified int64
		if it.LastModifiedDateTime != "" {
			if t, err := time.Parse(time.RFC3339Nano, it.LastModifiedDateTime); err == nil {
				modified = t.Unix()
			}
		}
		itemDriveID := driveID
		if it.ParentReference != nil && it.ParentReference.DriveID != "" {
			itemDriveID = it.ParentReference.DriveID
		}
		node := cloud.Node{
			ID:        it.ID,
			Parent:    folderID,
			Name:      it.Name,
			Path:      fullPath,
			Directory: isDir,
			Size:      it.Size,
			Modified:  modified,
			URL:       it.WebURL,
		}
		if !isDir {
			if it.Size < 0 {
				return nil, errors.New("文件大小无效")
			}
			node.Hash = it.primaryHash()
			node.Version = contentVersion(it.CTag, it.ETag, node.Hash, it.LastModifiedDateTime, it.Size)
			rd := remoteData{
				DriveID:    itemDriveID,
				ItemID:     it.ID,
				ShareToken: shareToken,
				AuthKey:    authKey,
				Backend:    backend,
			}
			if it.File != nil {
				rd.QuickXorHash = it.File.Hashes.QuickXorHash
				rd.Sha1Hash = it.File.Hashes.Sha1Hash
				rd.Sha256Hash = it.File.Hashes.Sha256Hash
			}
			rawRD, _ := json.Marshal(rd)
			node.RemoteData = string(rawRD)
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

func isDegradableSubdirError(err error) bool {
	kind, _, _ := cloud.Failure(err)
	return kind == "auth" || kind == "missing"
}

func (c *Client) Scan(ctx context.Context) (cloud.Folder, error) {
	ctx = cloud.EnsureInlineRetryBudget(ctx, cloud.DefaultScanInlineRetryBudget)
	rootItem, backend, shareToken, driveID, authKey, err := c.fetchRoot(ctx)
	if err != nil {
		return cloud.Folder{}, err
	}
	if rootItem.Folder == nil {
		return cloud.Folder{}, errors.New("此 OneDrive 个人版链接指向单个文件而非公开文件夹")
	}
	c.mu.Lock()
	c.activeBackend = backend
	c.activeToken = shareToken
	if driveID != "" {
		c.cid = driveID
	}
	c.mu.Unlock()

	rootName := rootItem.Name
	if rootName == "" {
		rootName = "OneDrive 个人版分享"
	}
	return c.walkTree(ctx, backend, shareToken, driveID, authKey, rootItem.ID, rootName, "", rootItem.Children, rootItem.ChildrenNextLink)
}

// ScanSubtree traverses only the requested subfolder without rescanning the share root.
func (c *Client) ScanSubtree(ctx context.Context, nodeID, relPath string) (cloud.ScanResult, error) {
	ctx = cloud.EnsureInlineRetryBudget(ctx, cloud.DefaultScanInlineRetryBudget)
	cleanRel := strings.Trim(relPath, "/")

	c.mu.Lock()
	backend := c.activeBackend
	shareToken := c.activeToken
	driveID := c.cid
	authKey := c.authKey
	c.mu.Unlock()

	if backend == "" || shareToken == "" {
		rootItem, b, tok, did, ak, err := c.fetchRoot(ctx)
		if err != nil {
			return cloud.ScanResult{}, err
		}
		backend, shareToken, driveID, authKey = b, tok, did, ak
		c.mu.Lock()
		c.activeBackend = backend
		c.activeToken = shareToken
		if driveID != "" {
			c.cid = driveID
		}
		c.mu.Unlock()
		if nodeID == "" || nodeID == rootItem.ID || cleanRel == "" {
			return c.walkTree(ctx, backend, shareToken, driveID, authKey, rootItem.ID, rootItem.Name, "", rootItem.Children, rootItem.ChildrenNextLink)
		}
	}
	if nodeID == "" {
		return c.Scan(ctx)
	}
	name := path.Base(cleanRel)
	if cleanRel == "" {
		name = "OneDrive 个人版分享"
	}
	return c.walkTree(ctx, backend, shareToken, driveID, authKey, nodeID, name, cleanRel, nil, "")
}

func (c *Client) walkTree(ctx context.Context, backend, shareToken, driveID, authKey, startID, startName, startPath string, initialChildren []driveItem, initialNext string) (cloud.Folder, error) {
	result := cloud.Folder{ID: startID, Name: startName, Nodes: []cloud.Node{}}

	type job struct {
		id         string
		parentID   string
		path       string
		parentPath string
		isRoot     bool
		initial    []driveItem
		initNext   string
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
				n, e := c.listFolderChildren(scanCtx, backend, shareToken, driveID, j.id, authKey, j.path, j.initial, j.initNext)
				resultsCh <- answer{job: j, nodes: n, err: e}
			}
		}()
	}

	queue := []job{{
		id:         startID,
		path:       startPath,
		parentPath: "/",
		isRoot:     true,
		initial:    initialChildren,
		initNext:   initialNext,
	}}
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
