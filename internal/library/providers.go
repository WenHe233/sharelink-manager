// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
	_ "github.com/WenHe233/sharelink-manager/internal/cloud/providers"
	"github.com/WenHe233/sharelink-manager/internal/mega"
	"github.com/WenHe233/sharelink-manager/internal/secrets"
)

type clientCacheKey struct {
	sourceID     string
	provider     string
	url          string
	proxyHash    string
	passwordHash string
	apiKeyHash   string
}

func hashSecret(value string) string {
	if value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func parseSourceLink(raw string) (cloud.ParsedLink, error) {
	return cloud.DefaultRegistry.ParseLink(raw)
}

func parseSourceLinkFor(providerID, raw string) (cloud.ParsedLink, error) {
	if strings.TrimSpace(providerID) != "" {
		return cloud.DefaultRegistry.ParseLinkFor(providerID, raw)
	}
	return cloud.DefaultRegistry.ParseLink(raw)
}

func providerHints(id string) []string {
	switch id {
	case cloud.ProviderMEGA:
		return []string{
			"支持 https://mega.nz/folder/...#解密密钥",
			"链接必须保留 # 后的解密密钥",
		}
	case cloud.ProviderOneDrive:
		return []string{
			"支持 *.sharepoint.com 与 *.sharepoint.cn 公开文件夹分享链接",
			"支持带访问密码的加密分享（可直接粘贴含密码的文本）",
		}
	case cloud.ProviderOneDrivePersonal:
		return []string{
			"支持 1drv.ms 与 onedrive.live.com 公开文件夹链接",
		}
	case cloud.ProviderGDrive:
		return []string{
			"支持 drive.google.com/drive/folders/... 公开文件夹链接",
			"无需 API Key 即可扫描；配置 Google Drive API Key 可获得更快更完整的大目录扫描",
		}
	case cloud.ProviderNextcloud:
		return []string{
			"支持 Nextcloud / OwnCloud /s/<token> 公开分享链接",
			"支持带密码的公开分享",
		}
	case cloud.ProviderOpenList:
		return []string{
			"支持 openlist:// / openlists:// 链接，或手动选择此类型后粘贴 http(s):// 地址",
			"支持目录密码与访问令牌",
		}
	case cloud.ProviderWebDAV:
		return []string{
			"支持 webdav:// / dav:// 链接，或手动选择此类型后粘贴 http(s):// 目录地址",
			"如需 Basic 认证，可在密码框填写 用户名:密码",
		}
	default:
		return []string{}
	}
}

// Providers returns metadata about all registered cloud providers for UI display.
func Providers() []ProviderInfo {
	specs := cloud.DefaultRegistry.All()
	out := make([]ProviderInfo, 0, len(specs))
	for _, spec := range specs {
		out = append(out, ProviderInfo{
			ID:               spec.ID,
			DisplayName:      spec.DisplayName,
			SupportsPassword: spec.SupportsPassword,
			SupportsAPIKey:   spec.SupportsAPIKey,
			SupportsSubtree:  spec.SupportsSubtree,
			Hints:            providerHints(spec.ID),
		})
	}
	return out
}

func (s *Service) Providers() []ProviderInfo {
	return Providers()
}

type megaProvider struct {
	client *mega.Client
	link   mega.Link
}

func (p *megaProvider) Scan(ctx context.Context) (cloud.Folder, error) {
	return p.client.Scan(ctx, p.link)
}

func (p *megaProvider) Download(ctx context.Context, n cloud.Node, root *os.Root, partial string, progress cloud.Progress, options ...cloud.DownloadOptions) (string, error) {
	err := p.client.Download(ctx, p.link.ID, n, root, partial, mega.Progress(progress), options...)
	return "MEGA MAC", err
}

func (s *Service) invalidateClientCache(sourceID string) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	if s.clientCache == nil {
		return
	}
	if sourceID == "" {
		clear(s.clientCache)
		return
	}
	for k := range s.clientCache {
		if k.sourceID == sourceID {
			delete(s.clientCache, k)
		}
	}
}

func (s *Service) provider(source Source, proxy string) (cloud.Provider, error) {
	var apiKey string
	if s.store != nil {
		if raw, err := s.store.RawSettings(); err == nil {
			apiKey = strings.TrimSpace(raw.GoogleDriveAPIKey)
		}
	}
	return s.providerWithAPIKey(source, proxy, apiKey)
}

