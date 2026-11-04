import { useEffect, useRef, useState } from "react";
import {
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
  FolderOpen,
  HardDrive,
  ListFilter,
  Loader2,
  Plus,
  Radio,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import {
  CheckBox,
  Empty,
  FileIcon,
  SectionHeading,
  SourceStatus,
  ProviderBadge,
} from "@/components/common";
import { WatchDialog, type WatchTarget } from "@/components/watch-dialog";
import { WatchList } from "@/components/watch-list";
import { PathPreview } from "@/components/path-template-field";
import { SourceIssueDialog } from "@/components/source-issue-dialog";
import {
  call,
  copyText,
  type Directory,
  type Entry,
  type FileLocation,
  type QueueResult,
  type SearchResult,
  type Snapshot,
  type Source,
  type Watch,
} from "@/lib/api";
import { bytes, count, date, errorText } from "@/lib/utils";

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

export function FilesView({
  snapshot,
  location,
  onNavigate,
  onAdd,
  refresh,
  onDownloads,
  resetToken,
}: {
  snapshot: Snapshot;
  location: FileLocation;
  onNavigate: (sourceId: string, nodeId?: string) => void;
  onAdd: () => void;
  refresh: () => Promise<void>;
  onDownloads: () => void;
  resetToken: number;
}) {
  const { sourceId } = location;
  const currentSource = snapshot.sources.find((s) => s.id === sourceId);
  const nodeId = location.nodeId || currentSource?.rootId || "";
  const [query, setQuery] = useState("");
  const [debounced, setDebounced] = useState("");
  const [category, setCategory] = useState("");
  const [sort, setSort] = useState("name");
  const [page, setPage] = useState(0);
  const [selected, setSelected] = useState<Map<number, Entry>>(new Map());
  const [result, setResult] = useState<SearchResult>({ entries: [], total: 0 });
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [crumbs, setCrumbs] = useState<Directory[]>([]);
  const [pathError, setPathError] = useState("");
  const [detail, setDetail] = useState<Entry | null>(null);
  const [queue, setQueue] = useState<Entry[] | null>(null);
  const [queueing, setQueueing] = useState(false);
  const [notice, setNotice] = useState<Source | null>(null);
  const [watchEditor, setWatchEditor] = useState<{
    target: WatchTarget;
    existing?: Watch;
  } | null>(null);
  const [watchManager, setWatchManager] = useState<{
    target: WatchTarget | null;
  } | null>(null);
  const [syncing, setSyncing] = useState(false);
  const previous = useRef<FileLocation>(location);
  const history = useRef<FileLocation[]>([]);
  const backNavigation = useRef(false);
  const preserveFilter = useRef(false);
  const searchRef = useRef<HTMLInputElement>(null);
  const searching = !!debounced.trim() || !!category;
  const sourceOverview = !sourceId && !searching;
  const revision = snapshot.sources
    .map((s) => `${s.id}:${s.rootId}:${s.lastScan}:${s.files}:${s.folders}`)
    .join("|");

  useEffect(() => {
    setQuery("");
    setDebounced("");
    setCategory("");
    setPage(0);
    setSelected(new Map());
    preserveFilter.current = false;
  }, [resetToken]);

  useEffect(() => {
    const timer = setTimeout(() => setDebounced(query), 220);
    return () => clearTimeout(timer);
  }, [query]);
  useEffect(() => {
    if (
      previous.current.sourceId === location.sourceId &&
      previous.current.nodeId === location.nodeId
    )
      return;
    if (!backNavigation.current) history.current.push(previous.current);
    backNavigation.current = false;
    previous.current = location;
    if (!preserveFilter.current) {
      setQuery("");
      setDebounced("");
      setCategory("");
    }
    preserveFilter.current = false;
    setPage(0);
    setSelected(new Map());
  }, [location.sourceId, location.nodeId]);
  useEffect(() => {
    setPage(0);
    setSelected(new Map());
  }, [debounced, category, sort]);
  useEffect(() => {
    let live = true;
    setPathError("");
    setCrumbs([]);
    if (!sourceId) return;
    call<Directory[]>("DirectoryPath", sourceId, nodeId)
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
    call<SearchResult>("Search", {
      query: debounced,
      sourceId,
      parentId: searching ? "" : nodeId,
      scopeNodeId: searching ? nodeId : "",
      category,
      sort,
      offset: page * 50,
      limit: 50,
    })
      .then((data) => {
        if (live) {
          setResult(data);
          if (page && page * 50 >= data.total) setPage(0);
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
    sourceId,
    nodeId,
    debounced,
    category,
    sort,
    page,
    revision,
    sourceOverview,
    searching,
  ]);

  const navigate = (source: string, node = "", keepSearch = false) => {
    if (source === location.sourceId && node === location.nodeId) {
      if (!keepSearch) {
        setQuery("");
        setDebounced("");
        setCategory("");
        setPage(0);
        setSelected(new Map());
      }
      preserveFilter.current = false;
      return;
    }
    preserveFilter.current = keepSearch;
    onNavigate(source, node);
  };
  const back = () => {
    const target = history.current.pop();
    if (target) {
      backNavigation.current = true;
      onNavigate(target.sourceId, target.nodeId);
    }
  };
  const up = () => {
    const parent = crumbs.at(-2);
    navigate(parent ? sourceId : "", parent?.id || "");
  };
  const scan = async () => {
    setSyncing(true);
    try {
      await call("ScanSource", sourceId);
      await refresh();
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setSyncing(false);
    }
  };
  const toggle = (entry: Entry) =>
    setSelected((previous) => {
      const next = new Map(previous);
      if (next.has(entry.id)) next.delete(entry.id);
      else next.set(entry.id, entry);
      return next;
    });
  const allSelected =
    !!result.entries.length && result.entries.every((e) => selected.has(e.id));
  const toggleAll = () =>
    setSelected((previous) => {
      const next = new Map(previous);
      result.entries.forEach((e) =>
        allSelected ? next.delete(e.id) : next.set(e.id, e),
      );
      return next;
    });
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
  const open = async (entry: Entry) => {
    try {
      await call("OpenEntry", entry.id);
    } catch (e) {
      toast.error(errorText(e));
    }
  };
  const download = async () => {
    if (!queue) return;
    setQueueing(true);
    try {
      const r = await call<QueueResult>(
        "QueueDownloads",
        queue.map((e) => e.id),
      );
      toast.success(
        `已加入 ${r.added} 个文件${r.skipped ? `，跳过 ${r.skipped} 个已有任务` : ""}`,
        { action: { label: "查看队列", onClick: onDownloads } },
      );
      setQueue(null);
      setSelected(new Map());
      await refresh();
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setQueueing(false);
    }
  };
  const matchingWatches = (target: WatchTarget) =>
    snapshot.watches.filter(
      (w) => w.sourceId === target.sourceId && w.nodeId === target.nodeId,
    );
  const watch = (target: WatchTarget) => {
    if (matchingWatches(target).length) setWatchManager({ target });
    else setWatchEditor({ target });
  };
  const monitorButton = (target: WatchTarget, compact = false) => {
    const rules = matchingWatches(target);
    const active = rules.some((w) => w.enabled);
    return (
      <Button
        size="sm"
        variant="ghost"
        className={`folder-watch ${active ? "watch-active" : ""}`}
        disabled={!target.nodeId}
        title={`${rules.length ? "管理" : "添加"}监控：${target.path}`}
        aria-label={`${rules.length ? "管理" : "添加"}监控 ${target.sourceId}/${target.nodeId}`}
        onClick={() => watch(target)}
      >
        <Radio />
        {rules.length
          ? active
            ? "监控中"
            : "已暂停"
          : compact
            ? "添加"
            : "监控此目录"}
      </Button>
    );
  };
  const addWatch = () => {
    const target = watchManager?.target;
    const source = snapshot.sources.find((s) => s.rootId);
    if (target) setWatchEditor({ target });
    else if (source)
      setWatchEditor({
        target: { sourceId: source.id, nodeId: source.rootId, path: "/" },
      });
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
  const sources = [...snapshot.sources].sort((a, b) =>
    sort === "size"
      ? b.bytes - a.bytes
      : sort === "modified"
        ? b.lastScan - a.lastScan
        : sort === "newest"
          ? b.added - a.added
          : (sort === "name-desc" ? -1 : 1) *
            a.name.localeCompare(b.name, "zh-CN"),
  );

  return (
    <>
      <SectionHeading title="全部文件">
        <Button
          variant="outline"
          onClick={() => setWatchManager({ target: null })}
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
          {isScanning ? "更新中" : "更新索引"}
        </Button>
        <Button onClick={onAdd}>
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
            disabled={!history.current.length}
            onClick={back}
          >
            <ArrowLeft />
          </Button>
          <Button
            size="icon"
            variant="ghost"
            aria-label="返回上级目录"
            disabled={!sourceId}
            onClick={up}
          >
            <ArrowUp />
          </Button>
          <div className="explorer-breadcrumbs">
            <button onClick={() => navigate("")}>
              <FolderOpen size={15} />
              全部来源
            </button>
            {crumbs.map((d) => (
              <span key={d.id}>
                <ChevronRight size={12} />
                <button title={d.path} onClick={() => navigate(sourceId, d.id)}>
                  {d.name}
                </button>
              </span>
            ))}
            {searching && (
              <span>
                <ChevronRight size={12} />
                <strong>搜索结果</strong>
              </span>
            )}
          </div>
          {currentTarget &&
            !pathError &&
            currentCrumb?.id === nodeId &&
            monitorButton(currentTarget)}
        </div>
        <div className="file-toolbar">
          <div className="search-field">
            <Search size={17} />
            <input
              id="file-search"
              ref={searchRef}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={
                !sourceId
                  ? "搜索所有来源…"
                  : nodeId === currentSource?.rootId
                    ? "搜索此来源…"
                    : "搜索此目录及子目录…"
              }
              aria-label="搜索文件"
            />
            {query ? (
              <button onClick={() => setQuery("")} aria-label="清空搜索">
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
              { value: "size", label: "文件最大" },
            ]}
            className="sort-select"
          />
        </div>
        <div className="type-tabs" role="tablist" aria-label="文件类型">
          {categories.map((c) => (
            <button
              key={c.id}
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
            <span>此处有无法解密的节点</span>
            <button onClick={() => setNotice(currentSource)}>查看位置</button>
          </div>
        )}
        {selected.size > 0 && !sourceOverview && (
          <div className="selection-bar">
            <span>
              <Check size={15} />
              已选择 <b>{selected.size}</b> 项
            </span>
            <button onClick={() => setSelected(new Map())}>取消选择</button>
            <Button size="sm" onClick={() => setQueue([...selected.values()])}>
              <ArrowDownToLine />
              下载所选
            </Button>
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
              <table className="file-table source-table">
                <thead>
                  <tr>
                    <th>来源</th>
                    <th className="contents-col">内容</th>
                    <th className="size-col">大小</th>
                    <th className="date-col">
                      {sort === "newest" ? "添加时间" : "上次扫描"}
                    </th>
                    <th className="monitor-col">监控</th>
                    <th className="action-col">
                      <span className="sr-only">操作</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {sources.map((source, index) => (
                    <tr key={source.id} data-source-id={source.id}>
                      <td>
                        <div className="file-name-cell">
                          <FileIcon category="folder" />
                          <button
                            className="file-name-button"
                            onClick={() => navigate(source.id, source.rootId)}
                            title={source.name}
                          >
                            <strong>{source.name}</strong>
                            <span>
                              <span className={`source-dot dot-${index % 5}`} />
                              <ProviderBadge provider={source.provider} />
                              <SourceStatus
                                status={source.status}
                                ignored={source.errorIgnored}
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
                      <td className="number-cell">
                        {date(
                          sort === "newest" ? source.added : source.lastScan,
                        )}
                      </td>
                      <td>
                        {monitorButton(
                          {
                            sourceId: source.id,
                            nodeId: source.rootId,
                            path: "/",
                          },
                          true,
                        )}
                      </td>
                      <td>
                        <div className="row-actions">
                          {source.error && (
                            <Button
                              variant="ghost"
                              size="icon"
                              title={source.error}
                              aria-label={`查看 ${source.name} 提示`}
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
                            title="打开来源"
                            aria-label={`打开来源 ${source.name}`}
                            onClick={() => navigate(source.id, source.rootId)}
                          >
                            <ChevronRight />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <Empty
              title="还没有分享来源"
              action={
                <Button onClick={onAdd}>
                  <Plus />
                  添加来源
                </Button>
              }
            />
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
            action={
              searching ? (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setQuery("");
                    setCategory("");
                  }}
                >
                  清除筛选
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="table-scroll">
            <table className="file-table explorer-table">
              <thead>
                <tr>
                  <th className="check-cell">
                    <CheckBox
                      checked={allSelected}
                      mixed={
                        !allSelected &&
                        result.entries.some((e) => selected.has(e.id))
                      }
                      onChange={toggleAll}
                      label="选择本页全部"
                    />
                  </th>
                  <th>名称</th>
                  {searching && !sourceId && (
                    <th className="source-col">来源</th>
                  )}
                  <th className="size-col">大小</th>
                  <th className="date-col">
                    {sort === "newest" ? "发现时间" : "修改时间"}
                  </th>
                  <th className="monitor-col">监控</th>
                  <th className="action-col">
                    <span className="sr-only">操作</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {result.entries.map((entry) => (
                  <tr
                    key={entry.id}
                    data-node-id={entry.nodeId}
                    className={selected.has(entry.id) ? "selected-row" : ""}
                  >
                    <td className="check-cell">
                      <CheckBox
                        checked={selected.has(entry.id)}
                        onChange={() => toggle(entry)}
                        label={`选择 ${entry.name}`}
                      />
                    </td>
                    <td>
                      <div className="file-name-cell">
                        <FileIcon category={entry.category} />
                        <button
                          className="file-name-button"
                          title={entry.path}
                          onClick={() =>
                            entry.directory
                              ? navigate(entry.sourceId, entry.nodeId)
                              : setDetail(entry)
                          }
                        >
                          <strong>{entry.name}</strong>
                          {searching && (
                            <span>
                              {entry.path.includes("/")
                                ? entry.path.slice(
                                    0,
                                    entry.path.lastIndexOf("/"),
                                  )
                                : "根目录"}
                            </span>
                          )}
                        </button>
                      </div>
                    </td>
                    {searching && !sourceId && (
                      <td>
                        <span className="source-pill" title={entry.sourceName}>
                          {entry.sourceName}
                        </span>
                      </td>
                    )}
                    <td className="number-cell">
                      {entry.directory ? "文件夹" : bytes(entry.size)}
                    </td>
                    <td className="number-cell date-cell">
                      {date(
                        sort === "newest" ? entry.firstSeen : entry.modified,
                      )}
                    </td>
                    <td>
                      {entry.directory &&
                        monitorButton(
                          {
                            sourceId: entry.sourceId,
                            nodeId: entry.nodeId,
                            path: entry.path,
                          },
                          true,
                        )}
                    </td>
                    <td>
                      <div className="row-actions">
                        {searching && (
                          <Button
                            variant="ghost"
                            size="icon"
                            title="打开所在目录"
                            aria-label={`打开 ${entry.name} 所在目录`}
                            onClick={() =>
                              navigate(entry.sourceId, entry.parentId)
                            }
                          >
                            <FolderOpen />
                          </Button>
                        )}
                        <Button
                          variant="ghost"
                          size="icon"
                          title={
                            entry.provider === "onedrive_share"
                              ? "复制分享链接"
                              : "复制链接"
                          }
                          aria-label={
                            entry.provider === "onedrive_share"
                              ? `复制 ${entry.name} 的分享链接`
                              : `复制 ${entry.name} 链接`
                          }
                          onClick={() => void copy(entry)}
                        >
                          <Copy />
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon"
                          title="加入下载队列"
                          aria-label={`下载 ${entry.name}`}
                          onClick={() => setQueue([entry])}
                        >
                          <ArrowDownToLine />
                        </Button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <div className="table-footer">
          <span>
            {sourceOverview
              ? `${sources.length} 个来源`
              : result.total
                ? `第 ${page * 50 + 1}–${Math.min((page + 1) * 50, result.total)} 项，共 ${count(result.total)} 项`
                : "0 项"}
            {loading && <Loader2 size={12} className="animate-spin" />}
          </span>
          {!sourceOverview && (
            <div>
              <Button
                variant="ghost"
                size="icon"
                aria-label="上一页"
                disabled={!page || loading}
                onClick={() => setPage(page - 1)}
              >
                <ChevronLeft />
              </Button>
              <span>
                {page + 1} / {Math.max(1, Math.ceil(result.total / 50))}
              </span>
              <Button
                variant="ghost"
                size="icon"
                aria-label="下一页"
                disabled={(page + 1) * 50 >= result.total || loading}
                onClick={() => setPage(page + 1)}
              >
                <ChevronRight />
              </Button>
            </div>
          )}
        </div>
      </section>
      <Dialog
        open={!!detail}
        onOpenChange={(open) => {
          if (!open) setDetail(null);
        }}
        title="文件详情"
      >
        {detail && (
          <>
            <div className="detail-file">
              <FileIcon category={detail.category} large />
              <h3>{detail.name}</h3>
            </div>
            <dl className="detail-list">
              <dt>来源</dt>
              <dd>{detail.sourceName}</dd>
              <dt>路径</dt>
              <dd>{detail.path}</dd>
              <dt>大小</dt>
              <dd>{bytes(detail.size)}</dd>
              <dt>修改时间</dt>
              <dd>{date(detail.modified)}</dd>
              <dt>首次发现</dt>
              <dd>{date(detail.firstSeen)}</dd>
            </dl>
            <div className="dialog-footer">
              <Button
                variant="ghost"
                onClick={() => {
                  navigate(detail.sourceId, detail.parentId);
                  setDetail(null);
                }}
              >
                <FolderOpen />
                所在目录
              </Button>
              <div>
                <Button variant="outline" onClick={() => void open(detail)}>
                  <ExternalLink />
                  {detail.provider === "onedrive_share" ? "打开分享" : "MEGA"}
                </Button>
                <Button
                  onClick={() => {
                    setQueue([detail]);
                    setDetail(null);
                  }}
                >
                  <ArrowDownToLine />
                  下载
                </Button>
              </div>
            </div>
          </>
        )}
      </Dialog>
      <Dialog
        open={!!queue}
        onOpenChange={(open) => {
          if (!open && !queueing) setQueue(null);
        }}
        title="加入下载队列"
        description="选择文件夹会下载其中的全部文件。"
      >
        {queue && (
          <>
            <div className="queue-preview">
              {queue.slice(0, 4).map((e) => (
                <div key={e.id}>
                  <FileIcon category={e.category} />
                  <span>{e.name}</span>
                  <small>{e.directory ? "含全部子文件" : bytes(e.size)}</small>
                </div>
              ))}
              {queue.length > 4 && <p>还有 {queue.length - 4} 项</p>}
            </div>
            <div className="download-destination">
              <HardDrive size={18} />
              <div>
                <span>下载到</span>
                <strong>{snapshot.settings.downloadDir}</strong>
              </div>
            </div>
            <PathPreview
              template={snapshot.settings.pathTemplate}
              directory={snapshot.settings.downloadDir}
              entryId={queue[0]?.id}
            />
            <div className="dialog-footer justify-end">
              <Button
                variant="outline"
                disabled={queueing}
                onClick={() => setQueue(null)}
              >
                取消
              </Button>
              <Button disabled={queueing} onClick={() => void download()}>
                {queueing ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <ArrowDownToLine />
                )}
                确认下载
              </Button>
            </div>
          </>
        )}
      </Dialog>
      <Dialog
        open={!!watchManager}
        onOpenChange={(open) => {
          if (!open) setWatchManager(null);
        }}
        title={watchManager?.target ? "此目录的监控" : "目录监控"}
        description={watchManager?.target?.path}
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
    </>
  );
}
