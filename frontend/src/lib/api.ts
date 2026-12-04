import type {
  ActivityFilter,
  ActivityPage,
  AppEventMap,
  AppEventName,
  BackupImportResult,
  ConflictPolicy,
  Density,
  Directory,
  DownloadActionName,
  DownloadFilter,
  DownloadPage,
  DuplicateGroup,
  ImportResult,
  ProviderInfo,
  ProxyTestResult,
  QueueResult,
  SearchOptions,
  SearchResult,
  Settings,
  Snapshot,
  Theme,
  Watch,
  WatchActionName,
  WatchPreview,
  WindowState,
} from "./types";

export * from "./types";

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

const READ_TIMEOUT_METHODS = new Set([
  "GetSnapshot",
  "Search",
  "ListDirectories",
  "DirectoryPath",
  "GetLicenses",
  "PreviewWatch",
  "PreviewDownloadPath",
  "ListProviders",
  "ListDownloads",
  "ListActivities",
  "FindDuplicates",
  "GetWindowState",
  "GetLaunchAtStartup",
  "DetectSystemProxy",
]);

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
    const fn = native[name];
    if (typeof fn !== "function") {
      throw new Error(`不支持的方法：${name}`);
    }
    const task = fn(...args) as Promise<T>;
    if (!READ_TIMEOUT_METHODS.has(name)) return task;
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

export async function copyText(text: string): Promise<void> {
  if (window.go) await call("CopyText", text);
  else await navigator.clipboard.writeText(text);
}

// Shared ref-counted EventSource for --serve browser mode.
let sharedSSE: EventSource | null = null;
let sseSubscriberCount = 0;

function acquireEventSource(): EventSource {
  if (!sharedSSE) {
    sharedSSE = new EventSource("/api/events");
  }
  sseSubscriberCount++;
  return sharedSSE;
}

function releaseEventSource(): void {
  sseSubscriberCount = Math.max(0, sseSubscriberCount - 1);
  if (sseSubscriberCount === 0 && sharedSSE) {
    sharedSSE.close();
    sharedSSE = null;
  }
}

/**
 * Subscribe to a backend event in either Wails desktop mode (runtime.EventsOn)
 * or --serve browser mode (GET /api/events SSE). Returns an unsubscribe cleanup function.
 */
export function subscribe<E extends AppEventName>(
  event: E,
  handler: (payload: AppEventMap[E]) => void,
): () => void;
export function subscribe<T = unknown>(
  event: string,
  handler: (payload: T) => void,
): () => void;
export function subscribe(
  event: string,
  handler: (payload: unknown) => void,
): () => void {
  if (typeof window !== "undefined" && window.runtime?.EventsOn) {
    return window.runtime.EventsOn(event, (...args: unknown[]) => {
      handler(args.length > 0 ? args[0] : undefined);
    });
  }
  if (typeof EventSource === "undefined") {
    return () => {};
  }
  const source = acquireEventSource();
  const listener = (ev: Event) => {
    const raw = (ev as MessageEvent).data;
    if (typeof raw === "string" && raw !== "" && raw !== "null") {
      try {
        handler(JSON.parse(raw));
        return;
      } catch {
        handler(raw);
        return;
      }
    }
    handler(undefined);
  };
  source.addEventListener(event, listener);
  let active = true;
  return () => {
    if (!active) return;
    active = false;
    source.removeEventListener(event, listener);
    releaseEventSource();
  };
}

