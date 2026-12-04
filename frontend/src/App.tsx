import {
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
} from "react";
import {
  Activity,
  ArrowDownToLine,
  ArrowUpRight,
  CircleAlert,
  CircleHelp,
  DatabaseBackup,
  Folders,
  Keyboard,
  LayoutGrid,
  Link2,
  Loader2,
  Plus,
  Radio,
  Save,
  Search,
  Settings2,
  SlidersHorizontal,
  Sparkles,
  Upload,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { useGlobalContextMenuGuard } from "@/components/ui/context-menu";
import { applyDensity, type Density } from "@/components/ui/density-toggle";
import {
  ErrorPanel,
  PROVIDER_ORDER,
  ProviderBadge,
} from "@/components/common";
import { DirectoryTree } from "@/components/directory-tree";
import { FilesView } from "@/components/files-view";
import { CloseDialog } from "@/components/close-dialog";
import type { WatchTarget } from "@/components/watch-dialog";
import {
  api,
  type DownloadProgressItem,
  type DownloadProgressPayload,
  type ProviderInfo,
  type Snapshot,
  type Source,
  type Theme,
} from "@/lib/api";
import { bytes, errorText } from "@/lib/utils";

const SourcesView = lazy(() =>
  import("@/components/sources-view").then((m) => ({ default: m.SourcesView })),
);
const DownloadsView = lazy(() =>
  import("@/components/downloads-view").then((m) => ({
    default: m.DownloadsView,
  })),
);
const WatchesView = lazy(() =>
  import("@/components/watches-view").then((m) => ({ default: m.WatchesView })),
);
const ActivityView = lazy(() =>
  import("@/components/activity-view").then((m) => ({
    default: m.ActivityView,
  })),
);
const SettingsView = lazy(() =>
  import("@/components/settings-view").then((m) => ({
    default: m.SettingsView,
  })),
);
const ImportDialog = lazy(() =>
  import("@/components/import-dialog").then((m) => ({
    default: m.ImportDialog,
  })),
);
const DuplicatesDialog = lazy(() =>
  import("@/components/duplicates-dialog").then((m) => ({
    default: m.DuplicatesDialog,
  })),
);
const WatchDialog = lazy(() =>
  import("@/components/watch-dialog").then((m) => ({ default: m.WatchDialog })),
);
const SourcePasswordDialog = lazy(() =>
  import("@/components/source-password-dialog").then((m) => ({
    default: m.SourcePasswordDialog,
  })),
);

type View =
  | "files"
  | "sources"
  | "downloads"
  | "watches"
  | "activity"
  | "settings";

const MIN_SIDEBAR_WIDTH = 190;
const MAX_SIDEBAR_WIDTH = 340;
const DEFAULT_SIDEBAR_WIDTH = 232;
const VISIBLE_FALLBACK_MS = 30_000;
const CHANGE_DEBOUNCE_MS = 200;

const ACTIVE_DOWNLOAD_STATUSES = new Set([
  "queued",
  "downloading",
  "verifying",
  "paused",
  "retry_wait",
]);

const NAV_ITEMS = [
  { id: "files", label: "全部文件", icon: LayoutGrid },
  { id: "sources", label: "分享来源", icon: Link2 },
  { id: "downloads", label: "下载队列", icon: ArrowDownToLine },
  { id: "watches", label: "目录监控", icon: Radio },
  { id: "activity", label: "活动记录", icon: Activity },
] as const;

function clampSidebarWidth(value: number): number {
  if (!Number.isFinite(value) || value <= 0) return DEFAULT_SIDEBAR_WIDTH;
  return Math.min(
    MAX_SIDEBAR_WIDTH,
    Math.max(MIN_SIDEBAR_WIDTH, Math.round(value)),
  );
}

export default function App() {
  useGlobalContextMenuGuard(true);

  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [providers, setProviders] = useState<ProviderInfo[]>([]);
  const [error, setError] = useState("");
  const [view, setView] = useState<View>("files");
  const [sourceId, setSourceId] = useState("");
  const [folderId, setFolderId] = useState("");
  const [fileReset, setFileReset] = useState(0);

  // Watch view filter context
  const [watchFilterSourceId, setWatchFilterSourceId] = useState("");
  const [watchFilterNodeId, setWatchFilterNodeId] = useState("");
  const [quickWatchTarget, setQuickWatchTarget] = useState<WatchTarget | null>(
    null,
  );

  // Appearance & resizable sidebar
  const [sidebarWidth, setSidebarWidth] = useState<number>(
    DEFAULT_SIDEBAR_WIDTH,
  );
  const [resizingSidebar, setResizingSidebar] = useState(false);
  const sidebarWidthRef = useRef(DEFAULT_SIDEBAR_WIDTH);
  const resizeDragRef = useRef<{
    pointerId: number;
    startX: number;
    startWidth: number;
  } | null>(null);

  const [density, setDensity] = useState<Density>(() => {
    applyDensity("compact");
    return "compact";
  });
  const [theme, setTheme] = useState<Theme>("system");
  const densityPendingRef = useRef(0);
  const themePendingRef = useRef(0);
  const lastServerDensityRef = useRef<Density | null>(null);
  const lastServerThemeRef = useRef<Theme | null>(null);

  // Live download speed (patched from downloads:progress without full snapshot refresh)
  const [liveSpeed, setLiveSpeed] = useState<number | null>(null);

  // Settings unsaved-changes guard
  const [settingsDirty, setSettingsDirty] = useState(false);
  const settingsSaveRef = useRef<(() => Promise<boolean>) | null>(null);
  const [pendingNav, setPendingNav] = useState<(() => void) | null>(null);
  const [savingBeforeLeave, setSavingBeforeLeave] = useState(false);

  // Global dialogs & window drag-and-drop
  const [importOpen, setImportOpen] = useState(false);
  const [importInitialText, setImportInitialText] = useState("");
  const [windowDragActive, setWindowDragActive] = useState(false);
  const windowDragDepthRef = useRef(0);
  const [duplicatesOpen, setDuplicatesOpen] = useState(false);
  const [passwordSource, setPasswordSource] = useState<Source | null>(null);
  const [closeDialogOpen, setCloseDialogOpen] = useState(false);
  const [helpOpen, setHelpOpen] = useState(false);
  const [legalOpen, setLegalOpen] = useState(false);
  const [licenses, setLicenses] = useState("");

  // Event-driven refresh coordination
  const updatingRef = useRef(false);
  const pendingRefreshRef = useRef(false);
  const debounceTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const syncAppearanceFromSnapshot = useCallback((next: Snapshot) => {
    const serverDensity = next.settings.density || "compact";
    if (
      lastServerDensityRef.current !== serverDensity &&
      densityPendingRef.current === 0
    ) {
      lastServerDensityRef.current = serverDensity;
      setDensity(serverDensity);
      applyDensity(serverDensity);
    }

    const serverTheme = next.settings.theme || "system";
    if (
      lastServerThemeRef.current !== serverTheme &&
      themePendingRef.current === 0
    ) {
      lastServerThemeRef.current = serverTheme;
      setTheme(serverTheme);
    }
  }, []);

  const refresh = useCallback(async () => {
    if (updatingRef.current) {
      pendingRefreshRef.current = true;
      return;
    }
    updatingRef.current = true;
    try {
      const next = await api.getSnapshot();
      setSnapshot(next);
      setError("");
      syncAppearanceFromSnapshot(next);
      if (next.desktop.closeRequested) {
        setCloseDialogOpen(true);
      }
      if (!next.downloads.some((d) => d.status === "downloading")) {
        setLiveSpeed(0);
      }
    } catch (e) {
      setError(errorText(e));
    } finally {
      updatingRef.current = false;
      if (pendingRefreshRef.current) {
        pendingRefreshRef.current = false;
        void refresh();
      }
    }
  }, [syncAppearanceFromSnapshot]);

  const scheduleRefresh = useCallback(() => {
    if (debounceTimerRef.current) {
      clearTimeout(debounceTimerRef.current);
    }
    debounceTimerRef.current = setTimeout(() => {
      debounceTimerRef.current = null;
      void refresh();
    }, CHANGE_DEBOUNCE_MS);
  }, [refresh]);

  // Initial hydration: snapshot + window state + providers in parallel
  useEffect(() => {
    let active = true;
    const hydrate = async () => {
      const [snapRes, wsRes, provRes] = await Promise.allSettled([
        api.getSnapshot(),
        api.getWindowState(),
        api.listProviders(),
      ]);
      if (!active) return;

      if (wsRes.status === "fulfilled" && wsRes.value) {
        const ws = wsRes.value;
        const clamped = clampSidebarWidth(ws.sidebarWidth);
        sidebarWidthRef.current = clamped;
        setSidebarWidth(clamped);
        if (snapRes.status !== "fulfilled") {
          if (ws.theme) setTheme(ws.theme);
          if (ws.density) {
            setDensity(ws.density);
            applyDensity(ws.density);
          }
        }
      }

      if (provRes.status === "fulfilled" && provRes.value?.length) {
        setProviders(provRes.value);
      }

      if (snapRes.status === "fulfilled") {
        const snap = snapRes.value;
        setSnapshot(snap);
        setError("");
        const resolvedDensity =
          snap.settings.density ||
          (wsRes.status === "fulfilled" ? wsRes.value?.density : undefined) ||
          "compact";
        lastServerDensityRef.current = resolvedDensity;
        setDensity(resolvedDensity);
        applyDensity(resolvedDensity);

        const resolvedTheme =
          snap.settings.theme ||
          (wsRes.status === "fulfilled" ? wsRes.value?.theme : undefined) ||
          "system";
        lastServerThemeRef.current = resolvedTheme;
        setTheme(resolvedTheme);

        if (snap.desktop.closeRequested) {
          setCloseDialogOpen(true);
        }
      } else {
        setError(errorText(snapRes.reason));
      }
    };
    void hydrate();
    return () => {
      active = false;
    };
  }, []);

  // Event-driven backend sync (Wails runtime.EventsOn or --serve SSE)
  useEffect(() => {
    const unsubProgress = api.subscribe(
      "downloads:progress",
      (payload: DownloadProgressPayload) => {
        if (!payload) return;
        setLiveSpeed(payload.totalSpeed ?? 0);
        setSnapshot((prev) => {
          if (!prev) return prev;
          const byId = new Map<string, DownloadProgressItem>();
          for (const item of payload.items || []) {
            byId.set(item.id, item);
          }
          let changed = false;
          const nextDownloads = prev.downloads.map((d) => {
            const live = byId.get(d.id);
            if (live) {
              const nextSize = live.size > 0 ? live.size : d.size;
              const nextStatus = live.status || d.status;
              if (
                d.done === live.done &&
                d.size === nextSize &&
                d.speed === live.speed &&
                d.status === nextStatus &&
                d.verifyDone === live.verifyDone &&
                d.verifyTotal === live.verifyTotal
              ) {
                return d;
              }
              changed = true;
              return {
                ...d,
                done: live.done,
                size: nextSize,
                speed: live.speed,
                status: nextStatus,
                verifyDone: live.verifyDone,
                verifyTotal: live.verifyTotal,
              };
            }
            if (d.speed !== 0) {
              changed = true;
              return { ...d, speed: 0 };
            }
            return d;
          });
          if (!changed) return prev;
          return { ...prev, downloads: nextDownloads };
        });
      },
    );

    const unsubDownloads = api.subscribe("downloads:changed", scheduleRefresh);
    const unsubSources = api.subscribe("sources:changed", scheduleRefresh);
    const unsubWatches = api.subscribe("watches:changed", scheduleRefresh);
    const unsubActivities = api.subscribe(
      "activities:changed",
      scheduleRefresh,
    );
    const unsubClose = api.subscribe("window:close-request", () => {
      setCloseDialogOpen(true);
      void refresh();
    });

    return () => {
      unsubProgress();
      unsubDownloads();
      unsubSources();
      unsubWatches();
      unsubActivities();
      unsubClose();
      if (debounceTimerRef.current) {
        clearTimeout(debounceTimerRef.current);
        debounceTimerRef.current = null;
      }
    };
  }, [refresh, scheduleRefresh]);

  // Refresh once when window becomes visible + gentle 30s fallback ONLY while visible (zero polling in tray)
  useEffect(() => {
    let fallbackTimer: ReturnType<typeof setInterval> | null = null;

    const startFallback = () => {
      if (fallbackTimer) return;
      fallbackTimer = setInterval(() => {
        if (document.visibilityState === "visible") {
          void refresh();
        }
      }, VISIBLE_FALLBACK_MS);
    };

    const stopFallback = () => {
      if (fallbackTimer) {
        clearInterval(fallbackTimer);
        fallbackTimer = null;
      }
    };

    if (document.visibilityState === "visible") {
      startFallback();
    }

    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") {
        void refresh();
        startFallback();
      } else {
        stopFallback();
      }
    };

    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      document.removeEventListener("visibilitychange", onVisibilityChange);
      stopFallback();
    };
  }, [refresh]);

  // Keep DOM density attribute synchronized
  useEffect(() => {
    applyDensity(density);
  }, [density]);

  // Keep DOM .dark class and native Wails window titlebar theme synchronized
  useEffect(() => {
    const media = window.matchMedia("(prefers-color-scheme: dark)");
    const update = () => {
      const dark = theme === "dark" || (theme === "system" && media.matches);
      document.documentElement.classList.toggle("dark", dark);
      if (window.go) {
        void api.setWindowTheme(dark ? "dark" : "light").catch((e) => {
          toast.error(errorText(e));
        });
      }
    };
    update();
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, [theme]);

  // Instant density handler (optimistic + persisted)
  const handleDensityChange = useCallback(
    (next: Density) => {
      const prev = density;
      if (next === prev) return;
      densityPendingRef.current += 1;
      lastServerDensityRef.current = next;
      setDensity(next);
      applyDensity(next);
      setSnapshot((curr) =>
        curr
          ? { ...curr, settings: { ...curr.settings, density: next } }
          : curr,
      );
      void api
        .setDensity(next)
        .catch((e) => {
          lastServerDensityRef.current = prev;
          setDensity(prev);
          applyDensity(prev);
          setSnapshot((curr) =>
            curr
              ? { ...curr, settings: { ...curr.settings, density: prev } }
              : curr,
          );
          toast.error(errorText(e));
        })
        .finally(() => {
          densityPendingRef.current = Math.max(
            0,
            densityPendingRef.current - 1,
          );
        });
    },
    [density],
  );

  // Instant theme handler (optimistic + persisted)
  const handleThemeChange = useCallback(
    (next: Theme) => {
      const prev = theme;
      if (next === prev) return;
      themePendingRef.current += 1;
      lastServerThemeRef.current = next;
      setTheme(next);
      setSnapshot((curr) =>
        curr ? { ...curr, settings: { ...curr.settings, theme: next } } : curr,
      );
      void api
        .setTheme(next)
        .catch((e) => {
          lastServerThemeRef.current = prev;
          setTheme(prev);
          setSnapshot((curr) =>
            curr
              ? { ...curr, settings: { ...curr.settings, theme: prev } }
              : curr,
          );
          toast.error(errorText(e));
        })
        .finally(() => {
          themePendingRef.current = Math.max(0, themePendingRef.current - 1);
        });
    },
    [theme],
  );

  // Settings dirty-state navigation guard
  const guardNavigation = useCallback(
    (action: () => void) => {
      if (view === "settings" && settingsDirty) {
        setPendingNav(() => action);
        return;
      }
      action();
    },
    [view, settingsDirty],
  );

  const navigateView = useCallback(
    (
      next: View,
      options?: { resetFilesToRoot?: boolean; clearWatchFilter?: boolean },
    ) => {
      guardNavigation(() => {
        if (next === "files") {
          if (view === "files" && options?.resetFilesToRoot && sourceId) {
            setSourceId("");
            setFolderId("");
          }
          setView("files");
          return;
        }
        if (next === "watches" && options?.clearWatchFilter) {
          setWatchFilterSourceId("");
          setWatchFilterNodeId("");
        }
        setView(next);
      });
    },
    [guardNavigation, view, sourceId],
  );

  const selectLocation = useCallback(
    (id: string, nodeId = "") => {
      guardNavigation(() => {
        setSourceId(id);
        setFolderId(nodeId);
        setView("files");
      });
    },
    [guardNavigation],
  );

  const browseSource = useCallback(
    (id: string, nodeId = "") => {
      guardNavigation(() => {
        setSourceId(id);
        setFolderId(nodeId);
        setView("files");
        setFileReset((n) => n + 1);
      });
    },
    [guardNavigation],
  );

  const navigateToWatches = useCallback(
    (targetSourceId = "", targetNodeId = "") => {
      guardNavigation(() => {
        setWatchFilterSourceId(targetSourceId);
        setWatchFilterNodeId(targetNodeId);
        setView("watches");
      });
    },
    [guardNavigation],
  );

  const focusFileSearch = useCallback(() => {
    guardNavigation(() => {
      setView("files");
      setTimeout(() => {
        const input = document.querySelector<HTMLInputElement>("#file-search");
        input?.focus();
        input?.select();
      }, 40);
    });
  }, [guardNavigation]);

  const showImport = useCallback((initial = "") => {
    setImportInitialText(initial);
    setImportOpen(true);
  }, []);

  // Global keyboard shortcuts: Ctrl+K, Ctrl+N, Ctrl+1..5, Ctrl+,, F5
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "F5" && !e.ctrlKey && !e.metaKey && !e.altKey && !e.shiftKey) {
        e.preventDefault();
        void refresh();
        return;
      }

      if (!(e.ctrlKey || e.metaKey) || e.altKey) return;

      const hasModal = Boolean(document.querySelector('[role="dialog"]'));
      if (hasModal) return;

      const key = e.key.toLowerCase();
      if (key === "k" && !e.shiftKey) {
        e.preventDefault();
        focusFileSearch();
        return;
      }
      if (key === "n" && !e.shiftKey) {
        e.preventDefault();
        showImport();
        return;
      }
      if (e.key === "," && !e.shiftKey) {
        e.preventDefault();
        navigateView("settings");
        return;
      }
      if (!e.shiftKey) {
        if (e.key === "1") {
          e.preventDefault();
          navigateView("files");
        } else if (e.key === "2") {
          e.preventDefault();
          navigateView("sources");
        } else if (e.key === "3") {
          e.preventDefault();
          navigateView("downloads");
        } else if (e.key === "4") {
          e.preventDefault();
          navigateView("watches", { clearWatchFilter: true });
        } else if (e.key === "5") {
          e.preventDefault();
          navigateView("activity");
        }
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [refresh, focusFileSearch, showImport, navigateView]);

  // Global window drag-and-drop for .txt files or dragged share URLs
  useEffect(() => {
    const isSupportedDrag = (e: DragEvent) => {
      const types = e.dataTransfer?.types;
      if (!types) return false;
      return (
        types.includes("Files") ||
        types.includes("text/uri-list") ||
        types.includes("text/plain")
      );
    };

    const resetDrag = () => {
      windowDragDepthRef.current = 0;
      setWindowDragActive(false);
    };

    const hasModalOpen = () =>
      importOpen || Boolean(document.querySelector('[role="dialog"]'));

    const onDragEnter = (e: DragEvent) => {
      if (hasModalOpen() || !isSupportedDrag(e)) return;
      e.preventDefault();
      windowDragDepthRef.current += 1;
      setWindowDragActive(true);
    };

    const onDragOver = (e: DragEvent) => {
      if (hasModalOpen() || !isSupportedDrag(e)) return;
      e.preventDefault();
      if (e.dataTransfer) e.dataTransfer.dropEffect = "copy";
      setWindowDragActive(true);
    };

    const onDragLeave = (e: DragEvent) => {
      if (windowDragDepthRef.current <= 0) return;
      e.preventDefault();
      windowDragDepthRef.current = Math.max(0, windowDragDepthRef.current - 1);
      if (windowDragDepthRef.current === 0) {
        setWindowDragActive(false);
      }
    };

    const onDrop = (e: DragEvent) => {
      const wasActive = windowDragDepthRef.current > 0;
      resetDrag();
      if (hasModalOpen() || (!wasActive && !isSupportedDrag(e))) return;
      e.preventDefault();

      const files = Array.from(e.dataTransfer?.files || []);
      if (files.length > 0) {
        void (async () => {
          const chunks: string[] = [];
          for (const file of files) {
            const isTextFile =
              file.name.toLowerCase().endsWith(".txt") ||
              file.type.startsWith("text/");
            if (!isTextFile) {
              toast.error(
                `不支持的文件 “${file.name}”，请拖入 .txt 文件或分享链接`,
              );
              continue;
            }
            if (file.size > 1024 * 1024) {
              toast.error(`文件 “${file.name}” 超过 1 MiB，已跳过`);
              continue;
            }
            try {
              const content = (await file.text()).trim();
              if (content) chunks.push(content);
            } catch {
              toast.error(`无法读取文件 “${file.name}”`);
            }
          }
          if (chunks.length > 0) {
            showImport(chunks.join("\n"));
          }
        })();
        return;
      }

      const uriList = (e.dataTransfer?.getData("text/uri-list") || "")
        .split(/\r?\n/)
        .map((line) => line.trim())
        .filter((line) => line && !line.startsWith("#"))
        .join("\n");
      const plain = (e.dataTransfer?.getData("text/plain") || "").trim();
      const droppedText = (uriList || plain).trim();
      if (droppedText) {
        showImport(droppedText);
      }
    };

    window.addEventListener("dragenter", onDragEnter);
    window.addEventListener("dragover", onDragOver);
    window.addEventListener("dragleave", onDragLeave);
    window.addEventListener("drop", onDrop);
    window.addEventListener("dragend", resetDrag);
    window.addEventListener("blur", resetDrag);
    return () => {
      window.removeEventListener("dragenter", onDragEnter);
      window.removeEventListener("dragover", onDragOver);
      window.removeEventListener("dragleave", onDragLeave);
      window.removeEventListener("drop", onDrop);
      window.removeEventListener("dragend", resetDrag);
      window.removeEventListener("blur", resetDrag);
    };
  }, [importOpen, showImport]);

  const handleTreeScanSource = useCallback(
    (targetSourceId: string) => {
      const targetName =
        snapshot?.sources.find((s) => s.id === targetSourceId)?.name || "来源";
      void api
        .scanSource(targetSourceId)
        .then(async () => {
          toast.success(`已开始扫描 “${targetName}”`);
          await refresh();
        })
        .catch((e) => toast.error(errorText(e)));
    },
    [snapshot?.sources, refresh],
  );

  const handleTreeWatchTarget = useCallback(
    (target: WatchTarget) => {
      const alreadyMonitored = snapshot?.watches.some(
        (w) => w.sourceId === target.sourceId && w.nodeId === target.nodeId,
      );
      if (alreadyMonitored) {
        navigateToWatches(target.sourceId, target.nodeId);
      } else {
        setQuickWatchTarget(target);
      }
    },
    [snapshot?.watches, navigateToWatches],
  );

  const handleQuickToggleSkipConfirm = useCallback(
    async (skip: boolean) => {
      if (!snapshot) return;
      const prev = snapshot.settings.skipSingleFileConfirm;
      setSnapshot((curr) =>
        curr
          ? {
              ...curr,
              settings: { ...curr.settings, skipSingleFileConfirm: skip },
            }
          : curr,
      );
      try {
        await api.saveSettings({
          ...snapshot.settings,
          skipSingleFileConfirm: skip,
        });
        await refresh();
      } catch (e) {
        setSnapshot((curr) =>
          curr
            ? {
                ...curr,
                settings: { ...curr.settings, skipSingleFileConfirm: prev },
              }
            : curr,
        );
        toast.error(errorText(e));
      }
    },
    [snapshot, refresh],
  );

  // Sidebar drag resize handlers
  const handleResizerPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.preventDefault();
    e.currentTarget.setPointerCapture(e.pointerId);
    resizeDragRef.current = {
      pointerId: e.pointerId,
      startX: e.clientX,
      startWidth: sidebarWidthRef.current,
    };
    setResizingSidebar(true);
  };

  const handleResizerPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const drag = resizeDragRef.current;
    if (!drag || drag.pointerId !== e.pointerId) return;
    const next = clampSidebarWidth(drag.startWidth + (e.clientX - drag.startX));
    if (next !== sidebarWidthRef.current) {
      sidebarWidthRef.current = next;
      setSidebarWidth(next);
    }
  };

  const finishSidebarResize = (e: ReactPointerEvent<HTMLDivElement>) => {
    const drag = resizeDragRef.current;
    if (!drag || drag.pointerId !== e.pointerId) return;
    resizeDragRef.current = null;
    if (e.currentTarget.hasPointerCapture(e.pointerId)) {
      e.currentTarget.releasePointerCapture(e.pointerId);
    }
    setResizingSidebar(false);
    void api.setSidebarWidth(sidebarWidthRef.current).catch(() => {});
  };

  const resetSidebarWidth = () => {
    sidebarWidthRef.current = DEFAULT_SIDEBAR_WIDTH;
    setSidebarWidth(DEFAULT_SIDEBAR_WIDTH);
    void api.setSidebarWidth(DEFAULT_SIDEBAR_WIDTH).catch(() => {});
  };

  const handleResizerKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    let next: number | null = null;
    if (e.key === "ArrowLeft") next = sidebarWidthRef.current - 12;
    else if (e.key === "ArrowRight") next = sidebarWidthRef.current + 12;
    else if (e.key === "Home") next = MIN_SIDEBAR_WIDTH;
    else if (e.key === "End") next = MAX_SIDEBAR_WIDTH;
    else if (e.key === "Enter" || e.key === " ") next = DEFAULT_SIDEBAR_WIDTH;
    if (next === null) return;
    e.preventDefault();
    const clamped = clampSidebarWidth(next);
    sidebarWidthRef.current = clamped;
    setSidebarWidth(clamped);
    void api.setSidebarWidth(clamped).catch(() => {});
  };

  // Unsaved Settings dialog actions
  const handleSaveAndLeave = async () => {
    if (!pendingNav || savingBeforeLeave) return;
    setSavingBeforeLeave(true);
    try {
      const ok = await settingsSaveRef.current?.();
      if (ok) {
        const nextAction = pendingNav;
        setSettingsDirty(false);
        setPendingNav(null);
        nextAction();
      }
    } finally {
      setSavingBeforeLeave(false);
    }
  };

  const handleDiscardAndLeave = () => {
    if (!pendingNav || savingBeforeLeave) return;
    const nextAction = pendingNav;
    setSettingsDirty(false);
    setPendingNav(null);
    nextAction();
  };

  // Live sidebar metrics
  const sidebarMetrics = useMemo(() => {
    const sources = snapshot?.sources || [];
    const downloads = snapshot?.downloads || [];
    const watches = snapshot?.watches || [];

    const sourcesCount = sources.length;
    const hasSourceError = sources.some(
      (s) =>
        !s.errorIgnored &&
        (s.status === "error" ||
          s.failureKind === "auth" ||
          s.failureKind === "missing"),
    );

    let activeDownloads = 0;
    let snapshotSpeed = 0;
    for (const d of downloads) {
      if (ACTIVE_DOWNLOAD_STATUSES.has(d.status)) activeDownloads++;
      if (d.status === "downloading") snapshotSpeed += d.speed || 0;
    }

    let activeWatches = 0;
    let hasWatchError = false;
    for (const w of watches) {
      if (w.enabled) {
        activeWatches++;
        if (w.error) hasWatchError = true;
      }
    }

    return {
      sourcesCount,
      hasSourceError,
      activeDownloads,
      speed: liveSpeed ?? snapshotSpeed,
      activeWatches,
      hasWatchError,
    };
  }, [snapshot?.sources, snapshot?.downloads, snapshot?.watches, liveSpeed]);

  const activeSourceInFiles = view === "files" && Boolean(sourceId);

  const shellStyle = useMemo(
    () =>
      ({
        "--sidebar-width": `${sidebarWidth}px`,
      }) as CSSProperties,
    [sidebarWidth],
  );

  return (
    <div
      className={`app-shell ${resizingSidebar ? "resizing-sidebar" : ""}`}
      style={shellStyle}
    >
      <aside className="sidebar">
        <button
          type="button"
          className="brand"
          onClick={() => navigateView("files", { resetFilesToRoot: true })}
          aria-label="sharelink-manager 首页"
        >
          <span className="brand-mark">
            <Folders size={23} strokeWidth={1.8} />
          </span>
          <span className="brand-name">sharelink-manager</span>
        </button>

        {view !== "files" && (
          <button
            type="button"
            className="sidebar-search"
            onClick={focusFileSearch}
          >
            <Search size={15} />
            <span>搜索文件</span>
            <kbd>Ctrl K</kbd>
          </button>
        )}

        <div
          className={`nav-label ${view === "files" ? "sidebar-nav-section" : ""}`}
        >
          工作空间
        </div>

        <nav className="nav-main" aria-label="主导航">
          {NAV_ITEMS.map((item) => {
            const isCurrent =
              item.id === "files"
                ? view === "files" && !activeSourceInFiles
                : view === item.id;

            return (
              <button
                key={item.id}
                type="button"
                className={`nav-item ${isCurrent ? "active" : ""}`}
                aria-current={isCurrent ? "page" : undefined}
                onClick={() =>
                  navigateView(item.id, {
                    resetFilesToRoot: item.id === "files",
                    clearWatchFilter: item.id === "watches",
                  })
                }
              >
                <item.icon size={18} strokeWidth={1.8} />
                <span>{item.label}</span>

                {item.id === "sources" &&
                  (sidebarMetrics.sourcesCount > 0 ||
                    sidebarMetrics.hasSourceError) && (
                    <span className="nav-badges">
                      {sidebarMetrics.hasSourceError && (
                        <span
                          className="nav-alert-dot"
                          title="有来源扫描异常或需要密码"
                          aria-label="存在异常来源"
                        />
                      )}
                      {sidebarMetrics.sourcesCount > 0 && (
                        <span className="nav-count">
                          {sidebarMetrics.sourcesCount}
                        </span>
                      )}
                    </span>
                  )}

                {item.id === "downloads" &&
                  (sidebarMetrics.activeDownloads > 0 ||
                    sidebarMetrics.speed > 0) && (
                    <span className="nav-badges">
                      {sidebarMetrics.speed > 0 && (
                        <span
                          className="nav-speed-pill"
                          title={`当前总速度 ${bytes(sidebarMetrics.speed)}/s`}
                        >
                          {bytes(sidebarMetrics.speed)}/s
                        </span>
                      )}
                      {sidebarMetrics.activeDownloads > 0 && (
                        <span className="nav-count">
                          {sidebarMetrics.activeDownloads}
                        </span>
                      )}
                    </span>
                  )}

                {item.id === "watches" &&
                  (sidebarMetrics.activeWatches > 0 ||
                    sidebarMetrics.hasWatchError) && (
                    <span className="nav-badges">
                      {sidebarMetrics.hasWatchError && (
                        <span
                          className="nav-alert-dot"
                          title="有目录监控检查异常"
                          aria-label="存在异常监控"
                        />
                      )}
                      {sidebarMetrics.activeWatches > 0 && (
                        <span className="nav-count">
                          {sidebarMetrics.activeWatches}
                        </span>
                      )}
                    </span>
                  )}
              </button>
            );
          })}
        </nav>

        <div className="nav-label source-label">
          <span>我的来源</span>
          <button
            type="button"
            title="添加来源 (Ctrl+N)"
            aria-label="添加来源"
            onClick={() => showImport()}
          >
            <Plus size={15} />
          </button>
        </div>

        <div className="sidebar-sources">
          {!snapshot ? (
            <div className="sidebar-sources-empty">
              <Loader2 size={14} className="animate-spin" />
              <span>正在读取来源…</span>
            </div>
          ) : snapshot.sources.length > 0 ? (
            <DirectoryTree
              sources={snapshot.sources}
              location={{
                sourceId: view === "files" ? sourceId : "",
                nodeId: folderId,
              }}
              onNavigate={selectLocation}
              onScanSource={handleTreeScanSource}
              onWatchTarget={handleTreeWatchTarget}
              refresh={refresh}
            />
          ) : (
            <p className="sidebar-sources-empty">暂无来源，点击上方 + 添加</p>
          )}
        </div>

        <div className="sidebar-bottom">
          <div className="sidebar-footer">
            <button
              type="button"
              className={view === "settings" ? "selected" : ""}
              aria-current={view === "settings" ? "page" : undefined}
              onClick={() => navigateView("settings")}
            >
              <Settings2 size={16} />
              <span>偏好设置</span>
              {settingsDirty && (
                <span
                  className="nav-dirty-dot"
                  title="有未保存的设置更改"
                  aria-label="有未保存更改"
                />
              )}
            </button>
            <button
              type="button"
              aria-label="使用帮助"
              title="使用帮助与快捷键"
              onClick={() => setHelpOpen(true)}
            >
              <CircleHelp size={17} />
            </button>
          </div>
        </div>

        <div
          className={`sidebar-resizer ${resizingSidebar ? "resizing" : ""}`}
          role="separator"
          aria-orientation="vertical"
          aria-label="调整侧边栏宽度"
          aria-valuemin={MIN_SIDEBAR_WIDTH}
          aria-valuemax={MAX_SIDEBAR_WIDTH}
          aria-valuenow={sidebarWidth}
          tabIndex={0}
          data-resizing={resizingSidebar ? "true" : undefined}
          title="拖动调整侧边栏宽度，双击恢复默认"
          onPointerDown={handleResizerPointerDown}
          onPointerMove={handleResizerPointerMove}
          onPointerUp={finishSidebarResize}
          onPointerCancel={finishSidebarResize}
          onDoubleClick={resetSidebarWidth}
          onKeyDown={handleResizerKeyDown}
        />
      </aside>

      <div className="workspace">
        <main
          className={`main-content ${view === "files" ? "file-workspace" : ""}`}
        >
          {error && (
            <ErrorPanel>
              {error}
              <Button
                size="sm"
                variant="outline"
                onClick={() => void refresh()}
              >
                重新连接
              </Button>
            </ErrorPanel>
          )}
          {snapshot?.desktop.error && (
            <ErrorPanel>{snapshot.desktop.error}</ErrorPanel>
          )}

          {!snapshot ? (
            <div className="boot-loading">
              <Loader2 className="animate-spin" size={26} />
              <span>正在打开资料库…</span>
            </div>
          ) : (
            <>
              {/* Persistent FilesView: keeps location, filters, sort, page, selection & history intact */}
              <div
                className="files-view-host"
                style={{ display: view === "files" ? undefined : "none" }}
                aria-hidden={view !== "files" || undefined}
              >
                <FilesView
                  active={view === "files"}
                  snapshot={snapshot}
                  location={{ sourceId, nodeId: folderId }}
                  onNavigate={selectLocation}
                  resetToken={fileReset}
                  onAdd={() => showImport()}
                  onOpenImport={() => showImport()}
                  refresh={refresh}
                  onDownloads={() => navigateView("downloads")}
                  density={density}
                  onDensityChange={handleDensityChange}
                  onOpenDuplicates={() => setDuplicatesOpen(true)}
                  onNavigateWatch={navigateToWatches}
                  onQuickToggleSkipConfirm={handleQuickToggleSkipConfirm}
                />
              </div>

              {view !== "files" && (
                <Suspense
                  fallback={
                    <div className="boot-loading">
                      <Loader2 className="animate-spin" size={22} />
                    </div>
                  }
                >
                  {view === "sources" && (
                    <SourcesView
                      snapshot={snapshot}
                      providers={providers}
                      onAdd={() => showImport()}
                      onOpenImport={() => showImport()}
                      onBrowse={browseSource}
                      onNavigateWatch={(id) => navigateToWatches(id, "")}
                      refresh={refresh}
                    />
                  )}
                  {view === "downloads" && (
                    <DownloadsView
                      snapshot={snapshot}
                      refresh={refresh}
                      onBrowse={() => navigateView("files")}
                      density={density}
                      onDensityChange={handleDensityChange}
                      onOpenSettings={() => navigateView("settings")}
                      onJumpSource={(id) => {
                        const target = snapshot.sources.find(
                          (s) => s.id === id,
                        );
                        selectLocation(id, target?.rootId || "");
                      }}
                      onOpenPassword={(src) => setPasswordSource(src)}
                    />
                  )}
                  {view === "watches" && (
                    <WatchesView
                      snapshot={snapshot}
                      density={density}
                      onDensityChange={handleDensityChange}
                      filterSourceId={watchFilterSourceId}
                      filterNodeId={watchFilterNodeId}
                      onClearFilter={() => {
                        setWatchFilterSourceId("");
                        setWatchFilterNodeId("");
                      }}
                      onRefresh={refresh}
                      onJumpFolder={(srcId, nodeId) =>
                        selectLocation(srcId, nodeId)
                      }
                    />
                  )}
                  {view === "activity" && (
                    <ActivityView
                      snapshot={snapshot}
                      onJumpSource={(id) => {
                        const target = snapshot.sources.find(
                          (s) => s.id === id,
                        );
                        selectLocation(id, target?.rootId || "");
                      }}
                      onJumpDownloads={() => navigateView("downloads")}
                    />
                  )}
                  {view === "settings" && (
                    <SettingsView
                      snapshot={snapshot}
                      refresh={refresh}
                      density={density}
                      onDensityChange={handleDensityChange}
                      onThemeChange={handleThemeChange}
                      onDirtyChange={setSettingsDirty}
                      saveRef={settingsSaveRef}
                    />
                  )}
                </Suspense>
              )}
            </>
          )}
        </main>
      </div>

      {/* Global Smart Import Dialog */}
      <Suspense fallback={null}>
        {importOpen && (
          <ImportDialog
            open={importOpen}
            onOpenChange={(open) => {
              setImportOpen(open);
              if (!open) setImportInitialText("");
            }}
            providers={providers}
            initialText={importInitialText}
            onLocateSource={(id) => {
              const target = snapshot?.sources.find((s) => s.id === id);
              browseSource(id, target?.rootId || "");
            }}
            refresh={refresh}
          />
        )}
      </Suspense>

      {/* Global Duplicate Finder Dialog */}
      <Suspense fallback={null}>
        {duplicatesOpen && (
          <DuplicatesDialog
            open={duplicatesOpen}
            onOpenChange={setDuplicatesOpen}
            downloads={snapshot?.downloads}
            onJumpFolder={(srcId, nodeId) =>
              selectLocation(srcId, nodeId || "")
            }
            onRevealDownload={(downloadId) => {
              void api
                .revealDownloadFile(downloadId)
                .catch((e) => toast.error(errorText(e)));
            }}
          />
        )}
      </Suspense>

      {/* Single-layer Watch Dialog launched from DirectoryTree */}
      <Suspense fallback={null}>
        {snapshot && quickWatchTarget && (
          <WatchDialog
            snapshot={snapshot}
            target={quickWatchTarget}
            onClose={() => setQuickWatchTarget(null)}
            onSaved={refresh}
          />
        )}
      </Suspense>

      {/* Source Password Dialog launched from DownloadsView recovery */}
      <Suspense fallback={null}>
        {passwordSource && (
          <SourcePasswordDialog
            source={passwordSource}
            onClose={() => setPasswordSource(null)}
            refresh={refresh}
          />
        )}
      </Suspense>

      {/* Unsaved Settings Leave Guard Dialog */}
      <Dialog
        open={pendingNav !== null}
        onOpenChange={(open) => {
          if (!open && !savingBeforeLeave) setPendingNav(null);
        }}
        title="有未保存的设置更改"
        description="当前偏好设置包含尚未保存的修改。离开前是否保存这些更改？"
        footer={
          <div className="dialog-footer">
            <Button
              type="button"
              variant="ghost"
              disabled={savingBeforeLeave}
              onClick={() => setPendingNav(null)}
            >
              留在设置页
            </Button>
            <div>
              <Button
                type="button"
                variant="outline"
                disabled={savingBeforeLeave}
                onClick={handleDiscardAndLeave}
              >
                放弃更改并离开
              </Button>
              <Button
                type="button"
                disabled={savingBeforeLeave}
                onClick={() => void handleSaveAndLeave()}
              >
                {savingBeforeLeave ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <Save />
                )}
                保存并离开
              </Button>
            </div>
          </div>
        }
      >
        <p className="text-[13px] text-muted-foreground leading-relaxed">
          外观主题、界面密度和开机自启动已即时生效；其余下载目录、路径模板、代理及通知等配置需要保存后才会生效。
        </p>
      </Dialog>

      {/* v1.2.0 Help & Shortcuts Dialog */}
      <Dialog
        open={helpOpen}
        onOpenChange={setHelpOpen}
        title="使用指南 · ShareLink Manager"
        description="跨网盘聚合管理公开分享文件夹：智能导入、高级筛选、自动监控追更与断点续传。"
        className="help-dialog"
        footer={
          <div className="dialog-footer">
            <Button
              type="button"
              variant="ghost"
              onClick={async () => {
                try {
                  setLicenses(await api.getLicenses());
                  setHelpOpen(false);
                  setLegalOpen(true);
                } catch (e) {
                  toast.error(errorText(e));
                }
              }}
            >
              开源许可
            </Button>
            <div>
              <Button
                type="button"
                variant="outline"
                onClick={() => setHelpOpen(false)}
              >
                关闭
              </Button>
              <Button
                type="button"
                onClick={() => {
                  setHelpOpen(false);
                  showImport();
                }}
              >
                添加分享来源
                <ArrowUpRight />
              </Button>
            </div>
          </div>
        }
      >
        <div className="space-y-4">
          <section>
            <h3 className="text-[13px] font-semibold text-foreground mb-2">
              支持 7 大公开分享网盘与自建服务
            </h3>
            <div className="help-providers">
              {PROVIDER_ORDER.map((p) => (
                <ProviderBadge key={p} provider={p} />
              ))}
            </div>
          </section>

          <div className="help-grid">
            <article className="help-card">
              <div className="help-card-title">
                <Sparkles size={15} />
                <h3>智能导入与密码提取</h3>
              </div>
              <p>
                直接粘贴聊天或论坛文本即可自动提取多个链接与同行/下行访问密码，支持将{" "}
                <code>.txt</code>{" "}
                文件或网页链接直接拖入窗口导入，自动按规范化地址去重。
              </p>
            </article>

            <article className="help-card">
              <div className="help-card-title">
                <Radio size={15} />
                <h3>目录监控规则 2.0</h3>
              </div>
              <p>
                同一目录支持多条独立监控规则，支持包含/排除关键词或正则、文件分类与大小区间筛选，编辑时可实时预览命中文件数与总大小。
              </p>
            </article>

            <article className="help-card">
              <div className="help-card-title">
                <SlidersHorizontal size={15} />
                <h3>路径模板与按次覆盖</h3>
              </div>
              <p>
                内置 17 个路径变量，支持按 <code>{"{category}"}</code>、
                <code>{"{modified_year}"}</code>、
                <code>{"{modified_month}"}</code>{" "}
                归档；下载确认时可临时自定义目录、模板和同名文件冲突策略。
              </p>
            </article>

            <article className="help-card">
              <div className="help-card-title">
                <DatabaseBackup size={15} />
                <h3>代理测试与配置热备份</h3>
              </div>
              <p>
                偏好设置支持一键读取并测试系统代理（凭据经 Windows DPAPI
                本地加密存储），并支持 JSON 配置迁移与 SQLite 在线热备份。
              </p>
            </article>
          </div>

          <section className="help-note">
            <div className="flex items-center gap-2 text-[13px] font-semibold text-foreground mb-2.5">
              <Keyboard size={15} className="text-[var(--green)]" />
              <span>常用快捷键</span>
            </div>
            <div className="help-shortcuts">
              <div>
                <span>聚焦文件搜索</span>
                <kbd>Ctrl + K</kbd>
              </div>
              <div>
                <span>添加分享来源</span>
                <kbd>Ctrl + N</kbd>
              </div>
              <div>
                <span>切换 5 个主视图</span>
                <kbd>Ctrl + 1~5</kbd>
              </div>
              <div>
                <span>打开偏好设置</span>
                <kbd>Ctrl + ,</kbd>
              </div>
              <div>
                <span>刷新资料库数据</span>
                <kbd>F5</kbd>
              </div>
              <div>
                <span>保存设置（设置页）</span>
                <kbd>Ctrl + S</kbd>
              </div>
              <div>
                <span>全选当前页（文件页）</span>
                <kbd>Ctrl + A</kbd>
              </div>
              <div>
                <span>返回上级 / 后退</span>
                <kbd>Backspace / Alt+←</kbd>
              </div>
            </div>
          </section>

          <div className="flex items-start gap-2 text-xs text-muted-foreground leading-relaxed">
            <CircleAlert size={14} className="mt-0.5 shrink-0" />
            <span>
              右键点击文件、来源卡片、目录树、下载任务或监控条目均可打开桌面快捷菜单；收起到托盘后仍会持续监控和下载。
            </span>
          </div>
        </div>
      </Dialog>

      <Dialog open={legalOpen} onOpenChange={setLegalOpen} title="开源许可">
        <pre className="legal-text">{licenses}</pre>
      </Dialog>

      <CloseDialog
        snapshot={snapshot}
        refresh={refresh}
        open={closeDialogOpen}
        onOpenChange={setCloseDialogOpen}
      />

      {windowDragActive && !importOpen && (
        <div
          className="window-drop-overlay"
          aria-live="polite"
          aria-label="拖放导入分享来源"
        >
          <div className="window-drop-card drop-zone-active">
            <span className="window-drop-icon" aria-hidden="true">
              <Upload size={26} />
            </span>
            <strong>松开即可导入分享来源</strong>
            <p>
              支持拖入 .txt 文本文件或网盘分享链接，自动识别 7 大网盘并提取密码
            </p>
          </div>
        </div>
      )}
    </div>
  );
}
