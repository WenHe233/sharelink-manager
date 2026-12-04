// SPDX-License-Identifier: AGPL-3.0-only
package cloud

import (
	"errors"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// ClientConfig contains parameters passed to a provider's NewClient factory.
type ClientConfig struct {
	Link     Link
	Password string
	Username string
	ProxyURL string
	APIKey   string
	HTTPPool *HTTPClientPool
}

// Pool returns cfg.HTTPPool or DefaultHTTPPool when nil.
func (cfg ClientConfig) Pool() *HTTPClientPool {
	if cfg.HTTPPool != nil {
		return cfg.HTTPPool
	}
	return DefaultHTTPPool
}

// ProviderSpec declaratively describes a cloud share provider for the registry.
type ProviderSpec struct {
	ID                  string
	Aliases             []string
	DisplayName         string
	SupportsPassword    bool
	SupportsAPIKey      bool
	SupportsSubtree     bool
	AutoDetectPriority  int
	ScanTimeout         time.Duration
	ParseLink           func(raw string) (ParsedLink, error)
	ParseExplicitLink   func(raw string) (ParsedLink, error)
	CanonicalKey        func(raw string) string
	ValidateExternalURL func(raw string) bool
	NodeURL             func(sourceURL string, node Node) string
	NewClient           func(cfg ClientConfig) (Provider, error)
}

// Registry stores registered ProviderSpecs and dispatches link parsing,
// canonicalization, URL validation, and client construction.
type Registry struct {
	mu      sync.RWMutex
	specs   map[string]ProviderSpec
	aliases map[string]string
}

// DefaultRegistry is the process-wide registry populated by provider init() calls.
var DefaultRegistry = NewRegistry()

func NewRegistry() *Registry {
	return &Registry{
		specs:   make(map[string]ProviderSpec),
		aliases: make(map[string]string),
	}
}

func (r *Registry) Register(spec ProviderSpec) {
	if spec.ID == "" {
		panic("cloud: provider spec ID must not be empty")
	}
	if spec.ScanTimeout <= 0 {
		spec.ScanTimeout = 15 * time.Minute
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs[spec.ID] = spec
	for _, alias := range spec.Aliases {
		if alias != "" && alias != spec.ID {
			r.aliases[alias] = spec.ID
		}
	}
}

func (r *Registry) resolveIDLocked(id string) string {
	id = strings.TrimSpace(strings.ToLower(id))
	if id == "" {
		return ProviderMEGA
	}
	if target, ok := r.aliases[id]; ok {
		return target
	}
	return id
}

func (r *Registry) Spec(providerID string) (ProviderSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	resolved := r.resolveIDLocked(providerID)
	spec, ok := r.specs[resolved]
	return spec, ok
}

func (r *Registry) All() []ProviderSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ProviderSpec, 0, len(r.specs))
	for _, spec := range r.specs {
		out = append(out, spec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AutoDetectPriority != out[j].AutoDetectPriority {
			return out[i].AutoDetectPriority < out[j].AutoDetectPriority
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ParseLink tries registered providers in AutoDetectPriority order.
func (r *Registry) ParseLink(raw string) (ParsedLink, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedLink{}, errors.New("请输入有效的公开文件夹分享链接")
	}
	specs := r.All()
	var matchedHostErr error
	for _, spec := range specs {
		if spec.ParseLink == nil {
			continue
		}
		parsed, err := spec.ParseLink(trimmed)
		if err == nil {
			if parsed.Provider == "" {
				parsed.Provider = spec.ID
			}
			if parsed.CanonicalKey == "" {
				if spec.CanonicalKey != nil {
					parsed.CanonicalKey = spec.CanonicalKey(parsed.URL)
				} else {
					parsed.CanonicalKey = parsed.URL
				}
			}
			return parsed, nil
		}
		// Keep a specific provider's validation message if the link clearly targets that provider's host/scheme.
		if matchedHostErr == nil && looksLikeProvider(spec.ID, trimmed) {
			matchedHostErr = err
		}
	}
	if matchedHostErr != nil {
		return ParsedLink{}, matchedHostErr
	}
	return ParsedLink{}, errors.New("无法识别该分享链接，支持 MEGA、OneDrive/SharePoint、Google Drive、Nextcloud、OpenList、WebDAV 公开文件夹链接")
}

// ParseLinkFor parses a raw link explicitly as providerID (enabling plain http(s)://
// URLs for providers such as webdav and openlist).
func (r *Registry) ParseLinkFor(providerID, raw string) (ParsedLink, error) {
	spec, ok := r.Spec(providerID)
	if !ok {
		return ParsedLink{}, errors.New("不支持的网盘类型")
	}
	parser := spec.ParseExplicitLink
	if parser == nil {
		parser = spec.ParseLink
	}
	if parser == nil {
		return ParsedLink{}, errors.New("该网盘类型未配置链接解析器")
	}
	parsed, err := parser(strings.TrimSpace(raw))
	if err != nil {
		return ParsedLink{}, err
	}
	if parsed.Provider == "" {
		parsed.Provider = spec.ID
	}
	if parsed.CanonicalKey == "" {
		if spec.CanonicalKey != nil {
			parsed.CanonicalKey = spec.CanonicalKey(parsed.URL)
		} else {
			parsed.CanonicalKey = parsed.URL
		}
	}
	return parsed, nil
}

func (r *Registry) CanonicalKey(providerID, raw string) string {
	if spec, ok := r.Spec(providerID); ok && spec.CanonicalKey != nil {
		if key := spec.CanonicalKey(raw); key != "" {
			return key
		}
	}
	if parsed, err := r.ParseLink(raw); err == nil && parsed.CanonicalKey != "" {
		return parsed.CanonicalKey
	}
	return strings.TrimSpace(raw)
}

func (r *Registry) ValidateExternalURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	for _, spec := range r.All() {
		if spec.ValidateExternalURL != nil && spec.ValidateExternalURL(trimmed) {
			return true
		}
	}
	return false
}

func (r *Registry) NodeURL(providerID, sourceURL string, node Node) string {
	if strings.TrimSpace(node.URL) != "" {
		return node.URL
	}
	if spec, ok := r.Spec(providerID); ok && spec.NodeURL != nil {
		if target := spec.NodeURL(sourceURL, node); target != "" {
			return target
		}
	}
	return sourceURL
}

func (r *Registry) NewClient(cfg ClientConfig) (Provider, error) {
	spec, ok := r.Spec(cfg.Link.Provider)
	if !ok {
		return nil, errors.New("不支持的网盘类型")
	}
	if spec.NewClient == nil {
		return nil, errors.New("该网盘类型暂不支持创建客户端")
	}
	cfg.Link.Provider = spec.ID
	return spec.NewClient(cfg)
}

func looksLikeProvider(id, raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch id {
	case ProviderMEGA:
		return strings.Contains(lower, "mega.nz") || strings.Contains(lower, "mega.co.nz")
	case ProviderOneDrive:
		return strings.Contains(lower, ".sharepoint.com") || strings.Contains(lower, ".sharepoint.cn")
	case ProviderOneDrivePersonal:
		return strings.Contains(lower, "1drv.ms") || strings.Contains(lower, "onedrive.live.com")
	case ProviderGDrive:
		return strings.Contains(lower, "drive.google.com")
	case ProviderOpenList:
		return strings.HasPrefix(lower, "openlist://") || strings.HasPrefix(lower, "openlists://")
	case ProviderWebDAV:
		return strings.HasPrefix(lower, "webdav://") || strings.HasPrefix(lower, "webdavs://") || strings.HasPrefix(lower, "dav://") || strings.HasPrefix(lower, "davs://")
	default:
		return false
	}
}

// Package-level helpers delegating to DefaultRegistry.

func Register(spec ProviderSpec)                                { DefaultRegistry.Register(spec) }
func Spec(providerID string) (ProviderSpec, bool)               { return DefaultRegistry.Spec(providerID) }
func Providers() []ProviderSpec                                 { return DefaultRegistry.All() }
func ParseLink(raw string) (ParsedLink, error)                  { return DefaultRegistry.ParseLink(raw) }
func ParseLinkFor(providerID, raw string) (ParsedLink, error)   { return DefaultRegistry.ParseLinkFor(providerID, raw) }
func CanonicalKey(providerID, raw string) string                { return DefaultRegistry.CanonicalKey(providerID, raw) }
func ValidateExternalURL(raw string) bool                       { return DefaultRegistry.ValidateExternalURL(raw) }
func NodeURL(providerID, sourceURL string, node Node) string    { return DefaultRegistry.NodeURL(providerID, sourceURL, node) }
func NewClient(cfg ClientConfig) (Provider, error)              { return DefaultRegistry.NewClient(cfg) }
