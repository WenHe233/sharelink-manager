package library

import "github.com/WenHe233/sharelink-manager/internal/cloud"

type Source struct {
	Provider            string            `json:"provider"`
	HasPassword         bool              `json:"hasPassword"`
	Password            string            `json:"-"`
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	URL                 string            `json:"url"`
	CanonicalKey        string            `json:"canonicalKey"`
	RootID              string            `json:"rootId"`
	Status              string            `json:"status"`
	Error               string            `json:"error"`
	ErrorIgnored        bool              `json:"errorIgnored"`
	FailureKind         string            `json:"failureKind"`
	ConsecutiveFailures int               `json:"consecutiveFailures"`
	NextAutoScanAt      int64             `json:"nextAutoScanAt"`
	Issues              []cloud.NodeIssue `json:"issues"`
	Files               int64             `json:"files"`
	Folders             int64             `json:"folders"`
	Bytes               int64             `json:"bytes"`
	Added               int64             `json:"added"`
	LastScan            int64             `json:"lastScan"`
	LastAttempt         int64             `json:"lastAttempt"`
	AutoScan            bool              `json:"autoScan"`
	Tags                []string          `json:"tags"`
	Notes               string            `json:"notes"`
	Pinned              bool              `json:"pinned"`
}

type Entry struct {
	Provider        string `json:"provider"`
	Version         string `json:"-"`
	RemoteData      string `json:"-"`
	ID              int64  `json:"id"`
	SourceID        string `json:"sourceId"`
	SourceName      string `json:"sourceName"`
	NodeID          string `json:"nodeId"`
	ParentID        string `json:"parentId"`
	Name            string `json:"name"`
	Path            string `json:"path"`
	Directory       bool   `json:"directory"`
	Size            int64  `json:"size"`
	DescendantFiles int64  `json:"descendantFiles"`
	DescendantSize  int64  `json:"descendantSize"`
	Modified        int64  `json:"modified"`
	FirstSeen       int64  `json:"firstSeen"`
	Changed         int64  `json:"changed"`
	Category        string `json:"category"`
	Hash            string `json:"hash,omitempty"`
	URL             string `json:"url"`
	DownloadStatus  string `json:"downloadStatus,omitempty"`
	DownloadID      string `json:"downloadId,omitempty"`
	Key             string `json:"-"`
}

type SearchOptions struct {
	Query            string `json:"query"`
	SourceID         string `json:"sourceId"`
	ParentID         string `json:"parentId"`
	ScopeNodeID      string `json:"scopeNodeId"`
	Category         string `json:"category"`
	Ext              string `json:"ext"`
	Exclude          string `json:"exclude"`
	MinSize          int64  `json:"minSize"`
	MaxSize          int64  `json:"maxSize"`
	RecentDays       int    `json:"recentDays"`
	OnlyUndownloaded bool   `json:"onlyUndownloaded"`
	Provider         string `json:"provider"`
	Tag              string `json:"tag"`
	Sort             string `json:"sort"`
	Offset           int    `json:"offset"`
	Limit            int    `json:"limit"`
}
type SearchResult struct {
	Entries []Entry `json:"entries"`
	Total   int64   `json:"total"`
}

type Activity struct {
	ID         int64  `json:"id"`
	SourceID   string `json:"sourceId"`
	SourceName string `json:"sourceName"`
	DownloadID string `json:"downloadId,omitempty"`
	Kind       string `json:"kind"`
	Message    string `json:"message"`
	Time       int64  `json:"time"`
}

type ActivityFilter struct {
	Kind     string `json:"kind"`
	SourceID string `json:"sourceId"`
	Query    string `json:"query"`
	Offset   int    `json:"offset"`
	Limit    int    `json:"limit"`
}

type ActivityPage struct {
	Items []Activity `json:"items"`
	Total int64      `json:"total"`
}

type Settings struct {
	AutoRetry             bool   `json:"autoRetry"`
	RetryLimit            int    `json:"retryLimit"`
	DownloadLimitKiBps    int64  `json:"downloadLimitKiBps"`
	CloseBehavior         string `json:"closeBehavior"`
	ResumeOnStartup       bool   `json:"resumeOnStartup"`
	DownloadDir           string `json:"downloadDir"`
	PathTemplate          string `json:"pathTemplate"`
	ScanHours             int    `json:"scanHours"`
	Concurrent            int    `json:"concurrent"`
	ScanOnStartup         bool   `json:"scanOnStartup"`
	ProxyURL              string `json:"proxyUrl"`
	Theme                 string `json:"theme"`
	Density               string `json:"density"`
	SkipSingleFileConfirm bool   `json:"skipSingleFileConfirm"`
	NotifyOnComplete      bool   `json:"notifyOnComplete"`
	NotifyOnWatch         bool   `json:"notifyOnWatch"`
	NotifyOnError         bool   `json:"notifyOnError"`
	LaunchAtStartup       bool   `json:"launchAtStartup"`
	GoogleDriveAPIKey     string `json:"googleDriveAPIKey"`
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
	VerifyDone     int64  `json:"verifyDone"`
	VerifyTotal    int64  `json:"verifyTotal"`
	Priority       int    `json:"priority"`
	WatchID        string `json:"watchId"`
	ConflictPolicy string `json:"conflictPolicy"`
	Status         string `json:"status"`
	Error          string `json:"error"`
	Created        int64  `json:"created"`
	Updated        int64  `json:"updated"`
	Key            string `json:"-"`
	FolderID       string `json:"-"`
}

