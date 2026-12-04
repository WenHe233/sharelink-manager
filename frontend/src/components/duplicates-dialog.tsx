import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Copy,
  Files,
  FolderOpen,
  HardDrive,
  Loader2,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import {
  Badge,
  DownloadStatusChip,
  Empty,
  ErrorPanel,
  FileIcon,
  ProviderBadge,
} from "@/components/common";
import {
  api,
  copyText,
  type Download,
  type DuplicateGroup,
  type Entry,
} from "@/lib/api";
import { bytes, count, errorText } from "@/lib/utils";

export interface DuplicatesDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  downloads?: Download[];
  onJumpFolder?: (sourceId: string, nodeId?: string) => void;
  onRevealDownload?: (downloadId: string) => void;
}

const MIN_SIZE_OPTIONS = [
  { value: "0", label: "全部大小 (≥ 1 B)" },
  { value: String(1024 * 1024), label: "≥ 1 MB" },
  { value: String(10 * 1024 * 1024), label: "≥ 10 MB" },
  { value: String(100 * 1024 * 1024), label: "≥ 100 MB" },
];

const MATCH_KIND_OPTIONS = [
  { value: "", label: "全部匹配方式" },
  { value: "hash", label: "仅 Hash 精确一致" },
  { value: "name_size", label: "仅同名同大小" },
];

