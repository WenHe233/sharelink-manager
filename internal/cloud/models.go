// SPDX-License-Identifier: AGPL-3.0-only
package cloud

import (
	"context"
	"os"
)

const Mega = "mega"
const OneDrive = "onedrive_share"

type Node struct {
	ID         string `json:"id"`
	Parent     string `json:"parent"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Directory  bool   `json:"directory"`
	Size       int64  `json:"size"`
	Modified   int64  `json:"modified"`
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
type Progress func(done int64, verifying bool)
type Provider interface {
	Scan(context.Context) (Folder, error)
	Download(context.Context, Node, *os.Root, string, Progress, ...DownloadOptions) (string, error)
}
