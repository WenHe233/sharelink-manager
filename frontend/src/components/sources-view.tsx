import { Suspense, lazy, useMemo, useState } from "react";
import {
  AlertTriangle,
  ArrowDownToLine,
  ArrowRight,
  ArrowUpDown,
  CalendarClock,
  Copy,
  ExternalLink,
  EyeOff,
  File,
  FolderOpen,
  Info,
  KeyRound,
  Link2,
  ListFilter,
  Loader2,
  Pencil,
  Plus,
  Radio,
  RefreshCw,
  RotateCcw,
  Search,
  Square,
  Star,
  StickyNote,
  Tag,
  Trash2,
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
import type { WatchTarget } from "@/components/watch-dialog";
import { WatchList } from "@/components/watch-list";
import {
  Empty,
  FALLBACK_PROVIDERS,
  OnboardingCard,
  ProviderBadge,
  SectionHeading,
  SourceStatus,
  formatSourceHost,
  getProviderMeta,
  providerSupportsPassword,
} from "@/components/common";
import {
  api,
  copyText,
  type ProviderInfo,
  type Snapshot,
  type Source,
  type Watch,
} from "@/lib/api";
import {
  bytes,
  cn,
  count,
  errorKindLabel,
  errorText,
  fullDate,
  relative,
} from "@/lib/utils";

const WatchDialog = lazy(() =>
  import("@/components/watch-dialog").then((m) => ({ default: m.WatchDialog })),
);
const SourceIssueDialog = lazy(() =>
  import("@/components/source-issue-dialog").then((m) => ({
    default: m.SourceIssueDialog,
  })),
);
const SourcePasswordDialog = lazy(() =>
  import("@/components/source-password-dialog").then((m) => ({
    default: m.SourcePasswordDialog,
  })),
);

export interface SourcesViewProps {
  snapshot: Snapshot;
  onAdd: () => void;
  onBrowse: (id: string, nodeId?: string) => void;
  refresh: () => Promise<void>;
  providers?: ProviderInfo[];
  onNavigateWatch?: (sourceId: string) => void;
  onOpenImport?: () => void;
}

type StatusFilter = "" | "healthy" | "issue" | "scanning";
type SourceSort = "pinned" | "name" | "lastScan" | "files";

function splitTagInput(raw: string): string[] {
  return raw
    .split(/[,，\n]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function mergeTags(existing: string[], incoming: string[]): string[] {
  const result = [...existing];
  const seen = new Set(existing.map((t) => t.toLowerCase()));
  for (const tag of incoming) {
    const clean = tag.trim().slice(0, 40);
    if (!clean) continue;
    const key = clean.toLowerCase();
    if (seen.has(key)) continue;
    if (result.length >= 20) break;
    seen.add(key);
    result.push(clean);
  }
  return result;
}

export function SourcesView({
  snapshot,
  onAdd,
  onBrowse,
  refresh,
  providers: providersProp,
  onNavigateWatch,
  onOpenImport,
}: SourcesViewProps) {
  const openImport = onOpenImport ?? onAdd;
  const providers =
    providersProp && providersProp.length > 0
      ? providersProp
      : FALLBACK_PROVIDERS;

  const [searchQuery, setSearchQuery] = useState("");
  const [providerFilter, setProviderFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("");
  const [tagFilter, setTagFilter] = useState("");
  const [sortBy, setSortBy] = useState<SourceSort>("pinned");

  const [passwordSource, setPasswordSource] = useState<Source | null>(null);
  const [editing, setEditing] = useState<Source | null>(null);
  const [editTags, setEditTags] = useState<string[]>([]);
  const [editTagInput, setEditTagInput] = useState("");
  const [editNotes, setEditNotes] = useState("");
  const [editPinned, setEditPinned] = useState(false);

  const [removing, setRemoving] = useState<Source | null>(null);
  const [busy, setBusy] = useState(false);
  const [retryingFailed, setRetryingFailed] = useState(false);
  const [localError, setLocalError] = useState("");
  const [notice, setNotice] = useState<Source | null>(null);
  const [watchTarget, setWatchTarget] = useState<WatchTarget | null>(null);
  const [watchEditing, setWatchEditing] = useState<Watch | undefined>();
  const [watchManagerSource, setWatchManagerSource] = useState<Source | null>(
    null,
  );

  const { open, position, data: menuSource, openMenu, closeMenu } =
    useContextMenu<Source>();

  const watchesBySource = useMemo(() => {
    const map = new Map<string, Watch[]>();
    for (const w of snapshot.watches) {
      const list = map.get(w.sourceId);
      if (list) list.push(w);
      else map.set(w.sourceId, [w]);
    }
    return map;
  }, [snapshot.watches]);

  const allTags = useMemo(() => {
    const counts = new Map<string, number>();
    for (const s of snapshot.sources) {
      for (const t of s.tags || []) {
        const clean = t.trim();
        if (!clean) continue;
        counts.set(clean, (counts.get(clean) || 0) + 1);
      }
    }
    return Array.from(counts.entries()).sort((a, b) =>
      b[1] !== a[1] ? b[1] - a[1] : a[0].localeCompare(b[0], "zh-CN"),
    );
  }, [snapshot.sources]);

  const stats = useMemo(() => {
    let healthy = 0;
    let issues = 0;
    let failedCount = 0;
    let scanningCount = 0;
    for (const s of snapshot.sources) {
      if (s.status === "ready") healthy++;
      if (s.status === "scanning") scanningCount++;
      if (["error", "partial"].includes(s.status)) {
        failedCount++;
        if (!s.errorIgnored) issues++;
      }
    }
    return { healthy, issues, failedCount, scanningCount };
  }, [snapshot.sources]);

  const filteredSources = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    const list = snapshot.sources.filter((s) => {
      if (providerFilter && s.provider !== providerFilter) return false;
      if (tagFilter && !(s.tags || []).includes(tagFilter)) return false;
      if (statusFilter === "healthy" && s.status !== "ready") return false;
      if (
        statusFilter === "issue" &&
        !["error", "partial"].includes(s.status) &&
        s.failureKind !== "auth"
      ) {
        return false;
      }
      if (statusFilter === "scanning" && s.status !== "scanning") return false;
      if (!q) return true;
      const providerLabel = getProviderMeta(s.provider).label.toLowerCase();
      return (
        s.name.toLowerCase().includes(q) ||
        s.url.toLowerCase().includes(q) ||
        (s.notes || "").toLowerCase().includes(q) ||
        providerLabel.includes(q) ||
        (s.tags || []).some((t) => t.toLowerCase().includes(q))
      );
    });

    return [...list].sort((a, b) => {
      if (sortBy === "pinned") {
        if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
        return a.name.localeCompare(b.name, "zh-CN");
      }
      if (sortBy === "name") {
        return a.name.localeCompare(b.name, "zh-CN");
      }
      if (sortBy === "lastScan") {
        return b.lastScan - a.lastScan || a.name.localeCompare(b.name, "zh-CN");
      }
      return b.files - a.files || a.name.localeCompare(b.name, "zh-CN");
    });
  }, [
    snapshot.sources,
    searchQuery,
    providerFilter,
    statusFilter,
    tagFilter,
    sortBy,
  ]);

  const hasActiveFilters = Boolean(
    searchQuery.trim() || providerFilter || statusFilter || tagFilter,
  );

  const openEditDialog = (source: Source) => {
    setEditing({ ...source });
    setEditTags([...(source.tags || [])]);
    setEditTagInput("");
    setEditNotes(source.notes || "");
    setEditPinned(!!source.pinned);
    setLocalError("");
  };

  const watchSource = (source: Source) => {
    setWatchEditing(undefined);
    setWatchTarget({ sourceId: source.id, nodeId: source.rootId, path: "/" });
  };

  const handleMonitorClick = (source: Source) => {
    const sourceWatches = watchesBySource.get(source.id) || [];
    if (sourceWatches.length > 0) {
      if (onNavigateWatch) {
        onNavigateWatch(source.id);
      } else {
        setWatchManagerSource(source);
      }
      return;
    }
    watchSource(source);
  };

  const scanSource = async (id: string) => {
    try {
      await api.scanSource(id);
      await refresh();
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const cancelScan = async (source: Source) => {
    try {
      await api.cancelScan(source.id);
      await refresh();
      toast.info(`已取消扫描 “${source.name}”`);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const retryFailed = async () => {
    setRetryingFailed(true);
    try {
      const started = await api.retryFailedSources();
      await refresh();
      if (started > 0) {
        toast.success(`已重新开始扫描 ${started} 个失败来源`);
      } else {
        toast.info("当前没有需要重试的失败来源");
      }
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setRetryingFailed(false);
    }
  };

  const togglePin = async (source: Source) => {
    try {
      await api.updateSourceMeta(
        source.id,
        source.tags || [],
        source.notes || "",
        !source.pinned,
      );
      await refresh();
      toast.success(source.pinned ? "已取消置顶" : "已置顶该来源");
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const ignoreError = async (sourceId: string, ignore: boolean) => {
    try {
      await api.ignoreSourceError(sourceId, ignore);
      await refresh();
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const openSourceExternal = async (sourceId: string) => {
    try {
      await api.openSource(sourceId);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const commitEditTagInput = () => {
    const parts = splitTagInput(editTagInput);
    if (!parts.length) return;
    setEditTags((prev) => mergeTags(prev, parts));
    setEditTagInput("");
  };

  const saveEdit = async () => {
    if (!editing) return;
    setBusy(true);
    setLocalError("");
    const finalTags = mergeTags(editTags, splitTagInput(editTagInput));
    try {
      await api.updateSource(
        editing.id,
        editing.name,
        editing.url,
        editing.autoScan,
      );
      await api.updateSourceMeta(editing.id, finalTags, editNotes, editPinned);
      setEditing(null);
      await refresh();
      toast.success("来源信息已保存");
    } catch (e) {
      setLocalError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const removeSource = async () => {
    if (!removing) return;
    setBusy(true);
    try {
      await api.removeSource(removing.id);
      setRemoving(null);
      await refresh();
      toast.success("已移除此来源及其索引");
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const exportLinks = async () => {
    try {
      const path = await api.exportSources();
      if (path) toast.success("来源链接已导出");
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const menuItems = useMemo<ContextMenuItem[]>(() => {
    if (!menuSource) return [];
    const sourceWatches = watchesBySource.get(menuSource.id) || [];
    const items: ContextMenuItem[] = [
      {
        type: "label",
        label: menuSource.name,
      },
      {
        label: "浏览文件",
        icon: <FolderOpen size={14} />,
        disabled: !menuSource.lastScan,
        onSelect: () => onBrowse(menuSource.id),
      },
      menuSource.status === "scanning"
        ? {
            label: "取消扫描",
            icon: <Square size={14} />,
            onSelect: () => void cancelScan(menuSource),
          }
        : {
            label: "立即扫描",
            icon: <RefreshCw size={14} />,
            onSelect: () => void scanSource(menuSource.id),
          },
      {
        label: menuSource.pinned ? "取消置顶" : "置顶来源",
        icon: <Star size={14} />,
        onSelect: () => void togglePin(menuSource),
      },
      {
        label: sourceWatches.length > 0 ? "管理监控" : "添加目录监控",
        icon: <Radio size={14} />,
        disabled: !menuSource.rootId,
        onSelect: () => handleMonitorClick(menuSource),
      },
      { type: "separator" },
      {
        label: "编辑信息与标签",
        icon: <Pencil size={14} />,
        disabled: menuSource.status === "scanning",
        onSelect: () => openEditDialog(menuSource),
      },
    ];

    if (providerSupportsPassword(menuSource.provider)) {
      items.push({
        label: menuSource.hasPassword ? "更改分享密码" : "填写分享密码",
        icon: <KeyRound size={14} />,
        disabled: menuSource.status === "scanning",
        onSelect: () => setPasswordSource(menuSource),
      });
    }

    items.push(
      {
        label: "复制分享链接",
        icon: <Copy size={14} />,
        onSelect: () => {
          void copyText(menuSource.url)
            .then(() => toast.success("已复制完整分享链接"))
            .catch((e) => toast.error(errorText(e)));
        },
      },
      {
        label: "在浏览器打开",
        icon: <ExternalLink size={14} />,
        onSelect: () => void openSourceExternal(menuSource.id),
      },
      { type: "separator" },
      {
        label: "移除来源",
        icon: <Trash2 size={14} />,
        danger: true,
        onSelect: () => setRemoving(menuSource),
      },
    );
    return items;
  }, [menuSource, watchesBySource, onBrowse]);

  const scanning = stats.scanningCount > 0;

  return (
    <>
      <SectionHeading
        title="分享来源"
        meta={
          snapshot.sources.length > 0
            ? `${snapshot.sources.length} 个来源`
            : undefined
        }
      >
        {stats.failedCount > 0 && (
          <Button
            variant="outline"
            onClick={() => void retryFailed()}
            disabled={retryingFailed}
          >
            <RotateCcw className={retryingFailed ? "animate-spin" : ""} />
            仅重试失败来源 ({stats.failedCount})
          </Button>
        )}
        <Button
          variant="outline"
          onClick={() => void exportLinks()}
          disabled={!snapshot.sources.length}
        >
          <ArrowDownToLine />
          导出链接
        </Button>
        <Button onClick={openImport}>
          <Plus />
          添加来源
        </Button>
      </SectionHeading>

      {snapshot.sources.length > 0 && (
        <>
          <div className="sources-summary">
            <div>
              <span className="summary-icon">
                <Link2 size={20} />
              </span>
              <div>
                <strong>{snapshot.sources.length} 个分享来源</strong>
                <p>
                  {stats.healthy} 个已更新，{stats.issues} 个需要检查
                  {stats.scanningCount > 0
                    ? `，${stats.scanningCount} 个扫描中`
                    : ""}
                </p>
              </div>
            </div>
            <div>
              <CalendarClock size={16} />
              <span>
                {snapshot.settings.scanHours
                  ? `每 ${snapshot.settings.scanHours} 小时自动检查`
                  : "自动扫描已关闭"}
              </span>
              <Button
                size="sm"
                variant="outline"
                disabled={!snapshot.sources.length || scanning}
                onClick={() => void scanSource("")}
              >
                <RefreshCw className={scanning ? "animate-spin" : ""} />
                更新全部
              </Button>
            </div>
          </div>

          <div className="content-card mb-5">
            <div className="filter-bar border-b-0">
              <div className="search-field min-w-[200px]">
                <Search size={15} />
                <input
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  placeholder="搜索名称、链接、备注或标签…"
                  aria-label="搜索分享来源"
                />
                {searchQuery && (
                  <button
                    type="button"
                    aria-label="清空来源搜索"
                    onClick={() => setSearchQuery("")}
                  >
                    <X size={14} />
                  </button>
                )}
              </div>
              <Select
                label="按网盘筛选"
                icon={<ListFilter size={14} />}
                value={providerFilter}
                onValueChange={setProviderFilter}
                options={[
                  { value: "", label: "全部网盘" },
                  ...providers.map((p) => ({
                    value: p.id,
                    label: p.displayName,
                  })),
                ]}
                className="compact-select w-[156px]"
              />
              <Select
                label="按状态筛选"
                value={statusFilter}
                onValueChange={(v) => setStatusFilter(v as StatusFilter)}
                options={[
                  { value: "", label: "全部状态" },
                  { value: "healthy", label: "健康已更新" },
                  { value: "issue", label: "异常或需密码" },
                  { value: "scanning", label: "扫描中" },
                ]}
                className="compact-select w-[144px]"
              />
              <Select
                label="来源排序"
                icon={<ArrowUpDown size={14} />}
                value={sortBy}
                onValueChange={(v) => setSortBy(v as SourceSort)}
                options={[
                  { value: "pinned", label: "置顶优先" },
                  { value: "name", label: "名称 A → Z" },
                  { value: "lastScan", label: "最近扫描" },
                  { value: "files", label: "文件数最多" },
                ]}
                className="compact-select w-[140px]"
              />
              {hasActiveFilters && (
                <Button
                  variant="ghost"
                  size="sm"
                  className="h-9 text-xs"
                  onClick={() => {
                    setSearchQuery("");
                    setProviderFilter("");
                    setStatusFilter("");
                    setTagFilter("");
                  }}
                >
                  清除筛选
                </Button>
              )}
            </div>

            {allTags.length > 0 && (
              <div
                className="flex flex-wrap items-center gap-1.5 border-t border-border px-[18px] py-2.5"
                role="group"
                aria-label="按标签筛选"
              >
                <span className="inline-flex items-center gap-1 text-xs text-muted-foreground mr-1">
                  <Tag size={12} />
                  标签
                </span>
                {allTags.map(([tag, n]) => {
                  const active = tagFilter === tag;
                  return (
                    <button
                      key={tag}
                      type="button"
                      className={cn("tag-chip", active && "active")}
                      aria-pressed={active}
                      onClick={() => setTagFilter(active ? "" : tag)}
                    >
                      <span>{tag}</span>
                      <span className="opacity-70">{n}</span>
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        </>
      )}

      {!snapshot.sources.length ? (
        <OnboardingCard
          downloadDir={snapshot.settings.downloadDir}
          onAdd={openImport}
        />
      ) : !filteredSources.length ? (
        <div className="content-card">
          <Empty
            icon={<Search size={26} />}
            title="没有匹配的分享来源"
            description="尝试更换搜索关键词或清除网盘、状态与标签筛选条件。"
            action={
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setSearchQuery("");
                  setProviderFilter("");
                  setStatusFilter("");
                  setTagFilter("");
                }}
              >
                清除全部筛选
              </Button>
            }
          />
        </div>
      ) : (
        <div className="source-grid">
          {filteredSources.map((source, index) => {
            const sourceWatches = watchesBySource.get(source.id) || [];
            const activeWatchCount = sourceWatches.filter(
              (w) => w.enabled,
            ).length;
            const hasWatches = sourceWatches.length > 0;
            const supportsPwd = providerSupportsPassword(source.provider);
            const autoScanPaused =
              (source.failureKind === "missing" ||
                source.failureKind === "auth") &&
              !source.errorIgnored;
            const hostLabel = formatSourceHost(source);

            return (
              <article
                className="source-card"
                key={source.id}
                onContextMenu={(e) => openMenu(e, source)}
              >
                <div className="source-card-header">
                  <span className={`source-card-icon source-bg-${index % 5}`}>
                    <FolderOpen size={22} strokeWidth={1.6} />
                  </span>
                  <div className="flex flex-wrap items-center justify-end gap-1.5 min-w-0">
                    <button
                      type="button"
                      className={cn(
                        "inline-grid place-items-center size-7 rounded-md transition-colors",
                        source.pinned
                          ? "text-[var(--status-warning-fg)] bg-[var(--status-warning-bg)]"
                          : "text-muted-foreground hover:bg-accent hover:text-foreground",
                      )}
                      title={source.pinned ? "取消置顶" : "置顶来源"}
                      aria-label={
                        source.pinned
                          ? `取消置顶 ${source.name}`
                          : `置顶 ${source.name}`
                      }
                      aria-pressed={source.pinned}
                      onClick={() => void togglePin(source)}
                    >
                      <Star
                        size={14}
                        fill={source.pinned ? "currentColor" : "none"}
                      />
                    </button>
                    <ProviderBadge provider={source.provider} compact />
                    <SourceStatus
                      status={source.status}
                      ignored={source.errorIgnored}
                      failureKind={source.failureKind}
                    />
                  </div>
                </div>

                <h2 title={source.name}>{source.name}</h2>

                <div className="source-link">
                  <span className="flex-1" title={source.url}>
                    {hostLabel}
                  </span>
                  <button
                    type="button"
                    title="复制完整链接"
                    aria-label={`复制 ${source.name} 链接`}
                    onClick={() =>
                      void copyText(source.url)
                        .then(() => toast.success("已复制完整分享链接"))
                        .catch((e) => toast.error(errorText(e)))
                    }
                  >
                    <Copy size={12} />
                  </button>
                  {supportsPwd && (
                    <button
                      type="button"
                      className={
                        source.hasPassword ? "text-[var(--green)]" : undefined
                      }
                      title={
                        source.hasPassword
                          ? "已保存访问密码（点击更改）"
                          : "填写访问密码"
                      }
                      aria-label={`填写 ${source.name} 分享密码`}
                      disabled={source.status === "scanning"}
                      onClick={() => setPasswordSource(source)}
                    >
                      <KeyRound size={13} />
                    </button>
                  )}
                </div>

                {!!source.tags?.length && (
                  <div className="mt-2.5 flex flex-wrap gap-1">
                    {source.tags.map((tag) => {
                      const active = tagFilter === tag;
                      return (
                        <button
                          key={tag}
                          type="button"
                          className={cn(
                            "tag-chip h-[22px] px-2 text-[12px]",
                            active && "active",
                          )}
                          aria-pressed={active}
                          onClick={() => setTagFilter(active ? "" : tag)}
                        >
                          {tag}
                        </button>
                      );
                    })}
                  </div>
                )}

                {source.notes && (
                  <p
                    className="mt-2 flex items-start gap-1.5 text-xs text-muted-foreground line-clamp-2 select-text"
                    title={source.notes}
                  >
                    <StickyNote size={12} className="mt-0.5 shrink-0" />
                    <span className="min-w-0 break-words">{source.notes}</span>
                  </p>
                )}

                <div className="source-card-stats">
                  <span>
                    <File size={14} />
                    <b>{count(source.files)}</b> 个文件
                  </span>
                  <span>{bytes(source.bytes)}</span>
                </div>

                {autoScanPaused && (
                  <div className="mt-2.5 flex items-center gap-1.5 rounded-md border border-[var(--status-warning-border)] bg-[var(--status-warning-bg)] px-2.5 py-1.5 text-xs text-[var(--status-warning-fg)]">
                    <AlertTriangle size={13} className="shrink-0" />
                    <span className="truncate">
                      {source.failureKind === "auth"
                        ? "密码失效，自动扫描已暂停"
                        : "链接不可访问，自动扫描已暂停"}
                    </span>
                  </div>
                )}

                {source.error && !source.errorIgnored ? (
                  <div className="source-error">
                    <span title={source.error}>
                      {errorKindLabel(source.failureKind) && (
                        <span className="error-kind-tag">
                          {errorKindLabel(source.failureKind)}
                        </span>
                      )}
                      {source.error}
                    </span>
                    <div className="source-error-actions">
                      <button type="button" onClick={() => setNotice(source)}>
                        <Info size={12} />
                        详情
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          const label = errorKindLabel(source.failureKind);
                          const text = label
                            ? `[${label}] ${source.name} — ${source.error}`
                            : `${source.name} — ${source.error}`;
                          void copyText(text)
                            .then(() => toast.success("已复制错误详情"))
                            .catch((e) => toast.error(errorText(e)));
                        }}
                      >
                        <Copy size={12} />
                        复制错误
                      </button>
                      {supportsPwd && source.failureKind === "auth" && (
                        <button
                          type="button"
                          onClick={() => setPasswordSource(source)}
                        >
                          <KeyRound size={12} />
                          填写密码
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => void ignoreError(source.id, true)}
                      >
                        <EyeOff size={12} />
                        忽略此提示
                      </button>
                    </div>
                  </div>
                ) : (
                  <div className="source-scan-note">
                    <span className="online-dot" />
                    <span
                      title={
                        source.lastScan ? fullDate(source.lastScan) : undefined
                      }
                    >
                      {source.status === "scanning"
                        ? "正在读取文件名与目录结构…"
                        : source.lastScan
                          ? `上次更新 ${relative(source.lastScan)}`
                          : "等待首次扫描"}
                    </span>
                    {!source.autoScan && (
                      <span className="manual-tag">仅手动</span>
                    )}
                    {source.errorIgnored && source.error && (
                      <button
                        type="button"
                        className="ignored-notice"
                        onClick={() => setNotice(source)}
                      >
                        查看已忽略提示
                      </button>
                    )}
                  </div>
                )}

                <div className="source-card-footer">
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => onBrowse(source.id)}
                    disabled={!source.lastScan}
                  >
                    浏览文件
                    <ArrowRight size={13} />
                  </Button>
                  <div>
                    <Button
                      variant="ghost"
                      size="icon"
                      className={cn(
                        activeWatchCount > 0 &&
                          "text-[var(--status-success-fg)] bg-[var(--status-success-bg)] hover:bg-[var(--status-success-bg)] hover:text-[var(--status-success-fg)]",
                        hasWatches &&
                          activeWatchCount === 0 &&
                          "text-[var(--status-warning-fg)]",
                      )}
                      aria-label={
                        hasWatches
                          ? `管理 ${source.name} 的 ${sourceWatches.length} 条监控`
                          : `监控 ${source.name}`
                      }
                      title={
                        activeWatchCount > 0
                          ? `监控中（${activeWatchCount}/${sourceWatches.length} 条规则，点击管理）`
                          : hasWatches
                            ? `监控已暂停（${sourceWatches.length} 条规则，点击管理）`
                            : "监控整个来源"
                      }
                      disabled={!source.rootId}
                      onClick={() => handleMonitorClick(source)}
                    >
                      <Radio />
                    </Button>
                    {source.status === "scanning" ? (
                      <Button
                        variant="ghost"
                        size="icon"
                        className="text-[var(--status-warning-fg)] hover:bg-[var(--status-warning-bg)] hover:text-[var(--status-warning-fg)]"
                        aria-label={`取消扫描 ${source.name}`}
                        title="取消扫描"
                        onClick={() => void cancelScan(source)}
                      >
                        <Square />
                      </Button>
                    ) : (
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={`更新 ${source.name}`}
                        title="更新索引"
                        onClick={() => void scanSource(source.id)}
                      >
                        <RefreshCw />
                      </Button>
                    )}
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label={`编辑 ${source.name}`}
                      title="编辑来源与标签"
                      disabled={source.status === "scanning"}
                      onClick={() => openEditDialog(source)}
                    >
                      <Pencil />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label={`打开 ${source.name} 分享`}
                      title="打开分享"
                      onClick={() => void openSourceExternal(source.id)}
                    >
                      <ExternalLink />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      className="delete-action"
                      aria-label={`移除 ${source.name}`}
                      title="移除来源"
                      onClick={() => setRemoving(source)}
                    >
                      <Trash2 />
                    </Button>
                  </div>
                </div>
              </article>
            );
          })}
          {!hasActiveFilters && (
            <button
              type="button"
              className="add-source-card"
              onClick={openImport}
            >
              <span>
                <Plus size={25} />
              </span>
              <strong>添加更多来源</strong>
              <p>支持 7 种网盘链接与批量文本粘贴</p>
            </button>
          )}
        </div>
      )}

      {!onNavigateWatch && snapshot.sources.length > 0 && (
        <WatchList
          snapshot={snapshot}
          onAdd={() => {
            const source = snapshot.sources.find((s) => s.rootId);
            if (source) watchSource(source);
          }}
          onEdit={(w) => {
            setWatchEditing(w);
            setWatchTarget({
              sourceId: w.sourceId,
              nodeId: w.nodeId,
              path: w.path,
            });
          }}
          refresh={refresh}
        />
      )}

      <ContextMenu
        open={open}
        position={position}
        items={menuItems}
        onClose={closeMenu}
        ariaLabel="来源操作菜单"
      />

      <Suspense fallback={null}>
        {passwordSource && (
          <SourcePasswordDialog
            source={passwordSource}
            onClose={() => setPasswordSource(null)}
            refresh={refresh}
          />
        )}
      </Suspense>

      {watchManagerSource && (
        <Dialog
          open
          onOpenChange={(isOpen) => {
            if (!isOpen) setWatchManagerSource(null);
          }}
          title={`${watchManagerSource.name} 的目录监控`}
          className="watch-manager-dialog"
        >
          <WatchList
            hideTitle
            snapshot={{
              ...snapshot,
              watches: watchesBySource.get(watchManagerSource.id) || [],
            }}
            onAdd={() => {
              const targetSource = watchManagerSource;
              setWatchManagerSource(null);
              watchSource(targetSource);
            }}
            onEdit={(w) => {
              setWatchManagerSource(null);
              setWatchEditing(w);
              setWatchTarget({
                sourceId: w.sourceId,
                nodeId: w.nodeId,
                path: w.path,
              });
            }}
            refresh={refresh}
          />
        </Dialog>
      )}

      <Suspense fallback={null}>
        {watchTarget && (
          <WatchDialog
            snapshot={snapshot}
            target={watchTarget}
            existing={watchEditing}
            onClose={() => setWatchTarget(null)}
            onSaved={refresh}
          />
        )}

        {notice && (
          <SourceIssueDialog
            source={notice}
            onClose={() => setNotice(null)}
            onBrowse={onBrowse}
            refresh={refresh}
          />
        )}
      </Suspense>

      <Dialog
        open={!!editing}
        onOpenChange={(isOpen) => {
          if (!isOpen && !busy) setEditing(null);
        }}
        title="编辑分享来源"
        footer={
          <div className="dialog-footer justify-end">
            <Button
              type="button"
              variant="outline"
              disabled={busy}
              onClick={() => setEditing(null)}
            >
              取消
            </Button>
            <Button disabled={busy} type="submit" form="edit-source-form">
              {busy && <Loader2 className="animate-spin" />}
              保存更改
            </Button>
          </div>
        }
      >
        {editing && (
          <form
            id="edit-source-form"
            onSubmit={(e) => {
              e.preventDefault();
              void saveEdit();
            }}
          >
            <label className="field-label" htmlFor="edit-name">
              来源名称
            </label>
            <input
              className="input"
              id="edit-name"
              value={editing.name}
              maxLength={120}
              onChange={(e) => setEditing({ ...editing, name: e.target.value })}
              required
            />

            <label className="field-label mt-4" htmlFor="edit-link">
              完整分享链接
            </label>
            <textarea
              className="input link-input"
              rows={3}
              id="edit-link"
              value={editing.url}
              onChange={(e) => setEditing({ ...editing, url: e.target.value })}
              required
              spellCheck={false}
            />

            <div className="mt-4">
              <label className="field-label" htmlFor="edit-tags">
                标签
                <span>按回车或逗号添加，最多 20 个</span>
              </label>
              {editTags.length > 0 && (
                <div className="mb-2 flex flex-wrap gap-1.5">
                  {editTags.map((tag) => (
                    <span key={tag} className="tag-chip active">
                      <span>{tag}</span>
                      <button
                        type="button"
                        className="tag-chip-remove"
                        aria-label={`移除标签 ${tag}`}
                        onClick={() =>
                          setEditTags((prev) => prev.filter((t) => t !== tag))
                        }
                      >
                        <X size={11} />
                      </button>
                    </span>
                  ))}
                </div>
              )}
              <div className="flex items-center gap-2">
                <input
                  id="edit-tags"
                  className="input"
                  value={editTagInput}
                  maxLength={120}
                  placeholder="例如：设计素材, 4K视频, 教程"
                  onChange={(e) => {
                    const val = e.target.value;
                    if (/[,，]/.test(val)) {
                      setEditTags((prev) => mergeTags(prev, splitTagInput(val)));
                      setEditTagInput("");
                    } else {
                      setEditTagInput(val);
                    }
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      commitEditTagInput();
                    } else if (
                      e.key === "Backspace" &&
                      !editTagInput &&
                      editTags.length > 0
                    ) {
                      setEditTags((prev) => prev.slice(0, -1));
                    }
                  }}
                  onBlur={commitEditTagInput}
                />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="h-9 shrink-0"
                  disabled={!editTagInput.trim() || editTags.length >= 20}
                  onClick={commitEditTagInput}
                >
                  添加
                </Button>
              </div>
            </div>

            <label className="field-label mt-4" htmlFor="edit-notes">
              备注
              <span>选填，支持搜索</span>
            </label>
            <textarea
              id="edit-notes"
              className="input"
              rows={2}
              maxLength={4000}
              value={editNotes}
              placeholder="记录分享者信息、提取说明或更新规律…"
              onChange={(e) => setEditNotes(e.target.value)}
            />

            <div className="mt-4 flex flex-wrap items-center gap-6">
              <label className="check-label">
                <input
                  type="checkbox"
                  className="checkbox"
                  checked={editing.autoScan}
                  onChange={(e) =>
                    setEditing({ ...editing, autoScan: e.target.checked })
                  }
                />
                允许自动扫描此来源
              </label>
              <label className="check-label">
                <input
                  type="checkbox"
                  className="checkbox"
                  checked={editPinned}
                  onChange={(e) => setEditPinned(e.target.checked)}
                />
                置顶显示
              </label>
            </div>

            {localError && (
              <p className="inline-error" role="alert">
                {localError}
              </p>
            )}
          </form>
        )}
      </Dialog>

      <Dialog
        open={!!removing}
        onOpenChange={(isOpen) => {
          if (!isOpen && !busy) setRemoving(null);
        }}
        title="移除分享来源"
        description={`移除“${removing?.name || ""}”及其本地文件索引。已下载的文件和下载记录会保留。`}
      >
        <div className="dialog-footer justify-end">
          <Button
            variant="outline"
            disabled={busy}
            onClick={() => setRemoving(null)}
          >
            取消
          </Button>
          <Button
            variant="destructive"
            disabled={busy}
            onClick={() => void removeSource()}
          >
            {busy ? <Loader2 className="animate-spin" /> : <Trash2 />}
            移除来源
          </Button>
        </div>
      </Dialog>
    </>
  );
}