export function DuplicatesDialog({
  open,
  onOpenChange,
  downloads,
  onJumpFolder,
  onRevealDownload,
}: DuplicatesDialogProps) {
  const [minSize, setMinSize] = useState("0");
  const [matchKind, setMatchKind] = useState("");
  const [filterQuery, setFilterQuery] = useState("");
  const [groups, setGroups] = useState<DuplicateGroup[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  const load = useCallback(async (sizeValue: number) => {
    setLoading(true);
    setError("");
    try {
      const data = await api.findDuplicates(sizeValue);
      setGroups(data || []);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!open) return;
    void load(Number(minSize) || 0);
  }, [open, minSize, load]);

  const downloadMap = useMemo(() => {
    const map = new Map<string, Download>();
    if (!downloads?.length) return map;
    for (const d of downloads) {
      const key = `${d.sourceId}:${d.nodeId}`;
      const existing = map.get(key);
      if (
        !existing ||
        (d.status === "completed" &&
          (existing.status !== "completed" || d.updated > existing.updated)) ||
        (existing.status !== "completed" && d.updated > existing.updated)
      ) {
        map.set(key, d);
      }
    }
    return map;
  }, [downloads]);

  const filteredGroups = useMemo(() => {
    const q = filterQuery.trim().toLowerCase();
    return groups.filter((group) => {
      if (matchKind && group.matchKind !== matchKind) return false;
      if (!q) return true;
      if (group.name.toLowerCase().includes(q)) return true;
      return group.entries.some(
        (entry) =>
          entry.sourceName.toLowerCase().includes(q) ||
          entry.path.toLowerCase().includes(q),
      );
    });
  }, [groups, matchKind, filterQuery]);

  const summary = useMemo(() => {
    let totalEntries = 0;
    let totalWasted = 0;
    for (const g of filteredGroups) {
      totalEntries += g.entries.length;
      totalWasted += g.wastedSize || 0;
    }
    return {
      groupCount: filteredGroups.length,
      totalEntries,
      totalWasted,
    };
  }, [filteredGroups]);

  const handleCopy = async (entry: Entry) => {
    try {
      await copyText(entry.url);
      toast.success("已复制文件链接");
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const handleReveal = async (downloadId: string) => {
    if (onRevealDownload) {
      onRevealDownload(downloadId);
      return;
    }
    try {
      await api.revealDownloadFile(downloadId);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title="查找重复文件"
      description="跨来源与同来源检测重复文件，优先按内容校验值（Hash）精确匹配，其次按相同文件名与大小匹配。"
      className="watch-manager-dialog"
      footer={
        <div className="dialog-footer">
          <div className="text-xs text-muted-foreground">
            {loading
              ? "正在分析本地索引…"
              : `共 ${count(summary.groupCount)} 组（${count(summary.totalEntries)} 个副本），重复占用 ${bytes(summary.totalWasted)}`}
          </div>
          <div>
            <Button variant="outline" onClick={() => onOpenChange(false)}>
              关闭
            </Button>
          </div>
        </div>
      }
    >
      <div className="flex flex-wrap items-center gap-2 mb-4">
        <div className="search-field min-w-[180px]">
          <Search size={15} />
          <input
            value={filterQuery}
            onChange={(e) => setFilterQuery(e.target.value)}
            placeholder="按文件名、路径或来源筛选…"
            aria-label="筛选重复文件"
          />
          {filterQuery && (
            <button
              type="button"
              aria-label="清空筛选"
              onClick={() => setFilterQuery("")}
            >
              <X size={14} />
            </button>
          )}
        </div>
        <Select
          label="最小文件大小"
          value={minSize}
          onValueChange={setMinSize}
          options={MIN_SIZE_OPTIONS}
          className="compact-select w-[156px]"
        />
        <Select
          label="匹配方式"
          value={matchKind}
          onValueChange={setMatchKind}
          options={MATCH_KIND_OPTIONS}
          className="compact-select w-[156px]"
        />
        <Button
          variant="outline"
          size="sm"
          className="h-9"
          disabled={loading}
          onClick={() => void load(Number(minSize) || 0)}
        >
          <RefreshCw size={14} className={loading ? "animate-spin" : ""} />
          重新检测
        </Button>
      </div>

      {summary.groupCount > 0 && !loading && (
        <div className="mb-4 flex flex-wrap items-center gap-4 rounded-lg border border-border bg-muted px-3.5 py-2.5 text-xs text-muted-foreground">
          <span className="inline-flex items-center gap-1.5 text-foreground font-medium">
            <Files size={14} className="text-[var(--green)]" />
            发现 {count(summary.groupCount)} 组重复文件
          </span>
          <span className="inline-flex items-center gap-1.5">
            <HardDrive size={14} />
            重复副本合计占用{" "}
            <strong className="text-foreground">
              {bytes(summary.totalWasted)}
            </strong>
          </span>
        </div>
      )}

      {error && <ErrorPanel>{error}</ErrorPanel>}

      {loading && !groups.length ? (
        <div className="flex flex-col items-center justify-center gap-3 py-16 text-sm text-muted-foreground">
          <Loader2 size={22} className="animate-spin" />
          <span>正在扫描索引中的重复文件…</span>
        </div>
      ) : !filteredGroups.length ? (
        <Empty
          icon={<Files size={26} strokeWidth={1.5} />}
          title={
            groups.length
              ? "没有符合筛选条件的重复组"
              : "未发现重复文件"
          }
          description={
            groups.length
              ? "尝试放宽关键词或匹配方式条件。"
              : "当前筛选大小阈值下，各来源索引中没有检测到重复文件。"
          }
          action={
            groups.length ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setFilterQuery("");
                  setMatchKind("");
                }}
              >
                重置筛选
              </Button>
            ) : undefined
          }
        />
      ) : (
        <div className="space-y-3">
          {filteredGroups.map((group) => {
            const first = group.entries[0];
            const isHash = group.matchKind === "hash";
            return (
              <section
                key={group.key}
                className="rounded-xl border border-border bg-background overflow-hidden"
              >
                <div className="flex items-center justify-between gap-3 border-b border-border bg-muted px-3.5 py-2.5">
                  <div className="flex items-center gap-2.5 min-w-0">
                    <FileIcon
                      category={first?.category}
                      name={group.name}
                    />
                    <div className="min-w-0">
                      <h3
                        className="truncate text-[13px] font-semibold text-foreground select-text"
                        title={group.name}
                      >
                        {group.name}
                      </h3>
                      <div className="mt-0.5 flex flex-wrap items-center gap-2 text-xs text-muted-foreground tabular-nums">
                        <span>单份 {bytes(group.size)}</span>
                        <span>·</span>
                        <span>{group.entries.length} 份副本</span>
                        <span>·</span>
                        <span>冗余 {bytes(group.wastedSize)}</span>
                      </div>
                    </div>
                  </div>
                  <Badge
                    tone={isHash ? "green" : "amber"}
                    title={
                      isHash && group.hash
                        ? `内容校验值：${group.hash}`
                        : "按相同文件名和文件字节数匹配"
                    }
                  >
                    {isHash ? "Hash 一致" : "文件名+大小"}
                  </Badge>
                </div>
                <div className="divide-y divide-border">
                  {group.entries.map((entry) => {
                    const liveDownload = downloadMap.get(
                      `${entry.sourceId}:${entry.nodeId}`,
                    );
                    const dlStatus =
                      liveDownload?.status || entry.downloadStatus;
                    const dlId = liveDownload?.id || entry.downloadId;
                    return (
                      <div
                        key={entry.id}
                        className="flex items-center justify-between gap-3 px-3.5 py-2 text-xs hover:bg-muted/60 transition-colors"
                      >
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-2 flex-wrap">
                            <ProviderBadge provider={entry.provider} compact />
                            <span className="font-medium text-foreground truncate max-w-[200px]">
                              {entry.sourceName}
                            </span>
                            <DownloadStatusChip
                              status={dlStatus}
                              onReveal={
                                dlStatus === "completed" && dlId
                                  ? () => void handleReveal(dlId)
                                  : undefined
                              }
                            />
                          </div>
                          <p
                            className="mt-1 truncate font-mono text-muted-foreground select-text"
                            title={entry.path}
                          >
                            {entry.path}
                          </p>
                        </div>
                        <div className="flex items-center gap-1 shrink-0">
                          {onJumpFolder && (
                            <Button
                              variant="ghost"
                              size="sm"
                              className="h-7 px-2 text-xs"
                              title="跳转到所在目录"
                              onClick={() => {
                                onOpenChange(false);
                                onJumpFolder(entry.sourceId, entry.parentId);
                              }}
                            >
                              <FolderOpen size={13} />
                              所在目录
                            </Button>
                          )}
                          <Button
                            variant="ghost"
                            size="icon"
                            className="size-7 text-muted-foreground hover:text-foreground"
                            title="复制链接"
                            aria-label={`复制 ${entry.name} 的链接`}
                            onClick={() => void handleCopy(entry)}
                          >
                            <Copy size={13} />
                          </Button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </section>
            );
          })}
        </div>
      )}
    </Dialog>
  );
}
