package library

import "github.com/WenHe233/sharelink-manager/internal/cloud"

type Source struct {
	Provider     string            `json:"provider"`
	HasPassword  bool              `json:"hasPassword"`
	Password     string            `json:"-"`
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	URL          string            `json:"url"`
	RootID       string            `json:"rootId"`
	Status       string            `json:"status"`
	Error        string            `json:"error"`
	ErrorIgnored bool              `json:"errorIgnored"`
	Issues       []cloud.NodeIssue `json:"issues"`
	Files        int64             `json:"files"`
	Folders      int64             `json:"folders"`
	Bytes        int64             `json:"bytes"`
	Added        int64             `json:"added"`
	LastScan     int64             `json:"lastScan"`
	LastAttempt  int64             `json:"lastAttempt"`
	AutoScan     bool              `json:"autoScan"`
}

type Entry struct {
	Provider   string `json:"provider"`
	Version    string `json:"-"`
	RemoteData string `json:"-"`
	ID         int64  `json:"id"`
	SourceID   string `json:"sourceId"`
	SourceName string `json:"sourceName"`
	NodeID     string `json:"nodeId"`
	ParentID   string `json:"parentId"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Directory  bool   `json:"directory"`
	Size       int64  `json:"size"`
	Modified   int64  `json:"modified"`
	FirstSeen  int64  `json:"firstSeen"`
	Changed    int64  `json:"changed"`
	Category   string `json:"category"`
	URL        string `json:"url"`
	Key        string `json:"-"`
}

type SearchOptions struct {
	Query       string `json:"query"`
	SourceID    string `json:"sourceId"`
	ParentID    string `json:"parentId"`
	ScopeNodeID string `json:"scopeNodeId"`
	Category    string `json:"category"`
	Sort        string `json:"sort"`
	Offset      int    `json:"offset"`
	Limit       int    `json:"limit"`
}
type SearchResult struct {
	Entries []Entry `json:"entries"`
	Total   int64   `json:"total"`
}

type Activity struct {
	ID         int64  `json:"id"`
	SourceID   string `json:"sourceId"`
	SourceName string `json:"sourceName"`
	Kind       string `json:"kind"`
	Message    string `json:"message"`
	Time       int64  `json:"time"`
}

type Settings struct {
	AutoRetry          bool   `json:"autoRetry"`
	RetryLimit         int    `json:"retryLimit"`
	DownloadLimitKiBps int64  `json:"downloadLimitKiBps"`
	CloseBehavior      string `json:"closeBehavior"`
	ResumeOnStartup    bool   `json:"resumeOnStartup"`
	DownloadDir        string `json:"downloadDir"`
	PathTemplate       string `json:"pathTemplate"`
	ScanHours          int    `json:"scanHours"`
	Concurrent         int    `json:"concurrent"`
	ScanOnStartup      bool   `json:"scanOnStartup"`
	ProxyURL           string `json:"proxyUrl"`
	Theme              string `json:"theme"`
}

type Download struct {
	RetryCount     int    `json:"retryCount"`
	NextRetryAt    int64  `json:"nextRetryAt"`
	RetryNotBefore int64  `json:"retryNotBefore"`
	ErrorKind      string `json:"errorKind"`
	PauseReason    string `json:"pauseReason"`
	Provider       string `json:"provider"`
	SourceURL      string `json:"-"`
	Password       string `json:"-"`
	Version        string `json:"-"`
	RemoteData     string `json:"-"`
	Verification   string `json:"verification"`
	ID             string `json:"id"`
	SourceID       string `json:"sourceId"`
	SourceName     string `json:"sourceName"`
	NodeID         string `json:"nodeId"`
	Name           string `json:"name"`
	Path           string `json:"path"`
	Directory      string `json:"directory"`
	RelativePath   string `json:"relativePath"`
	Partial        string `json:"-"`
	Size           int64  `json:"size"`
	Done           int64  `json:"done"`
	Speed          int64  `json:"speed"`
	Status         string `json:"status"`
	Error          string `json:"error"`
	Created        int64  `json:"created"`
	Updated        int64  `json:"updated"`
	Key            string `json:"-"`
	FolderID       string `json:"-"`
}

type Stats struct {
	Files     int64 `json:"files"`
	Folders   int64 `json:"folders"`
	Bytes     int64 `json:"bytes"`
	Sources   int64 `json:"sources"`
	LastScan  int64 `json:"lastScan"`
	Completed int64 `json:"completed"`
}

type Snapshot struct {
	Desktop    DesktopState `json:"desktop"`
	Sources    []Source     `json:"sources"`
	Downloads  []Download   `json:"downloads"`
	Activities []Activity   `json:"activities"`
	Stats      Stats        `json:"stats"`
	Settings   Settings     `json:"settings"`
	DataDir    string       `json:"dataDir"`
	Version    string       `json:"version"`
	Watches    []Watch      `json:"watches"`
}

type DesktopState struct {
	Available      bool   `json:"available"`
	TrayAvailable  bool   `json:"trayAvailable"`
	CloseRequested bool   `json:"closeRequested"`
	Error          string `json:"error"`
}

type Watch struct {
	Name            string `json:"name"`
	Pattern         string `json:"pattern"`
	UseRegex        bool   `json:"useRegex"`
	MatchTarget     string `json:"matchTarget"`
	PathTemplate    string `json:"pathTemplate"`
	ID              string `json:"id"`
	SourceID        string `json:"sourceId"`
	SourceName      string `json:"sourceName"`
	NodeID          string `json:"nodeId"`
	Path            string `json:"path"`
	DownloadDir     string `json:"downloadDir"`
	IntervalMinutes int    `json:"intervalMinutes"`
	Enabled         bool   `json:"enabled"`
	IncludeExisting bool   `json:"includeExisting"`
	Initialized     bool   `json:"initialized"`
	LastCheck       int64  `json:"lastCheck"`
	LastAttempt     int64  `json:"lastAttempt"`
	LastAdded       int    `json:"lastAdded"`
	TotalAdded      int    `json:"totalAdded"`
	Error           string `json:"error"`
}

type WatchPreview struct {
	Total   int     `json:"total"`
	Matched int     `json:"matched"`
	Samples []Entry `json:"samples"`
}

type Directory struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	ParentID    string `json:"parentId"`
	HasChildren bool   `json:"hasChildren"`
}

type ImportResult struct {
	Added      int      `json:"added"`
	Duplicates int      `json:"duplicates"`
	Errors     []string `json:"errors"`
}
type QueueResult struct {
	Added   int `json:"added"`
	Skipped int `json:"skipped"`
}