type DownloadFilter struct {
	Status   string `json:"status"`
	SourceID string `json:"sourceId"`
	WatchID  string `json:"watchId"`
	Query    string `json:"query"`
	Offset   int    `json:"offset"`
	Limit    int    `json:"limit"`
}

type DownloadPage struct {
	Items      []Download `json:"items"`
	Total      int64      `json:"total"`
	Active     int64      `json:"active"`
	Completed  int64      `json:"completed"`
	Failed     int64      `json:"failed"`
	TotalSpeed int64      `json:"totalSpeed"`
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
	Name            string   `json:"name"`
	Pattern         string   `json:"pattern"`
	ExcludePattern  string   `json:"excludePattern"`
	UseRegex        bool     `json:"useRegex"`
	MatchTarget     string   `json:"matchTarget"`
	PathTemplate    string   `json:"pathTemplate"`
	MinSize         int64    `json:"minSize"`
	MaxSize         int64    `json:"maxSize"`
	Categories      []string `json:"categories"`
	ID              string   `json:"id"`
	SourceID        string   `json:"sourceId"`
	SourceName      string   `json:"sourceName"`
	NodeID          string   `json:"nodeId"`
	Path            string   `json:"path"`
	DownloadDir     string   `json:"downloadDir"`
	IntervalMinutes int      `json:"intervalMinutes"`
	Enabled         bool     `json:"enabled"`
	IncludeExisting bool     `json:"includeExisting"`
	Initialized     bool     `json:"initialized"`
	LastCheck       int64    `json:"lastCheck"`
	LastAttempt     int64    `json:"lastAttempt"`
	LastAdded       int      `json:"lastAdded"`
	TotalAdded      int      `json:"totalAdded"`
	Error           string   `json:"error"`
}

type WatchPreview struct {
	Total        int     `json:"total"`
	Matched      int     `json:"matched"`
	MatchedCount int     `json:"matchedCount"`
	MatchedBytes int64   `json:"matchedBytes"`
	Samples      []Entry `json:"samples"`
}

type Directory struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	ParentID    string `json:"parentId"`
	HasChildren bool   `json:"hasChildren"`
}

type ImportDuplicate struct {
	URL                string `json:"url"`
	ExistingSourceID   string `json:"existingSourceId"`
	ExistingSourceName string `json:"existingSourceName"`
	TokenDiffers       bool   `json:"tokenDiffers"`
}

type ImportResult struct {
	Added      int               `json:"added"`
	AddedIDs   []string          `json:"addedIds"`
	Duplicates []ImportDuplicate `json:"duplicates"`
	Errors     []string          `json:"errors"`
}

type QueueResult struct {
	Added   int `json:"added"`
	Skipped int `json:"skipped"`
}

type ProviderInfo struct {
	ID               string   `json:"id"`
	DisplayName      string   `json:"displayName"`
	SupportsPassword bool     `json:"supportsPassword"`
	SupportsAPIKey   bool     `json:"supportsApiKey"`
	SupportsSubtree  bool     `json:"supportsSubtree"`
	Hints            []string `json:"hints"`
}

type DuplicateGroup struct {
	Key        string  `json:"key"`
	MatchKind  string  `json:"matchKind"`
	Name       string  `json:"name"`
	Size       int64   `json:"size"`
	Hash       string  `json:"hash,omitempty"`
	WastedSize int64   `json:"wastedSize"`
	Entries    []Entry `json:"entries"`
}

type BackupImportResult struct {
	SourcesAdded    int      `json:"sourcesAdded"`
	SourcesSkipped  int      `json:"sourcesSkipped"`
	WatchesAdded    int      `json:"watchesAdded"`
	WatchesSkipped  int      `json:"watchesSkipped"`
	SettingsApplied bool     `json:"settingsApplied"`
	Warnings        []string `json:"warnings"`
}

type ProxyTestResult struct {
	OK        bool   `json:"ok"`
	LatencyMs int64  `json:"latencyMs"`
	Status    int    `json:"status"`
	Message   string `json:"message"`
}

type DownloadProgressItem struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Done        int64  `json:"done"`
	Size        int64  `json:"size"`
	Speed       int64  `json:"speed"`
	VerifyDone  int64  `json:"verifyDone"`
	VerifyTotal int64  `json:"verifyTotal"`
}

type DownloadProgressPayload struct {
	Items      []DownloadProgressItem `json:"items"`
	Active     int                    `json:"active"`
	TotalSpeed int64                  `json:"totalSpeed"`
}

type NotificationEvent struct {
	Kind    string
	Title   string
	Body    string
	IsError bool
}