func (s *Service) providerWithAPIKey(source Source, proxy, apiKey string) (cloud.Provider, error) {
	providerID := strings.TrimSpace(source.Provider)
	if providerID == "" {
		providerID = cloud.ProviderMEGA
	}
	spec, ok := cloud.DefaultRegistry.Spec(providerID)
	if !ok {
		return nil, errors.New("不支持的网盘类型")
	}
	providerID = spec.ID

	// Only pass APIKey for providers that use it so unrelated cache keys stay clean.
	effectiveAPIKey := ""
	if spec.SupportsAPIKey {
		effectiveAPIKey = apiKey
	}

	var password string
	if source.Password != "" {
		var err error
		password, err = secrets.Unprotect(source.Password)
		if err != nil {
			return nil, err
		}
	}

	// Check cache when running in production (no per-test factory overrides) or with sourceID.
	useCache := source.ID != "" && s.newProvider == nil && s.newClient == nil && s.newOneDrive == nil
	cacheKey := clientCacheKey{
		sourceID:     source.ID,
		provider:     providerID,
		url:          source.URL,
		proxyHash:    hashSecret(proxy),
		passwordHash: hashSecret(password),
		apiKeyHash:   hashSecret(effectiveAPIKey),
	}
	if useCache {
		s.clientMu.Lock()
		if s.clientCache != nil {
			if cached, hit := s.clientCache[cacheKey]; hit {
				s.clientMu.Unlock()
				return cached, nil
			}
		}
		s.clientMu.Unlock()
	}

	cfg := cloud.ClientConfig{
		Link:     cloud.Link{ID: source.ID, URL: source.URL, Provider: providerID},
		Password: password,
		ProxyURL: proxy,
		APIKey:   effectiveAPIKey,
		HTTPPool: cloud.DefaultHTTPPool,
	}

	var client cloud.Provider
	var err error
	switch {
	case s.newProvider != nil:
		client, err = s.newProvider(cfg)
	case providerID == cloud.ProviderMEGA && s.newClient != nil:
		link, parseErr := mega.ParseLink(source.URL)
		if parseErr != nil {
			if source.ID != "" {
				link = mega.Link{ID: source.ID, URL: source.URL}
			} else {
				return nil, parseErr
			}
		}
		legacy, clientErr := s.newClient(proxy)
		if clientErr != nil {
			return nil, clientErr
		}
		client = &megaProvider{client: legacy, link: link}
	case providerID == cloud.ProviderOneDrive && s.newOneDrive != nil:
		client, err = s.newOneDrive(cfg.Link, password, proxy)
	default:
		client, err = cloud.DefaultRegistry.NewClient(cfg)
	}
	if err != nil {
		return nil, err
	}

	if useCache {
		s.clientMu.Lock()
		if s.clientCache == nil {
			s.clientCache = map[clientCacheKey]cloud.Provider{}
		}
		// Evict older cache keys for the same sourceID before caching the new one.
		for k := range s.clientCache {
			if k.sourceID == source.ID && k != cacheKey {
				delete(s.clientCache, k)
			}
		}
		s.clientCache[cacheKey] = client
		s.clientMu.Unlock()
	}
	return client, nil
}

func (s *Service) SetSourcePassword(id, password string) error {
	if len(password) > 4096 {
		return errors.New("分享密码过长")
	}
	protected, err := secrets.Protect(password)
	if err != nil {
		return err
	}
	s.mu.Lock()
	source, err := s.store.Source(id)
	if err == nil {
		spec, ok := cloud.DefaultRegistry.Spec(source.Provider)
		if !ok || !spec.SupportsPassword {
			err = errors.New("此来源不使用分享密码")
		}
	}
	if err == nil && s.scans[id] != nil {
		err = errors.New("请等待当前扫描结束后再填写密码")
	}
	if err == nil {
		tx, e := s.store.DB.Begin()
		err = e
		if err == nil {
			_, err = tx.Exec("UPDATE sources SET password=?,failure_kind='',consecutive_failures=0,next_auto_scan_at=0 WHERE id=?", protected, id)
			if err == nil {
				_, err = tx.Exec("UPDATE downloads SET password=? WHERE source_id=?", protected, id)
			}
			if err == nil {
				err = tx.Commit()
			} else {
				_ = tx.Rollback()
			}
		}
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.invalidateClientCache(id)
	s.emit("sources:changed", nil)
	return s.Scan(id)
}
