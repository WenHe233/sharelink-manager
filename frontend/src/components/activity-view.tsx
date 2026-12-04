import { useCallback, useEffect, useRef, useState } from "react";
import {
  Activity as ActivityIcon,
  ArrowDownToLine,
  ArrowUpRight,
  CircleAlert,
  CircleCheck,
  Info,
  Link2,
  Loader2,
  Radio,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { Badge, Empty, SectionHeading } from "@/components/common";
import { api, type Activity, type ActivityPage, type Snapshot } from "@/lib/api";
import { cn, date, errorText } from "@/lib/utils";

export interface ActivityViewProps {
  snapshot: Snapshot;
  onJumpSource?: (sourceId: string) => void;
  onJumpDownloads?: (downloadId?: string) => void;
}

type KindFilter = "all" | "scan" | "download" | "watch" | "error" | "system";

const KIND_FILTERS: readonly { id: KindFilter; label: string }[] = [
  { id: "all", label: "全部" },
  { id: "scan", label: "扫描" },
  { id: "download", label: "下载" },
  { id: "watch", label: "监控" },
  { id: "error", label: "错误" },
  { id: "system", label: "系统" },
];

const KIND_LABELS: Record<string, string> = {
  scan: "扫描",
  download: "下载",
  watch: "监控",
  error: "错误",
  system: "系统",
};

const PAGE_SIZE = 50;

function formatFullTime(timestamp: number): string {
  if (!timestamp) return "";
  return new Date(timestamp * 1000).toLocaleString("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
}

function ActivitySymbolIcon({ kind }: { kind: string }) {
  if (kind === "error") return <CircleAlert size={16} />;
  if (kind === "download") return <ArrowDownToLine size={16} />;
  if (kind === "watch") return <Radio size={16} />;
  if (kind === "scan") return <RefreshCw size={15} />;
  if (kind === "system") return <Info size={16} />;
  return <CircleCheck size={16} />;
}

export function ActivityView({
  snapshot,
  onJumpSource,
  onJumpDownloads,
}: ActivityViewProps) {
  const [kind, setKind] = useState<KindFilter>("all");
  const [sourceFilter, setSourceFilter] = useState("");
  const [searchInput, setSearchInput] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");

  const [items, setItems] = useState<Activity[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);

  const fetchIdRef = useRef(0);
  const loadedCountRef = useRef(PAGE_SIZE);

  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedQuery(searchInput.trim());
    }, 200);
    return () => clearTimeout(timer);
  }, [searchInput]);

  const fetchPages = useCallback(
    async (targetCount: number, silent = false) => {
      const reqId = ++fetchIdRef.current;
      if (!silent) setLoading(true);
      try {
        const collected: Activity[] = [];
        let offset = 0;
        let lastPage: ActivityPage | null = null;
        const cap = Math.max(PAGE_SIZE, targetCount);

        while (offset < cap) {
          const chunk = Math.min(200, cap - offset);
          const page = await api.listActivities({
            kind: kind === "all" ? undefined : kind,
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
        const deduped: Activity[] = [];
        const seen = new Set<number>();
        for (const item of collected) {
          if (!seen.has(item.id)) {
            seen.add(item.id);
            deduped.push(item);
          }
        }
        setItems(deduped);
        setTotal(lastPage.total);
      } catch (e) {
        if (reqId === fetchIdRef.current && !silent) {
          toast.error(errorText(e));
        }
      } finally {
        if (reqId === fetchIdRef.current) {
          setLoading(false);
        }
      }
    },
    [kind, sourceFilter, debouncedQuery],
  );

  // Initial & filter-driven load
  useEffect(() => {
    loadedCountRef.current = PAGE_SIZE;
    void fetchPages(PAGE_SIZE, false);
  }, [fetchPages]);

  // Refresh silently when new activities arrive via snapshot or backend event
  const latestActivityId = snapshot.activities[0]?.id || 0;
  const firstHeadRef = useRef(true);
  useEffect(() => {
    if (firstHeadRef.current) {
      firstHeadRef.current = false;
      return;
    }
    void fetchPages(loadedCountRef.current, true);
  }, [latestActivityId, fetchPages]);

  useEffect(() => {
    return api.subscribe("activities:changed", () => {
      void fetchPages(loadedCountRef.current, true);
    });
  }, [fetchPages]);

  const handleLoadMore = async () => {
    setLoadingMore(true);
    try {
      const nextOffset = items.length;
      const page = await api.listActivities({
        kind: kind === "all" ? undefined : kind,
        sourceId: sourceFilter || undefined,
        query: debouncedQuery || undefined,
        offset: nextOffset,
        limit: PAGE_SIZE,
      });
      setItems((prev) => {
        const seen = new Set(prev.map((x) => x.id));
        const next = [...prev];
        for (const item of page.items) {
          if (!seen.has(item.id)) {
            seen.add(item.id);
            next.push(item);
          }
        }
        return next;
      });
      setTotal(page.total);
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

  const hasFilters = kind !== "all" || !!sourceFilter || !!debouncedQuery;
  const remainingCount = Math.max(0, total - items.length);
  const existingSourceIds = new Set(snapshot.sources.map((s) => s.id));

  return (
    <>
      <SectionHeading
        title="活动记录"
        description="按时间倒序保留最近 2,000 条扫描、下载、监控与错误日志。"
      >
        <Button
          variant="outline"
          disabled={loading}
          onClick={() => void fetchPages(loadedCountRef.current, false)}
        >
          <RefreshCw className={loading ? "animate-spin" : ""} />
          刷新
        </Button>
      </SectionHeading>

      <section className="content-card activity-card">
        <div className="activity-title">
          <ActivityIcon size={17} />
          <h2>日志流</h2>
          <span>
            {hasFilters
              ? `筛选匹配 ${total} 条`
              : `共 ${total} 条活动记录`}
          </span>
        </div>

        <div className="filter-bar">
          <div className="search-field">
            <Search size={15} />
            <input
              type="search"
              aria-label="搜索活动日志"
              placeholder="搜索日志内容或来源名称…"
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

          <div
            className="flex flex-wrap items-center gap-1.5"
            role="group"
            aria-label="按类型筛选活动"
          >
            {KIND_FILTERS.map((opt) => {
              const active = kind === opt.id;
              return (
                <button
                  key={opt.id}
                  type="button"
                  className={cn("tag-chip", active && "active")}
                  aria-pressed={active}
                  onClick={() => setKind(opt.id)}
                >
                  {opt.label}
                </button>
              );
            })}
          </div>
        </div>

        {loading && !items.length ? (
          <div className="empty-state">
            <Loader2 size={24} className="animate-spin text-muted-foreground" />
            <p>正在读取活动记录…</p>
          </div>
        ) : !items.length ? (
          <Empty
            icon={<ActivityIcon size={28} />}
            title={hasFilters ? "没有匹配的活动记录" : "还没有活动记录"}
            description={
              hasFilters
                ? "尝试更换日志类型、清空搜索关键词或选择其他来源。"
                : "扫描分享来源、执行目录监控或完成下载后，详细记录会显示在这里。"
            }
            action={
              hasFilters ? (
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    setKind("all");
                    setSourceFilter("");
                    setSearchInput("");
                    setDebouncedQuery("");
                  }}
                >
                  重置筛选
                </Button>
              ) : undefined
            }
          />
        ) : (
          <>
            <div className="activity-list">
              {items.map((item) => {
                const canJumpSource =
                  !!onJumpSource &&
                  !!item.sourceId &&
                  existingSourceIds.has(item.sourceId);
                const canJumpDownload =
                  !!onJumpDownloads &&
                  (!!item.downloadId || item.kind === "download");
                const kindTone =
                  item.kind === "error"
                    ? "red"
                    : item.kind === "download"
                      ? "blue"
                      : item.kind === "watch"
                        ? "green"
                        : "muted";

                return (
                  <article
                    className={`activity-item activity-${item.kind}`}
                    key={item.id}
                  >
                    <span className="activity-symbol">
                      <ActivitySymbolIcon kind={item.kind} />
                    </span>

                    <div>
                      <h3>{item.message}</h3>
                      <div className="mt-1.5 flex flex-wrap items-center gap-2">
                        <Badge tone={kindTone}>
                          {KIND_LABELS[item.kind] || item.kind}
                        </Badge>

                        {item.sourceName &&
                          (canJumpSource ? (
                            <button
                              type="button"
                              className="source-pill cursor-pointer hover:border-ring hover:text-foreground"
                              title={`跳转到来源：${item.sourceName}`}
                              onClick={() => onJumpSource!(item.sourceId)}
                            >
                              <Link2 size={11} />
                              <span className="max-w-[240px] truncate">
                                {item.sourceName}
                              </span>
                              <ArrowUpRight size={11} />
                            </button>
                          ) : (
                            <span
                              className="source-pill"
                              title={item.sourceName}
                            >
                              <Link2 size={11} />
                              <span className="max-w-[240px] truncate">
                                {item.sourceName}
                              </span>
                            </span>
                          ))}

                        {canJumpDownload && (
                          <button
                            type="button"
                            className="source-pill cursor-pointer hover:border-ring hover:text-foreground"
                            title="前往下载队列查看关联任务"
                            onClick={() =>
                              onJumpDownloads!(item.downloadId || undefined)
                            }
                          >
                            <ArrowDownToLine size={11} />
                            <span>
                              {item.downloadId ? "查看下载任务" : "打开下载队列"}
                            </span>
                            <ArrowUpRight size={11} />
                          </button>
                        )}
                      </div>
                    </div>

                    <time
                      dateTime={
                        item.time
                          ? new Date(item.time * 1000).toISOString()
                          : undefined
                      }
                      title={formatFullTime(item.time)}
                    >
                      {date(item.time)}
                    </time>
                  </article>
                );
              })}
            </div>

            {(total > items.length || total > PAGE_SIZE) && (
              <div className="table-footer">
                <span>
                  已显示 {items.length} / {total} 条活动记录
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
                    加载更多（剩余 {remainingCount} 条）
                  </Button>
                )}
              </div>
            )}
          </>
        )}
      </section>
    </>
  );
}
