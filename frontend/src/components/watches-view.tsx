import { useCallback, useEffect, useMemo, useState } from "react";
import {
  CheckSquare,
  FolderOpen,
  Loader2,
  Pause,
  Play,
  Plus,
  Radio,
  RefreshCw,
  Search,
  Trash2,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import {
  DensityToggle,
  applyDensity,
  type Density,
} from "@/components/ui/density-toggle";
import { CheckBox, Empty, SectionHeading } from "@/components/common";
import { WatchDialog, type WatchTarget } from "@/components/watch-dialog";
import { WatchList } from "@/components/watch-list";
import { api, type Snapshot, type Watch } from "@/lib/api";
import { cn, errorText } from "@/lib/utils";

export interface WatchesViewProps {
  snapshot: Snapshot;
  density?: Density;
  onDensityChange?: (d: Density) => void;
  filterSourceId?: string;
  filterNodeId?: string;
  onClearFilter?: () => void;
  onRefresh: () => Promise<void>;
  onJumpFolder?: (sourceId: string, nodeId: string) => void;
}

type StatusFilter = "all" | "running" | "paused" | "error";

const STATUS_OPTIONS: readonly { id: StatusFilter; label: string }[] = [
  { id: "all", label: "全部" },
  { id: "running", label: "运行中" },
  { id: "paused", label: "已暂停" },
  { id: "error", label: "异常" },
];

export function WatchesView({
  snapshot,
  density,
  onDensityChange,
  filterSourceId,
  filterNodeId,
  onClearFilter,
  onRefresh,
  onJumpFolder,
}: WatchesViewProps) {
  const [sourceFilter, setSourceFilter] = useState(filterSourceId || "");
  const [nodeFilter, setNodeFilter] = useState(filterNodeId || "");
  const [nodeFilterPath, setNodeFilterPath] = useState("");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [query, setQuery] = useState("");
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [batchBusy, setBatchBusy] = useState("");
  const [checkingAll, setCheckingAll] = useState(false);
  const [batchDeleteOpen, setBatchDeleteOpen] = useState(false);
  const [editor, setEditor] = useState<{
    target: WatchTarget;
    existing?: Watch;
  } | null>(null);

  const [localDensity, setLocalDensity] = useState<Density>(
    snapshot.settings.density || "compact",
  );
  const effectiveDensity: Density = density ?? localDensity;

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
        .then(() => onRefresh())
        .catch((e) => toast.error(errorText(e)));
    },
    [onDensityChange, onRefresh],
  );

  // Sync external filter props when navigated from FilesView / SourcesView
  useEffect(() => {
    setSourceFilter(filterSourceId || "");
    setNodeFilter(filterNodeId || "");
  }, [filterSourceId, filterNodeId]);

  // Resolve folder path label when filtering by a specific folder node
  useEffect(() => {
    if (!sourceFilter || !nodeFilter) {
      setNodeFilterPath("");
      return;
    }
    const source = snapshot.sources.find((s) => s.id === sourceFilter);
    if (source && nodeFilter === source.rootId) {
      setNodeFilterPath("/");
      return;
    }
    const existingWatch = snapshot.watches.find(
      (w) => w.sourceId === sourceFilter && w.nodeId === nodeFilter,
    );
    if (existingWatch) {
      setNodeFilterPath(existingWatch.path);
      return;
    }
    let live = true;
    api
      .directoryPath(sourceFilter, nodeFilter)
      .then((dirs) => {
        if (live) {
          setNodeFilterPath(dirs.at(-1)?.path || "/");
        }
      })
      .catch(() => {
        if (live) setNodeFilterPath("");
      });
    return () => {
      live = false;
    };
  }, [sourceFilter, nodeFilter, snapshot.sources, snapshot.watches]);

  // Prune stale selections when watches are deleted
  useEffect(() => {
    const valid = new Set(snapshot.watches.map((w) => w.id));
    setSelectedIds((prev) => {
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (valid.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [snapshot.watches]);

  const counts = useMemo(() => {
    let running = 0;
    let paused = 0;
    let error = 0;
    for (const w of snapshot.watches) {
      if (!w.enabled) paused++;
      else if (w.error) error++;
      else running++;
    }
    return {
      all: snapshot.watches.length,
      running,
      paused,
      error,
      enabled: running + error,
    };
  }, [snapshot.watches]);

  const filteredWatches = useMemo(() => {
    const q = query.trim().toLowerCase();
    return snapshot.watches.filter((w) => {
      if (sourceFilter && w.sourceId !== sourceFilter) return false;
      if (nodeFilter && w.nodeId !== nodeFilter) return false;
      if (statusFilter === "running" && (!w.enabled || !!w.error)) return false;
      if (statusFilter === "paused" && w.enabled) return false;
      if (statusFilter === "error" && (!w.enabled || !w.error)) return false;
      if (q) {
        const hay = [
          w.name,
          w.sourceName,
          w.path,
          w.pattern,
          w.excludePattern || "",
          w.downloadDir,
        ]
          .join(" ")
          .toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [snapshot.watches, sourceFilter, nodeFilter, statusFilter, query]);

  const selectedInView = useMemo(
    () => filteredWatches.filter((w) => selectedIds.has(w.id)),
    [filteredWatches, selectedIds],
  );
  const allFilteredSelected =
    filteredWatches.length > 0 &&
    selectedInView.length === filteredWatches.length;
  const someFilteredSelected =
    selectedInView.length > 0 && !allFilteredSelected;

  const toggleSelect = (id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const toggleSelectAll = () => {
    if (allFilteredSelected) {
      setSelectedIds((prev) => {
        const next = new Set(prev);
        for (const w of filteredWatches) next.delete(w.id);
        return next;
      });
    } else {
      setSelectedIds((prev) => {
        const next = new Set(prev);
        for (const w of filteredWatches) next.add(w.id);
        return next;
      });
    }
  };

  const clearAllFilters = () => {
    setSourceFilter("");
    setNodeFilter("");
    setStatusFilter("all");
    setQuery("");
    onClearFilter?.();
  };

  const openNewWatch = () => {
    const targetSource =
      (sourceFilter
        ? snapshot.sources.find((s) => s.id === sourceFilter && s.rootId)
        : undefined) || snapshot.sources.find((s) => s.rootId);
    if (!targetSource) {
      toast.info("请先添加并完成至少一个分享来源的扫描");
      return;
    }
    const targetNode =
      sourceFilter === targetSource.id && nodeFilter
        ? nodeFilter
        : targetSource.rootId;
    const targetPath =
      sourceFilter === targetSource.id && nodeFilter
        ? nodeFilterPath || "/"
        : "/";
    setEditor({
      target: {
        sourceId: targetSource.id,
        nodeId: targetNode,
        path: targetPath,
      },
    });
  };

  const checkAll = async () => {
    setCheckingAll(true);
    try {
      await api.checkAllWatches();
      await onRefresh();
      toast.success("已触发全部启用的目录监控检查");
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setCheckingAll(false);
    }
  };

  const runBatchAction = async (
    action: "pause" | "resume" | "scan" | "remove",
  ) => {
    const ids = Array.from(selectedIds);
    if (!ids.length) return;
    setBatchBusy(action);
    try {
      await api.batchWatchAction(ids, action);
      await onRefresh();
      if (action === "remove") {
        setBatchDeleteOpen(false);
        setSelectedIds(new Set());
        toast.success(`已删除 ${ids.length} 条监控规则`);
      } else if (action === "pause") {
        toast.success(`已暂停 ${ids.length} 条监控规则`);
      } else if (action === "resume") {
        toast.success(`已恢复 ${ids.length} 条监控规则`);
      } else if (action === "scan") {
        toast.success(`已触发 ${ids.length} 条监控立即检查`);
      }
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBatchBusy("");
    }
  };

  const hasScannedSource = snapshot.sources.some((s) => !!s.rootId);
  const hasFilters =
    !!sourceFilter || !!nodeFilter || statusFilter !== "all" || !!query.trim();
  const activeSourceName = sourceFilter
    ? snapshot.sources.find((s) => s.id === sourceFilter)?.name
    : "";

  return (
    <>
      <SectionHeading
        title="目录监控"
        description={
          counts.all > 0
            ? `共 ${counts.all} 条规则 · ${counts.running} 运行中 · ${counts.paused} 已暂停${counts.error > 0 ? ` · ${counts.error} 需检查` : ""}`
            : "自动定期检测公开分享目录的新增与更新文件，按规则静默加入下载队列。"
        }
      >
        <DensityToggle
          size="sm"
          value={effectiveDensity}
          onChange={handleDensityChange}
        />
        <Button
          variant="outline"
          disabled={checkingAll || counts.enabled === 0}
          onClick={() => void checkAll()}
        >
          {checkingAll ? (
            <Loader2 className="animate-spin" />
          ) : (
            <RefreshCw />
          )}
          立即检查全部
        </Button>
        <Button disabled={!hasScannedSource} onClick={openNewWatch}>
          <Plus />
          新建监控
        </Button>
      </SectionHeading>

      <div className="content-card mb-4">
        <div className="filter-bar border-b-0">
          {filteredWatches.length > 0 && (
            <CheckBox
              checked={allFilteredSelected}
              mixed={someFilteredSelected}
              onChange={toggleSelectAll}
              label="全选当前列表监控规则"
            />
          )}

          <div className="search-field">
            <Search size={15} />
            <input
              type="search"
              aria-label="搜索监控规则"
              placeholder="搜索监控名称、路径或筛选规则…"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
            {query && (
              <button
                type="button"
                aria-label="清空搜索"
                onClick={() => setQuery("")}
              >
                <X size={13} />
              </button>
            )}
          </div>

          <Select
            label="按来源筛选"
            className="source-select"
            value={sourceFilter}
            onValueChange={(next) => {
              setSourceFilter(next);
              setNodeFilter("");
              if (!next) onClearFilter?.();
            }}
            options={[
              { value: "", label: "全部来源" },
              ...snapshot.sources.map((s) => ({
                value: s.id,
                label: s.name,
              })),
            ]}
          />

          <div
            className="flex flex-wrap items-center gap-1.5"
            role="group"
            aria-label="按状态筛选监控"
          >
            {STATUS_OPTIONS.map((opt) => {
              const active = statusFilter === opt.id;
              return (
                <button
                  key={opt.id}
                  type="button"
                  className={cn("tag-chip", active && "active")}
                  aria-pressed={active}
                  onClick={() => setStatusFilter(opt.id)}
                >
                  {opt.label}
                  <span>{counts[opt.id]}</span>
                </button>
              );
            })}
          </div>
        </div>

        {(nodeFilter || (filterSourceId && sourceFilter === filterSourceId)) && (
          <div className="flex items-center justify-between gap-3 border-t border-border bg-muted/50 px-[18px] py-2 text-[12px] text-muted-foreground">
            <span className="flex items-center gap-2 truncate">
              <FolderOpen size={14} className="shrink-0 text-primary" />
              <span>
                已筛选范围：
                <strong className="text-foreground">
                  {activeSourceName || "指定来源"}
                </strong>
                {nodeFilter && (
                  <>
                    {" / "}
                    <code className="font-mono">
                      {nodeFilterPath === "/"
                        ? "根目录"
                        : nodeFilterPath || nodeFilter}
                    </code>
                  </>
                )}
              </span>
            </span>
            <Button
              size="sm"
              variant="ghost"
              className="h-7 px-2 text-[12px]"
              onClick={clearAllFilters}
            >
              <X size={13} />
              清除筛选
            </Button>
          </div>
        )}

        {selectedIds.size > 0 && (
          <div className="selection-bar border-t border-b-0">
            <span>
              <CheckSquare size={15} />
              已选择 {selectedIds.size} 条规则
            </span>
            <button
              type="button"
              onClick={() => setSelectedIds(new Set())}
            >
              取消选择
            </button>
            <div className="ml-auto flex flex-wrap items-center gap-2">
              <Button
                size="sm"
                variant="outline"
                disabled={!!batchBusy}
                onClick={() => void runBatchAction("pause")}
              >
                {batchBusy === "pause" ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <Pause />
                )}
                批量暂停
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={!!batchBusy}
                onClick={() => void runBatchAction("resume")}
              >
                {batchBusy === "resume" ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <Play />
                )}
                批量恢复
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={!!batchBusy}
                onClick={() => void runBatchAction("scan")}
              >
                {batchBusy === "scan" ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <RefreshCw />
                )}
                批量立即检查
              </Button>
              <Button
                size="sm"
                variant="destructive"
                disabled={!!batchBusy}
                onClick={() => setBatchDeleteOpen(true)}
              >
                <Trash2 />
                批量删除
              </Button>
            </div>
          </div>
        )}
      </div>

      <WatchList
        hideHeader
        snapshot={snapshot}
        watches={filteredWatches}
        selectedIds={selectedIds}
        onToggleSelect={toggleSelect}
        onJumpFolder={onJumpFolder}
        onAdd={openNewWatch}
        onEdit={(w) =>
          setEditor({
            target: {
              sourceId: w.sourceId,
              nodeId: w.nodeId,
              path: w.path,
            },
            existing: w,
          })
        }
        refresh={onRefresh}
        emptyState={
          hasFilters ? (
            <Empty
              icon={<Radio size={28} />}
              title="没有匹配的监控规则"
              description="当前筛选条件下没有目录监控。你可以清除筛选，或直接针对该目录新建一条监控规则。"
              action={
                <div className="flex items-center gap-2">
                  <Button size="sm" variant="outline" onClick={clearAllFilters}>
                    清除筛选
                  </Button>
                  {hasScannedSource && (
                    <Button size="sm" onClick={openNewWatch}>
                      <Plus />
                      新建监控
                    </Button>
                  )}
                </div>
              }
            />
          ) : (
            <Empty
              icon={<Radio size={28} />}
              title="还没有目录监控规则"
              description="为任意公开分享文件夹创建自动监控，系统会按设定间隔检测新增与更新的文件，支持关键词/正则包含与排除规则、文件类型与大小范围过滤，并自动按模板归档下载。"
              action={
                <Button disabled={!hasScannedSource} onClick={openNewWatch}>
                  <Plus />
                  {hasScannedSource
                    ? "新建第一个目录监控"
                    : "请先添加并扫描分享来源"}
                </Button>
              }
            />
          )
        }
      />

      {editor && (
        <WatchDialog
          snapshot={snapshot}
          target={editor.target}
          existing={editor.existing}
          onClose={() => setEditor(null)}
          onSaved={onRefresh}
        />
      )}

      <Dialog
        open={batchDeleteOpen}
        onOpenChange={(open) => {
          if (!batchBusy) setBatchDeleteOpen(open);
        }}
        title="批量移除目录监控"
        description={`将移除已选中的 ${selectedIds.size} 条监控规则。已加入队列的下载任务不会被删除。`}
        footer={
          <div className="dialog-footer justify-end">
            <Button
              variant="outline"
              disabled={!!batchBusy}
              onClick={() => setBatchDeleteOpen(false)}
            >
              取消
            </Button>
            <Button
              variant="destructive"
              disabled={!!batchBusy}
              onClick={() => void runBatchAction("remove")}
            >
              {batchBusy === "remove" ? (
                <Loader2 className="animate-spin" />
              ) : (
                <Trash2 />
              )}
              确认删除 {selectedIds.size} 条规则
            </Button>
          </div>
        }
      >
        <p className="text-[13px] text-muted-foreground">
          此操作不可撤销，之后这些目录不再自动检查更新。
        </p>
      </Dialog>
    </>
  );
}
