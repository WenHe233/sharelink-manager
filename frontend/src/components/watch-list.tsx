import { useMemo, useState, type ReactNode } from "react";
import {
  CircleAlert,
  Clock,
  Copy,
  Filter,
  FolderOpen,
  HardDrive,
  Link2,
  Loader2,
  Pause,
  Pencil,
  Play,
  Plus,
  Radio,
  RefreshCw,
  Tag,
  Trash2,
} from "lucide-react";
import { toast } from "sonner";
import { Badge, CheckBox } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import {
  ContextMenu,
  useContextMenu,
  type ContextMenuItem,
} from "@/components/ui/context-menu";
import { api, type Snapshot, type Watch } from "@/lib/api";
import { bytes, errorText, fullDate, relative } from "@/lib/utils";

export interface WatchListProps {
  snapshot: Snapshot;
  onAdd: () => void;
  onEdit: (w: Watch) => void;
  refresh: () => Promise<void>;
  hideTitle?: boolean;
  /** Optional filtered watch subset (defaults to snapshot.watches) */
  watches?: Watch[];
  /** Optional multi-select state controlled by WatchesView */
  selectedIds?: Set<string>;
  onToggleSelect?: (id: string) => void;
  /** Optional navigation into the watched folder in FilesView */
  onJumpFolder?: (sourceId: string, nodeId: string) => void;
  /** Optional custom empty state node */
  emptyState?: ReactNode;
  /** Hide section header when hosted inside WatchesView */
  hideHeader?: boolean;
}

const CATEGORY_LABELS: Record<string, string> = {
  video: "视频",
  audio: "音频",
  image: "图片",
  archive: "压缩包",
  document: "文档",
  other: "其他",
};

function watchDisplayName(w: Watch): string {
  const folder = w.path === "/" ? "整个来源" : w.path;
  return w.name ? `${w.name}（${w.sourceName}）` : `${w.sourceName} ${folder}`;
}

function formatInterval(minutes: number): string {
  if (minutes < 60) return `每 ${minutes} 分钟`;
  const hours = minutes / 60;
  return Number.isInteger(hours) ? `每 ${hours} 小时` : `每 ${minutes} 分钟`;
}

function formatSizeRange(minSize?: number, maxSize?: number): string {
  const hasMin = !!minSize && minSize > 0;
  const hasMax = !!maxSize && maxSize > 0;
  if (hasMin && hasMax) return `${bytes(minSize!)} – ${bytes(maxSize!)}`;
  if (hasMin) return `≥ ${bytes(minSize!)}`;
  if (hasMax) return `≤ ${bytes(maxSize!)}`;
  return "";
}

