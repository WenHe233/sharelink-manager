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
import { call, type Snapshot, type Watch, type Directory } from "@/lib/api";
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
  const [directory, setDirectory] = useState(
    existing?.downloadDir || snapshot.settings.downloadDir,
  );
  const [interval, setIntervalValue] = useState(
    existing?.intervalMinutes || 30,
  );
  const [includeExisting, setIncludeExisting] = useState(
    existing?.includeExisting || false,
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
    (sourceId !== existing.sourceId || nodeId !== existing.nodeId);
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
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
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
        {(!existing?.initialized || identityChanged) && (
          <label className="check-label mt-5">
            <input
              type="checkbox"
              className="checkbox"
              checked={includeExisting}
              onChange={(e) => setIncludeExisting(e.target.checked)}
            />
            同时下载目录内已有文件
          </label>
        )}
        <p className="watch-scope">
          包含子目录，新增或内容更新的文件会自动加入下载队列。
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
          <Button disabled={busy || !source?.rootId || !nodeId}>
            {busy ? <Loader2 className="animate-spin" /> : <RefreshCw />}
            {existing ? "保存" : "开始监控"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
