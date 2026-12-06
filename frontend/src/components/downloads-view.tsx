import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import {
  ArrowDownToLine,
  ArrowUpToLine,
  Check,
  CircleAlert,
  CircleCheck,
  Clock,
  Copy,
  ExternalLink,
  FolderOpen,
  FolderSearch,
  Gauge,
  KeyRound,
  Link2,
  Loader2,
  Pause,
  Play,
  RefreshCw,
  RotateCw,
  Search,
  Settings2,
  ShieldCheck,
  SlidersHorizontal,
  Trash2,
  X,
  Zap,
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
import { Badge, Empty, SectionHeading } from "@/components/common";
import {
  api,
  type Download,
  type DownloadPage,
  type DownloadProgressItem,
  type Snapshot,
  type Source,
} from "@/lib/api";
import { getFileIcon, getFileIconClass } from "@/lib/file-icons";
import { bytes, cn, date, errorKindLabel, errorText, fullDate } from "@/lib/utils";

export interface DownloadsViewProps {
  snapshot: Snapshot;
  refresh: () => Promise<void>;
  onBrowse: () => void;
  density?: Density;
  onDensityChange?: (d: Density) => void;
  onOpenSettings?: () => void;
  onJumpSource?: (sourceId: string) => void;
  onOpenPassword?: (source: Source) => void;
}

type TabId = "all" | "active" | "completed" | "failed" | "canceled";

const TABS: readonly { id: TabId; label: string }[] = [
  { id: "all", label: "全部" },
  { id: "active", label: "进行中" },
  { id: "completed", label: "已完成" },
  { id: "failed", label: "失败" },
  { id: "canceled", label: "已取消" },
];

const ACTIVE_STATUSES = new Set([
  "queued",
  "downloading",
  "verifying",
  "paused",
  "retry_wait",
]);

const STATUS_LABELS: Record<string, string> = {
  queued: "等待下载",
  retry_wait: "等待重试",
  downloading: "下载中",
  verifying: "正在校验",
  paused: "已暂停",
  completed: "已完成",
  failed: "下载失败",
  canceled: "已取消",
};

const SPEED_LIMIT_PRESETS = [
  { label: "不限速", kibps: 0 },
  { label: "1 MB/s", kibps: 1024 },
  { label: "2 MB/s", kibps: 2048 },
  { label: "5 MB/s", kibps: 5120 },
  { label: "10 MB/s", kibps: 10240 },
] as const;

const PAGE_SIZE = 50;

function formatSpeedLimit(kibps: number): string {
  if (!kibps || kibps <= 0) return "不限速";
  if (kibps >= 1024) {
    const mb = kibps / 1024;
    const text = Number.isInteger(mb)
      ? mb.toFixed(1)
      : mb.toFixed(mb >= 10 ? 1 : 2);
    return `限速 ${text} MB/s`;
  }
  return `限速 ${kibps} KiB/s`;
}

function formatEta(remainingBytes: number, speedBps: number): string {
  if (remainingBytes <= 0 || speedBps <= 0) return "";
  const totalSeconds = Math.ceil(remainingBytes / speedBps);
  if (totalSeconds < 60) return `剩余 ${totalSeconds} 秒`;
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (minutes < 60) {
    return seconds > 0
      ? `剩余 ${minutes} 分 ${seconds} 秒`
      : `剩余 ${minutes} 分钟`;
  }
  const hours = Math.floor(minutes / 60);
  const remMinutes = minutes % 60;
  if (hours < 24) {
    return remMinutes > 0
      ? `剩余 ${hours} 小时 ${remMinutes} 分`
      : `剩余 ${hours} 小时`;
  }
  const days = Math.floor(hours / 24);
  const remHours = hours % 24;
  return remHours > 0 ? `剩余 ${days} 天 ${remHours} 小时` : `剩余 ${days} 天`;
}

function formatRetryWait(d: Download, nowSec: number): string {
  const target = Math.max(d.nextRetryAt, d.retryNotBefore);
  const seconds = Math.max(0, Math.ceil(target - nowSec));
  if (!seconds) return "已到期，等待空闲下载位置";
  if (seconds < 60) return `${seconds} 秒后重试`;
  const mins = Math.floor(seconds / 60);
  const remSec = seconds % 60;
  if (mins < 60) {
    return remSec > 0 ? `${mins} 分 ${remSec} 秒后重试` : `${mins} 分钟后重试`;
  }
  return `${Math.ceil(mins / 60)} 小时内重试`;
}

function fullLocalPath(d: Download): string {
  const dir = d.directory.replace(/[\\/]+$/, "");
  const rel = d.relativePath.replace(/^[\\/]+/, "");
  return dir && rel ? `${dir}\\${rel}` : dir || rel;
}

export function DownloadsView({
  snapshot,
  refresh,
  onBrowse,
  density,
  onDensityChange,
  onOpenSettings,
  onJumpSource,
  onOpenPassword,
}: DownloadsViewProps) {
  const [tab, setTab] = useState<TabId>("all");
  const [searchInput, setSearchInput] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [sourceFilter, setSourceFilter] = useState("");

  const [pageItems, setPageItems] = useState<Download[]>([]);
  const [pageTotal, setPageTotal] = useState(0);
  const [pageMeta, setPageMeta] = useState<Pick<
    DownloadPage,
    "active" | "completed" | "failed" | "totalSpeed"
  > | null>(null);
  const [loadingList, setLoadingList] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);

  const [liveProgress, setLiveProgress] = useState<
    Record<string, DownloadProgressItem>
  >({});
  const [liveTotalSpeed, setLiveTotalSpeed] = useState<number | null>(null);

  const [localDensity, setLocalDensity] = useState<Density>(
    snapshot.settings.density || "compact",
  );
  const effectiveDensity: Density = density ?? localDensity;

  const [busyIds, setBusyIds] = useState<string[]>([]);
  const [batchBusy, setBatchBusy] = useState("");
  const [removing, setRemoving] = useState<Download | null>(null);
  const [removeError, setRemoveError] = useState("");
  const [speedDialogOpen, setSpeedDialogOpen] = useState(false);
  const [speedDraft, setSpeedDraft] = useState(
    String(snapshot.settings.downloadLimitKiBps || 0),
  );
  const [savingSpeed, setSavingSpeed] = useState(false);
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));

  const tabRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const fetchIdRef = useRef(0);
  const loadedCountRef = useRef(PAGE_SIZE);
  const contextMenu = useContextMenu<Download>();

  useEffect(() => {
    if (density === undefined) {
      setLocalDensity(snapshot.settings.density || "compact");
    }
  }, [density, snapshot.settings.density]);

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

  // Debounce search query
  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedQuery(searchInput.trim());
    }, 200);
    return () => clearTimeout(timer);
  }, [searchInput]);

  const fetchPages = useCallback(
    async (targetCount: number, silent = false) => {
      const reqId = ++fetchIdRef.current;
      if (!silent) setLoadingList(true);
      try {
        const statusParam = tab === "all" ? "" : tab;
        const collected: Download[] = [];
        let offset = 0;
        let lastPage: DownloadPage | null = null;
        const cap = Math.max(PAGE_SIZE, targetCount);

        while (offset < cap) {
          const chunk = Math.min(200, cap - offset);
          const page = await api.listDownloads({
            status: statusParam,
            sourceId: sourceFilter || undefined,
            query: debouncedQuery || undefined,
            offset,
            limit: chunk,
          });
          if (reqId !== fetchIdRef.current) return;
          lastPage = page;
          collected.push(...page.items);
          offset += page.items.length;
          if (page.items.length < chunk || offset >= page.total) {
            break;
          }
        }

        if (reqId !== fetchIdRef.current || !lastPage) return;
        const deduped: Download[] = [];
        const seen = new Set<string>();
        for (const item of collected) {
          if (!seen.has(item.id)) {
            seen.add(item.id);
            deduped.push(item);
          }
        }
        setPageItems(deduped);
        setPageTotal(lastPage.total);
        setPageMeta({
          active: lastPage.active,
          completed: lastPage.completed,
          failed: lastPage.failed,
          totalSpeed: lastPage.totalSpeed,
        });
      } catch (e) {
        if (reqId === fetchIdRef.current && !silent) {
          toast.error(errorText(e));
        }
      } finally {
        if (reqId === fetchIdRef.current) {
          setLoadingList(false);
        }
      }
    },
    [tab, sourceFilter, debouncedQuery],
  );

  // Initial + filter-driven fetch (resets pagination window to first page)
  useEffect(() => {
    loadedCountRef.current = PAGE_SIZE;
    void fetchPages(PAGE_SIZE, false);
  }, [fetchPages]);

  // Keep paginated list fresh when snapshot downloads change
  const snapshotSig = useMemo(
    () =>
      snapshot.downloads
        .map((d) => `${d.id}:${d.status}:${d.priority}:${d.updated}`)
        .join("|"),
    [snapshot.downloads],
  );
  const firstSigRef = useRef(true);
  useEffect(() => {
    if (firstSigRef.current) {
      firstSigRef.current = false;
      return;
    }
    void fetchPages(loadedCountRef.current, true);
  }, [snapshotSig, fetchPages]);

  // Subscribe to live progress and changed events
  useEffect(() => {
    const unsubProgress = api.subscribe("downloads:progress", (payload) => {
      if (!payload) return;
      const nextMap: Record<string, DownloadProgressItem> = {};
      for (const item of payload.items || []) {
        nextMap[item.id] = item;
      }
      setLiveProgress(nextMap);
      setLiveTotalSpeed(payload.totalSpeed ?? 0);
    });
    const unsubChanged = api.subscribe("downloads:changed", () => {
      void fetchPages(loadedCountRef.current, true);
    });
    return () => {
      unsubProgress();
      unsubChanged();
    };
  }, [fetchPages]);

  // Merge snapshot + live progress updates onto paginated items
  const snapshotMap = useMemo(() => {
    const map = new Map<string, Download>();
    for (const d of snapshot.downloads) {
      map.set(d.id, d);
    }
    return map;
  }, [snapshot.downloads]);

  const items = useMemo(() => {
    return pageItems.map((item) => {
      const snap = snapshotMap.get(item.id);
      const merged: Download = snap ? { ...item, ...snap } : { ...item };
      const live = liveProgress[merged.id];
      if (live) {
        merged.status = live.status || merged.status;
        if (live.done >= merged.done || merged.status === "downloading") {
          merged.done = live.done;
        }
        if (live.size > 0) merged.size = live.size;
        merged.speed = live.speed;
        merged.verifyDone = live.verifyDone;
        merged.verifyTotal = live.verifyTotal;
      }
      return merged;
    });
  }, [pageItems, snapshotMap, liveProgress]);

  // Live 1-second ticker only when retry_wait items are displayed
  const hasRetryWaitVisible = useMemo(
    () => items.some((d) => d.status === "retry_wait"),
    [items],
  );
  useEffect(() => {
    if (!hasRetryWaitVisible) return;
    setNowSec(Math.floor(Date.now() / 1000));
    const timer = setInterval(() => {
      setNowSec(Math.floor(Date.now() / 1000));
    }, 1000);
    return () => clearInterval(timer);
  }, [hasRetryWaitVisible]);

  // Aggregate counts & stats
  const snapshotCounts = useMemo(() => {
    let active = 0;
    let completed = 0;
    let failed = 0;
    let canceled = 0;
    let paused = 0;
    let pausable = 0;
    let speed = 0;
    let maxPriority = 0;
    for (const d of snapshot.downloads) {
      if (d.priority > maxPriority) maxPriority = d.priority;
      if (ACTIVE_STATUSES.has(d.status)) {
        active++;
        if (d.status === "paused") paused++;
        else pausable++;
      } else if (d.status === "completed") {
        completed++;
      } else if (d.status === "failed") {
        failed++;
      } else if (d.status === "canceled") {
        canceled++;
      }
      const live = liveProgress[d.id];
      if (live) {
        if (live.status === "downloading") speed += live.speed;
      } else if (d.status === "downloading") {
        speed += d.speed;
      }
    }
    return {
      total: snapshot.downloads.length,
      active,
      completed,
      failed,
      canceled,
      paused,
      pausable,
      speed,
      maxPriority,
    };
  }, [snapshot.downloads, liveProgress]);

  const activeCount = pageMeta?.active ?? snapshotCounts.active;
  const completedCount = pageMeta?.completed ?? snapshotCounts.completed;
  const failedCount = pageMeta?.failed ?? snapshotCounts.failed;
  const canceledCount =
    tab === "canceled" && !debouncedQuery && !sourceFilter
      ? pageTotal
      : snapshotCounts.canceled;
  const allCount = Math.max(
    snapshotCounts.total,
    activeCount + completedCount + failedCount + canceledCount,
  );
  const totalSpeed =
    liveTotalSpeed !== null
      ? liveTotalSpeed
      : (pageMeta?.totalSpeed ?? snapshotCounts.speed);

  const maxPriority = useMemo(() => {
    let maxP = snapshotCounts.maxPriority;
    for (const d of items) {
      if (d.priority > maxP) maxP = d.priority;
    }
    return maxP;
  }, [snapshotCounts.maxPriority, items]);

  const tabCounts: Record<TabId, number> = {
    all: allCount,
    active: activeCount,
    completed: completedCount,
    failed: failedCount,
    canceled: canceledCount,
  };

  const handleLoadMore = async () => {
    setLoadingMore(true);
    try {
      const nextOffset = pageItems.length;
      const page = await api.listDownloads({
        status: tab === "all" ? "" : tab,
        sourceId: sourceFilter || undefined,
        query: debouncedQuery || undefined,
        offset: nextOffset,
        limit: PAGE_SIZE,
      });
      setPageItems((prev) => {
        const seen = new Set(prev.map((x) => x.id));
        const appended = [...prev];
        for (const item of page.items) {
          if (!seen.has(item.id)) {
            seen.add(item.id);
            appended.push(item);
          }
        }
        return appended;
      });
      setPageTotal(page.total);
      loadedCountRef.current = Math.max(
        loadedCountRef.current,
        nextOffset + page.items.length,
      );
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setLoadingMore(false);
    }
  };

  const runAction = async (
    id: string,
    action: "pause" | "resume" | "retry_now" | "cancel" | "remove" | "force_remove",
    successMsg?: string,
  ) => {
    setBusyIds((prev) => (prev.includes(id) ? prev : [...prev, id]));
    try {
      await api.downloadAction(id, action);
      await Promise.all([refresh(), fetchPages(loadedCountRef.current, true)]);
      if (action === "remove" || action === "force_remove") {
        setRemoving(null);
        setRemoveError("");
        toast.success(
          action === "force_remove" ? "已强制清除任务记录" : "已移除任务记录",
        );
      } else if (successMsg) {
        toast.success(successMsg);
      }
    } catch (e) {
      const msg = errorText(e);
      if (action === "remove" && removing?.id === id) {
        setRemoveError(msg);
      } else {
        toast.error(msg);
      }
    } finally {
      setBusyIds((prev) => prev.filter((x) => x !== id));
    }
  };

  const pinPriority = async (d: Download) => {
    setBusyIds((prev) => (prev.includes(d.id) ? prev : [...prev, d.id]));
    try {
      const nextPriority = Math.min(100, Math.max(1, maxPriority + 1));
      await api.setDownloadPriority(d.id, nextPriority);
      await Promise.all([refresh(), fetchPages(loadedCountRef.current, true)]);
      toast.success(`已将“${d.name}”置顶优先`);
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBusyIds((prev) => prev.filter((x) => x !== d.id));
    }
  };

  const runBatch = async (
    key: string,
    fn: () => Promise<unknown>,
    onDone: (res: unknown) => string,
  ) => {
    setBatchBusy(key);
    try {
      const res = await fn();
      await Promise.all([refresh(), fetchPages(loadedCountRef.current, true)]);
      toast.success(onDone(res));
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBatchBusy("");
    }
  };

  const openFolder = async (id = "") => {
    try {
      await api.openDownloadFolder(id);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const revealFile = async (id: string) => {
    try {
      await api.revealDownloadFile(id);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const openDownloadedFile = async (id: string) => {
    try {
      await api.openDownloadedFile(id);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const copyLocalPath = async (d: Download) => {
    try {
      await api.copyText(fullLocalPath(d));
      toast.success("已复制保存路径");
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const copyDownloadError = async (d: Download) => {
    if (!d.error) return;
    const label = errorKindLabel(d.errorKind);
    const payload = label ? `[${label}] ${d.name} — ${d.error}` : `${d.name} — ${d.error}`;
    try {
      await api.copyText(payload);
      toast.success("已复制错误详情");
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const refreshSourceForItem = async (d: Download) => {
    setBusyIds((prev) => (prev.includes(d.id) ? prev : [...prev, d.id]));
    try {
      await api.scanSource(d.sourceId);
      await refresh();
      toast.success("已触发来源刷新，扫描完成后即可重试下载");
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBusyIds((prev) => prev.filter((x) => x !== d.id));
    }
  };

  const handleAuthRecovery = (d: Download) => {
    const source = snapshot.sources.find((s) => s.id === d.sourceId);
    if (onOpenPassword && source) {
      onOpenPassword(source);
      return;
    }
    if (onJumpSource && d.sourceId) {
      onJumpSource(d.sourceId);
      toast.info("请在来源卡片中填写访问密码后重试");
      return;
    }
    toast.info("请前往“分享来源”填写该来源的访问密码后重试");
  };

  const openSpeedDialog = () => {
    setSpeedDraft(String(snapshot.settings.downloadLimitKiBps || 0));
    setSpeedDialogOpen(true);
  };

  const saveSpeedLimit = async (kibps: number) => {
    if (!Number.isSafeInteger(kibps) || kibps < 0) {
      toast.error("请输入有效的非负整数限速值");
      return;
    }
    setSavingSpeed(true);
    try {
      await api.saveSettings({
        ...snapshot.settings,
        downloadLimitKiBps: kibps,
      });
      await refresh();
      setSpeedDialogOpen(false);
      toast.success(
        kibps > 0
          ? `全局限速已设为 ${formatSpeedLimit(kibps).replace(/^限速 /, "")}`
          : "已取消下载限速",
      );
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setSavingSpeed(false);
    }
  };

  const handleTabKeyDown = (
    event: ReactKeyboardEvent<HTMLButtonElement>,
    index: number,
  ) => {
    let nextIndex = -1;
    if (event.key === "ArrowRight") {
      nextIndex = (index + 1) % TABS.length;
    } else if (event.key === "ArrowLeft") {
      nextIndex = (index - 1 + TABS.length) % TABS.length;
    } else if (event.key === "Home") {
      nextIndex = 0;
    } else if (event.key === "End") {
      nextIndex = TABS.length - 1;
    }
    if (nextIndex >= 0) {
      event.preventDefault();
      const target = TABS[nextIndex];
      setTab(target.id);
      tabRefs.current[nextIndex]?.focus();
    }
  };

  const contextMenuItems = useMemo<ContextMenuItem[]>(() => {
    const d = contextMenu.data;
    if (!d) return [];
    const working = d.status === "downloading" || d.status === "verifying";
    const canPause =
      working || d.status === "queued" || d.status === "retry_wait";
    const canResume =
      d.status === "paused" || d.status === "failed" || d.status === "canceled";
    const canRetryNow = d.status === "retry_wait" || d.status === "failed";
    const canPin =
      d.status === "queued" ||
      d.status === "paused" ||
      d.status === "retry_wait";

    const menu: ContextMenuItem[] = [
      { type: "label", label: d.name },
    ];

    if (canPause) {
      menu.push({
        label: "暂停下载",
        icon: <Pause size={14} />,
        disabled: busyIds.includes(d.id),
        onSelect: () => void runAction(d.id, "pause"),
      });
    }
    if (canResume) {
      menu.push({
        label: d.status === "failed" ? "重试下载" : "继续下载",
        icon: d.status === "failed" ? <RotateCw size={14} /> : <Play size={14} />,
        disabled: busyIds.includes(d.id),
        onSelect: () => void runAction(d.id, "resume"),
      });
    }
    if (canRetryNow) {
      menu.push({
        label: "立即重试",
        icon: <Zap size={14} />,
        disabled: busyIds.includes(d.id),
        onSelect: () => void runAction(d.id, "retry_now", "已重新加入优先队列"),
      });
    }
    if (canPin) {
      menu.push({
        label: "置顶优先",
        icon: <ArrowUpToLine size={14} />,
        disabled: busyIds.includes(d.id),
        onSelect: () => void pinPriority(d),
      });
    }

    menu.push({ type: "separator" });

    if (d.status === "completed") {
      menu.push(
        {
          label: "定位文件",
          icon: <FolderSearch size={14} />,
          onSelect: () => void revealFile(d.id),
        },
        {
          label: "打开文件",
          icon: <ExternalLink size={14} />,
          onSelect: () => void openDownloadedFile(d.id),
        },
      );
    } else {
      menu.push({
        label: "打开所在目录",
        icon: <FolderOpen size={14} />,
        onSelect: () => void openFolder(d.id),
      });
    }

    menu.push({
      label: "复制目标路径",
      icon: <Copy size={14} />,
      onSelect: () => void copyLocalPath(d),
    });

    if (d.error) {
      menu.push({
        label: "复制错误详情",
        icon: <CircleAlert size={14} />,
        onSelect: () => void copyDownloadError(d),
      });
    }

    if (onJumpSource && d.sourceId) {
      menu.push({
        label: "跳转到来源",
        icon: <Link2 size={14} />,
        onSelect: () => onJumpSource(d.sourceId),
      });
    }

    menu.push({ type: "separator" });

    if (canPause) {
      menu.push({
        label: "取消任务（保留进度）",
        icon: <X size={14} />,
        disabled: busyIds.includes(d.id),
        onSelect: () => void runAction(d.id, "cancel", "已取消任务"),
      });
    }

    menu.push({
      label: "移除任务",
      icon: <Trash2 size={14} />,
      danger: true,
      disabled: working || busyIds.includes(d.id),
      onSelect: () => {
        setRemoveError("");
        setRemoving(d);
      },
    });

    return menu;
  }, [contextMenu.data, busyIds, onJumpSource, maxPriority]);

  const speedLimitKiBps = snapshot.settings.downloadLimitKiBps || 0;
  const parsedSpeedDraft =
    speedDraft.trim() === "" ? NaN : Number(speedDraft.trim());
  const speedDraftValid =
    Number.isSafeInteger(parsedSpeedDraft) && parsedSpeedDraft >= 0;

  const hasFilters = tab !== "all" || !!debouncedQuery || !!sourceFilter;
  const remainingCount = Math.max(0, pageTotal - items.length);

  return (
    <>
      <SectionHeading title="下载队列">
        <DensityToggle
          size="sm"
          value={effectiveDensity}
          onChange={handleDensityChange}
        />
        <Button
          variant="outline"
          disabled={!!batchBusy || snapshotCounts.paused === 0}
          onClick={() =>
            void runBatch(
              "resumeAll",
              () => api.resumeAll(),
              () => "已恢复全部暂停的下载",
            )
          }
        >
          {batchBusy === "resumeAll" ? (
            <Loader2 className="animate-spin" />
          ) : (
            <Play />
          )}
          全部继续
        </Button>
        <Button
          variant="outline"
          disabled={!!batchBusy || snapshotCounts.pausable === 0}
          onClick={() =>
            void runBatch(
              "pauseAll",
              () => api.pauseAll(),
              () => "已暂停全部下载",
            )
          }
        >
          {batchBusy === "pauseAll" ? (
            <Loader2 className="animate-spin" />
          ) : (
            <Pause />
          )}
          全部暂停
        </Button>
        <Button onClick={() => void openFolder()}>
          <FolderOpen />
          打开下载目录
        </Button>
      </SectionHeading>

      <div className="download-stats">
        <div>
          <span className="download-stat-icon">
            <ArrowDownToLine size={20} />
          </span>
          <section>
            <span>进行中的任务</span>
            <strong>
              {activeCount}
              <small> 个</small>
            </strong>
          </section>
        </div>

        <div>
          <span className="download-stat-icon">
            <Gauge size={20} />
          </span>
          <section className="min-w-0 flex-1">
            <div className="download-stat-header">
              <span className="download-stat-label shrink-0 whitespace-nowrap">
                当前下载速度
              </span>
              <button
                type="button"
                className={cn(
                  "status-pill shrink-0 whitespace-nowrap cursor-pointer transition-opacity hover:opacity-85",
                  speedLimitKiBps === 0 && "badge-muted",
                )}
                onClick={openSpeedDialog}
                title="点击快捷调整或前往设置修改下载限速"
              >
                <SlidersHorizontal size={11} />
                {formatSpeedLimit(speedLimitKiBps)}
              </button>
            </div>
            <strong>
              {bytes(totalSpeed)}
              <small> /s</small>
            </strong>
          </section>
        </div>

        <div>
          <span className="download-stat-icon">
            <CircleCheck size={20} />
          </span>
          <section>
            <span>已完成</span>
            <strong>
              {completedCount}
              <small> 个文件</small>
            </strong>
          </section>
        </div>
      </div>

      <section className="content-card downloads-panel">
        <div
          className="download-tabs"
          role="tablist"
          aria-label="下载任务状态筛选"
        >
          {TABS.map((t, index) => {
            const activeTab = tab === t.id;
            return (
              <button
                key={t.id}
                ref={(el) => {
                  tabRefs.current[index] = el;
                }}
                type="button"
                role="tab"
                id={`downloads-tab-${t.id}`}
                aria-selected={activeTab}
                aria-controls="downloads-tabpanel"
                tabIndex={activeTab ? 0 : -1}
                className={activeTab ? "active" : ""}
                onClick={() => setTab(t.id)}
                onKeyDown={(e) => handleTabKeyDown(e, index)}
              >
                {t.label}
                <span>{tabCounts[t.id]}</span>
              </button>
            );
          })}
        </div>

        <div className="filter-bar">
          <div className="search-field">
            <Search size={15} />
            <input
              type="search"
              aria-label="搜索下载任务"
              placeholder="搜索文件名、路径或来源…"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
            />
            {searchInput && (
              <button
                type="button"
                aria-label="清空搜索"
                onClick={() => setSearchInput("")}
              >
                <X size={13} />
              </button>
            )}
          </div>

          <Select
            label="按来源筛选"
            className="source-select"
            value={sourceFilter}
            onValueChange={setSourceFilter}
            options={[
              { value: "", label: "全部来源" },
              ...snapshot.sources.map((s) => ({
                value: s.id,
                label: s.name,
              })),
            ]}
          />

          <div className="ml-auto flex flex-wrap items-center gap-2">
            {failedCount > 0 && (
              <Button
                size="sm"
                variant="outline"
                disabled={!!batchBusy}
                onClick={() =>
                  void runBatch(
                    "retryFailed",
                    () => api.retryAllFailed(),
                    () => "已重试全部失败任务",
                  )
                }
              >
                {batchBusy === "retryFailed" ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <RotateCw />
                )}
                重试全部失败
              </Button>
            )}
            <Button
              size="sm"
              variant="outline"
              disabled={!!batchBusy || completedCount === 0}
              onClick={() =>
                void runBatch(
                  "clearCompleted",
                  () => api.clearDownloads(["completed"]),
                  (n) => `已清除 ${Number(n) || 0} 条已完成记录（本地文件已保留）`,
                )
              }
            >
              {batchBusy === "clearCompleted" ? (
                <Loader2 className="animate-spin" />
              ) : (
                <Trash2 />
              )}
              清除已完成
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={!!batchBusy || canceledCount === 0}
              onClick={() =>
                void runBatch(
                  "clearCanceled",
                  () => api.clearDownloads(["canceled"]),
                  (n) => `已清除 ${Number(n) || 0} 条已取消记录`,
                )
              }
            >
              {batchBusy === "clearCanceled" ? (
                <Loader2 className="animate-spin" />
              ) : (
                <Trash2 />
              )}
              清除已取消
            </Button>
          </div>
        </div>

        <div
          id="downloads-tabpanel"
          role="tabpanel"
          aria-labelledby={`downloads-tab-${tab}`}
        >
          {loadingList && !items.length ? (
            <div className="empty-state">
              <Loader2 size={24} className="animate-spin text-muted-foreground" />
              <p>正在读取下载队列…</p>
            </div>
          ) : !items.length ? (
            <Empty
              icon={<ArrowDownToLine size={28} />}
              title={
                !hasFilters
                  ? "下载队列还是空的"
                  : "没有符合条件的下载任务"
              }
              description={
                !hasFilters
                  ? "在“全部文件”中勾选文件或文件夹即可加入下载队列。"
                  : "尝试切换状态标签、清空搜索词或重置来源筛选。"
              }
              action={
                !hasFilters ? (
                  <Button variant="outline" onClick={onBrowse}>
                    去文件库选择
                  </Button>
                ) : (
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => {
                      setTab("all");
                      setSearchInput("");
                      setDebouncedQuery("");
                      setSourceFilter("");
                    }}
                  >
                    查看全部
                  </Button>
                )
              }
            />
          ) : (
            <>
              <div className="download-list">
                {items.map((d) => {
                  const Icon = getFileIcon(undefined, d.name, false);
                  const iconClass = getFileIconClass(undefined, d.name, false);
                  const isDownloading = d.status === "downloading";
                  const isVerifying = d.status === "verifying";
                  const isRetryWait = d.status === "retry_wait";
                  const isQueued = d.status === "queued";
                  const isPaused = d.status === "paused";
                  const isCompleted = d.status === "completed";
                  const isFailed = d.status === "failed";
                  const working = isDownloading || isVerifying;
                  const canPin = isQueued || isPaused || isRetryWait;
                  const canRemove = !working;
                  const itemBusy = busyIds.includes(d.id);

                  const rawPercent = d.size
                    ? Math.min(100, (d.done / d.size) * 100)
                    : isCompleted
                      ? 100
                      : 0;
                  const verifyPercent =
                    isVerifying && d.verifyTotal > 0
                      ? Math.min(100, (d.verifyDone / d.verifyTotal) * 100)
                      : isVerifying
                        ? 100
                        : rawPercent;
                  const displayPercent = isVerifying
                    ? verifyPercent
                    : rawPercent;

                  const etaText =
                    isDownloading && d.speed > 0 && d.size > d.done
                      ? formatEta(d.size - d.done, d.speed)
                      : "";

                  const trackModifier = isFailed
                    ? "progress-error"
                    : isPaused
                      ? "progress-paused"
                      : isRetryWait
                        ? "progress-retry-wait"
                        : isVerifying
                          ? "progress-verifying"
                          : isCompleted
                            ? "progress-completed"
                            : "";

                  const fillModifier = isFailed
                    ? "error"
                    : isPaused
                      ? "paused"
                      : isRetryWait
                        ? "retry-wait"
                        : isVerifying
                          ? "verifying"
                          : isCompleted
                            ? "completed"
                            : "";

                  const localPath = fullLocalPath(d);

                  return (
                    <article
                      className="download-item"
                      key={d.id}
                      onContextMenu={(e) => contextMenu.openMenu(e, d)}
                    >
                      <span
                        className={cn(
                          "file-icon",
                          effectiveDensity === "comfortable" &&
                            "file-icon-large",
                          iconClass,
                        )}
                      >
                        <Icon
                          size={effectiveDensity === "compact" ? 18 : 22}
                          strokeWidth={1.65}
                        />
                      </span>

                      <div className="download-item-main">
                        <div className="download-item-title">
                          <h3 title={d.name}>{d.name}</h3>
                          <div className="flex shrink-0 items-center gap-1.5">
                            {d.priority > 0 && ACTIVE_STATUSES.has(d.status) && (
                              <Badge tone="blue">
                                <ArrowUpToLine size={11} />
                                优先
                              </Badge>
                            )}
                            <Badge
                              tone={
                                isCompleted
                                  ? "green"
                                  : isFailed
                                    ? "red"
                                    : isRetryWait
                                      ? "amber"
                                      : working
                                        ? "blue"
                                        : "muted"
                              }
                            >
                              {isDownloading && (
                                <Loader2 size={11} className="animate-spin" />
                              )}
                              {isVerifying && <ShieldCheck size={11} />}
                              {isRetryWait && <Clock size={11} />}
                              {isCompleted && <Check size={11} />}
                              {STATUS_LABELS[d.status] || d.status}
                            </Badge>
                          </div>
                        </div>

                        <p
                          className="download-path"
                          title={`${d.sourceName} / ${d.path} → ${localPath}`}
                        >
                          {onJumpSource && d.sourceId ? (
                            <button
                              type="button"
                              className="hover:text-foreground hover:underline"
                              onClick={() => onJumpSource(d.sourceId)}
                            >
                              {d.sourceName}
                            </button>
                          ) : (
                            <span>{d.sourceName}</span>
                          )}
                          <Chevron />
                          <span className="truncate">{d.path}</span>
                        </p>

                        {effectiveDensity === "comfortable" && (
                          <p
                            className="download-local-path"
                            title={localPath}
                          >
                            保存到：{localPath}
                          </p>
                        )}

                        <div
                          className={cn("progress-track", trackModifier)}
                          role="progressbar"
                          aria-label={`${d.name} ${isVerifying ? "校验进度" : "下载进度"}`}
                          aria-valuenow={Math.round(displayPercent)}
                          aria-valuemin={0}
                          aria-valuemax={100}
                        >
                          <div
                            className={cn("download-progress-fill", fillModifier)}
                            style={{ width: `${displayPercent}%` }}
                          />
                        </div>

                        <div className="download-meta">
                          <span>
                            {isVerifying ? (
                              d.verifyTotal > 0 ? (
                                <>
                                  校验完整性 {verifyPercent.toFixed(1)}% ·{" "}
                                  {bytes(d.verifyDone)} / {bytes(d.verifyTotal)}
                                </>
                              ) : (
                                <>
                                  {bytes(d.done)} / {bytes(d.size)} · 正在校验完整性…
                                </>
                              )
                            ) : (
                              <>
                                {bytes(d.done)} / {bytes(d.size)}
                                {isDownloading && ` · ${bytes(d.speed)}/s`}
                                {etaText && ` · ${etaText}`}
                              </>
                            )}
                          </span>
                          <span
                            title={
                              isCompleted && d.updated
                                ? fullDate(d.updated)
                                : undefined
                            }
                          >
                            {isCompleted
                              ? date(d.updated)
                              : `${displayPercent.toFixed(1)}%`}
                          </span>
                        </div>

                        {isCompleted && d.verification && (
                          <p className="verification-note">
                            校验：{d.verification}
                          </p>
                        )}

                        {d.error && (
                          <div className="download-error">
                            <CircleAlert size={13} className="shrink-0" />
                            <div className="download-error-body">
                              {errorKindLabel(d.errorKind) && (
                                <span className="error-kind-tag">
                                  {errorKindLabel(d.errorKind)}
                                </span>
                              )}
                              <span className="download-error-text">
                                {d.error}
                              </span>
                            </div>
                            <button
                              type="button"
                              className="error-copy-btn"
                              title="复制错误详情"
                              aria-label={`复制 ${d.name} 错误详情`}
                              onClick={() => void copyDownloadError(d)}
                            >
                              <Copy size={12} />
                              <span>复制错误</span>
                            </button>
                          </div>
                        )}

                        {isFailed &&
                          (d.errorKind === "auth" ||
                            d.errorKind === "changed" ||
                            d.errorKind === "integrity") && (
                            <div className="mt-2 flex flex-wrap items-center gap-2">
                              {d.errorKind === "auth" && (
                                <Button
                                  size="sm"
                                  variant="outline"
                                  disabled={itemBusy}
                                  onClick={() => handleAuthRecovery(d)}
                                >
                                  <KeyRound />
                                  填写密码
                                </Button>
                              )}
                              {d.errorKind === "changed" && (
                                <Button
                                  size="sm"
                                  variant="outline"
                                  disabled={itemBusy}
                                  onClick={() => void refreshSourceForItem(d)}
                                >
                                  <RefreshCw />
                                  刷新源并重下
                                </Button>
                              )}
                              {d.errorKind === "integrity" && (
                                <Button
                                  size="sm"
                                  variant="outline"
                                  disabled={itemBusy}
                                  onClick={() =>
                                    void runAction(
                                      d.id,
                                      "resume",
                                      "已清理损坏的临时文件并重新加入队列",
                                    )
                                  }
                                >
                                  <RotateCw />
                                  清理临时文件并重下
                                </Button>
                              )}
                            </div>
                          )}

                        {isRetryWait && (
                          <div className="mt-1.5 flex flex-wrap items-center gap-2">
                            <p className="retry-note !mt-0" aria-live="polite">
                              {d.retryCount
                                ? `等待第 ${d.retryCount} / ${snapshot.settings.retryLimit} 次自动重试`
                                : "等待服务端允许下载"}
                              ，{formatRetryWait(d, nowSec)}
                              （下次尝试：
                              {fullDate(
                                Math.max(d.nextRetryAt, d.retryNotBefore),
                              )}
                              ）
                            </p>
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={itemBusy}
                              onClick={() =>
                                void runAction(
                                  d.id,
                                  "retry_now",
                                  "已跳过等待，立即重试",
                                )
                              }
                            >
                              <Zap />
                              立即重试
                            </Button>
                          </div>
                        )}

                        {isFailed &&
                          d.retryCount >= snapshot.settings.retryLimit &&
                          [
                            "network",
                            "timeout",
                            "server",
                            "throttled",
                            "quota",
                          ].includes(d.errorKind) && (
                            <p className="retry-note">
                              已达到自动重试次数上限，可手动重试。
                            </p>
                          )}
                      </div>

                      <div className="download-actions">
                        {canPin && (
                          <Button
                            variant="ghost"
                            size="icon"
                            title="置顶优先"
                            aria-label={`置顶优先 ${d.name}`}
                            disabled={itemBusy}
                            onClick={() => void pinPriority(d)}
                          >
                            <ArrowUpToLine />
                          </Button>
                        )}

                        {isRetryWait && (
                          <Button
                            variant="outline"
                            size="icon"
                            title="立即重试"
                            aria-label={`立即重试 ${d.name}`}
                            disabled={itemBusy}
                            onClick={() =>
                              void runAction(
                                d.id,
                                "retry_now",
                                "已跳过等待，立即重试",
                              )
                            }
                          >
                            <Zap />
                          </Button>
                        )}

                        {working || isQueued || isRetryWait ? (
                          <>
                            <Button
                              variant="outline"
                              size="icon"
                              aria-label={`暂停 ${d.name}`}
                              title="暂停下载"
                              disabled={itemBusy}
                              onClick={() => void runAction(d.id, "pause")}
                            >
                              <Pause />
                            </Button>
                            <Button
                              variant="ghost"
                              size="icon"
                              aria-label={`取消 ${d.name}`}
                              title="取消任务，保留进度"
                              disabled={itemBusy}
                              onClick={() =>
                                void runAction(d.id, "cancel", "已取消任务")
                              }
                            >
                              <X />
                            </Button>
                          </>
                        ) : isCompleted ? (
                          <>
                            <Button
                              variant="outline"
                              size="icon"
                              title="定位文件"
                              aria-label={`定位文件 ${d.name}`}
                              onClick={() => void revealFile(d.id)}
                            >
                              <FolderSearch />
                            </Button>
                            <Button
                              variant="outline"
                              size="icon"
                              title="打开文件"
                              aria-label={`打开文件 ${d.name}`}
                              onClick={() => void openDownloadedFile(d.id)}
                            >
                              <ExternalLink />
                            </Button>
                          </>
                        ) : (
                          <Button
                            variant="outline"
                            size="icon"
                            aria-label={`${isFailed ? "重试" : "继续"} ${d.name}`}
                            title={isFailed ? "重试下载" : "继续下载"}
                            disabled={itemBusy}
                            onClick={() => void runAction(d.id, "resume")}
                          >
                            {isFailed ? <RotateCw /> : <Play />}
                          </Button>
                        )}

                        {canRemove && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="delete-action"
                            title="移除任务"
                            aria-label={`移除 ${d.name} 任务`}
                            disabled={itemBusy}
                            onClick={() => {
                              setRemoveError("");
                              setRemoving(d);
                            }}
                          >
                            <Trash2 />
                          </Button>
                        )}
                      </div>
                    </article>
                  );
                })}
              </div>

              {(pageTotal > items.length || pageTotal > PAGE_SIZE) && (
                <div className="table-footer">
                  <span>
                    已显示 {items.length} / {pageTotal} 个任务
                  </span>
                  {remainingCount > 0 && (
                    <Button
                      size="sm"
                      variant="outline"
                      className="!w-auto px-3"
                      disabled={loadingMore}
                      onClick={() => void handleLoadMore()}
                    >
                      {loadingMore && <Loader2 className="animate-spin" />}
                      加载更多（剩余 {remainingCount} 项）
                    </Button>
                  )}
                </div>
              )}
            </>
          )}
        </div>
      </section>

      <ContextMenu
        open={contextMenu.open}
        position={contextMenu.position}
        items={contextMenuItems}
        onClose={contextMenu.closeMenu}
        ariaLabel="下载任务操作菜单"
      />

      <Dialog
        open={!!removing}
        onOpenChange={(open) => {
          if (!open) {
            setRemoving(null);
            setRemoveError("");
          }
        }}
        title="移除下载任务"
        description={
          removing?.status === "completed"
            ? "移除这条下载记录，已下载的本地文件会保留。"
            : "移除任务并删除尚未完成的临时文件。下次下载将从头开始。"
        }
        footer={
          <div className="dialog-footer justify-end">
            <Button
              variant="outline"
              onClick={() => {
                setRemoving(null);
                setRemoveError("");
              }}
            >
              取消
            </Button>
            {removeError && removing && (
              <Button
                variant="destructive"
                disabled={busyIds.includes(removing.id)}
                onClick={() => void runAction(removing.id, "force_remove")}
              >
                <Trash2 />
                强制清除记录
              </Button>
            )}
            <Button
              variant="destructive"
              disabled={!!removing && busyIds.includes(removing.id)}
              onClick={() => removing && void runAction(removing.id, "remove")}
            >
              <Trash2 />
              移除任务
            </Button>
          </div>
        }
      >
        {removing && (
          <p className="text-[13px] text-foreground break-all">
            目标文件：<strong>{removing.name}</strong>
          </p>
        )}
        {removeError && (
          <div className="error-panel mt-3 mb-0">
            <CircleAlert size={16} className="shrink-0" />
            <div>
              <span>无法删除磁盘上的临时文件：{removeError}</span>
              <span className="text-[12px]">
                如果目标磁盘已断开或文件无权限删除，可点击“强制清除记录”仅从队列移除。
              </span>
            </div>
          </div>
        )}
      </Dialog>

      <Dialog
        open={speedDialogOpen}
        onOpenChange={(open) => {
          if (!savingSpeed) setSpeedDialogOpen(open);
        }}
        title="快捷调整下载限速"
        description="全局总限速立即对所有进行中的下载生效，0 表示不限速。"
        footer={
          <div className="dialog-footer">
            {onOpenSettings ? (
              <Button
                type="button"
                variant="ghost"
                disabled={savingSpeed}
                onClick={() => {
                  setSpeedDialogOpen(false);
                  onOpenSettings();
                }}
              >
                <Settings2 />
                前往偏好设置
              </Button>
            ) : (
              <span />
            )}
            <div>
              <Button
                type="button"
                variant="outline"
                disabled={savingSpeed}
                onClick={() => setSpeedDialogOpen(false)}
              >
                取消
              </Button>
              <Button
                type="button"
                disabled={savingSpeed || !speedDraftValid}
                onClick={() => void saveSpeedLimit(parsedSpeedDraft)}
              >
                {savingSpeed && <Loader2 className="animate-spin" />}
                应用限速
              </Button>
            </div>
          </div>
        }
      >
        <div className="flex flex-wrap gap-2 mb-4">
          {SPEED_LIMIT_PRESETS.map((preset) => {
            const active =
              speedDraftValid && parsedSpeedDraft === preset.kibps;
            return (
              <button
                key={preset.kibps}
                type="button"
                className={cn("tag-chip", active && "active")}
                aria-pressed={active}
                onClick={() => setSpeedDraft(String(preset.kibps))}
              >
                {preset.label}
              </button>
            );
          })}
        </div>
        <label className="field-label" htmlFor="quick-speed-limit">
          自定义总下载限速
          <span>
            {speedDraftValid
              ? parsedSpeedDraft === 0
                ? "不限速"
                : `≈ ${(parsedSpeedDraft / 1024).toFixed(2)} MB/s`
              : "请输入非负整数"}
          </span>
        </label>
        <div className="number-setting">
          <input
            id="quick-speed-limit"
            className="input !w-36"
            inputMode="numeric"
            value={speedDraft}
            onChange={(e) => setSpeedDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && speedDraftValid && !savingSpeed) {
                e.preventDefault();
                void saveSpeedLimit(parsedSpeedDraft);
              }
            }}
          />
          <span>KiB/s</span>
        </div>
      </Dialog>
    </>
  );
}

function Chevron() {
  return <span className="download-path-divider">/</span>;
}
