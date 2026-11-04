// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"context"
	"errors"
	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/mega"
	"github.com/WenHe233/sharelink-manager/internal/onedrive"
	"github.com/WenHe233/sharelink-manager/internal/secrets"
	"net/url"
	"os"
	"strings"
)

func parseSourceLink(raw string) (cloud.Link, error) {
	u, err := url.Parse(raw)
	if err == nil && (strings.EqualFold(u.Hostname(), "mega.nz") || strings.EqualFold(u.Hostname(), "mega.co.nz")) {
		link, e := mega.ParseLink(raw)
		return cloud.Link{ID: link.ID, URL: link.URL, Provider: cloud.Mega}, e
	}
	return onedrive.ParseLink(raw)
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
func (s *Service) provider(source Source, proxy string) (cloud.Provider, error) {
	if source.Provider == "" || source.Provider == cloud.Mega {
		link, err := mega.ParseLink(source.URL)
		if err != nil {
			return nil, err
		}
		client, err := s.newClient(proxy)
		if err != nil {
			return nil, err
		}
		return &megaProvider{client: client, link: link}, nil
	}
	if source.Provider != cloud.OneDrive {
		return nil, errors.New("不支持的网盘类型")
	}
	password, err := secrets.Unprotect(source.Password)
	if err != nil {
		return nil, err
	}
	link := cloud.Link{ID: source.ID, URL: source.URL, Provider: cloud.OneDrive}
	if s.newOneDrive != nil {
		return s.newOneDrive(link, password, proxy)
	}
	return onedrive.NewClient(link, password, proxy)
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
	if err == nil && source.Provider != cloud.OneDrive {
		err = errors.New("此来源不使用分享密码")
	}
	if err == nil && s.scans[id] != nil {
		err = errors.New("请等待当前扫描结束后再填写密码")
	}
	if err == nil {
		tx, e := s.store.DB.Begin()
		err = e
		if err == nil {
			_, err = tx.Exec("UPDATE sources SET password=? WHERE id=?", protected, id)
			if err == nil {
				_, err = tx.Exec("UPDATE downloads SET password=? WHERE source_id=? AND provider=?", protected, id, cloud.OneDrive)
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
	return s.Scan(id)
}
