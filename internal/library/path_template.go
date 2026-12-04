package library

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
)

const DefaultPathTemplate = "{source_name} [{source_id}]/{share_path}/{filename}"

var templateVariable = regexp.MustCompile(`\{([a-z_]+)\}`)
var pathVariables = map[string]bool{
	"source_name": true, "source_id": true, "provider": true,
	"share_path": true, "relative_path": true, "watch_name": true,
	"filename": true, "stem": true, "ext": true,
	"date": true, "year": true, "month": true, "day": true,
	"category": true, "modified_date": true, "modified_year": true, "modified_month": true,
}

func normalizePathTemplate(value string) string {
	value = strings.ReplaceAll(strings.TrimSpace(value), `\`, "/")
	if value == "" {
		return DefaultPathTemplate
	}
	return value
}

func validatePathTemplate(value string) error {
	value = normalizePathTemplate(value)
	if len(value) > 1024 {
		return errors.New("路径模板不能超过 1024 字节")
	}
	parts := strings.Split(value, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return errors.New("路径模板必须是相对路径，不能有空目录、. 或 ..")
		}
		for _, token := range templateVariable.FindAllStringSubmatch(part, -1) {
			name := token[1]
			if !pathVariables[name] {
				return fmt.Errorf("未知路径变量：{%s}", name)
			}
			if name == "share_path" || name == "relative_path" {
				if part != token[0] || i == len(parts)-1 {
					return errors.New("目录变量必须单独占一级，且不能放在模板末尾")
				}
			}
			if (name == "filename" || name == "stem" || name == "ext") && i != len(parts)-1 {
				return errors.New("文件名变量只能放在模板最后一级")
			}
		}
		literal := templateVariable.ReplaceAllString(part, "x")
		if strings.ContainsAny(literal, `{}<>:"|?*`) || strings.ContainsFunc(literal, func(r rune) bool { return r < 32 || r == 127 }) {
			return errors.New("路径模板含有无效字符或变量格式")
		}
	}
	last := parts[len(parts)-1]
	if !strings.Contains(last, "{filename}") && !strings.Contains(last, "{stem}") {
		return errors.New("路径模板末尾必须包含 {filename} 或 {stem}")
	}
	return nil
}

type pathDirectory struct{ id, name string }

type sourceDirNode struct {
	name      string
	parentID  string
	component string
}

type sourceDirGraph struct {
	rootID string
	dirs   map[string]sourceDirNode
}

// parentPathCache loads each source's directory tree ONCE per batch queue operation,
// eliminating N+1 SQL queries when queueing folders containing thousands of files.
type parentPathCache struct {
	sources  map[string]*sourceDirGraph
	resolved map[string][]pathDirectory // key: sourceID + "\x00" + parentID
}

func newParentPathCache() *parentPathCache {
	return &parentPathCache{
		sources:  map[string]*sourceDirGraph{},
		resolved: map[string][]pathDirectory{},
	}
}

func (c *parentPathCache) loadSource(q interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}, sourceID string) (*sourceDirGraph, error) {
	if g, ok := c.sources[sourceID]; ok {
		return g, nil
	}
	var rootID string
	if err := q.QueryRow("SELECT root_id FROM sources WHERE id=?", sourceID).Scan(&rootID); err != nil {
		return nil, err
	}
	rows, err := q.Query("SELECT node_id,parent_id,name FROM entries WHERE source_id=? AND directory=1", sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	dirs := map[string]sourceDirNode{}
	siblingCounts := map[string]map[string]int{} // parentID -> lower(safeName) -> count
	for rows.Next() {
		var nodeID, parentID, name string
		if err = rows.Scan(&nodeID, &parentID, &name); err != nil {
			return nil, err
		}
		safe := SafeName(name)
		dirs[nodeID] = sourceDirNode{name: name, parentID: parentID, component: safe}
		lower := strings.ToLower(safe)
		if siblingCounts[parentID] == nil {
			siblingCounts[parentID] = map[string]int{}
		}
		siblingCounts[parentID][lower]++
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for id, node := range dirs {
		if siblingCounts[node.parentID][strings.ToLower(node.component)] > 1 {
			node.component += " [" + SafeName(id) + "]"
			dirs[id] = node
		}
	}
	g := &sourceDirGraph{rootID: rootID, dirs: dirs}
	c.sources[sourceID] = g
	return g, nil
}

func (c *parentPathCache) parentsFor(q interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}, e Entry) ([]pathDirectory, error) {
	cacheKey := e.SourceID + "\x00" + e.ParentID
	if cached, ok := c.resolved[cacheKey]; ok {
		return cached, nil
	}
	g, err := c.loadSource(q, e.SourceID)
	if err != nil {
		return nil, err
	}
	parents := []pathDirectory{}
	seen := map[string]bool{}
	for parent := e.ParentID; parent != g.rootID; {
		if parent == "" || seen[parent] || len(parents) >= 256 {
			return nil, errors.New("下载文件的目录层级无效，请重新扫描来源")
		}
		seen[parent] = true
		node, ok := g.dirs[parent]
		if !ok {
			return nil, errors.New("下载文件的父目录不存在，请重新扫描来源")
		}
		parents = append(parents, pathDirectory{id: parent, name: node.component})
		parent = node.parentID
	}
	for i, j := 0, len(parents)-1; i < j; i, j = i+1, j-1 {
		parents[i], parents[j] = parents[j], parents[i]
	}
	c.resolved[cacheKey] = parents
	return parents, nil
}

// Resolve node IDs rather than splitting remote text paths: a remote name may contain a slash.
func downloadParents(tx *sql.Tx, e Entry) ([]pathDirectory, error) {
	return newParentPathCache().parentsFor(tx, e)
}

func providerFolderLabel(providerID string) string {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case "", cloud.ProviderMEGA:
		return "MEGA"
	case cloud.ProviderOneDrive, "onedrive":
		return "OneDrive"
	case cloud.ProviderOneDrivePersonal:
		return "OneDrive Personal"
	case cloud.ProviderGDrive:
		return "Google Drive"
	case cloud.ProviderNextcloud:
		return "Nextcloud"
	case cloud.ProviderOpenList:
		return "OpenList"
	case cloud.ProviderWebDAV:
		return "WebDAV"
	default:
		if spec, ok := cloud.DefaultRegistry.Spec(providerID); ok && spec.DisplayName != "" {
			return SafeName(spec.DisplayName)
		}
		return SafeName(providerID)
	}
}

