import {
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent,
} from "react";
import { createPortal } from "react-dom";
import {
  ArrowDown,
  ArrowDownToLine,
  ArrowLeft,
  ArrowUp,
  ArrowUpDown,
  Check,
  ChevronLeft,
  ChevronRight,
  CircleAlert,
  Copy,
  ExternalLink,
  FileSearch,
  Files,
  FolderOpen,
  HardDrive,
  Info,
  ListFilter,
  Loader2,
  MoreHorizontal,
  Plus,
  Radio,
  RefreshCw,
  Search,
  SlidersHorizontal,
  Square,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import {
  ContextMenu,
  useContextMenu,
  type ContextMenuItem,
} from "@/components/ui/context-menu";
import {
  DensityToggle,
  applyDensity,
  type Density,
} from "@/components/ui/density-toggle";
import {
  CheckBox,
  DownloadStatusChip,
  Empty,
  FALLBACK_PROVIDERS,
  FileIcon,
  OnboardingCard,
  ProviderBadge,
  SectionHeading,
  SourceStatus,
  getProviderMeta,
} from "@/components/common";
import {
  PathPreview,
  defaultPathTemplate,
} from "@/components/path-template-field";
import type { WatchTarget } from "@/components/watch-dialog";
import { WatchList } from "@/components/watch-list";
import {
  api,
  copyText,
  type ConflictPolicy,
  type Directory,
  type Download,
  type Entry,
  type FileLocation,
  type QueueResult,
  type SearchOptions,
  type SearchResult,
  type Snapshot,
  type Source,
  type Watch,
} from "@/lib/api";
import { bytes, cn, count, date, errorText, fullDate } from "@/lib/utils";
import { useColumnWidths, type ColumnSpec } from "@/lib/use-column-widths";

const WatchDialog = lazy(() =>
  import("@/components/watch-dialog").then((m) => ({ default: m.WatchDialog })),
);
const SourceIssueDialog = lazy(() =>
  import("@/components/source-issue-dialog").then((m) => ({
    default: m.SourceIssueDialog,
  })),
);
const DuplicatesDialog = lazy(() =>
  import("@/components/duplicates-dialog").then((m) => ({
    default: m.DuplicatesDialog,
  })),
);

export interface FilesViewProps {
  snapshot: Snapshot;
  location: FileLocation;
  onNavigate: (sourceId: string, nodeId?: string) => void;
  onAdd: () => void;
  refresh: () => Promise<void>;
  onDownloads: () => void;
  resetToken: number;
  density?: Density;
  onDensityChange?: (d: Density) => void;
  onOpenDuplicates?: () => void;
  onNavigateWatch?: (sourceId: string, nodeId?: string) => void;
  onOpenImport?: () => void;
  onQuickToggleSkipConfirm?: (skip: boolean) => void | Promise<void>;
  /** Whether FilesView is the currently visible view (gates global window shortcuts while kept mounted). */
  active?: boolean;
}

const EXPLORER_COL_SPECS = {
  name: { min: 180, max: 1200 },
  source: { min: 88, max: 320, defaultWidth: 132 },
  size: { min: 92, max: 280, defaultWidth: 148 },
  date: { min: 120, max: 240, defaultWidth: 148 },
} satisfies Record<string, ColumnSpec>;

const SOURCE_COL_SPECS = {
  name: { min: 180, max: 1200 },
  contents: { min: 96, max: 240, defaultWidth: 140 },
  size: { min: 84, max: 220, defaultWidth: 112 },
  date: { min: 120, max: 240, defaultWidth: 148 },
} satisfies Record<string, ColumnSpec>;

const EXPLORER_CHECK_COL_WIDTH = 44;
const EXPLORER_ACTION_COL_WIDTH = 140;
const SOURCE_ACTION_COL_WIDTH = 112;

const categories = [
  { id: "", label: "全部类型" },
  { id: "document", label: "文档" },
  { id: "video", label: "视频" },
  { id: "image", label: "图片" },
  { id: "audio", label: "音频" },
  { id: "archive", label: "压缩包" },
  { id: "folder", label: "文件夹" },
  { id: "other", label: "其他" },
];

const SIZE_PRESETS = [
  { value: "", label: "全部大小", minMB: "", maxMB: "" },
  { value: "lt10", label: "< 10 MB", minMB: "", maxMB: "10" },
  { value: "10to100", label: "10 – 100 MB", minMB: "10", maxMB: "100" },
  { value: "100to1024", label: "100 MB – 1 GB", minMB: "100", maxMB: "1024" },
  { value: "gt1024", label: "≥ 1 GB", minMB: "1024", maxMB: "" },
];

const RECENT_OPTIONS = [
  { value: "0", label: "全部时间" },
  { value: "1", label: "最近 1 天" },
  { value: "7", label: "最近 7 天" },
  { value: "30", label: "最近 30 天" },
];

const TEMPLATE_PRESETS = [
  { value: "__inherit__", label: "跟随全局模板" },
  { value: defaultPathTemplate, label: "按分享保留目录（默认）" },
  { value: "{source_name}/{share_path}/{filename}", label: "按分享保留目录（无 ID）" },
  { value: "{date}/{filename}", label: "按日期归档" },
  { value: "{filename}", label: "直接保存到下载目录" },
  { value: "__custom__", label: "自定义模板" },
];

const CONFLICT_OPTIONS: { value: ConflictPolicy; label: string }[] = [
  { value: "rename", label: "重命名保留（自动编号）" },
  { value: "skip", label: "跳过已存在的同名文件" },
  { value: "overwrite", label: "覆盖本地同名文件" },
];

const PAGE_SIZE_OPTIONS = [
  { value: "50", label: "50 条/页" },
  { value: "100", label: "100 条/页" },
  { value: "200", label: "200 条/页" },
];

function isTypingTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

function parseSizeMB(raw: string): number {
  const n = Number(raw.trim());
  if (!Number.isFinite(n) || n <= 0) return 0;
  return Math.round(n * 1024 * 1024);
}

export function FilesView({
  snapshot,
  location,
  onNavigate,
  onAdd,
  refresh,
  onDownloads,
  resetToken,
  density: densityProp,
  onDensityChange,
  onOpenDuplicates,
  onNavigateWatch,
  onOpenImport,
  onQuickToggleSkipConfirm,
  active = true,
}: FilesViewProps) {
  const openImport = onOpenImport ?? onAdd;
  const { sourceId } = location;
  const currentSource = snapshot.sources.find((s) => s.id === sourceId);
  const nodeId = location.nodeId || currentSource?.rootId || "";

  // Local fallback density state when parent App.tsx doesn't control density yet
  const [localDensity, setLocalDensity] = useState<Density>(
    snapshot.settings.density || "comfortable",
  );
  useEffect(() => {
    if (snapshot.settings.density) setLocalDensity(snapshot.settings.density);
  }, [snapshot.settings.density]);
  const effectiveDensity = densityProp ?? localDensity;
  const handleDensityChange = useCallback(
    (next: Density) => {
      if (onDensityChange) {
        onDensityChange(next);
        return;
      }
      setLocalDensity(next);
      applyDensity(next);
      void api
        .setDensity(next)
        .then(() => refresh())
        .catch((e) => toast.error(errorText(e)));
    },
    [onDensityChange, refresh],
  );

  // Search & advanced filters
  const [query, setQuery] = useState("");
  const [debounced, setDebounced] = useState("");
  const [category, setCategory] = useState("");
  const [filtersOpen, setFiltersOpen] = useState(false);
  const [extFilter, setExtFilter] = useState("");
  const [debouncedExt, setDebouncedExt] = useState("");
  const [excludeFilter, setExcludeFilter] = useState("");
  const [debouncedExclude, setDebouncedExclude] = useState("");
  const [minSizeMB, setMinSizeMB] = useState("");
  const [maxSizeMB, setMaxSizeMB] = useState("");
  const [debouncedMinSize, setDebouncedMinSize] = useState(0);
  const [debouncedMaxSize, setDebouncedMaxSize] = useState(0);
  const [recentDays, setRecentDays] = useState(0);
  const [onlyUndownloaded, setOnlyUndownloaded] = useState(false);
  const [providerFilter, setProviderFilter] = useState("");
  const [tagFilter, setTagFilter] = useState("");

  const [sort, setSort] = useState("name");
  const [page, setPage] = useState(0);
  const [pageSize, setPageSize] = useState(50);
  const [pageJump, setPageJump] = useState("");

  // Selection state
  const [selected, setSelected] = useState<Map<number, Entry>>(new Map());
  const [selectAllScope, setSelectAllScope] = useState(false);
  const [selectingAllScope, setSelectingAllScope] = useState(false);
  const lastClickedIndexRef = useRef<number | null>(null);

  // Data state
  const [result, setResult] = useState<SearchResult>({ entries: [], total: 0 });
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [crumbs, setCrumbs] = useState<Directory[]>([]);
  const [pathError, setPathError] = useState("");
  const [crumbMenuPos, setCrumbMenuPos] = useState<{
    left: number;
    top: number;
  } | null>(null);
  const crumbBtnRef = useRef<HTMLButtonElement>(null);
  const crumbMenuRef = useRef<HTMLDivElement>(null);

  // Dialogs state
  const [detail, setDetail] = useState<Entry | null>(null);
  const [queue, setQueue] = useState<Entry[] | null>(null);
  const [queueing, setQueueing] = useState(false);
  const [overrideOpen, setOverrideOpen] = useState(false);
  const [overrideDir, setOverrideDir] = useState("");
  const [overrideTemplateMode, setOverrideTemplateMode] =
    useState("__inherit__");
  const [overrideTemplate, setOverrideTemplate] = useState("");
  const [overrideTemplateValid, setOverrideTemplateValid] = useState(true);
  const [conflictPolicy, setConflictPolicy] =
    useState<ConflictPolicy>("rename");
  const [skipFutureConfirm, setSkipFutureConfirm] = useState(false);

  const [localDuplicatesOpen, setLocalDuplicatesOpen] = useState(false);
  const [notice, setNotice] = useState<Source | null>(null);
  const [watchEditor, setWatchEditor] = useState<{
    target: WatchTarget;
    existing?: Watch;
  } | null>(null);
  const [watchManager, setWatchManager] = useState<{
    target: WatchTarget | null;
  } | null>(null);
  const [syncing, setSyncing] = useState(false);

  // Context menus
  const entryMenu = useContextMenu<Entry>();
  const sourceMenu = useContextMenu<Source>();

  const previous = useRef<FileLocation>(location);
  const history = useRef<FileLocation[]>([]);
  const backNavigation = useRef(false);
  const preserveFilter = useRef(false);
  const searchRef = useRef<HTMLInputElement>(null);

  const activeAdvancedCount = useMemo(() => {
    let n = 0;
    if (extFilter.trim()) n++;
    if (excludeFilter.trim()) n++;
    if (minSizeMB.trim() || maxSizeMB.trim()) n++;
    if (recentDays > 0) n++;
    if (onlyUndownloaded) n++;
    if (providerFilter) n++;
    if (tagFilter) n++;
    return n;
  }, [
    extFilter,
    excludeFilter,
    minSizeMB,
    maxSizeMB,
    recentDays,
    onlyUndownloaded,
    providerFilter,
    tagFilter,
  ]);

  const hasAdvancedFilter = Boolean(
    debouncedExt.trim() ||
      debouncedExclude.trim() ||
      debouncedMinSize > 0 ||
      debouncedMaxSize > 0 ||
      recentDays > 0 ||
      onlyUndownloaded ||
      providerFilter ||
      tagFilter,
  );

  const searching = Boolean(debounced.trim() || category || hasAdvancedFilter);
  const sourceOverview = !sourceId && !searching;

  const revision = snapshot.sources
    .map((s) => `${s.id}:${s.rootId}:${s.lastScan}:${s.files}:${s.folders}`)
    .join("|");

  // Map downloads by sourceId:nodeId so live snapshot status overrides stale search-time status
  const downloadMap = useMemo(() => {
    const map = new Map<string, Download>();
    for (const d of snapshot.downloads) {
      const key = `${d.sourceId}:${d.nodeId}`;
      const prev = map.get(key);
      if (
        !prev ||
        (d.status === "completed" &&
          (prev.status !== "completed" || d.updated > prev.updated)) ||
        (prev.status !== "completed" && d.updated > prev.updated)
      ) {
        map.set(key, d);
      }
    }
    return map;
  }, [snapshot.downloads]);

  const getEntryDownload = useCallback(
    (entry: Entry): { status?: string; id?: string } => {
      const live = downloadMap.get(`${entry.sourceId}:${entry.nodeId}`);
      return {
        status: live?.status || entry.downloadStatus,
        id: live?.id || entry.downloadId,
      };
    },
    [downloadMap],
  );

  const allTags = useMemo(() => {
    const set = new Set<string>();
    for (const s of snapshot.sources) {
      for (const t of s.tags || []) {
        const clean = t.trim();
        if (clean) set.add(clean);
      }
    }
    return Array.from(set).sort((a, b) => a.localeCompare(b, "zh-CN"));
  }, [snapshot.sources]);

  const clearAdvancedFilters = useCallback(() => {
    setExtFilter("");
    setDebouncedExt("");
    setExcludeFilter("");
    setDebouncedExclude("");
    setMinSizeMB("");
    setMaxSizeMB("");
    setDebouncedMinSize(0);
    setDebouncedMaxSize(0);
    setRecentDays(0);
    setOnlyUndownloaded(false);
    setProviderFilter("");
    setTagFilter("");
  }, []);

  const clearAllFilters = useCallback(() => {
    setQuery("");
    setDebounced("");
    setCategory("");
    clearAdvancedFilters();
  }, [clearAdvancedFilters]);

  useEffect(() => {
    clearAllFilters();
    setPage(0);
    setSelected(new Map());
    setSelectAllScope(false);
    lastClickedIndexRef.current = null;
    preserveFilter.current = false;
  }, [resetToken, clearAllFilters]);

  useEffect(() => {
    const timer = setTimeout(() => setDebounced(query), 220);
    return () => clearTimeout(timer);
  }, [query]);

  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedExt(extFilter);
      setDebouncedExclude(excludeFilter);
      setDebouncedMinSize(parseSizeMB(minSizeMB));
      setDebouncedMaxSize(parseSizeMB(maxSizeMB));
    }, 240);
    return () => clearTimeout(timer);
  }, [extFilter, excludeFilter, minSizeMB, maxSizeMB]);

  useEffect(() => {
    if (
      previous.current.sourceId === location.sourceId &&
      previous.current.nodeId === location.nodeId
    ) {
      return;
    }
    if (!backNavigation.current) history.current.push(previous.current);
    backNavigation.current = false;
    previous.current = location;
    if (!preserveFilter.current) {
      clearAllFilters();
    }
    preserveFilter.current = false;
    setPage(0);
    setSelected(new Map());
    setSelectAllScope(false);
    lastClickedIndexRef.current = null;
  }, [location.sourceId, location.nodeId, clearAllFilters]);

  // Reset page & selection when FILTERS change (preserve selection when only SORT changes!)
  useEffect(() => {
    setPage(0);
    setSelected(new Map());
    setSelectAllScope(false);
    lastClickedIndexRef.current = null;
  }, [
    debounced,
    category,
    debouncedExt,
    debouncedExclude,
    debouncedMinSize,
    debouncedMaxSize,
    recentDays,
    onlyUndownloaded,
    providerFilter,
    tagFilter,
  ]);

  // When only sort or pageSize changes, reset to page 0 while preserving selection!
  useEffect(() => {
    setPage(0);
    lastClickedIndexRef.current = null;
  }, [sort, pageSize]);

  const isAtSourceRoot =
    !location.nodeId ||
    Boolean(currentSource?.rootId && nodeId === currentSource.rootId);

  const buildSearchOptions = useCallback(
    (offset: number, limit: number): SearchOptions => ({
      query: debounced,
      sourceId,
      parentId: searching ? "" : nodeId,
      scopeNodeId: searching && !isAtSourceRoot ? nodeId : "",
      category,
      ext: debouncedExt.trim() || undefined,
      exclude: debouncedExclude.trim() || undefined,
      minSize: debouncedMinSize > 0 ? debouncedMinSize : undefined,
      maxSize: debouncedMaxSize > 0 ? debouncedMaxSize : undefined,
      recentDays: recentDays > 0 ? recentDays : undefined,
      onlyUndownloaded: onlyUndownloaded || undefined,
      provider: providerFilter || undefined,
      tag: tagFilter || undefined,
      sort,
      offset,
      limit,
    }),
    [
      debounced,
      sourceId,
      searching,
      nodeId,
      isAtSourceRoot,
      category,
      debouncedExt,
      debouncedExclude,
      debouncedMinSize,
      debouncedMaxSize,
      recentDays,
      onlyUndownloaded,
      providerFilter,
      tagFilter,
      sort,
    ],
  );

  useEffect(() => {
    let live = true;
    setPathError("");
    setCrumbs([]);
    setCrumbMenuPos(null);
    if (!sourceId) return;
    api
      .directoryPath(sourceId, nodeId)
      .then((path) => {
        if (live) setCrumbs(path);
      })
      .catch((e) => {
        if (live) setPathError(errorText(e));
      });
    return () => {
      live = false;
    };
  }, [sourceId, nodeId, revision]);

  useEffect(() => {
    let live = true;
    setError("");
    if (sourceOverview || (!searching && sourceId && !nodeId)) {
      setResult({ entries: [], total: 0 });
      setLoading(false);
      return;
    }
    setLoading(true);
    api
      .search(buildSearchOptions(page * pageSize, pageSize))
      .then((data) => {
        if (live) {
          setResult(data);
          if (page && page * pageSize >= data.total) setPage(0);
        }
      })
      .catch((e) => {
        if (live) setError(errorText(e));
      })
      .finally(() => {
        if (live) setLoading(false);
      });
    return () => {
      live = false;
    };
  }, [
    buildSearchOptions,
    page,
    pageSize,
    revision,
    sourceOverview,
    searching,
    sourceId,
    nodeId,
  ]);

  // Close breadcrumb ellipsis dropdown on outside click / Escape
  useEffect(() => {
    if (!crumbMenuPos) return;
    const onDown = (e: globalThis.MouseEvent) => {
      if (
        crumbMenuRef.current?.contains(e.target as Node) ||
        crumbBtnRef.current?.contains(e.target as Node)
      ) {
        return;
      }
      setCrumbMenuPos(null);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setCrumbMenuPos(null);
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [crumbMenuPos]);

  const navigate = useCallback(
    (source: string, node = "", keepSearch = false) => {
      setCrumbMenuPos(null);
      if (source === location.sourceId && node === location.nodeId) {
        if (!keepSearch) {
          clearAllFilters();
          setPage(0);
          setSelected(new Map());
          setSelectAllScope(false);
          lastClickedIndexRef.current = null;
        }
        preserveFilter.current = false;
        return;
      }
      preserveFilter.current = keepSearch;
      onNavigate(source, node);
    },
    [location.sourceId, location.nodeId, clearAllFilters, onNavigate],
  );

  const back = useCallback(() => {
    const target = history.current.pop();
    if (target) {
      backNavigation.current = true;
      onNavigate(target.sourceId, target.nodeId);
    }
  }, [onNavigate]);

  const up = useCallback(() => {
    if (!sourceId) return;
    const parent = crumbs.at(-2);
    navigate(parent ? sourceId : "", parent?.id || "");
  }, [sourceId, crumbs, navigate]);

  const hasOpenDialog = Boolean(
    detail ||
      queue ||
      watchManager ||
      watchEditor ||
      notice ||
      localDuplicatesOpen,
  );

  // Desktop keyboard shortcuts: Ctrl+A (select page), Alt+Left / Backspace (up/back), Esc (clear selection/search)
  useEffect(() => {
    if (!active) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (hasOpenDialog || entryMenu.open || sourceMenu.open) return;

      if (e.key === "Escape") {
        if (selected.size > 0) {
          e.preventDefault();
          setSelected(new Map());
          setSelectAllScope(false);
          lastClickedIndexRef.current = null;
        } else if (query) {
          e.preventDefault();
          setQuery("");
        }
        return;
      }

      if (isTypingTarget(e.target)) return;

      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "a") {
        if (!sourceOverview && result.entries.length > 0) {
          e.preventDefault();
          setSelected((prev) => {
            const next = new Map(prev);
            for (const entry of result.entries) next.set(entry.id, entry);
            return next;
          });
        }
        return;
      }

      if (e.altKey && e.key === "ArrowLeft") {
        e.preventDefault();
        if (history.current.length > 0) back();
        else if (sourceId) up();
        return;
      }

      if (e.key === "Backspace" && sourceId) {
        e.preventDefault();
        up();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    active,
    hasOpenDialog,
    entryMenu.open,
    sourceMenu.open,
    selected.size,
    query,
    sourceOverview,
    result.entries,
    back,
    up,
    sourceId,
  ]);

  const scan = async (targetSourceId = sourceId) => {
    setSyncing(true);
    try {
      await api.scanSource(targetSourceId);
      await refresh();
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setSyncing(false);
    }
  };

  const cancelScan = async (targetSource: Source) => {
    try {
      await api.cancelScan(targetSource.id);
      await refresh();
      toast.info(`已取消扫描 “${targetSource.name}”`);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const toggleWithRange = (
    entry: Entry,
    index: number,
    shiftKey: boolean,
  ) => {
    setSelectAllScope(false);
    if (shiftKey && lastClickedIndexRef.current !== null) {
      const start = Math.min(lastClickedIndexRef.current, index);
      const end = Math.max(lastClickedIndexRef.current, index);
      setSelected((prev) => {
        const next = new Map(prev);
        for (let i = start; i <= end; i++) {
          const item = result.entries[i];
          if (item) next.set(item.id, item);
        }
        return next;
      });
      lastClickedIndexRef.current = index;
      return;
    }

    setSelected((prev) => {
      const next = new Map(prev);
      if (next.has(entry.id)) next.delete(entry.id);
      else next.set(entry.id, entry);
      return next;
    });
    lastClickedIndexRef.current = index;
  };

  const allPageSelected =
    result.entries.length > 0 &&
    result.entries.every((e) => selected.has(e.id));

  const toggleAllPage = () => {
    setSelectAllScope(false);
    setSelected((prev) => {
      const next = new Map(prev);
      result.entries.forEach((e) =>
        allPageSelected ? next.delete(e.id) : next.set(e.id, e),
      );
      return next;
    });
  };

  const selectEntireScope = async () => {
    if (selectingAllScope || result.total <= 0) return;
    setSelectingAllScope(true);
    try {
      const maxFetch = Math.min(result.total, 2000);
      const gathered = new Map<number, Entry>();
      for (let offset = 0; offset < maxFetch; offset += 200) {
        const chunk = await api.search(
          buildSearchOptions(offset, Math.min(200, maxFetch - offset)),
        );
        for (const entry of chunk.entries) gathered.set(entry.id, entry);
        if (chunk.entries.length < 200) break;
      }
      setSelected(gathered);
      setSelectAllScope(true);
      if (result.total > maxFetch) {
        toast.info(`单次最多全选 ${count(maxFetch)} 项`);
      }
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setSelectingAllScope(false);
    }
  };

  const selectedStats = useMemo(() => {
    let files = 0;
    let totalBytes = 0;
    let folders = 0;
    for (const e of selected.values()) {
      if (e.directory) {
        folders++;
        files += e.descendantFiles || 0;
        totalBytes += e.descendantSize || 0;
      } else {
        files++;
        totalBytes += e.size || 0;
      }
    }
    return { items: selected.size, files, folders, totalBytes };
  }, [selected]);

  const queueStats = useMemo(() => {
    if (!queue) return { items: 0, files: 0, folders: 0, totalBytes: 0 };
    let files = 0;
    let totalBytes = 0;
    let folders = 0;
    for (const e of queue) {
      if (e.directory) {
        folders++;
        files += e.descendantFiles || 0;
        totalBytes += e.descendantSize || 0;
      } else {
        files++;
        totalBytes += e.size || 0;
      }
    }
    return { items: queue.length, files, folders, totalBytes };
  }, [queue]);

  const copy = async (entry: Entry) => {
    try {
      await copyText(entry.url);
      toast.success(
        entry.provider === "onedrive_share"
          ? "已复制分享链接"
          : "已复制文件链接",
      );
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const copySelectedLinks = async () => {
    const urls = Array.from(selected.values())
      .map((e) => e.url)
      .filter(Boolean);
    if (!urls.length) {
      toast.info("所选项没有可复制的链接");
      return;
    }
    try {
      await copyText(urls.join("\n"));
      toast.success(`已复制 ${urls.length} 条链接`);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const openExternal = async (entry: Entry) => {
    try {
      await api.openEntry(entry.id);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const revealDownload = async (downloadId: string) => {
    try {
      await api.revealDownloadFile(downloadId);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const openConfirmDialog = (entries: Entry[], expandOverride = false) => {
    setOverrideDir(snapshot.settings.downloadDir);
    setOverrideTemplateMode("__inherit__");
    setOverrideTemplate("");
    setOverrideTemplateValid(true);
    setConflictPolicy("rename");
    setOverrideOpen(expandOverride);
    setSkipFutureConfirm(false);
    setQueue(entries);
  };

  const quickQueueSingleFile = async (entry: Entry) => {
    setQueueing(true);
    try {
      const r = await api.queueDownloads([entry.id]);
      toast.success(
        r.added
          ? `已将 “${entry.name}” 加入下载队列`
          : `“${entry.name}” 已在下载队列或已完成`,
        { action: { label: "查看队列", onClick: onDownloads } },
      );
      await refresh();
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setQueueing(false);
    }
  };

  const triggerDownload = (entries: Entry[], forceDialog = false) => {
    if (!entries.length) return;
    if (
      !forceDialog &&
      entries.length === 1 &&
      !entries[0].directory &&
      snapshot.settings.skipSingleFileConfirm
    ) {
      void quickQueueSingleFile(entries[0]);
      return;
    }
    openConfirmDialog(entries, forceDialog);
  };

  const effectiveOverrideTemplate =
    overrideTemplateMode === "__inherit__"
      ? ""
      : overrideTemplateMode === "__custom__"
        ? overrideTemplate.trim()
        : overrideTemplateMode;

  const previewTemplate =
    effectiveOverrideTemplate ||
    snapshot.settings.pathTemplate ||
    defaultPathTemplate;

  const previewDir = overrideDir.trim() || snapshot.settings.downloadDir;

  const persistSkipConfirm = async (skip: boolean) => {
    if (onQuickToggleSkipConfirm) {
      await onQuickToggleSkipConfirm(skip);
      return;
    }
    await api.saveSettings({
      ...snapshot.settings,
      skipSingleFileConfirm: skip,
    });
  };

  const confirmDownload = async (alsoSkipFuture = false) => {
    if (!queue || !queue.length) return;
    setQueueing(true);
    try {
      const shouldSaveSkip =
        (alsoSkipFuture || skipFutureConfirm) &&
        queue.length === 1 &&
        !queue[0].directory &&
        !snapshot.settings.skipSingleFileConfirm;

      if (shouldSaveSkip) {
        await persistSkipConfirm(true);
      }

      const customDir =
        overrideDir.trim() &&
        overrideDir.trim() !== snapshot.settings.downloadDir
          ? overrideDir.trim()
          : "";
      const customTemplate = effectiveOverrideTemplate;

      // Group selected entries by sourceId so QueueDownloadsWithOptions works cleanly even for cross-source selections.
      const bySource = new Map<string, string[]>();
      for (const entry of queue) {
        const list = bySource.get(entry.sourceId);
        if (list) list.push(entry.nodeId);
        else bySource.set(entry.sourceId, [entry.nodeId]);
      }

      const totalRes: QueueResult = { added: 0, skipped: 0 };
      for (const [srcId, nodeIds] of bySource.entries()) {
        const res = await api.queueDownloadsWithOptions(
          srcId,
          nodeIds,
          customDir,
          customTemplate,
          conflictPolicy,
        );
        totalRes.added += res.added || 0;
        totalRes.skipped += res.skipped || 0;
      }

      toast.success(
        `已加入 ${totalRes.added} 个文件${totalRes.skipped ? `，跳过 ${totalRes.skipped} 个已有/冲突任务` : ""}${shouldSaveSkip ? "（已开启单文件跳过确认）" : ""}`,
        { action: { label: "查看队列", onClick: onDownloads } },
      );
      setQueue(null);
      setSelected(new Map());
      setSelectAllScope(false);
      await refresh();
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setQueueing(false);
    }
  };

  const chooseOverrideDir = async () => {
    try {
      const dir = await api.chooseDownloadDirectory();
      if (dir) setOverrideDir(dir);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const matchingWatches = useCallback(
    (target: WatchTarget) =>
      snapshot.watches.filter(
        (w) => w.sourceId === target.sourceId && w.nodeId === target.nodeId,
      ),
    [snapshot.watches],
  );

  const openWatch = useCallback(
    (target: WatchTarget) => {
      const rules = matchingWatches(target);
      if (rules.length > 0) {
        if (onNavigateWatch) {
          onNavigateWatch(target.sourceId, target.nodeId);
        } else {
          setWatchManager({ target });
        }
      } else {
        setWatchEditor({ target });
      }
    },
    [matchingWatches, onNavigateWatch],
  );

  const renderHeaderWatchButton = (target: WatchTarget) => {
    const rules = matchingWatches(target);
    const active = rules.some((w) => w.enabled);
    const folderLabel =
      target.path === "/"
        ? currentSource?.name || "此来源"
        : target.path.split("/").filter(Boolean).at(-1) || target.path;
    return (
      <Button
        size="sm"
        variant="ghost"
        className={`folder-watch ${active ? "watch-active" : ""}`}
        disabled={!target.nodeId}
        title={`${rules.length ? "管理" : "添加"}监控：${target.path}`}
        aria-label={`${rules.length ? "管理" : "添加"} ${folderLabel} 的目录监控`}
        onClick={() => openWatch(target)}
      >
        <Radio />
        {rules.length ? (active ? "监控中" : "已暂停") : "监控此目录"}
      </Button>
    );
  };

  const addWatch = () => {
    const target = watchManager?.target;
    const source = snapshot.sources.find((s) => s.rootId);
    if (target) setWatchEditor({ target });
    else if (source) {
      setWatchEditor({
        target: { sourceId: source.id, nodeId: source.rootId, path: "/" },
      });
    }
  };

  const managerSnapshot = watchManager?.target
    ? { ...snapshot, watches: matchingWatches(watchManager.target) }
    : snapshot;

  const isScanning = sourceId
    ? currentSource?.status === "scanning"
    : snapshot.sources.some((s) => s.status === "scanning");
  const currentCrumb = crumbs.at(-1);
  const currentTarget =
    currentSource && nodeId
      ? {
          sourceId,
          nodeId,
          path: currentCrumb?.id === nodeId ? currentCrumb.path : "/",
        }
      : null;
  const hereHasIssue =
    currentSource &&
    !currentSource.errorIgnored &&
    currentSource.issues?.some((issue) => issue.locationId === nodeId);

  const sources = useMemo(
    () =>
      [...snapshot.sources].sort((a, b) => {
        if (sort === "size") return b.bytes - a.bytes;
        if (sort === "modified" || sort === "changed")
          return b.lastScan - a.lastScan;
        if (sort === "newest") return b.added - a.added;
        return (
          (sort === "name-desc" ? -1 : 1) * a.name.localeCompare(b.name, "zh-CN")
        );
      }),
    [snapshot.sources, sort],
  );

  const explorerCols = useColumnWidths(
    "sharelink.tableColWidths.v1.explorer",
    EXPLORER_COL_SPECS,
    "name",
  );
  const sourceCols = useColumnWidths(
    "sharelink.tableColWidths.v1.sources",
    SOURCE_COL_SPECS,
    "name",
  );

  // Column sort helpers (ignore click immediately after column resize drag)
  const toggleNameSort = () => {
    if (explorerCols.wasJustResized() || sourceCols.wasJustResized()) return;
    setSort(sort === "name" ? "name-desc" : "name");
  };
  const selectSizeSort = () => {
    if (explorerCols.wasJustResized() || sourceCols.wasJustResized()) return;
    setSort("size");
  };
  const cycleDateSort = () => {
    if (explorerCols.wasJustResized() || sourceCols.wasJustResized()) return;
    if (sort === "modified") setSort("changed");
    else if (sort === "changed") setSort("newest");
    else setSort("modified");
  };

  const showSourceCol = searching && !sourceId;
  const expNameW = explorerCols.widths.name;
  const expSourceW = explorerCols.getWidth("source") ?? 132;
  const expSizeW = explorerCols.getWidth("size") ?? 148;
  const expDateW = explorerCols.getWidth("date") ?? 148;
  const expTableWidth =
    expNameW != null
      ? EXPLORER_CHECK_COL_WIDTH +
        expNameW +
        (showSourceCol ? expSourceW : 0) +
        expSizeW +
        expDateW +
        EXPLORER_ACTION_COL_WIDTH
      : undefined;

  const srcNameW = sourceCols.widths.name;
  const srcContentsW = sourceCols.getWidth("contents") ?? 140;
  const srcSizeW = sourceCols.getWidth("size") ?? 112;
  const srcDateW = sourceCols.getWidth("date") ?? 148;
  const srcTableWidth =
    srcNameW != null
      ? srcNameW + srcContentsW + srcSizeW + srcDateW + SOURCE_ACTION_COL_WIDTH
      : undefined;

  const dateColumnLabel =
    sort === "newest"
      ? "发现时间"
      : sort === "changed"
        ? "变更时间"
        : "修改时间";

  const activeSizePreset = useMemo(() => {
    const found = SIZE_PRESETS.find(
      (p) => p.minMB === minSizeMB && p.maxMB === maxSizeMB,
    );
    return found ? found.value : "__custom__";
  }, [minSizeMB, maxSizeMB]);

  // Deep breadcrumb collapsing (> 4 segments)
  const shouldCollapseCrumbs = crumbs.length > 4;
  const hiddenCrumbs = shouldCollapseCrumbs ? crumbs.slice(1, -2) : [];
  const trailingCrumbs = shouldCollapseCrumbs ? crumbs.slice(-2) : crumbs;

  const openDuplicates = () => {
    if (onOpenDuplicates) onOpenDuplicates();
    else setLocalDuplicatesOpen(true);
  };

  const totalPages = Math.max(1, Math.ceil(result.total / pageSize));

  const handlePageJumpSubmit = () => {
    const parsed = Number.parseInt(pageJump.trim(), 10);
    if (Number.isFinite(parsed) && parsed >= 1 && parsed <= totalPages) {
      setPage(parsed - 1);
    }
    setPageJump("");
  };

  // Context menu items for file/folder rows
  const entryMenuItems = useMemo<ContextMenuItem[]>(() => {
    const entry = entryMenu.data;
    if (!entry) return [];
    const dl = getEntryDownload(entry);
    const rules = entry.directory
      ? matchingWatches({
          sourceId: entry.sourceId,
          nodeId: entry.nodeId,
          path: entry.path,
        })
      : [];

    const items: ContextMenuItem[] = [
      { type: "label", label: entry.name },
    ];

    if (entry.directory) {
      items.push({
        label: "打开文件夹",
        icon: <FolderOpen size={14} />,
        onSelect: () => navigate(entry.sourceId, entry.nodeId),
      });
    }

    items.push({
      label: entry.directory ? "下载整个文件夹…" : "下载",
      icon: <ArrowDownToLine size={14} />,
      onSelect: () => triggerDownload([entry]),
    });

    if (!entry.directory) {
      items.push({
        label: "自定义下载位置…",
        icon: <HardDrive size={14} />,
        onSelect: () => openConfirmDialog([entry], true),
      });
    }

    if (dl.status === "completed" && dl.id) {
      const revealId = dl.id;
      items.push({
        label: "定位已下载文件",
        icon: <FolderOpen size={14} />,
        onSelect: () => void revealDownload(revealId),
      });
    }

    items.push({ type: "separator" });

    if (entry.directory) {
      items.push({
        label: rules.length ? "管理此目录监控" : "监控此目录",
        icon: <Radio size={14} />,
        onSelect: () =>
          openWatch({
            sourceId: entry.sourceId,
            nodeId: entry.nodeId,
            path: entry.path,
          }),
      });
    } else if (searching) {
      items.push({
        label: "打开所在目录",
        icon: <FolderOpen size={14} />,
        onSelect: () => navigate(entry.sourceId, entry.parentId),
      });
    }

    items.push(
      {
        label: "打开外链",
        icon: <ExternalLink size={14} />,
        onSelect: () => void openExternal(entry),
      },
      {
        label: "复制链接",
        icon: <Copy size={14} />,
        onSelect: () => void copy(entry),
      },
      { type: "separator" },
      {
        label: "查看详情",
        icon: <Info size={14} />,
        onSelect: () => setDetail(entry),
      },
    );

    return items;
  }, [
    entryMenu.data,
    getEntryDownload,
    matchingWatches,
    navigate,
    openWatch,
    searching,
  ]);

  // Context menu items for source overview rows
  const sourceMenuItems = useMemo<ContextMenuItem[]>(() => {
    const src = sourceMenu.data;
    if (!src) return [];
    const rules = matchingWatches({
      sourceId: src.id,
      nodeId: src.rootId,
      path: "/",
    });
    return [
      { type: "label", label: src.name },
      {
        label: "打开来源",
        icon: <FolderOpen size={14} />,
        onSelect: () => navigate(src.id, src.rootId),
      },
      src.status === "scanning"
        ? {
            label: "取消扫描",
            icon: <Square size={14} />,
            onSelect: () => void cancelScan(src),
          }
        : {
            label: "更新索引",
            icon: <RefreshCw size={14} />,
            onSelect: () => void scan(src.id),
          },
      {
        label: rules.length ? "管理目录监控" : "监控此来源",
        icon: <Radio size={14} />,
        disabled: !src.rootId,
        onSelect: () =>
          openWatch({ sourceId: src.id, nodeId: src.rootId, path: "/" }),
      },
      { type: "separator" },
      {
        label: "复制分享链接",
        icon: <Copy size={14} />,
        onSelect: () => {
          void copyText(src.url)
            .then(() => toast.success("已复制分享链接"))
            .catch((e) => toast.error(errorText(e)));
        },
      },
    ];
  }, [sourceMenu.data, matchingWatches, navigate, openWatch]);

  const headingTitle = currentSource ? currentSource.name : "全部文件";
  const refreshLabel = isScanning
    ? "更新中"
    : sourceId
      ? "更新索引"
      : "更新全部";

  const isSingleFileQueue =
    queue !== null && queue.length === 1 && !queue[0].directory;

  return (
    <>
      <SectionHeading
        title={headingTitle}
        meta={
          currentSource ? (
            <ProviderBadge provider={currentSource.provider} compact />
          ) : snapshot.sources.length > 0 ? (
            `${count(snapshot.stats.files)} 个文件 · ${bytes(snapshot.stats.bytes)}`
          ) : undefined
        }
      >
        <Button
          variant="outline"
          onClick={() => {
            if (onNavigateWatch) {
              onNavigateWatch(sourceId || "", sourceId ? nodeId : undefined);
            } else {
              setWatchManager({ target: null });
            }
          }}
        >
          <Radio />
          目录监控
          {snapshot.watches.length > 0 && (
            <span className="monitor-count">{snapshot.watches.length}</span>
          )}
        </Button>
        <Button
          variant="outline"
          onClick={() => void scan()}
          disabled={syncing || isScanning || !snapshot.sources.length}
        >
          <RefreshCw className={syncing || isScanning ? "animate-spin" : ""} />
          {refreshLabel}
        </Button>
        <Button onClick={openImport}>
          <Plus />
          添加来源
        </Button>
      </SectionHeading>

      <section className="file-panel explorer-panel">
        <div className="explorer-navigation">
          <Button
            size="icon"
            variant="ghost"
            aria-label="返回上一位置"
            title="返回上一位置 (Alt+←)"
            disabled={!history.current.length}
            onClick={back}
          >
            <ArrowLeft />
          </Button>
          <Button
            size="icon"
            variant="ghost"
            aria-label="返回上级目录"
            title="返回上级目录 (Backspace)"
            disabled={!sourceId}
            onClick={up}
          >
            <ArrowUp />
          </Button>
          <div className="explorer-breadcrumbs" aria-label="当前路径">
            <button type="button" onClick={() => navigate("")}>
              <FolderOpen size={15} />
              全部来源
            </button>
            {shouldCollapseCrumbs ? (
              <>
                {crumbs[0] && (
                  <span key={crumbs[0].id}>
                    <ChevronRight size={12} />
                    <button
                      type="button"
                      title={crumbs[0].path}
                      onClick={() => navigate(sourceId, crumbs[0].id)}
                    >
                      {crumbs[0].name}
                    </button>
                  </span>
                )}
                <span>
                  <ChevronRight size={12} />
                  <button
                    ref={crumbBtnRef}
                    type="button"
                    className="breadcrumb-ellipsis-btn"
                    aria-label="展开折叠的目录层级"
                    aria-haspopup="menu"
                    aria-expanded={!!crumbMenuPos}
                    title={`展开 ${hiddenCrumbs.length} 层已折叠目录`}
                    onClick={() => {
                      if (crumbMenuPos) {
                        setCrumbMenuPos(null);
                        return;
                      }
                      const rect = crumbBtnRef.current?.getBoundingClientRect();
                      if (rect) {
                        setCrumbMenuPos({
                          left: Math.min(rect.left, window.innerWidth - 260),
                          top: rect.bottom + 6,
                        });
                      }
                    }}
                  >
                    <MoreHorizontal size={15} />
                  </button>
                </span>
                {trailingCrumbs.map((d) => (
                  <span key={d.id}>
                    <ChevronRight size={12} />
                    <button
                      type="button"
                      title={d.path}
                      onClick={() => navigate(sourceId, d.id)}
                    >
                      {d.name}
                    </button>
                  </span>
                ))}
              </>
            ) : (
              crumbs.map((d) => (
                <span key={d.id}>
                  <ChevronRight size={12} />
                  <button
                    type="button"
                    title={d.path}
                    onClick={() => navigate(sourceId, d.id)}
                  >
                    {d.name}
                  </button>
                </span>
              ))
            )}
            {searching && (
              <span>
                <ChevronRight size={12} />
                <strong>筛选结果</strong>
              </span>
            )}
          </div>
          {currentTarget &&
            !pathError &&
            currentCrumb?.id === nodeId &&
            renderHeaderWatchButton(currentTarget)}
        </div>

        <div className="file-toolbar flex-wrap">
          <div className="search-field">
            <Search size={16} />
            <input
              id="file-search"
              ref={searchRef}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={
                !sourceId
                  ? "搜索所有来源…"
                  : nodeId === currentSource?.rootId
                    ? `在 ${currentSource?.name || "此来源"} 中搜索…`
                    : "搜索此目录及子目录…"
              }
              aria-label="搜索文件"
            />
            {query ? (
              <button
                type="button"
                onClick={() => setQuery("")}
                aria-label="清空搜索"
              >
                <X size={14} />
              </button>
            ) : (
              <kbd>Ctrl K</kbd>
            )}
          </div>

          <Select
            label="筛选来源"
            icon={<ListFilter size={15} />}
            value={sourceId}
            onValueChange={(v) =>
              navigate(
                v,
                snapshot.sources.find((s) => s.id === v)?.rootId || "",
                searching,
              )
            }
            options={[
              { value: "", label: "全部来源" },
              ...snapshot.sources.map((s) => ({ value: s.id, label: s.name })),
            ]}
            className="source-select"
          />

          <Select
            label="排序方式"
            icon={<ArrowUpDown size={15} />}
            value={sort}
            onValueChange={setSort}
            options={[
              { value: "name", label: "名称 A → Z" },
              { value: "name-desc", label: "名称 Z → A" },
              { value: "newest", label: "最近新增" },
              { value: "modified", label: "最近修改" },
              { value: "changed", label: "最近变更" },
              { value: "size", label: "文件最大" },
            ]}
            className="sort-select"
          />

          <Button
            type="button"
            variant={
              filtersOpen || activeAdvancedCount > 0 ? "secondary" : "outline"
            }
            size="sm"
            className="h-9 px-3 text-[13px]"
            aria-expanded={filtersOpen}
            onClick={() => setFiltersOpen((v) => !v)}
          >
            <SlidersHorizontal size={14} />
            筛选
            {activeAdvancedCount > 0 && (
              <span className="monitor-count">{activeAdvancedCount}</span>
            )}
          </Button>

          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-9 px-3 text-[13px]"
            disabled={!snapshot.sources.length}
            onClick={openDuplicates}
            title="跨来源查找重复文件"
          >
            <Files size={14} />
            查找重复文件
          </Button>

          <DensityToggle
            size="sm"
            value={effectiveDensity}
            onChange={handleDensityChange}
          />
        </div>

        {(filtersOpen || activeAdvancedCount > 0) && (
          <div className="filter-bar" aria-label="高级筛选条件">
            <div className="flex items-center gap-1.5">
              <label
                htmlFor="filter-ext"
                className="text-xs text-muted-foreground whitespace-nowrap"
              >
                扩展名
              </label>
              <input
                id="filter-ext"
                className="input h-8 w-[124px] px-2.5 py-1 text-xs"
                value={extFilter}
                onChange={(e) => setExtFilter(e.target.value)}
                placeholder=".mp4,.mkv"
              />
            </div>

            <div className="flex items-center gap-1.5">
              <label
                htmlFor="filter-exclude"
                className="text-xs text-muted-foreground whitespace-nowrap"
              >
                排除词
              </label>
              <input
                id="filter-exclude"
                className="input h-8 w-[124px] px-2.5 py-1 text-xs"
                value={excludeFilter}
                onChange={(e) => setExcludeFilter(e.target.value)}
                placeholder="sample 预告"
              />
            </div>

            <Select
              label="大小范围"
              value={activeSizePreset}
              onValueChange={(v) => {
                if (v === "__custom__") return;
                const found = SIZE_PRESETS.find((p) => p.value === v);
                if (found) {
                  setMinSizeMB(found.minMB);
                  setMaxSizeMB(found.maxMB);
                }
              }}
              options={[
                ...SIZE_PRESETS.map((p) => ({
                  value: p.value,
                  label: p.label,
                })),
                ...(activeSizePreset === "__custom__"
                  ? [{ value: "__custom__", label: "自定义大小" }]
                  : []),
              ]}
              className="h-8 min-w-[126px] text-xs"
            />

            <div className="flex items-center gap-1 text-xs text-muted-foreground">
              <input
                type="number"
                min={0}
                step="any"
                aria-label="最小文件大小 MB"
                className="input h-8 w-[72px] px-2 py-1 text-xs tabular-nums"
                value={minSizeMB}
                onChange={(e) => setMinSizeMB(e.target.value)}
                placeholder="最小MB"
              />
              <span>–</span>
              <input
                type="number"
                min={0}
                step="any"
                aria-label="最大文件大小 MB"
                className="input h-8 w-[72px] px-2 py-1 text-xs tabular-nums"
                value={maxSizeMB}
                onChange={(e) => setMaxSizeMB(e.target.value)}
                placeholder="最大MB"
              />
            </div>

            <Select
              label="发现时间范围"
              value={String(recentDays)}
              onValueChange={(v) => setRecentDays(Number(v) || 0)}
              options={RECENT_OPTIONS}
              className="h-8 min-w-[114px] text-xs"
            />

            <Select
              label="网盘类型筛选"
              value={providerFilter}
              onValueChange={setProviderFilter}
              options={[
                { value: "", label: "全部网盘" },
                ...FALLBACK_PROVIDERS.map((p) => ({
                  value: p.id,
                  label: p.displayName,
                })),
              ]}
              className="h-8 min-w-[128px] text-xs"
            />

            {allTags.length > 0 && (
              <Select
                label="来源标签筛选"
                value={tagFilter}
                onValueChange={setTagFilter}
                options={[
                  { value: "", label: "全部标签" },
                  ...allTags.map((t) => ({ value: t, label: t })),
                ]}
                className="h-8 min-w-[112px] text-xs"
              />
            )}

            <label className="check-label text-xs ml-1">
              <input
                type="checkbox"
                className="checkbox"
                checked={onlyUndownloaded}
                onChange={(e) => setOnlyUndownloaded(e.target.checked)}
              />
              仅看未下载
            </label>

            {activeAdvancedCount > 0 && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-8 px-2.5 text-xs ml-auto"
                onClick={clearAdvancedFilters}
              >
                重置筛选
              </Button>
            )}
          </div>
        )}

        <div className="type-tabs" role="tablist" aria-label="文件类型">
          {categories.map((c) => (
            <button
              key={c.id}
              type="button"
              role="tab"
              aria-selected={category === c.id}
              className={category === c.id ? "active" : ""}
              onClick={() => setCategory(c.id)}
            >
              {c.label}
            </button>
          ))}
        </div>

        {hereHasIssue && (
          <div className="directory-issue">
            <CircleAlert size={14} />
            <span>此处有无法解密或读取异常的节点</span>
            <button type="button" onClick={() => setNotice(currentSource)}>
              查看位置
            </button>
          </div>
        )}

        {selected.size > 0 && !sourceOverview && (
          <div className="selection-bar flex-wrap">
            <span>
              <Check size={15} />
              已选择 <b>{count(selectedStats.items)}</b> 项
              {selectedStats.folders > 0 && (
                <span className="font-normal">
                  （含 {count(selectedStats.files)} 个文件）
                </span>
              )}
              <span className="font-normal tabular-nums">
                · 共 {bytes(selectedStats.totalBytes)}
              </span>
            </span>
            <button
              type="button"
              onClick={() => {
                setSelected(new Map());
                setSelectAllScope(false);
                lastClickedIndexRef.current = null;
              }}
            >
              取消选择
            </button>
            {allPageSelected && result.total > pageSize && !selectAllScope && (
              <button
                type="button"
                className="text-xs font-semibold underline underline-offset-2 text-[var(--green)]"
                disabled={selectingAllScope}
                onClick={() => void selectEntireScope()}
              >
                {selectingAllScope
                  ? "正在全选…"
                  : `全选当前${searching ? "搜索结果" : "目录"}全部 ${count(result.total)} 项`}
              </button>
            )}
            {selectAllScope && (
              <span className="text-xs opacity-85">
                （已全选全部 {count(selected.size)} 项）
              </span>
            )}
            <div className="ml-auto flex items-center gap-2">
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="bg-background text-foreground"
                onClick={() => void copySelectedLinks()}
              >
                <Copy size={14} />
                批量复制链接
              </Button>
              <Button
                type="button"
                size="sm"
                onClick={() => triggerDownload([...selected.values()], true)}
              >
                <ArrowDownToLine />
                下载所选
              </Button>
            </div>
          </div>
        )}

        {error || pathError ? (
          <Empty
            icon={<FileSearch />}
            title="无法读取目录"
            description={error || pathError}
            action={
              <Button
                variant="outline"
                onClick={() =>
                  navigate(
                    currentSource ? sourceId : "",
                    currentSource?.rootId || "",
                  )
                }
              >
                返回来源根目录
              </Button>
            }
          />
        ) : sourceOverview ? (
          sources.length ? (
            <div className="table-scroll">
              <table
                className="file-table source-table"
                style={
                  srcTableWidth ? { width: `${srcTableWidth}px` } : undefined
                }
              >
                <colgroup>
                  <col
                    style={
                      srcNameW != null ? { width: `${srcNameW}px` } : undefined
                    }
                  />
                  <col style={{ width: `${srcContentsW}px` }} />
                  <col style={{ width: `${srcSizeW}px` }} />
                  <col style={{ width: `${srcDateW}px` }} />
                  <col
                    style={
                      srcNameW != null
                        ? undefined
                        : { width: `${SOURCE_ACTION_COL_WIDTH}px` }
                    }
                  />
                </colgroup>
                <thead>
                  <tr>
                    <th className="resizable-th" data-col="name">
                      <button
                        type="button"
                        className={cn(
                          "table-sort-btn",
                          (sort === "name" || sort === "name-desc") && "active",
                        )}
                        onClick={toggleNameSort}
                      >
                        来源
                        {sort === "name" && <ArrowUp size={12} />}
                        {sort === "name-desc" && <ArrowDown size={12} />}
                      </button>
                      <span
                        role="separator"
                        aria-orientation="vertical"
                        aria-label="调整来源列宽"
                        tabIndex={0}
                        title="拖拽调整列宽，双击恢复默认（Shift+双击重置全部）"
                        className={cn(
                          "col-resizer",
                          sourceCols.resizingCol === "name" && "resizing",
                        )}
                        onPointerDown={(e) => sourceCols.startResize("name", e)}
                        onDoubleClick={(e) => {
                          e.stopPropagation();
                          sourceCols.resetColumn("name", e.shiftKey);
                        }}
                        onClick={(e) => e.stopPropagation()}
                        onKeyDown={(e) => sourceCols.handleKeyResize("name", e)}
                      />
                    </th>
                    <th className="contents-col resizable-th" data-col="contents">
                      内容
                      <span
                        role="separator"
                        aria-orientation="vertical"
                        aria-label="调整内容列宽"
                        tabIndex={0}
                        title="拖拽调整列宽，双击恢复默认（Shift+双击重置全部）"
                        className={cn(
                          "col-resizer",
                          sourceCols.resizingCol === "contents" && "resizing",
                        )}
                        onPointerDown={(e) =>
                          sourceCols.startResize("contents", e)
                        }
                        onDoubleClick={(e) => {
                          e.stopPropagation();
                          sourceCols.resetColumn("contents", e.shiftKey);
                        }}
                        onClick={(e) => e.stopPropagation()}
                        onKeyDown={(e) =>
                          sourceCols.handleKeyResize("contents", e)
                        }
                      />
                    </th>
                    <th className="size-col resizable-th" data-col="size">
                      <button
                        type="button"
                        className={cn(
                          "table-sort-btn",
                          sort === "size" && "active",
                        )}
                        onClick={selectSizeSort}
                      >
                        大小
                        {sort === "size" && <ArrowDown size={12} />}
                      </button>
                      <span
                        role="separator"
                        aria-orientation="vertical"
                        aria-label="调整大小列宽"
                        tabIndex={0}
                        title="拖拽调整列宽，双击恢复默认（Shift+双击重置全部）"
                        className={cn(
                          "col-resizer",
                          sourceCols.resizingCol === "size" && "resizing",
                        )}
                        onPointerDown={(e) => sourceCols.startResize("size", e)}
                        onDoubleClick={(e) => {
                          e.stopPropagation();
                          sourceCols.resetColumn("size", e.shiftKey);
                        }}
                        onClick={(e) => e.stopPropagation()}
                        onKeyDown={(e) => sourceCols.handleKeyResize("size", e)}
                      />
                    </th>
                    <th className="date-col resizable-th" data-col="date">
                      <button
                        type="button"
                        className={cn(
                          "table-sort-btn",
                          ["modified", "changed", "newest"].includes(sort) &&
                            "active",
                        )}
                        onClick={cycleDateSort}
                      >
                        {sort === "newest" ? "添加时间" : "上次扫描"}
                        {["modified", "changed", "newest"].includes(sort) && (
                          <ArrowDown size={12} />
                        )}
                      </button>
                      <span
                        role="separator"
                        aria-orientation="vertical"
                        aria-label="调整时间列宽"
                        tabIndex={0}
                        title="拖拽调整列宽，双击恢复默认（Shift+双击重置全部）"
                        className={cn(
                          "col-resizer",
                          sourceCols.resizingCol === "date" && "resizing",
                        )}
                        onPointerDown={(e) => sourceCols.startResize("date", e)}
                        onDoubleClick={(e) => {
                          e.stopPropagation();
                          sourceCols.resetColumn("date", e.shiftKey);
                        }}
                        onClick={(e) => e.stopPropagation()}
                        onKeyDown={(e) => sourceCols.handleKeyResize("date", e)}
                      />
                    </th>
                    <th className="action-col">
                      <span className="sr-only">操作</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {sources.map((source, index) => {
                    const watchTarget: WatchTarget = {
                      sourceId: source.id,
                      nodeId: source.rootId,
                      path: "/",
                    };
                    const rules = matchingWatches(watchTarget);
                    const watchActive = rules.some((w) => w.enabled);

                    return (
                      <tr
                        key={source.id}
                        data-source-id={source.id}
                        onDoubleClick={() =>
                          navigate(source.id, source.rootId)
                        }
                        onContextMenu={(e) => sourceMenu.openMenu(e, source)}
                      >
                        <td>
                          <div className="file-name-cell">
                            <FileIcon category="folder" directory />
                            <button
                              type="button"
                              className="file-name-button"
                              onClick={() => navigate(source.id, source.rootId)}
                              title={source.name}
                            >
                              <div className="flex items-center gap-2 min-w-0">
                                <strong className="truncate">
                                  {source.name}
                                </strong>
                                {rules.length > 0 && (
                                  <span
                                    className="inline-watch-badge"
                                    title={`${watchActive ? "监控中" : "已暂停"}（${rules.length} 条规则）`}
                                  >
                                    <Radio size={11} />
                                    {watchActive ? "监控中" : "已暂停"}
                                  </span>
                                )}
                              </div>
                              <span>
                                <span
                                  className={`source-dot dot-${index % 5}`}
                                />
                                <ProviderBadge
                                  provider={source.provider}
                                  compact
                                />
                                <SourceStatus
                                  status={source.status}
                                  ignored={source.errorIgnored}
                                  failureKind={source.failureKind}
                                />
                              </span>
                            </button>
                          </div>
                        </td>
                        <td className="number-cell">
                          {count(source.files)} 文件
                          <span className="source-folder-total">
                            {count(source.folders)} 文件夹
                          </span>
                        </td>
                        <td className="number-cell">{bytes(source.bytes)}</td>
                        <td
                          className="number-cell date-cell"
                          title={fullDate(
                            sort === "newest" ? source.added : source.lastScan,
                            sort === "newest" ? "—" : "尚未扫描",
                          )}
                        >
                          {date(
                            sort === "newest" ? source.added : source.lastScan,
                            sort === "newest" ? "—" : "尚未扫描",
                          )}
                        </td>
                        <td>
                          <div className="row-actions">
                            {source.error && (
                              <Button
                                variant="ghost"
                                size="icon"
                                title={source.error}
                                aria-label={`查看 ${source.name} 异常提示`}
                                className={
                                  !source.errorIgnored ? "source-warning" : ""
                                }
                                onClick={() => setNotice(source)}
                              >
                                <CircleAlert />
                              </Button>
                            )}
                            <Button
                              variant="ghost"
                              size="icon"
                              className={
                                watchActive
                                  ? "text-[var(--status-success-fg)]"
                                  : undefined
                              }
                              title={
                                rules.length
                                  ? `管理 ${source.name} 监控`
                                  : `监控 ${source.name}`
                              }
                              aria-label={
                                rules.length
                                  ? `管理 ${source.name} 的目录监控`
                                  : `监控来源 ${source.name}`
                              }
                              disabled={!source.rootId}
                              onClick={() => openWatch(watchTarget)}
                            >
                              <Radio />
                            </Button>
                            <Button
                              variant="ghost"
                              size="icon"
                              title="打开来源"
                              aria-label={`打开来源 ${source.name}`}
                              onClick={() => navigate(source.id, source.rootId)}
                            >
                              <ChevronRight />
                            </Button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : (
            <div className="flex-1 overflow-y-auto px-4 py-2">
              <OnboardingCard
                downloadDir={snapshot.settings.downloadDir}
                onAdd={openImport}
              />
            </div>
          )
        ) : loading && !result.entries.length ? (
          <div className="file-loading">
            <Loader2 className="animate-spin" size={24} />
          </div>
        ) : !result.entries.length ? (
          <Empty
            icon={<FileSearch size={28} />}
            title={
              isScanning
                ? "正在读取目录"
                : searching
                  ? "没有匹配的文件"
                  : "此目录为空"
            }
            description={
              searching
                ? "尝试调整搜索词或放宽扩展名、大小、时间等高级筛选条件。"
                : undefined
            }
            action={
              searching ? (
                <Button variant="outline" size="sm" onClick={clearAllFilters}>
                  清除筛选
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className={cn("table-scroll", loading && "is-loading")}>
            <table
              className="file-table explorer-table"
              style={
                expTableWidth ? { width: `${expTableWidth}px` } : undefined
              }
            >
              <colgroup>
                <col style={{ width: `${EXPLORER_CHECK_COL_WIDTH}px` }} />
                <col
                  style={
                    expNameW != null ? { width: `${expNameW}px` } : undefined
                  }
                />
                {showSourceCol && <col style={{ width: `${expSourceW}px` }} />}
                <col style={{ width: `${expSizeW}px` }} />
                <col style={{ width: `${expDateW}px` }} />
                <col
                  style={
                    expNameW != null
                      ? undefined
                      : { width: `${EXPLORER_ACTION_COL_WIDTH}px` }
                  }
                />
              </colgroup>
              <thead>
                <tr>
                  <th className="check-cell">
                    <CheckBox
                      checked={allPageSelected}
                      mixed={
                        !allPageSelected &&
                        result.entries.some((e) => selected.has(e.id))
                      }
                      onChange={toggleAllPage}
                      label="选择本页全部"
                    />
                  </th>
                  <th className="name-col resizable-th" data-col="name">
                    <button
                      type="button"
                      className={cn(
                        "table-sort-btn",
                        (sort === "name" || sort === "name-desc") && "active",
                      )}
                      onClick={toggleNameSort}
                    >
                      名称
                      {sort === "name" && <ArrowUp size={12} />}
                      {sort === "name-desc" && <ArrowDown size={12} />}
                    </button>
                    <span
                      role="separator"
                      aria-orientation="vertical"
                      aria-label="调整名称列宽"
                      tabIndex={0}
                      title="拖拽调整列宽，双击恢复默认（Shift+双击重置全部）"
                      className={cn(
                        "col-resizer",
                        explorerCols.resizingCol === "name" && "resizing",
                      )}
                      onPointerDown={(e) => explorerCols.startResize("name", e)}
                      onDoubleClick={(e) => {
                        e.stopPropagation();
                        explorerCols.resetColumn("name", e.shiftKey);
                      }}
                      onClick={(e) => e.stopPropagation()}
                      onKeyDown={(e) => explorerCols.handleKeyResize("name", e)}
                    />
                  </th>
                  {showSourceCol && (
                    <th className="source-col resizable-th" data-col="source">
                      来源
                      <span
                        role="separator"
                        aria-orientation="vertical"
                        aria-label="调整来源列宽"
                        tabIndex={0}
                        title="拖拽调整列宽，双击恢复默认（Shift+双击重置全部）"
                        className={cn(
                          "col-resizer",
                          explorerCols.resizingCol === "source" && "resizing",
                        )}
                        onPointerDown={(e) =>
                          explorerCols.startResize("source", e)
                        }
                        onDoubleClick={(e) => {
                          e.stopPropagation();
                          explorerCols.resetColumn("source", e.shiftKey);
                        }}
                        onClick={(e) => e.stopPropagation()}
                        onKeyDown={(e) =>
                          explorerCols.handleKeyResize("source", e)
                        }
                      />
                    </th>
                  )}
                  <th className="size-col resizable-th" data-col="size">
                    <button
                      type="button"
                      className={cn(
                        "table-sort-btn",
                        sort === "size" && "active",
                      )}
                      onClick={selectSizeSort}
                    >
                      大小
                      {sort === "size" && <ArrowDown size={12} />}
                    </button>
                    <span
                      role="separator"
                      aria-orientation="vertical"
                      aria-label="调整大小列宽"
                      tabIndex={0}
                      title="拖拽调整列宽，双击恢复默认（Shift+双击重置全部）"
                      className={cn(
                        "col-resizer",
                        explorerCols.resizingCol === "size" && "resizing",
                      )}
                      onPointerDown={(e) => explorerCols.startResize("size", e)}
                      onDoubleClick={(e) => {
                        e.stopPropagation();
                        explorerCols.resetColumn("size", e.shiftKey);
                      }}
                      onClick={(e) => e.stopPropagation()}
                      onKeyDown={(e) => explorerCols.handleKeyResize("size", e)}
                    />
                  </th>
                  <th className="date-col resizable-th" data-col="date">
                    <button
                      type="button"
                      className={cn(
                        "table-sort-btn",
                        ["modified", "changed", "newest"].includes(sort) &&
                          "active",
                      )}
                      onClick={cycleDateSort}
                    >
                      {dateColumnLabel}
                      {["modified", "changed", "newest"].includes(sort) && (
                        <ArrowDown size={12} />
                      )}
                    </button>
                    <span
                      role="separator"
                      aria-orientation="vertical"
                      aria-label="调整时间列宽"
                      tabIndex={0}
                      title="拖拽调整列宽，双击恢复默认（Shift+双击重置全部）"
                      className={cn(
                        "col-resizer",
                        explorerCols.resizingCol === "date" && "resizing",
                      )}
                      onPointerDown={(e) => explorerCols.startResize("date", e)}
                      onDoubleClick={(e) => {
                        e.stopPropagation();
                        explorerCols.resetColumn("date", e.shiftKey);
                      }}
                      onClick={(e) => e.stopPropagation()}
                      onKeyDown={(e) => explorerCols.handleKeyResize("date", e)}
                    />
                  </th>
                  <th className="action-col">
                    <span className="sr-only">操作</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {result.entries.map((entry, index) => {
                  const isSelected = selected.has(entry.id);
                  const dl = !entry.directory
                    ? getEntryDownload(entry)
                    : { status: undefined, id: undefined };
                  const folderWatchTarget: WatchTarget | null = entry.directory
                    ? {
                        sourceId: entry.sourceId,
                        nodeId: entry.nodeId,
                        path: entry.path,
                      }
                    : null;
                  const folderRules = folderWatchTarget
                    ? matchingWatches(folderWatchTarget)
                    : [];
                  const folderWatchActive = folderRules.some((w) => w.enabled);

                  const handleRowClick = (e: MouseEvent<HTMLTableRowElement>) => {
                    const target = e.target as HTMLElement;
                    if (
                      target.closest(
                        "button.row-action-btn, .inline-watch-badge, .download-status-chip, input[type='checkbox']",
                      )
                    ) {
                      return;
                    }
                    toggleWithRange(entry, index, e.shiftKey);
                  };

                  const handleRowDoubleClick = (
                    e: MouseEvent<HTMLTableRowElement>,
                  ) => {
                    const target = e.target as HTMLElement;
                    if (
                      target.closest(
                        "button.row-action-btn, .inline-watch-badge, .download-status-chip, input[type='checkbox']",
                      )
                    ) {
                      return;
                    }
                    if (entry.directory) {
                      navigate(entry.sourceId, entry.nodeId);
                    } else {
                      setDetail(entry);
                    }
                  };

                  return (
                    <tr
                      key={entry.id}
                      data-node-id={entry.nodeId}
                      className={cn(
                        "cursor-pointer",
                        isSelected && "selected-row",
                      )}
                      onMouseDown={(e) => {
                        if (e.shiftKey) e.preventDefault();
                      }}
                      onClick={handleRowClick}
                      onDoubleClick={handleRowDoubleClick}
                      onContextMenu={(e) => entryMenu.openMenu(e, entry)}
                    >
                      <td
                        className="check-cell"
                        onClick={(e) => {
                          e.stopPropagation();
                          if (e.target === e.currentTarget) {
                            toggleWithRange(entry, index, e.shiftKey);
                          }
                        }}
                      >
                        <CheckBox
                          checked={isSelected}
                          onClick={(e) => {
                            e.stopPropagation();
                            if (e.shiftKey) {
                              e.preventDefault();
                              toggleWithRange(entry, index, true);
                            }
                          }}
                          onChange={() => toggleWithRange(entry, index, false)}
                          label={`选择 ${entry.name}`}
                        />
                      </td>
                      <td>
                        <div className="file-name-cell">
                          <FileIcon
                            category={entry.category}
                            name={entry.name}
                            directory={entry.directory}
                          />
                          <div
                            className="file-name-button"
                            tabIndex={0}
                            title={
                              entry.directory
                                ? `${entry.path}（单击选中，双击打开目录）`
                                : `${entry.path}（单击选中，双击查看详情）`
                            }
                            onKeyDown={(e) => {
                              if (e.target !== e.currentTarget) return;
                              if (e.key === "Enter") {
                                e.preventDefault();
                                e.stopPropagation();
                                if (entry.directory) {
                                  navigate(entry.sourceId, entry.nodeId);
                                } else {
                                  setDetail(entry);
                                }
                              } else if (e.key === " ") {
                                e.preventDefault();
                                e.stopPropagation();
                                toggleWithRange(entry, index, e.shiftKey);
                              }
                            }}
                          >
                            <div className="flex items-center gap-2 min-w-0">
                              <strong className="truncate">{entry.name}</strong>
                              {folderRules.length > 0 && folderWatchTarget && (
                                <button
                                  type="button"
                                  className="inline-watch-badge cursor-pointer"
                                  title={`${folderWatchActive ? "监控中" : "已暂停"}（${folderRules.length} 条规则，点击管理）`}
                                  aria-label={`管理 ${entry.name} 的目录监控`}
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    openWatch(folderWatchTarget);
                                  }}
                                >
                                  <Radio size={11} />
                                  {folderWatchActive ? "监控中" : "已暂停"}
                                </button>
                              )}
                              {!entry.directory && (
                                <DownloadStatusChip
                                  status={dl.status}
                                  onReveal={
                                    dl.status === "completed" && dl.id
                                      ? () => void revealDownload(dl.id!)
                                      : undefined
                                  }
                                />
                              )}
                            </div>
                            {searching && (
                              <span>
                                {entry.path.includes("/")
                                  ? entry.path.slice(
                                      0,
                                      entry.path.lastIndexOf("/"),
                                    ) || "根目录"
                                  : "根目录"}
                              </span>
                            )}
                          </div>
                        </div>
                      </td>
                      {showSourceCol && (
                        <td className="source-cell-truncate">
                          <span
                            className="source-pill max-w-full truncate"
                            title={entry.sourceName}
                          >
                            {entry.sourceName}
                          </span>
                        </td>
                      )}
                      <td className="number-cell">
                        {entry.directory ? (
                          entry.descendantFiles > 0 ||
                          entry.descendantSize > 0 ? (
                            <span
                              title={`包含 ${count(entry.descendantFiles)} 个文件，总计 ${bytes(entry.descendantSize)}`}
                            >
                              {count(entry.descendantFiles)} 项 ·{" "}
                              {bytes(entry.descendantSize)}
                            </span>
                          ) : (
                            "空文件夹"
                          )
                        ) : (
                          bytes(entry.size)
                        )}
                      </td>
                      <td
                        className="number-cell date-cell"
                        title={fullDate(
                          sort === "newest"
                            ? entry.firstSeen
                            : sort === "changed"
                              ? entry.changed || entry.modified
                              : entry.modified,
                        )}
                      >
                        {date(
                          sort === "newest"
                            ? entry.firstSeen
                            : sort === "changed"
                              ? entry.changed || entry.modified
                              : entry.modified,
                        )}
                      </td>
                      <td>
                        <div className="row-actions">
                          {entry.directory && folderWatchTarget && (
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon"
                              className={cn(
                                "row-action-btn",
                                folderWatchActive &&
                                  "text-[var(--status-success-fg)]",
                              )}
                              title={
                                folderRules.length
                                  ? `管理 ${entry.name} 的监控`
                                  : `监控目录 ${entry.name}`
                              }
                              aria-label={
                                folderRules.length
                                  ? `管理 ${entry.name} 的目录监控`
                                  : `监控目录 ${entry.name}`
                              }
                              onClick={(e) => {
                                e.stopPropagation();
                                openWatch(folderWatchTarget);
                              }}
                            >
                              <Radio />
                            </Button>
                          )}
                          {searching && (
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon"
                              className="row-action-btn"
                              title="打开所在目录"
                              aria-label={`打开 ${entry.name} 所在目录`}
                              onClick={(e) => {
                                e.stopPropagation();
                                navigate(entry.sourceId, entry.parentId);
                              }}
                            >
                              <FolderOpen />
                            </Button>
                          )}
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            className="row-action-btn"
                            title={
                              entry.provider === "onedrive_share"
                                ? "复制分享链接"
                                : "复制链接"
                            }
                            aria-label={`复制 ${entry.name} 的链接`}
                            onClick={(e) => {
                              e.stopPropagation();
                              void copy(entry);
                            }}
                          >
                            <Copy />
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            className="row-action-btn"
                            title={
                              !entry.directory &&
                              snapshot.settings.skipSingleFileConfirm
                                ? "直接加入下载队列"
                                : "加入下载队列"
                            }
                            aria-label={`下载 ${entry.name}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              triggerDownload([entry]);
                            }}
                          >
                            <ArrowDownToLine />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}

        <div className="table-footer">
          <span className="inline-flex items-center gap-2">
            {sourceOverview
              ? `${sources.length} 个来源`
              : result.total
                ? `第 ${page * pageSize + 1}–${Math.min((page + 1) * pageSize, result.total)} 项，共 ${count(result.total)} 项`
                : "0 项"}
            {loading && <Loader2 size={12} className="animate-spin" />}
            {(sourceOverview
              ? sourceCols.hasCustomWidths
              : explorerCols.hasCustomWidths) && (
              <button
                type="button"
                className="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
                onClick={() =>
                  sourceOverview
                    ? sourceCols.resetAll()
                    : explorerCols.resetAll()
                }
              >
                重置列宽
              </button>
            )}
          </span>
          {!sourceOverview && (
            <div className="flex items-center gap-2">
              <Select
                label="每页数量"
                value={String(pageSize)}
                onValueChange={(v) => setPageSize(Number(v) || 50)}
                options={PAGE_SIZE_OPTIONS}
                className="w-[100px] min-w-[96px] h-7 px-2 text-xs"
              />
              <Button
                variant="ghost"
                size="icon"
                aria-label="上一页"
                disabled={!page || loading}
                onClick={() => setPage(page - 1)}
              >
                <ChevronLeft />
              </Button>
              <form
                className="inline-flex items-center gap-1"
                onSubmit={(e) => {
                  e.preventDefault();
                  handlePageJumpSubmit();
                }}
              >
                <input
                  type="text"
                  inputMode="numeric"
                  aria-label="跳转页码"
                  className="input h-7 w-12 px-1.5 py-0 text-center text-xs tabular-nums"
                  placeholder={String(page + 1)}
                  value={pageJump}
                  onChange={(e) =>
                    setPageJump(e.target.value.replace(/[^0-9]/g, ""))
                  }
                  onBlur={handlePageJumpSubmit}
                />
                <span>/ {totalPages}</span>
              </form>
              <Button
                variant="ghost"
                size="icon"
                aria-label="下一页"
                disabled={(page + 1) * pageSize >= result.total || loading}
                onClick={() => setPage(page + 1)}
              >
                <ChevronRight />
              </Button>
            </div>
          )}
        </div>
      </section>

      {crumbMenuPos &&
        hiddenCrumbs.length > 0 &&
        createPortal(
          <div
            ref={crumbMenuRef}
            role="menu"
            aria-label="已折叠的路径层级"
            className="breadcrumb-dropdown"
            style={{
              position: "fixed",
              left: `${crumbMenuPos.left}px`,
              top: `${crumbMenuPos.top}px`,
            }}
          >
            {hiddenCrumbs.map((d) => (
              <button
                key={d.id}
                type="button"
                role="menuitem"
                className="context-menu-item"
                title={d.path}
                onClick={() => navigate(sourceId, d.id)}
              >
                <span className="context-menu-icon">
                  <FolderOpen size={14} />
                </span>
                <span className="context-menu-label">{d.name}</span>
              </button>
            ))}
          </div>,
          document.body,
        )}

      <ContextMenu
        open={entryMenu.open}
        position={entryMenu.position}
        items={entryMenuItems}
        onClose={entryMenu.closeMenu}
        ariaLabel="文件操作菜单"
      />

      <ContextMenu
        open={sourceMenu.open}
        position={sourceMenu.position}
        items={sourceMenuItems}
        onClose={sourceMenu.closeMenu}
        ariaLabel="来源操作菜单"
      />

      {/* File Details Dialog */}
      <Dialog
        open={!!detail}
        onOpenChange={(open) => {
          if (!open) setDetail(null);
        }}
        title={detail?.directory ? "文件夹详情" : "文件详情"}
        footer={
          detail ? (
            <div className="dialog-footer flex-wrap">
              <div className="flex items-center gap-1.5">
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    navigate(detail.sourceId, detail.parentId);
                    setDetail(null);
                  }}
                >
                  <FolderOpen />
                  所在目录
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => void copy(detail)}
                >
                  <Copy />
                  复制链接
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    void copyText(detail.path)
                      .then(() => toast.success("已复制路径"))
                      .catch((e) => toast.error(errorText(e)));
                  }}
                >
                  <Copy />
                  复制路径
                </Button>
              </div>
              <div>
                <Button
                  variant="outline"
                  onClick={() => void openExternal(detail)}
                >
                  <ExternalLink />
                  {getProviderMeta(detail.provider).shortLabel}
                </Button>
                <Button
                  onClick={() => {
                    const target = detail;
                    setDetail(null);
                    triggerDownload([target]);
                  }}
                >
                  <ArrowDownToLine />
                  下载
                </Button>
              </div>
            </div>
          ) : undefined
        }
      >
        {detail && (() => {
          const dl = !detail.directory
            ? getEntryDownload(detail)
            : { status: undefined, id: undefined };
          return (
            <>
              <div className="detail-file">
                <FileIcon
                  category={detail.category}
                  name={detail.name}
                  directory={detail.directory}
                  large
                />
                <div className="min-w-0 flex-1">
                  <h3>{detail.name}</h3>
                  <div className="mt-1.5 flex items-center gap-2 flex-wrap">
                    <ProviderBadge provider={detail.provider} compact />
                    <DownloadStatusChip
                      status={dl.status}
                      onReveal={
                        dl.status === "completed" && dl.id
                          ? () => void revealDownload(dl.id!)
                          : undefined
                      }
                    />
                  </div>
                </div>
              </div>
              <dl className="detail-list">
                <dt>来源</dt>
                <dd>{detail.sourceName}</dd>
                <dt>路径</dt>
                <dd className="font-mono text-xs">{detail.path}</dd>
                <dt>大小</dt>
                <dd>
                  {detail.directory
                    ? `${count(detail.descendantFiles)} 个文件 · 共 ${bytes(detail.descendantSize)}`
                    : bytes(detail.size)}
                </dd>
                <dt>修改时间</dt>
                <dd>{fullDate(detail.modified)}</dd>
                <dt>首次发现</dt>
                <dd>{fullDate(detail.firstSeen)}</dd>
                {detail.changed > 0 && (
                  <>
                    <dt>最近变更</dt>
                    <dd>{fullDate(detail.changed)}</dd>
                  </>
                )}
                {detail.hash && (
                  <>
                    <dt>内容校验</dt>
                    <dd className="font-mono text-xs break-all">
                      {detail.hash}
                    </dd>
                  </>
                )}
              </dl>
            </>
          );
        })()}
      </Dialog>

      {/* Download Confirm Dialog with per-download overrides & skip-confirm */}
      <Dialog
        open={!!queue}
        onOpenChange={(open) => {
          if (!open && !queueing) setQueue(null);
        }}
        title="加入下载队列"
        description={
          queueStats.folders > 0
            ? `共 ${count(queueStats.items)} 项（含 ${count(queueStats.files)} 个文件，总计 ${bytes(queueStats.totalBytes)}），文件夹会下载其中的全部子文件。`
            : `共 ${count(queueStats.files)} 个文件，总计 ${bytes(queueStats.totalBytes)}。`
        }
        className="w-[min(620px,calc(100vw-40px))]"
        footer={
          queue ? (
            <div className="dialog-footer flex-wrap">
              <div>
                {isSingleFileQueue &&
                  !snapshot.settings.skipSingleFileConfirm && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      disabled={
                        queueing ||
                        (overrideTemplateMode === "__custom__" &&
                          !overrideTemplateValid)
                      }
                      onClick={() => void confirmDownload(true)}
                      title="立即加入下载队列，并开启以后单文件免确认"
                    >
                      加入队列并以后跳过确认
                    </Button>
                  )}
              </div>
              <div>
                <Button
                  type="button"
                  variant="outline"
                  disabled={queueing}
                  onClick={() => setQueue(null)}
                >
                  取消
                </Button>
                <Button
                  type="button"
                  disabled={
                    queueing ||
                    (overrideTemplateMode === "__custom__" &&
                      !overrideTemplateValid)
                  }
                  onClick={() => void confirmDownload(false)}
                >
                  {queueing ? (
                    <Loader2 className="animate-spin" />
                  ) : (
                    <ArrowDownToLine />
                  )}
                  确认下载
                </Button>
              </div>
            </div>
          ) : undefined
        }
      >
        {queue && (
          <>
            <div className="queue-preview">
              {queue.slice(0, 4).map((e) => (
                <div key={e.id}>
                  <FileIcon
                    category={e.category}
                    name={e.name}
                    directory={e.directory}
                  />
                  <span>{e.name}</span>
                  <small>
                    {e.directory
                      ? `${count(e.descendantFiles)} 项 · ${bytes(e.descendantSize)}`
                      : bytes(e.size)}
                  </small>
                </div>
              ))}
              {queue.length > 4 && (
                <p>
                  还有 {count(queue.length - 4)} 项（总计{" "}
                  {count(queueStats.files)} 个文件 ·{" "}
                  {bytes(queueStats.totalBytes)}）
                </p>
              )}
            </div>

            <div className="download-destination">
              <HardDrive size={18} className="shrink-0" />
              <div className="min-w-0 flex-1">
                <span>保存位置</span>
                <strong>{previewDir}</strong>
              </div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="shrink-0 bg-background text-foreground"
                onClick={() => setOverrideOpen((v) => !v)}
              >
                {overrideOpen ? "收起选项" : "临时调整位置与规则"}
              </Button>
            </div>

            {overrideOpen && (
              <div className="mb-3 space-y-3 rounded-xl border border-border bg-muted p-3.5">
                <div>
                  <label className="field-label" htmlFor="override-dir">
                    临时下载目录
                    <span>仅本次生效，不影响全局设置</span>
                  </label>
                  <div className="directory-field mt-1">
                    <input
                      id="override-dir"
                      className="input"
                      value={overrideDir}
                      onChange={(e) => setOverrideDir(e.target.value)}
                      placeholder={snapshot.settings.downloadDir}
                    />
                    <Button
                      type="button"
                      variant="outline"
                      onClick={() => void chooseOverrideDir()}
                      aria-label="选择本次下载目录"
                    >
                      <FolderOpen />
                    </Button>
                  </div>
                </div>

                <div>
                  <label className="field-label" htmlFor="override-template-select">
                    路径模板
                  </label>
                  <Select
                    id="override-template-select"
                    label="临时路径模板"
                    value={overrideTemplateMode}
                    onValueChange={(v) => {
                      setOverrideTemplateMode(v);
                      if (v === "__custom__" && !overrideTemplate) {
                        setOverrideTemplate(
                          snapshot.settings.pathTemplate || defaultPathTemplate,
                        );
                      }
                    }}
                    options={TEMPLATE_PRESETS}
                    className="w-full"
                  />
                  {overrideTemplateMode === "__custom__" && (
                    <input
                      className="input template-input"
                      aria-label="自定义路径模板"
                      value={overrideTemplate}
                      onChange={(e) => setOverrideTemplate(e.target.value)}
                      placeholder={defaultPathTemplate}
                      spellCheck={false}
                      maxLength={1024}
                    />
                  )}
                </div>

                <div>
                  <label className="field-label" htmlFor="override-conflict">
                    同名文件冲突策略
                  </label>
                  <Select
                    id="override-conflict"
                    label="冲突处理策略"
                    value={conflictPolicy}
                    onValueChange={(v) =>
                      setConflictPolicy(v as ConflictPolicy)
                    }
                    options={CONFLICT_OPTIONS}
                    className="w-full"
                  />
                </div>
              </div>
            )}

            <PathPreview
              template={previewTemplate}
              directory={previewDir}
              entryId={queue[0]?.id}
              onValid={setOverrideTemplateValid}
            />

            {isSingleFileQueue && !snapshot.settings.skipSingleFileConfirm && (
              <label className="check-label mt-4 text-xs text-muted-foreground">
                <input
                  type="checkbox"
                  className="checkbox"
                  checked={skipFutureConfirm}
                  onChange={(e) => setSkipFutureConfirm(e.target.checked)}
                />
                以后单文件点击下载时直接加入队列，不再弹窗确认（可在设置中随时恢复）
              </label>
            )}
          </>
        )}
      </Dialog>

      <Suspense fallback={null}>
        {watchManager && (
          <Dialog
            open
            onOpenChange={(open) => {
              if (!open) setWatchManager(null);
            }}
            title={watchManager.target ? "此目录的监控" : "目录监控"}
            description={watchManager.target?.path}
            className="watch-manager-dialog"
          >
            <WatchList
              hideTitle
              snapshot={managerSnapshot}
              onAdd={addWatch}
              onEdit={(existing) =>
                setWatchEditor({
                  target: {
                    sourceId: existing.sourceId,
                    nodeId: existing.nodeId,
                    path: existing.path,
                  },
                  existing,
                })
              }
              refresh={refresh}
            />
          </Dialog>
        )}

        {watchEditor && (
          <WatchDialog
            snapshot={snapshot}
            target={watchEditor.target}
            existing={watchEditor.existing}
            onClose={() => setWatchEditor(null)}
            onSaved={refresh}
          />
        )}

        {notice && (
          <SourceIssueDialog
            source={notice}
            onClose={() => setNotice(null)}
            onBrowse={navigate}
            refresh={refresh}
          />
        )}

        {localDuplicatesOpen && (
          <DuplicatesDialog
            open={localDuplicatesOpen}
            onOpenChange={setLocalDuplicatesOpen}
            downloads={snapshot.downloads}
            onJumpFolder={(srcId, parentId) => navigate(srcId, parentId)}
            onRevealDownload={(dlId) => void revealDownload(dlId)}
          />
        )}
      </Suspense>
    </>
  );
}
