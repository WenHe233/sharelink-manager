import { useEffect, useRef, useState } from "react";
import type { KeyboardEvent } from "react";
import {
  ChevronRight,
  Folder,
  FolderOpen,
  Loader2,
  RefreshCw,
} from "lucide-react";
import {
  call,
  type Directory,
  type FileLocation,
  type Source,
} from "@/lib/api";

export function DirectoryTree({
  sources,
  location,
  onNavigate,
}: {
  sources: Source[];
  location: FileLocation;
  onNavigate: (sourceId: string, nodeId?: string) => void;
}) {
  const [ancestors, setAncestors] = useState<string[]>([]);
  const revision =
    sources.find((s) => s.id === location.sourceId)?.lastScan || 0;
  useEffect(() => {
    let live = true;
    if (!location.sourceId) {
      setAncestors([]);
      return;
    }
    call<Directory[]>("DirectoryPath", location.sourceId, location.nodeId)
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
  return (
    <div className="directory-tree" role="tree" aria-label="来源目录树">
      {sources.map((source, index) => (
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
          index={index}
          depth={0}
          location={location}
          ancestors={location.sourceId === source.id ? ancestors : []}
          onNavigate={onNavigate}
        />
      ))}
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
  onNavigate,
}: {
  source: Source;
  node: Directory;
  root?: boolean;
  index: number;
  depth: number;
  location: FileLocation;
  ancestors: string[];
  onNavigate: (sourceId: string, nodeId?: string) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const [children, setChildren] = useState<Directory[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState(false);
  const [retry, setRetry] = useState(0);
  const itemRef = useRef<HTMLDivElement>(null);
  const selected =
    location.sourceId === source.id &&
    (location.nodeId || source.rootId) === node.id;
  const ancestorKey = ancestors.join(",");
  useEffect(() => {
    if (
      ancestors.includes(node.id) &&
      node.id !== (location.nodeId || source.rootId)
    )
      setExpanded(true);
  }, [ancestorKey, node.id, location.nodeId, source.rootId]);
  useEffect(() => {
    if (!expanded || !node.id) return;
    let live = true;
    setLoading(true);
    setError(false);
    call<Directory[]>("ListDirectories", source.id, node.id)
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
  const toggle = () => setExpanded(!expanded);
  const label = root ? source.name : `${source.name}/${node.path}`;
  const keyboard = (e: KeyboardEvent) => {
    if (e.key === "ArrowRight") {
      e.preventDefault();
      if (node.hasChildren && !expanded) setExpanded(true);
      else
        itemRef.current
          ?.querySelector<HTMLButtonElement>('[role="group"] .tree-name')
          ?.focus();
    }
    if (e.key === "ArrowLeft") {
      e.preventDefault();
      if (expanded) setExpanded(false);
      else
        itemRef.current?.parentElement
          ?.closest('[role="treeitem"]')
          ?.querySelector<HTMLButtonElement>(".tree-name")
          ?.focus();
    }
    if (["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) {
      e.preventDefault();
      const buttons = Array.from(
        itemRef.current
          ?.closest('[role="tree"]')
          ?.querySelectorAll<HTMLButtonElement>(".tree-name") || [],
      );
      const i = buttons.indexOf(e.currentTarget as HTMLButtonElement);
      const next =
        e.key === "Home"
          ? 0
          : e.key === "End"
            ? buttons.length - 1
            : i + (e.key === "ArrowDown" ? 1 : -1);
      buttons[next]?.focus();
    }
  };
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
      >
        {node.hasChildren ? (
          <button
            className="tree-chevron"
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
          className="tree-name"
          title={label}
          onKeyDown={keyboard}
          onClick={() => onNavigate(source.id, node.id)}
        >
          {root ? (
            <span className={`source-dot dot-${index % 5}`} />
          ) : expanded ? (
            <FolderOpen size={14} />
          ) : (
            <Folder size={14} />
          )}
          <span>{node.name}</span>
          {root && source.status === "scanning" ? (
            <Loader2 size={11} className="animate-spin" />
          ) : root &&
            ["error", "partial"].includes(source.status) &&
            !source.errorIgnored ? (
            <span className="error-dot" />
          ) : null}
        </button>
      </div>
      {expanded && (
        <div role="group">
          {error ? (
            <button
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
                onNavigate={onNavigate}
              />
            ))
          )}
        </div>
      )}
    </div>
  );
}