func renderDownloadPath(template string, e Entry, parents []pathDirectory, w *Watch, now time.Time) (string, error) {
	if err := validatePathTemplate(template); err != nil {
		return "", err
	}
	share, relative := []string{}, []string{}
	for _, p := range parents {
		share = append(share, p.name)
	}
	relative = append(relative, share...)
	watchName := "手动下载"
	if w != nil {
		watchName = w.Name
		fallback := e.SourceName
		for i, p := range parents {
			if p.id == w.NodeID {
				relative = share[i+1:]
				fallback = p.name
				break
			}
		}
		if watchName == "" {
			watchName = fallback
		}
	}
	provider := providerFolderLabel(e.Provider)
	cat := strings.TrimSpace(e.Category)
	if cat == "" {
		cat = category(e.Name, e.Directory)
	}
	modTime := now
	if e.Modified > 0 {
		modTime = time.Unix(e.Modified, 0).In(now.Location())
	}
	ext := filepath.Ext(e.Name)
	values := map[string]string{
		"source_name":    SafeName(e.SourceName),
		"source_id":      SafeName(e.SourceID),
		"provider":       provider,
		"filename":       SafeName(e.Name),
		"stem":           SafeName(strings.TrimSuffix(e.Name, ext)),
		"ext":            ext,
		"watch_name":     SafeName(watchName),
		"date":           now.Format("2006-01-02"),
		"year":           now.Format("2006"),
		"month":          now.Format("01"),
		"day":            now.Format("02"),
		"category":       SafeName(cat),
		"modified_date":  modTime.Format("2006-01-02"),
		"modified_year":  modTime.Format("2006"),
		"modified_month": modTime.Format("01"),
	}
	parts := []string{}
	for _, part := range strings.Split(normalizePathTemplate(template), "/") {
		switch part {
		case "{share_path}":
			parts = append(parts, share...)
		case "{relative_path}":
			parts = append(parts, relative...)
		default:
			rendered := templateVariable.ReplaceAllStringFunc(part, func(token string) string { return values[token[1:len(token)-1]] })
			parts = append(parts, SafeName(rendered))
		}
	}
	result := filepath.Join(parts...)
	if !filepath.IsLocal(result) {
		return "", errors.New("路径模板超出下载目录")
	}
	return result, nil
}

// Preview uses the same renderer as queueing; it never reserves a path or creates a download.
func (s *Service) PreviewDownloadPath(template string, entryID int64, watchName string) (string, error) {
	e := Entry{SourceName: "示例分享", SourceID: "abcdefgh", Name: "示例文件.pdf", Category: "document", Modified: time.Now().Unix()}
	parents := []pathDirectory{{"example", "示例目录"}, {"child", "子目录"}}
	var w *Watch
	if watchName != "" {
		w = &Watch{Name: watchName, NodeID: "example"}
	}
	if entryID != 0 {
		var err error
		e, err = s.store.Entry(entryID)
		if err != nil {
			return "", err
		}
		if e.Directory {
			files, err := s.store.Descendants(e)
			if err != nil {
				return "", err
			}
			if len(files) == 0 {
				return "", errors.New("所选文件夹内没有文件")
			}
			e = files[0]
		}
		parents, err = newParentPathCache().parentsFor(s.store.readDB(), e)
		if err != nil {
			return "", err
		}
	}
	return renderDownloadPath(template, e, parents, w, time.Now())
}