/** Typed client covering all v1.2.0 Wails and --serve RPC methods. */
export const api = {
  // Core & Providers
  getSnapshot: () => call<Snapshot>("GetSnapshot"),
  getLicenses: () => call<string>("GetLicenses"),
  listProviders: () => call<ProviderInfo[]>("ListProviders"),

  // Sources
  importSources: (text: string, name = "") =>
    call<ImportResult>("ImportSources", text, name),
  importWithOptions: (text: string, provider = "", password = "") =>
    call<ImportResult>("ImportWithOptions", text, provider, password),
  importSourceFile: () => call<ImportResult>("ImportSourceFile"),
  exportSources: () => call<string>("ExportSources"),
  scanSource: (id: string) => call("ScanSource", id),
  cancelScan: (sourceId: string) => call("CancelScan", sourceId),
  retryFailedSources: () => call<number>("RetryFailedSources"),
  setSourcePassword: (id: string, password: string) =>
    call("SetSourcePassword", id, password),
  updateSource: (id: string, name: string, link: string, auto: boolean) =>
    call("UpdateSource", id, name, link, auto),
  updateSourceMeta: (
    id: string,
    tags: string[],
    notes: string,
    pinned: boolean,
  ) => call("UpdateSourceMeta", id, tags, notes, pinned),
  removeSource: (id: string) => call("RemoveSource", id),
  ignoreSourceError: (id: string, ignore: boolean) =>
    call("IgnoreSourceError", id, ignore),
  openSource: (id: string) => call("OpenSource", id),

  // Files, Search & Duplicates
  search: (options: SearchOptions) => call<SearchResult>("Search", options),
  findDuplicates: (minSize = 1) =>
    call<DuplicateGroup[]>("FindDuplicates", minSize),
  listDirectories: (sourceId: string, parentId: string) =>
    call<Directory[]>("ListDirectories", sourceId, parentId),
  directoryPath: (sourceId: string, nodeId: string) =>
    call<Directory[]>("DirectoryPath", sourceId, nodeId),
  openEntry: (id: number) => call("OpenEntry", id),

  // Downloads
  queueDownloads: (ids: number[]) => call<QueueResult>("QueueDownloads", ids),
  queueDownloadsWithOptions: (
    sourceId: string,
    nodeIds: string[],
    overrideDir = "",
    overrideTemplate = "",
    conflictPolicy: ConflictPolicy | "" = "rename",
  ) =>
    call<QueueResult>(
      "QueueDownloadsWithOptions",
      sourceId,
      nodeIds,
      overrideDir,
      overrideTemplate,
      conflictPolicy,
    ),
  listDownloads: (filter: DownloadFilter = {}) =>
    call<DownloadPage>("ListDownloads", filter),
  downloadAction: (id: string, action: DownloadActionName | string) =>
    call("DownloadAction", id, action),
  batchDownloadAction: (ids: string[], action: DownloadActionName | string) =>
    call("BatchDownloadAction", ids, action),
  setDownloadPriority: (id: string, priority: number) =>
    call("SetDownloadPriority", id, priority),
  pauseAll: () => call("PauseAll"),
  resumeAll: () => call("ResumeAll"),
  retryAllFailed: () => call("RetryAllFailed"),
  clearDownloads: (statuses: string[] = ["completed", "canceled"]) =>
    call<number>("ClearDownloads", statuses),
  openDownloadFolder: (id = "") => call("OpenDownloadFolder", id),
  revealDownloadFile: (id: string) => call("RevealDownloadFile", id),
  openDownloadedFile: (id: string) => call("OpenDownloadedFile", id),
  previewDownloadPath: (template: string, entryId = 0, watchName = "") =>
    call<string>("PreviewDownloadPath", template, entryId, watchName),

  // Watches
  saveWatch: (watch: Partial<Watch>) => call<Watch>("SaveWatch", watch),
  previewWatch: (watch: Partial<Watch>) =>
    call<WatchPreview>("PreviewWatch", watch),
  watchAction: (id: string, action: WatchActionName | string) =>
    call("WatchAction", id, action),
  batchWatchAction: (ids: string[], action: WatchActionName | string) =>
    call("BatchWatchAction", ids, action),
  duplicateWatch: (id: string) => call<Watch>("DuplicateWatch", id),
  checkAllWatches: () => call("CheckAllWatches"),

  // Activities
  listActivities: (filter: ActivityFilter = {}) =>
    call<ActivityPage>("ListActivities", filter),

  // Settings, Network & Backup
  saveSettings: (settings: Settings) => call("SaveSettings", settings),
  chooseDownloadDirectory: () => call<string>("ChooseDownloadDirectory"),
  openDataFolder: () => call("OpenDataFolder"),
  detectSystemProxy: () => call<string>("DetectSystemProxy"),
  testProxy: (proxyUrl: string) => call<ProxyTestResult>("TestProxy", proxyUrl),
  exportBackupJSON: () => call<string>("ExportBackupJSON"),
  exportBackupToFile: (destPath: string) =>
    call("ExportBackupToFile", destPath),
  importBackupJSON: (raw: string) =>
    call<BackupImportResult>("ImportBackupJSON", raw),
  backupDatabase: (destPath: string) => call("BackupDatabase", destPath),
  chooseBackupPath: (kind: "db" | "json" = "json") =>
    call<string>("ChooseBackupPath", kind),
  chooseJSONImportFile: () => call<string>("ChooseJSONImportFile"),

  // Window, Appearance, Startup & Clipboard
  getWindowState: () => call<WindowState>("GetWindowState"),
  setTheme: (theme: Theme) => call("SetTheme", theme),
  setWindowTheme: (theme: Theme) => call("SetWindowTheme", theme),
  setDensity: (density: Density) => call("SetDensity", density),
  setSidebarWidth: (width: number) => call("SetSidebarWidth", width),
  getLaunchAtStartup: () => call<boolean>("GetLaunchAtStartup"),
  setLaunchAtStartup: (enabled: boolean) =>
    call("SetLaunchAtStartup", enabled),
  resolveClose: (action: "tray" | "exit" | "cancel", remember: boolean) =>
    call("ResolveClose", action, remember),
  copyText,
  subscribe,
} as const;
