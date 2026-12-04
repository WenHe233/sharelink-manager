import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
} from "react";
import {
  AlertTriangle,
  ChevronRight,
  CircleAlert,
  Copy,
  Folder,
  FolderOpen,
  Loader2,
  Pin,
  Radio,
  RefreshCw,
  Search,
  Square,
  X,
} from "lucide-react";
import { toast } from "sonner";
import {
  ContextMenu,
  useContextMenu,
  type ContextMenuItem,
} from "@/components/ui/context-menu";
import { getProviderMeta } from "@/components/common";
import {
  api,
  copyText,
  type Directory,
  type FileLocation,
  type Source,
} from "@/lib/api";
import { errorText } from "@/lib/utils";

export interface DirectoryTreeProps {
  sources: Source[];
  location: FileLocation;
  onNavigate: (sourceId: string, nodeId?: string) => void;
  onScanSource?: (sourceId: string) => void;
  onWatchTarget?: (target: {
    sourceId: string;
    nodeId: string;
    path: string;
  }) => void;
  refresh?: () => Promise<void>;
}

interface TreeContextTarget {
  source: Source;
  node: Directory;
  root: boolean;
}

function makeNodeKey(sourceId: string, nodeId: string) {
  return `${sourceId}:${nodeId}`;
}

export function DirectoryTree({
  sources,
  location,
  onNavigate,
  onScanSource,
  onWatchTarget,
  refresh,
}: DirectoryTreeProps) {
  const [ancestors, setAncestors] = useState<string[]>([]);
  const [filter, setFilter] = useState("");
  const [focusedKey, setFocusedKey] = useState("");
  const { open, position, data, openMenu, closeMenu } =
    useContextMenu<TreeContextTarget>();

  const orderedSources = useMemo(() => {
    const indexed = sources.map((source, idx) => ({ source, idx }));
    indexed.sort((a, b) => {
      if (a.source.pinned !== b.source.pinned) return a.source.pinned ? -1 : 1;
      return a.idx - b.idx;
    });
    const q = filter.trim().toLowerCase();
    if (!q) return indexed;
    return indexed.filter(({ source }) => {
      const providerLabel = getProviderMeta(source.provider).label.toLowerCase();
      return (
        source.name.toLowerCase().includes(q) ||
        providerLabel.includes(q) ||
        (source.tags || []).some((t) => t.toLowerCase().includes(q))
      );
    });
  }, [sources, filter]);

  const revision =
    sources.find((s) => s.id === location.sourceId)?.lastScan || 0;

  useEffect(() => {
    let live = true;
    if (!location.sourceId) {
      setAncestors([]);
      return;
    }
    api
      .directoryPath(location.sourceId, location.nodeId)
      .then((path) => {
        if (live) setAncestors(path.map((d) => d.id));
      })
      .catch(() => {
        if (live) setAncestors([]);
      });
    return () => {
      live = false;
    };
  }, [location.sourceId, location.nodeId, revision]);

  // Keep roving focus aligned with active selection or first visible source.
  const activeKey = useMemo(() => {
    if (focusedKey) return focusedKey;
    if (location.sourceId) {
      const src = sources.find((s) => s.id === location.sourceId);
      const targetNode = location.nodeId || src?.rootId || "";
      if (src) return makeNodeKey(src.id, targetNode);
    }
    const first = orderedSources[0]?.source;
    return first ? makeNodeKey(first.id, first.rootId) : "";
  }, [focusedKey, location.sourceId, location.nodeId, sources, orderedSources]);

  useEffect(() => {
    if (!location.sourceId) return;
    const src = sources.find((s) => s.id === location.sourceId);
    if (src) {
      setFocusedKey(makeNodeKey(src.id, location.nodeId || src.rootId));
    }
  }, [location.sourceId, location.nodeId, sources]);

  const menuItems = useMemo<ContextMenuItem[]>(() => {
    if (!data) return [];
    const { source, node, root } = data;
    const items: ContextMenuItem[] = [
      {
        type: "label",
        label: root ? source.name : node.name,
      },
      {
        label: "浏览此目录",
        icon: <FolderOpen size={14} />,
        onSelect: () => onNavigate(source.id, node.id),
      },
    ];

    if (root) {
      if (source.status === "scanning") {
        items.push({
          label: "取消扫描",
          icon: <Square size={14} />,
          onSelect: () => {
            void api
              .cancelScan(source.id)
              .then(async () => {
                toast.info(`已取消扫描 “${source.name}”`);
                await refresh?.();
              })
              .catch((e) => toast.error(errorText(e)));
          },
        });
      } else {
        items.push({
          label: "立即扫描索引",
          icon: <RefreshCw size={14} />,
          onSelect: () => {
            if (onScanSource) {
              onScanSource(source.id);
            } else {
              void api
                .scanSource(source.id)
                .then(async () => {
                  toast.success(`已开始扫描 “${source.name}”`);
                  await refresh?.();
                })
                .catch((e) => toast.error(errorText(e)));
            }
          },
        });
      }
    }

    if (onWatchTarget && node.id) {
      items.push({
        label: "监控此目录",
        icon: <Radio size={14} />,
        onSelect: () =>
          onWatchTarget({
            sourceId: source.id,
            nodeId: node.id,
            path: node.path || "/",
          }),
      });
    }

    items.push({ type: "separator" });

    if (root) {
      items.push({
        label: "复制分享链接",
        icon: <Copy size={14} />,
        onSelect: () => {
          void copyText(source.url)
            .then(() => toast.success("已复制分享链接"))
            .catch((e) => toast.error(errorText(e)));
        },
      });
    } else {
      items.push({
        label: "复制目录路径",
        icon: <Copy size={14} />,
        onSelect: () => {
          void copyText(node.path)
            .then(() => toast.success("已复制目录路径"))
            .catch((e) => toast.error(errorText(e)));
        },
      });
    }

    return items;
  }, [data, onNavigate, onScanSource, onWatchTarget, refresh]);

  return (
    <div className="space-y-1.5">
      {sources.length > 6 && (
        <div className="px-0.5 pb-1">
          <div className="search-field h-7 px-2 min-w-0">
            <Search size={13} />
            <input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder="筛选来源…"
              aria-label="筛选侧边栏来源"
              className="text-xs"
            />
            {filter && (
              <button
                type="button"
                aria-label="清空来源筛选"
                onClick={() => setFilter("")}
              >
                <X size={12} />
              </button>
            )}
          </div>
        </div>
      )}
      <div className="directory-tree" role="tree" aria-label="来源目录树">
        {orderedSources.length > 0 ? (
          orderedSources.map(({ source, idx }) => (
            <TreeNode
              key={source.id}
              source={source}
              node={{
                id: source.rootId,
                name: source.name,
                path: "/",
                parentId: "",
                hasChildren: source.folders > 0,
              }}
              root
              index={idx}
              depth={0}
              location={location}
              ancestors={location.sourceId === source.id ? ancestors : []}
              activeKey={activeKey}
              onFocusKey={setFocusedKey}
              onNavigate={onNavigate}
              onContextMenu={openMenu}
            />
          ))
        ) : (
          <p className="px-2 py-4 text-center text-xs text-muted-foreground">
            没有匹配的来源
          </p>
        )}
      </div>
      <ContextMenu
        open={open}
        position={position}
        items={menuItems}
        onClose={closeMenu}
        ariaLabel="目录树操作菜单"
      />
    </div>
  );
}

