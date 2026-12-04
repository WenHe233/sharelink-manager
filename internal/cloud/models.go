// SPDX-License-Identifier: AGPL-3.0-only
package cloud

import (
	"context"
	"os"
)

const (
	Mega     = "mega"
	OneDrive = "onedrive_share"

	// Provider IDs used across the registry and persistence layer.
	// ProviderOneDrive keeps the historical "onedrive_share" value for SQLite backwards compatibility.
	ProviderMEGA             = Mega
	ProviderOneDrive         = OneDrive
	ProviderOneDrivePersonal = "onedrive_personal"
	ProviderGDrive           = "gdrive"
	ProviderNextcloud        = "nextcloud"
	ProviderOpenList         = "openlist"
	ProviderWebDAV           = "webdav"
)

type Node struct {
	ID         string `json:"id"`
	Parent     string `json:"parent"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Directory  bool   `json:"directory"`
	Size       int64  `json:"size"`
	Modified   int64  `json:"modified"`
	Hash       string `json:"hash,omitempty"`
	URL        string `json:"url,omitempty"`
	Key        string `json:"-"`
	Version    string `json:"-"`
	RemoteData string `json:"-"`
}

type Folder struct {
	ID            string
	Name          string
	Nodes         []Node
	Unreadable    int
	UnreadableIDs []string
	Issues        []NodeIssue
}

// ScanResult is the unified result type for both full-share and subtree scans.
type ScanResult = Folder

type NodeIssue struct {
	NodeID     string `json:"nodeId"`
	ParentID   string `json:"parentId"`
	ParentPath string `json:"parentPath"`
	Path       string `json:"path"`
	Directory  bool   `json:"directory"`
	LocationID string `json:"locationId"`
	Kind       string `json:"kind,omitempty"`
	Message    string `json:"message,omitempty"`
}

type ScanError struct {
	Message string
	Issue   NodeIssue
	Cause   error
}

func (e *ScanError) Error() string { return e.Message }
func (e *ScanError) Unwrap() error { return e.Cause }

type Link struct{ ID, URL, Provider string }

// ParsedLink holds normalized share-link metadata returned by a ProviderSpec parser.
type ParsedLink struct {
	ID           string
	URL          string
	Provider     string
	CanonicalKey string
	Password     string
}

func (p ParsedLink) Link() Link {
	return Link{ID: p.ID, URL: p.URL, Provider: p.Provider}
}

type Progress func(done int64, verifying bool)

type Provider interface {
	Scan(context.Context) (Folder, error)
	Download(context.Context, Node, *os.Root, string, Progress, ...DownloadOptions) (string, error)
}

// SubtreeScanner is an optional interface implemented by providers that can scan
// an individual subfolder without traversing the entire share root.
type SubtreeScanner interface {
	ScanSubtree(ctx context.Context, nodeID, relPath string) (ScanResult, error)
}
