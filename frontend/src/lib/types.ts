export type Provider =
  | "mega"
  | "onedrive_share"
  | "onedrive_personal"
  | "gdrive"
  | "nextcloud"
  | "openlist"
  | "webdav";

export type Theme = "light" | "dark" | "system";
export type Density = "compact" | "comfortable";
export type CloseBehavior = "ask" | "tray" | "exit";
export type ConflictPolicy = "rename" | "skip" | "overwrite";

export type DownloadActionName =
  | "pause"
  | "resume"
  | "retry_now"
  | "cancel"
  | "remove"
  | "force_remove";

export type WatchActionName = "pause" | "resume" | "remove" | "scan";

export interface ProviderInfo {
  id: Provider;
  displayName: string;
  supportsPassword: boolean;
  supportsApiKey: boolean;
  supportsSubtree: boolean;
  hints: string[];
}

export interface NodeIssue {
  kind?: string;
  message?: string;
  nodeId: string;
  parentId: string;
  parentPath: string;
  path: string;
  directory: boolean;
  locationId: string;
}

export interface Source {
  hasPassword: boolean;
  provider: Provider;
  id: string;
  name: string;
  url: string;
  canonicalKey: string;
  rootId: string;
  status: string;
  error: string;
  errorIgnored: boolean;
  failureKind: string;
  consecutiveFailures: number;
  nextAutoScanAt: number;
  issues: NodeIssue[];
  files: number;
  folders: number;
  bytes: number;
  added: number;
  lastScan: number;
  lastAttempt: number;
  autoScan: boolean;
  tags: string[];
  notes: string;
  pinned: boolean;
}

export interface Entry {
  provider: Provider;
  id: number;
  sourceId: string;
  sourceName: string;
  nodeId: string;
  parentId: string;
  name: string;
  path: string;
  directory: boolean;
  size: number;
  descendantFiles: number;
  descendantSize: number;
  modified: number;
  firstSeen: number;
  changed: number;
  category: string;
  hash?: string;
  url: string;
  downloadStatus?: string;
  downloadId?: string;
}

export interface Download {
  retryCount: number;
  nextRetryAt: number;
  retryNotBefore: number;
  errorKind: string;
  pauseReason: string;
  verification: string;
  provider: Provider;
  id: string;
  sourceId: string;
  sourceName: string;
  nodeId: string;
  name: string;
  path: string;
  directory: string;
  relativePath: string;
  size: number;
  done: number;
  speed: number;
  verifyDone: number;
  verifyTotal: number;
  priority: number;
  watchId: string;
  conflictPolicy: ConflictPolicy | string;
  status: string;
  error: string;
  created: number;
  updated: number;
}

export interface DownloadFilter {
  status?: string;
  sourceId?: string;
  watchId?: string;
  query?: string;
  offset?: number;
  limit?: number;
}

export interface DownloadPage {
  items: Download[];
  total: number;
  active: number;
  completed: number;
  failed: number;
  totalSpeed: number;
}

export interface Settings {
  autoRetry: boolean;
  retryLimit: number;
  downloadLimitKiBps: number;
  closeBehavior: CloseBehavior;
  resumeOnStartup: boolean;
  downloadDir: string;
  pathTemplate: string;
  scanHours: number;
  concurrent: number;
  scanOnStartup: boolean;
  proxyUrl: string;
  theme: Theme;
  density: Density;
  skipSingleFileConfirm: boolean;
  notifyOnComplete: boolean;
  notifyOnWatch: boolean;
  notifyOnError: boolean;
  launchAtStartup: boolean;
  googleDriveAPIKey: string;
}

export interface Activity {
  id: number;
  sourceId: string;
  sourceName: string;
  downloadId?: string;
  kind: string;
  message: string;
  time: number;
}

export interface ActivityFilter {
  kind?: string;
  sourceId?: string;
  query?: string;
  offset?: number;
  limit?: number;
}

export interface ActivityPage {
  items: Activity[];
  total: number;
}

export interface DesktopState {
  available: boolean;
  trayAvailable: boolean;
  closeRequested: boolean;
  error: string;
}

export interface Stats {
  files: number;
  folders: number;
  bytes: number;
  sources: number;
  lastScan: number;
  completed: number;
}

export interface Snapshot {
  desktop: DesktopState;
  sources: Source[];
  downloads: Download[];
  activities: Activity[];
  stats: Stats;
  settings: Settings;
  dataDir: string;
  version: string;
  watches: Watch[];
}

export interface Watch {
  name: string;
  pattern: string;
  excludePattern?: string;
  useRegex: boolean;
  matchTarget: "name" | "path";
  pathTemplate: string;
  minSize?: number;
  maxSize?: number;
  categories?: string[];
  id: string;
  sourceId: string;
  sourceName: string;
  nodeId: string;
  path: string;
  downloadDir: string;
  intervalMinutes: number;
  enabled: boolean;
  includeExisting: boolean;
  initialized: boolean;
  lastCheck: number;
  lastAttempt: number;
  lastAdded: number;
  totalAdded: number;
  error: string;
}

export interface WatchPreview {
  total: number;
  matched: number;
  matchedCount: number;
  matchedBytes: number;
  samples: Entry[];
}

export interface Directory {
  id: string;
  name: string;
  path: string;
  parentId: string;
  hasChildren: boolean;
}

export interface FileLocation {
  sourceId: string;
  nodeId: string;
}

export interface SearchOptions {
  query: string;
  sourceId: string;
  parentId: string;
  scopeNodeId?: string;
  category: string;
  ext?: string;
  exclude?: string;
  minSize?: number;
  maxSize?: number;
  recentDays?: number;
  onlyUndownloaded?: boolean;
  provider?: string;
  tag?: string;
  sort: string;
  offset: number;
  limit: number;
}

export interface SearchResult {
  entries: Entry[];
  total: number;
}

export interface ImportDuplicate {
  url: string;
  existingSourceId: string;
  existingSourceName: string;
  tokenDiffers: boolean;
}

export interface ImportResult {
  added: number;
  addedIds?: string[];
  duplicates: ImportDuplicate[];
  errors: string[];
}

export interface QueueResult {
  added: number;
  skipped: number;
}

export interface DuplicateGroup {
  key: string;
  matchKind: "hash" | "name_size" | string;
  name: string;
  size: number;
  hash?: string;
  wastedSize: number;
  entries: Entry[];
}

export interface BackupImportResult {
  sourcesAdded: number;
  sourcesSkipped: number;
  watchesAdded: number;
  watchesSkipped: number;
  settingsApplied: boolean;
  warnings: string[];
}

export interface ProxyTestResult {
  ok: boolean;
  latencyMs: number;
  status: number;
  message: string;
}

export interface WindowState {
  theme: Theme;
  density: Density;
  sidebarWidth: number;
  width: number;
  height: number;
  x: number;
  y: number;
  hasPos: boolean;
  maximized: boolean;
}

export interface DownloadProgressItem {
  id: string;
  status: string;
  done: number;
  size: number;
  speed: number;
  verifyDone: number;
  verifyTotal: number;
}

export interface DownloadProgressPayload {
  items: DownloadProgressItem[];
  active: number;
  totalSpeed: number;
}

export interface AppEventMap {
  "downloads:progress": DownloadProgressPayload;
  "downloads:changed": void;
  "sources:changed": void;
  "watches:changed": void;
  "activities:changed": void;
  "window:close-request": void;
}

export type AppEventName = keyof AppEventMap;