function TreeNode({
  source,
  node,
  root = false,
  index,
  depth,
  location,
  ancestors,
  activeKey,
  onFocusKey,
  onNavigate,
  onContextMenu,
}: {
  source: Source;
  node: Directory;
  root?: boolean;
  index: number;
  depth: number;
  location: FileLocation;
  ancestors: string[];
  activeKey: string;
  onFocusKey: (key: string) => void;
  onNavigate: (sourceId: string, nodeId?: string) => void;
  onContextMenu: (e: MouseEvent, target: TreeContextTarget) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const [children, setChildren] = useState<Directory[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState(false);
  const [retry, setRetry] = useState(0);
  const itemRef = useRef<HTMLDivElement>(null);

  const nodeKey = makeNodeKey(source.id, node.id);
  const selected =
    location.sourceId === source.id &&
    (location.nodeId || source.rootId) === node.id;
  const isTabStop = activeKey === nodeKey;
  const ancestorKey = ancestors.join(",");

  useEffect(() => {
    if (
      ancestors.includes(node.id) &&
      node.id !== (location.nodeId || source.rootId)
    ) {
      setExpanded(true);
    }
  }, [ancestorKey, node.id, location.nodeId, source.rootId]);

  useEffect(() => {
    if (!expanded || !node.id) return;
    let live = true;
    setLoading(true);
    setError(false);
    api
      .listDirectories(source.id, node.id)
      .then((data) => {
        if (live) setChildren(data);
      })
      .catch(() => {
        if (live) setError(true);
      })
      .finally(() => {
        if (live) setLoading(false);
      });
    return () => {
      live = false;
    };
  }, [expanded, source.id, source.lastScan, node.id, retry]);

  const toggle = () => setExpanded((v) => !v);
  const label = root ? source.name : `${source.name}${node.path}`;

  const focusButton = (btn: HTMLButtonElement | null | undefined) => {
    if (!btn) return;
    const key = btn.dataset.treeKey;
    if (key) onFocusKey(key);
    btn.focus();
  };

  const keyboard = (e: KeyboardEvent<HTMLButtonElement>) => {
    if (e.key === "ArrowRight") {
      e.preventDefault();
      if (node.hasChildren && !expanded) setExpanded(true);
      else {
        const firstChild = itemRef.current?.querySelector<HTMLButtonElement>(
          '[role="group"] .tree-name',
        );
        focusButton(firstChild);
      }
      return;
    }
    if (e.key === "ArrowLeft") {
      e.preventDefault();
      if (expanded) setExpanded(false);
      else {
        const parentBtn = itemRef.current?.parentElement
          ?.closest('[role="treeitem"]')
          ?.querySelector<HTMLButtonElement>(".tree-name");
        focusButton(parentBtn);
      }
      return;
    }
    if (["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) {
      e.preventDefault();
      const buttons = Array.from(
        itemRef.current
          ?.closest('[role="tree"]')
          ?.querySelectorAll<HTMLButtonElement>(".tree-name") || [],
      );
      const i = buttons.indexOf(e.currentTarget);
      const next =
        e.key === "Home"
          ? 0
          : e.key === "End"
            ? buttons.length - 1
            : i + (e.key === "ArrowDown" ? 1 : -1);
      focusButton(buttons[next]);
    }
  };

  const hasWarning =
    root &&
    ["error", "partial"].includes(source.status) &&
    !source.errorIgnored;
  const issueLabel =
    source.status === "partial"
      ? source.error || "部分目录读取异常"
      : source.error || "来源扫描失败";

  return (
    <div
      ref={itemRef}
      role="treeitem"
      aria-level={depth + 1}
      aria-selected={selected}
      aria-expanded={node.hasChildren ? expanded : undefined}
      data-node-id={node.id}
      data-source-id={source.id}
    >
      <div
        className={`tree-row ${selected ? "selected" : ""}`}
        style={{ paddingLeft: 4 + depth * 12 }}
        onContextMenu={(e) => onContextMenu(e, { source, node, root })}
      >
        {node.hasChildren ? (
          <button
            type="button"
            className="tree-chevron"
            tabIndex={-1}
            aria-label={`${expanded ? "折叠" : "展开"} ${label}`}
            onClick={toggle}
          >
            {loading ? (
              <Loader2 size={12} className="animate-spin" />
            ) : (
              <ChevronRight size={13} className={expanded ? "expanded" : ""} />
            )}
          </button>
        ) : (
          <span className="tree-chevron-placeholder" />
        )}
        <button
          type="button"
          className="tree-name"
          tabIndex={isTabStop ? 0 : -1}
          data-tree-key={nodeKey}
          title={hasWarning ? `${label} — ${issueLabel}` : label}
          onFocus={() => onFocusKey(nodeKey)}
          onKeyDown={keyboard}
          onClick={() => onNavigate(source.id, node.id)}
        >
          {root ? (
            <span className={`source-dot dot-${index % 5}`} aria-hidden="true" />
          ) : expanded ? (
            <FolderOpen size={14} aria-hidden="true" />
          ) : (
            <Folder size={14} aria-hidden="true" />
          )}
          <span>{node.name}</span>
          {root && source.pinned && (
            <Pin
              size={11}
              className="shrink-0 text-[var(--green)]"
              aria-label="已置顶"
            />
          )}
          {root && source.status === "scanning" ? (
            <Loader2
              size={12}
              className="animate-spin shrink-0 text-[var(--status-info-fg)]"
              aria-label="正在扫描"
            />
          ) : hasWarning ? (
            <span
              className="inline-flex items-center flex-none shrink-0"
              role="img"
              title={issueLabel}
              aria-label={issueLabel}
            >
              {source.status === "partial" ? (
                <AlertTriangle
                  size={12}
                  className="text-[var(--status-warning-fg)]"
                />
              ) : (
                <CircleAlert
                  size={12}
                  className="text-[var(--status-danger-fg)]"
                />
              )}
            </span>
          ) : null}
        </button>
      </div>
      {expanded && (
        <div role="group">
          {error ? (
            <button
              type="button"
              className="tree-retry"
              style={{ marginLeft: 20 + depth * 12 }}
              onClick={() => setRetry((n) => n + 1)}
            >
              <RefreshCw size={12} />
              读取失败，重试
            </button>
          ) : (
            children.map((child) => (
              <TreeNode
                key={child.id}
                source={source}
                node={child}
                index={index}
                depth={depth + 1}
                location={location}
                ancestors={ancestors}
                activeKey={activeKey}
                onFocusKey={onFocusKey}
                onNavigate={onNavigate}
                onContextMenu={onContextMenu}
              />
            ))
          )}
        </div>
      )}
    </div>
  );
}
