import { useEffect, useState } from "react";
import {
  ChevronRight,
  Folder,
  FolderOpen,
  Loader2,
  RefreshCw,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import { PathTemplateField } from "@/components/path-template-field";
import {
  call,
  type Snapshot,
  type Watch,
  type Directory,
  type WatchPreview,
} from "@/lib/api";
import { errorText } from "@/lib/utils";

export type WatchTarget = { sourceId: string; nodeId: string; path: string };
export function WatchDialog({
  snapshot,
  target,
  existing,
  onClose,
  onSaved,
}: {
  snapshot: Snapshot;
  target: WatchTarget;
  existing?: Watch;
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const [sourceId, setSourceId] = useState(target.sourceId);
  const [nodeId, setNodeId] = useState(target.nodeId);
  const [path, setPath] = useState(target.path);
  const [name, setName] = useState(existing?.name || "");
  const [pattern, setPattern] = useState(existing?.pattern || "");
  const [useRegex, setUseRegex] = useState(existing?.useRegex || false);
  const [matchTarget, setMatchTarget] = useState<"name" | "path">(
    existing?.matchTarget || "name",
  );
  const [pathTemplate, setPathTemplate] = useState(
    existing?.pathTemplate || "",
  );
  const [pathValid, setPathValid] = useState(false);
  const [preview, setPreview] = useState<WatchPreview | null>(null);
  const [previewError, setPreviewError] = useState("");
  const [directory, setDirectory] = useState(
    existing?.downloadDir || snapshot.settings.downloadDir,
  );
  const [interval, setIntervalValue] = useState(
    existing?.intervalMinutes || 30,
  );
  const [includeExisting, setIncludeExisting] = useState(
    existing?.initialized ? false : existing?.includeExisting || false,
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [picker, setPicker] = useState(false);
  const [crumbs, setCrumbs] = useState<
    { id: string; name: string; path: string }[]
  >([]);
  const [children, setChildren] = useState<Directory[]>([]);
  const [loading, setLoading] = useState(false);
  const [filter, setFilter] = useState("");
  const source = snapshot.sources.find((s) => s.id === sourceId);
  const parent = crumbs.at(-1)?.id || source?.rootId || "";
  const identityChanged =
    !!existing &&
    (sourceId !== existing.sourceId ||
      nodeId !== existing.nodeId ||
      pattern.trim() !== existing.pattern ||
      useRegex !== existing.useRegex ||
      matchTarget !== existing.matchTarget);
  useEffect(() => {
    let live = true;
    setPreview(null);
    setPreviewError("");
    const timer = setTimeout(() => {
      call<WatchPreview>("PreviewWatch", {
        sourceId,
        nodeId,
        pattern,
        useRegex,
        matchTarget,
      })
        .then((value) => {
          if (live) setPreview(value);
        })
        .catch((e) => {
          if (live) setPreviewError(errorText(e));
        });
    }, 350);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [sourceId, nodeId, pattern, useRegex, matchTarget, source?.lastScan]);
  useEffect(() => {
    if (!picker || !sourceId || !parent) return;
    let live = true;
    setLoading(true);
    setError("");
    call<Directory[]>("ListDirectories", sourceId, parent)
      .then((d) => {
        if (live) setChildren(d);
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
  }, [picker, sourceId, parent]);
  const choose = async () => {
    try {
      const value = await call<string>("ChooseDownloadDirectory");
      if (value) setDirectory(value);
    } catch (e) {
      setError(errorText(e));
    }
  };
  const save = async () => {
    setBusy(true);
    setError("");
    try {
      await call("SaveWatch", {
        ...existing,
        id: existing?.id || "",
        sourceId,
        nodeId,
        path,
        name,
        pattern,
        useRegex,
        matchTarget,
        pathTemplate,
        downloadDir: directory,
        intervalMinutes: interval,
        enabled: existing?.enabled ?? true,
        includeExisting,
      });
      await onSaved();
      toast.success(existing ? "监控已保存" : "已添加目录监控");
      onClose();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
      title={existing ? "编辑目录监控" : "添加目录监控"}
      className="watch-editor-dialog"
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <label className="field-label" htmlFor="watch-name">
          监控名称 <span>选填</span>
        </label>
        <input
          id="watch-name"
          className="input"
          value={name}
          maxLength={120}
          placeholder="例如：每周教程"
          onChange={(e) => setName(e.target.value)}
        />
        <label className="field-label" htmlFor="watch-source">
          分享来源
        </label>
        <Select
          id="watch-source"
          label="监控来源"
          value={sourceId}
          onValueChange={(id) => {
            const s = snapshot.sources.find((s) => s.id === id)!;
            setSourceId(id);
            setNodeId(s.rootId);
            setPath("/");
            setCrumbs([]);
            setFilter("");
          }}
          options={snapshot.sources.map((s) => ({
            value: s.id,
            label: s.name,
            disabled: !s.rootId,
          }))}
          className="w-full"
        />
        <label className="field-label mt-5">监控目录</label>
        <Button
          type="button"
          variant="outline"
          className="watch-folder-button"
          onClick={() => {
            setPicker(!picker);
            setCrumbs([]);
            setFilter("");
          }}
        >
          <FolderOpen />
          <span>{path === "/" ? "整个来源" : path}</span>
          <ChevronRight />
        </Button>
        {picker && (
          <div className="directory-picker">
            <div className="directory-picker-crumbs">
              <button
                type="button"
                onClick={() => {
                  setCrumbs([]);
                  setFilter("");
                }}
              >
                根目录
              </button>
              {crumbs.map((c, i) => (
                <span key={c.id}>
                  <ChevronRight size={12} />
                  <button
                    type="button"
                    onClick={() => {
                      setCrumbs(crumbs.slice(0, i + 1));
                      setFilter("");
                    }}
                  >
                    {c.name}
                  </button>
                </span>
              ))}
            </div>
            <input
              className="input"
              aria-label="筛选子目录"
              placeholder="筛选子目录"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
            />
            <div className="directory-picker-list">
              {loading ? (
                <Loader2 className="animate-spin" size={18} />
              ) : (
                children
                  .filter((d) =>
                    d.name.toLowerCase().includes(filter.toLowerCase()),
                  )
                  .map((d) => (
                    <button
                      type="button"
                      key={d.id}
                      onClick={() => {
                        setCrumbs([
                          ...crumbs,
                          { id: d.id, name: d.name, path: d.path },
                        ]);
                        setFilter("");
                      }}
                    >
                      <Folder size={16} />
                      <span>{d.name}</span>
                      <ChevronRight size={13} />
                    </button>
                  ))
              )}
              {!loading && !children.length && (
                <span className="muted">没有子目录</span>
              )}
            </div>
            <Button
              type="button"
              size="sm"
              onClick={() => {
                setNodeId(parent);
                setPath(crumbs.at(-1)?.path || "/");
                setPicker(false);
              }}
            >
              选择当前目录
            </Button>
          </div>
        )}
        <div className="setting-row">
          <label htmlFor="watch-interval">检查间隔</label>
          <Select
            id="watch-interval"
            label="检查间隔"
            value={String(interval)}
            onValueChange={(v) => setIntervalValue(Number(v))}
            options={[1, 5, 15, 30, 60, 360, 720, 1440].map((n) => ({
              value: String(n),
              label: n < 60 ? `每 ${n} 分钟` : `每 ${n / 60} 小时`,
            }))}
          />
        </div>
        <section className="watch-filter-section">
          <div className="filter-heading">
            <label className="field-label" htmlFor="watch-pattern">
              下载筛选
            </label>
            <label className="check-label">
              <input
                type="checkbox"
                className="checkbox"
                checked={useRegex}
                onChange={(e) => setUseRegex(e.target.checked)}
              />
              使用正则表达式
            </label>
          </div>
          <textarea
            id="watch-pattern"
            className="input"
            rows={2}
            value={pattern}
            maxLength={4096}
            spellCheck={false}
            onChange={(e) => setPattern(e.target.value)}
            placeholder={
              useRegex
                ? "例如：(?i)\\.(mp4|mkv)$"
                : "每行一个关键词，例如：教程"
            }
            aria-describedby="watch-pattern-help"
          />
          <div className="filter-target">
            <label htmlFor="watch-match-target">匹配范围</label>
            <Select
              id="watch-match-target"
              label="匹配范围"
              value={matchTarget}
              onValueChange={(v) => setMatchTarget(v as "name" | "path")}
              options={[
                { value: "name", label: "文件名" },
                { value: "path", label: "分享内相对路径" },
              ]}
            />
          </div>
          <p className="field-help" id="watch-pattern-help">
            {useRegex
              ? "留空匹配全部。正则默认区分大小写，添加 (?i) 可忽略大小写；不支持环视和反向引用。"
              : "留空匹配全部；包含任一行关键词即可，忽略大小写。空格属于关键词本身。"}
          </p>
          <div className="match-preview" aria-live="polite">
            {previewError ? (
              <p className="inline-error" role="alert">
                {previewError}
              </p>
            ) : preview ? (
              <>
                <strong>
                  当前索引匹配 {preview.matched} / {preview.total} 个文件
                </strong>
                {!!preview.samples.length && (
                  <ul>
                    {preview.samples.map((file) => (
                      <li key={file.id} title={file.path}>
                        {file.path}
                      </li>
                    ))}
                  </ul>
                )}
                <small>
                  {preview.matched > 5 ? "仅显示前 5 个。" : ""}
                  预览包含已有文件，实际入队还会检查基线与下载记录。
                </small>
              </>
            ) : (
              <span>正在检查筛选条件…</span>
            )}
          </div>
        </section>
        <label className="field-label" htmlFor="watch-download">
          下载目录
        </label>
        <div className="directory-field">
          <input
            id="watch-download"
            className="input"
            value={directory}
            onChange={(e) => setDirectory(e.target.value)}
            required
          />
          <Button
            type="button"
            variant="outline"
            onClick={() => void choose()}
            aria-label="选择监控下载目录"
          >
            <FolderOpen />
          </Button>
        </div>
        <PathTemplateField
          id="watch-template"
          value={pathTemplate}
          onChange={setPathTemplate}
          directory={directory}
          inherited={snapshot.settings.pathTemplate}
          watchName={
            name ||
            (path === "/" ? source?.name : path.split("/").at(-1)) ||
            "监控目录"
          }
          onValid={setPathValid}
        />
        {(!existing?.initialized || identityChanged) && (
          <label className="check-label mt-5">
            <input
              type="checkbox"
              className="checkbox"
              checked={includeExisting}
              onChange={(e) => setIncludeExisting(e.target.checked)}
            />
            同时下载当前匹配的已有文件
          </label>
        )}
        <p className="watch-scope">
          {identityChanged
            ? "监控目标或筛选条件已修改，保存后重新建立基线。"
            : "包含全部子目录。"}
          未勾选下载已有文件时，首次仅建立基线；之后新增或内容更新且匹配的文件会自动下载。
        </p>
        {error && (
          <p className="inline-error" role="alert">
            {error}
          </p>
        )}
        <div className="dialog-footer justify-end">
          <Button
            type="button"
            variant="outline"
            onClick={onClose}
            disabled={busy}
          >
            取消
          </Button>
          <Button
            disabled={
              busy ||
              !source?.rootId ||
              !nodeId ||
              !pathValid ||
              !preview ||
              !!previewError
            }
          >
            {busy ? <Loader2 className="animate-spin" /> : <RefreshCw />}
            {existing ? "保存" : "开始监控"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
