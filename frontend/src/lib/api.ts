export type Provider = "mega" | "onedrive_share";
export interface Source {
  hasPassword: boolean;
  provider: Provider;
  id: string;
  name: string;
  url: string;
  rootId: string;
  status: string;
  error: string;
  errorIgnored: boolean;
  issues: NodeIssue[];
  files: number;
  folders: number;
  bytes: number;
  added: number;
  lastScan: number;
  lastAttempt: number;
  autoScan: boolean;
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
  modified: number;
  firstSeen: number;
  changed: number;
  category: string;
  url: string;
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
  status: string;
  error: string;
  created: number;
  updated: number;
}
export interface Settings {
  autoRetry: boolean;
  retryLimit: number;
  downloadLimitKiBps: number;
  closeBehavior: "ask" | "tray" | "exit";
  resumeOnStartup: boolean;
  downloadDir: string;
  pathTemplate: string;
  scanHours: number;
  concurrent: number;
  scanOnStartup: boolean;
  proxyUrl: string;
  theme: "light" | "dark" | "system";
}
export interface Activity {
  id: number;
  sourceId: string;
  sourceName: string;
  kind: string;
  message: string;
  time: number;
}
export interface Snapshot {
  desktop: {
    available: boolean;
    trayAvailable: boolean;
    closeRequested: boolean;
    error: string;
  };
  sources: Source[];
  downloads: Download[];
  activities: Activity[];
  stats: {
    files: number;
    folders: number;
    bytes: number;
    sources: number;
    lastScan: number;
    completed: number;
  };
  settings: Settings;
  dataDir: string;
  version: string;
  watches: Watch[];
}
export interface Watch {
  name: string;
  pattern: string;
  useRegex: boolean;
  matchTarget: "name" | "path";
  pathTemplate: string;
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
  samples: Entry[];
}
export interface Directory {
  id: string;
  name: string;
  path: string;
  parentId: string;
  hasChildren: boolean;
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
  sort: string;
  offset: number;
  limit: number;
}
export interface SearchResult {
  entries: Entry[];
  total: number;
}
export interface ImportResult {
  added: number;
  duplicates: number;
  errors: string[];
}
export interface QueueResult {
  added: number;
  skipped: number;
}

declare global {
  interface Window {
    runtime?: {
      EventsOn: (
        name: string,
        callback: (...args: unknown[]) => void,
      ) => () => void;
    };
    go?: {
      main: { App: Record<string, (...args: unknown[]) => Promise<unknown>> };
    };
  }
}

export async function call<T = void>(
  name: string,
  ...args: unknown[]
): Promise<T> {
  const native = window.go?.main?.App;
  if (native) {
    const bridgeWindow = window as Window & { WailsInvoke?: unknown };
    const deadline = Date.now() + 5000;
    while (typeof bridgeWindow.WailsInvoke !== "function") {
      if (Date.now() >= deadline) throw new Error("窗口连接尚未就绪，正在重试");
      await new Promise((resolve) => setTimeout(resolve, 20));
    }
    const task = native[name](...args) as Promise<T>;
    if (
      ![
        "GetSnapshot",
        "Search",
        "ListDirectories",
        "DirectoryPath",
        "GetLicenses",
        "PreviewWatch",
        "PreviewDownloadPath",
      ].includes(name)
    )
      return task;
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      return await Promise.race([
        task,
        new Promise<T>((_, reject) => {
          timer = setTimeout(
            () => reject(new Error("读取超时，请稍后重试")),
            10000,
          );
        }),
      ]);
    } finally {
      clearTimeout(timer);
    }
  }
  const response = await fetch(`/api/${name}`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Shelf-Client": "desktop-test",
    },
    body: JSON.stringify(args),
  });
  const result = await response.json();
  if (!response.ok) throw new Error(result.error || "操作失败，请重试");
  return result;
}
export async function copyText(text: string) {
  if (window.go) await call("CopyText", text);
  else await navigator.clipboard.writeText(text);
}