export function WatchList({
  snapshot,
  onAdd,
  onEdit,
  refresh,
  hideTitle = false,
  watches,
  selectedIds,
  onToggleSelect,
  onJumpFolder,
  emptyState,
  hideHeader = false,
}: WatchListProps) {
  const [busy, setBusy] = useState("");
  const [removing, setRemoving] = useState<Watch | null>(null);
  const contextMenu = useContextMenu<Watch>();

  const list = watches ?? snapshot.watches;

  const runAction = async (
    w: Watch,
    action: "pause" | "resume" | "remove" | "scan",
  ) => {
    setBusy(w.id);
    try {
      await api.watchAction(w.id, action);
      await refresh();
      if (action === "remove") {
        setRemoving(null);
        toast.success("已移除监控规则");
      } else if (action === "scan") {
        toast.success("已触发立即检查");
      } else if (action === "pause") {
        toast.success("已暂停监控");
      } else if (action === "resume") {
        toast.success("已恢复监控");
      }
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBusy("");
    }
  };

  const duplicate = async (w: Watch) => {
    setBusy(w.id);
    try {
      await api.duplicateWatch(w.id);
      await refresh();
      toast.success("已复制监控规则");
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBusy("");
    }
  };

  const copyDownloadDir = async (dir: string) => {
    try {
      await api.copyText(dir);
      toast.success("已复制下载目录");
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const contextMenuItems = useMemo<ContextMenuItem[]>(() => {
    const w = contextMenu.data;
    if (!w) return [];
    const scanning =
      snapshot.sources.find((s) => s.id === w.sourceId)?.status === "scanning";
    const isBusy = busy === w.id;

    const menu: ContextMenuItem[] = [
      { type: "label", label: watchDisplayName(w) },
      {
        label: "立即检查",
        icon: <RefreshCw size={14} />,
        disabled: isBusy || !w.enabled || scanning,
        onSelect: () => void runAction(w, "scan"),
      },
      {
        label: w.enabled ? "暂停监控" : "继续监控",
        icon: w.enabled ? <Pause size={14} /> : <Play size={14} />,
        disabled: isBusy,
        onSelect: () => void runAction(w, w.enabled ? "pause" : "resume"),
      },
      {
        label: "编辑规则",
        icon: <Pencil size={14} />,
        disabled: isBusy,
        onSelect: () => onEdit(w),
      },
      {
        label: "复制规则",
        icon: <Copy size={14} />,
        disabled: isBusy,
        onSelect: () => void duplicate(w),
      },
      { type: "separator" },
    ];

    if (onJumpFolder) {
      menu.push({
        label: "打开监控目录",
        icon: <FolderOpen size={14} />,
        onSelect: () => onJumpFolder(w.sourceId, w.nodeId),
      });
    }

    menu.push(
      {
        label: "复制保存目录",
        icon: <HardDrive size={14} />,
        onSelect: () => void copyDownloadDir(w.downloadDir),
      },
      { type: "separator" },
      {
        label: "移除监控",
        icon: <Trash2 size={14} />,
        danger: true,
        disabled: isBusy,
        onSelect: () => setRemoving(w),
      },
    );

    return menu;
  }, [contextMenu.data, snapshot.sources, busy, onEdit, onJumpFolder]);

  return (
    <section className={hideHeader ? "" : "watch-section"}>
      {!hideHeader && (
        <div
          className={`watch-section-heading ${hideTitle ? "watch-heading-compact" : ""}`}
        >
          {!hideTitle && (
            <h2>
              <Radio size={18} />
              目录监控<span>{list.length}</span>
            </h2>
          )}
          <Button
            size="sm"
            variant="outline"
            onClick={onAdd}
            disabled={!snapshot.sources.some((s) => s.rootId)}
          >
            <Plus />
            添加监控
          </Button>
        </div>
      )}

      <div className="content-card">
        {!list.length ? (
          emptyState || <div className="watch-empty">暂无监控</div>
        ) : (
          list.map((w) => {
            const scanning =
              snapshot.sources.find((s) => s.id === w.sourceId)?.status ===
              "scanning";
            const label = watchDisplayName(w);
            const sizeRange = formatSizeRange(w.minSize, w.maxSize);
            const categoryLabels = (w.categories || [])
              .map((c) => CATEGORY_LABELS[c] || c)
              .filter(Boolean);
            const selected = !!selectedIds?.has(w.id);

            return (
              <article
                key={w.id}
                className="watch-item"
                onContextMenu={(e) => contextMenu.openMenu(e, w)}
              >
                {onToggleSelect && (
                  <CheckBox
                    checked={selected}
                    onChange={() => onToggleSelect(w.id)}
                    label={`选择监控 ${label}`}
                  />
                )}

                <span className="watch-icon">
                  <Radio size={19} />
                </span>

                <div className="watch-details">
                  <div>
                    <h3 title={`${w.name || w.sourceName} / ${w.path}`}>
                      {onJumpFolder ? (
                        <button
                          type="button"
                          className="text-left hover:text-primary hover:underline"
                          onClick={() => onJumpFolder(w.sourceId, w.nodeId)}
                        >
                          {w.name || w.sourceName}
                          <span>
                            {" "}
                            / {w.path === "/" ? "整个来源" : w.path}
                          </span>
                        </button>
                      ) : (
                        <>
                          {w.name || w.sourceName}
                          <span>
                            {" "}
                            / {w.path === "/" ? "整个来源" : w.path}
                          </span>
                        </>
                      )}
                    </h3>
                    <Badge
                      tone={
                        !w.enabled
                          ? "muted"
                          : w.error
                            ? "amber"
                            : scanning
                              ? "blue"
                              : "green"
                      }
                    >
                      {scanning && (
                        <Loader2 size={11} className="animate-spin" />
                      )}
                      {!w.enabled
                        ? "已暂停"
                        : w.error
                          ? "需要检查"
                          : !w.initialized
                            ? "首次检查"
                            : scanning
                              ? "检查中"
                              : "监控中"}
                    </Badge>
                  </div>

                  <div className="watch-chips">
                    <span className="watch-chip" title={`来源：${w.sourceName}`}>
                      <Link2 size={12} />
                      {w.sourceName}
                    </span>

                    <span className="watch-chip">
                      <Clock size={12} />
                      {formatInterval(w.intervalMinutes)}
                    </span>

                    {w.pattern ? (
                      <span
                        className="watch-chip watch-chip-mono"
                        title={`包含规则（${w.useRegex ? "正则" : "关键词"} · ${w.matchTarget === "path" ? "路径" : "文件名"}）：${w.pattern}`}
                      >
                        <Filter size={12} />
                        包含{w.useRegex ? "(正则)" : ""}：
                        <span className="max-w-[200px] truncate">
                          {w.pattern.replace(/\n/g, " | ")}
                        </span>
                      </span>
                    ) : (
                      <span className="watch-chip">全部新增/更新文件</span>
                    )}

                    {w.excludePattern && (
                      <span
                        className="watch-chip watch-chip-mono"
                        title={`排除规则：${w.excludePattern}`}
                      >
                        排除：
                        <span className="max-w-[180px] truncate">
                          {w.excludePattern.replace(/\n/g, " | ")}
                        </span>
                      </span>
                    )}

                    {categoryLabels.length > 0 && (
                      <span
                        className="watch-chip"
                        title={`限定文件分类：${categoryLabels.join("、")}`}
                      >
                        <Tag size={12} />
                        {categoryLabels.join(" · ")}
                      </span>
                    )}

                    {sizeRange && (
                      <span className="watch-chip" title={`大小限制：${sizeRange}`}>
                        {sizeRange}
                      </span>
                    )}

                    <span
                      className="watch-chip watch-chip-mono"
                      title={`保存目录：${w.downloadDir}${w.pathTemplate ? `\n路径模板：${w.pathTemplate}` : ""}`}
                    >
                      <FolderOpen size={12} />
                      <span className="max-w-[220px] truncate">
                        {w.downloadDir}
                      </span>
                    </span>
                  </div>

                  <div className="watch-meta">
                    <span title={w.lastCheck ? fullDate(w.lastCheck) : undefined}>
                      {w.lastCheck
                        ? `上次检查 ${relative(w.lastCheck)}`
                        : "等待首次检查"}
                    </span>
                    <span>
                      已加入 {w.totalAdded} 个下载
                      {w.lastAdded > 0 ? `（最近 +${w.lastAdded}）` : ""}
                    </span>
                    {w.pathTemplate && (
                      <span className="truncate max-w-[260px]" title={w.pathTemplate}>
                        模板：{w.pathTemplate}
                      </span>
                    )}
                  </div>

                  {w.error && w.enabled && (
                    <div className="watch-error">
                      <CircleAlert size={13} className="shrink-0" />
                      <span>{w.error}</span>
                    </div>
                  )}
                </div>

                <div className="watch-actions">
                  <Button
                    variant="ghost"
                    size="icon"
                    title="立即检查"
                    aria-label={`立即检查 ${label}`}
                    disabled={busy === w.id || !w.enabled || scanning}
                    onClick={() => void runAction(w, "scan")}
                  >
                    <RefreshCw className={scanning ? "animate-spin" : ""} />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    title={w.enabled ? "暂停监控" : "继续监控"}
                    aria-label={`${w.enabled ? "暂停" : "继续"}监控 ${label}`}
                    disabled={busy === w.id}
                    onClick={() =>
                      void runAction(w, w.enabled ? "pause" : "resume")
                    }
                  >
                    {busy === w.id ? (
                      <Loader2 className="animate-spin" />
                    ) : w.enabled ? (
                      <Pause />
                    ) : (
                      <Play />
                    )}
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    title="复制规则"
                    aria-label={`复制监控规则 ${label}`}
                    disabled={busy === w.id}
                    onClick={() => void duplicate(w)}
                  >
                    <Copy />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    title="编辑监控"
                    aria-label={`编辑监控 ${label}`}
                    onClick={() => onEdit(w)}
                  >
                    <Pencil />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    className="delete-action"
                    title="移除监控"
                    aria-label={`移除监控 ${label}`}
                    onClick={() => setRemoving(w)}
                  >
                    <Trash2 />
                  </Button>
                </div>
              </article>
            );
          })
        )}
      </div>

      <ContextMenu
        open={contextMenu.open}
        position={contextMenu.position}
        items={contextMenuItems}
        onClose={contextMenu.closeMenu}
        ariaLabel="监控规则操作菜单"
      />

      <Dialog
        open={!!removing}
        onOpenChange={(open) => {
          if (!open) setRemoving(null);
        }}
        title="移除目录监控"
        description="移除规则后将停止自动检查，已加入队列的下载任务会保留。"
        footer={
          <div className="dialog-footer justify-end">
            <Button variant="outline" onClick={() => setRemoving(null)}>
              取消
            </Button>
            <Button
              variant="destructive"
              disabled={!!removing && busy === removing.id}
              onClick={() => removing && void runAction(removing, "remove")}
            >
              <Trash2 />
              移除监控
            </Button>
          </div>
        }
      >
        {removing && (
          <p className="text-[13px] text-foreground break-all">
            确认移除监控：<strong>{watchDisplayName(removing)}</strong>？
          </p>
        )}
      </Dialog>
    </section>
  );
}
