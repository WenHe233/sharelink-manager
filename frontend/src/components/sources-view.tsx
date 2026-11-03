import { useState } from "react";
import {
  ArrowDownToLine,
  ArrowRight,
  CalendarClock,
  Copy,
  ExternalLink,
  File,
  FolderOpen,
  Link2,
  Loader2,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
  EyeOff,
  Info,
  Radio,
  KeyRound,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { WatchDialog, type WatchTarget } from "@/components/watch-dialog";
import { WatchList } from "@/components/watch-list";
import { SourceIssueDialog } from "@/components/source-issue-dialog";
import { SourcePasswordDialog } from "@/components/source-password-dialog";
import {
  Empty,
  SectionHeading,
  SourceStatus,
  ProviderBadge,
} from "@/components/common";
import {
  call,
  copyText,
  type Snapshot,
  type Source,
  type Watch,
} from "@/lib/api";
import { bytes, count, errorText, relative } from "@/lib/utils";

export function SourcesView({
  snapshot,
  onAdd,
  onBrowse,
  refresh,
}: {
  snapshot: Snapshot;
  onAdd: () => void;
  onBrowse: (id: string, nodeId?: string) => void;
  refresh: () => Promise<void>;
}) {
  const [passwordSource, setPasswordSource] = useState<Source | null>(null);
  const [editing, setEditing] = useState<Source | null>(null);
  const [removing, setRemoving] = useState<Source | null>(null);
  const [busy, setBusy] = useState(false);
  const [localError, setLocalError] = useState("");
  const [notice, setNotice] = useState<Source | null>(null);
  const [watchTarget, setWatchTarget] = useState<WatchTarget | null>(null);
  const [watchEditing, setWatchEditing] = useState<Watch | undefined>();
  const watchSource = (source: Source) => {
    setWatchEditing(undefined);
    setWatchTarget({ sourceId: source.id, nodeId: source.rootId, path: "/" });
  };
  const action = async (name: string, ...args: unknown[]) => {
    try {
      await call(name, ...args);
      await refresh();
    } catch (e) {
      toast.error(errorText(e));
    }
  };
  const edit = async () => {
    if (!editing) return;
    setBusy(true);
    setLocalError("");
    try {
      await call(
        "UpdateSource",
        editing.id,
        editing.name,
        editing.url,
        editing.autoScan,
      );
      setEditing(null);
      await refresh();
      toast.success("来源已保存");
    } catch (e) {
      setLocalError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  const remove = async () => {
    if (!removing) return;
    setBusy(true);
    try {
      await call("RemoveSource", removing.id);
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
      const path = await call<string>("ExportSources");
      if (path) toast.success("来源链接已导出");
    } catch (e) {
      toast.error(errorText(e));
    }
  };
  const scanning = snapshot.sources.some((s) => s.status === "scanning");

  return (
    <>
      <SectionHeading title="分享来源">
        <Button
          variant="outline"
          onClick={() => void exportLinks()}
          disabled={!snapshot.sources.length}
        >
          <ArrowDownToLine />
          导出链接
        </Button>
        <Button onClick={onAdd}>
          <Plus />
          添加来源
        </Button>
      </SectionHeading>
      <div className="sources-summary">
        <div>
          <span className="summary-icon">
            <Link2 size={20} />
          </span>
          <div>
            <strong>{snapshot.sources.length} 个分享来源</strong>
            <p>
              {snapshot.sources.filter((s) => s.status === "ready").length}{" "}
              个已更新，
              {
                snapshot.sources.filter(
                  (s) =>
                    ["error", "partial"].includes(s.status) && !s.errorIgnored,
                ).length
              }{" "}
              个需要检查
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
            onClick={() => void action("ScanSource", "")}
          >
            <RefreshCw className={scanning ? "animate-spin" : ""} />
            更新全部
          </Button>
        </div>
      </div>
      {!snapshot.sources.length ? (
        <div className="content-card">
          <Empty
            icon={<Link2 size={28} />}
            title="还没有分享来源"
            action={
              <Button onClick={onAdd}>
                <Plus />
                添加来源
              </Button>
            }
          />
        </div>
      ) : (
        <div className="source-grid">
          {snapshot.sources.map((source, index) => (
            <article className="source-card" key={source.id}>
              <div className="source-card-header">
                <span className={`source-card-icon source-bg-${index % 5}`}>
                  <FolderOpen size={23} strokeWidth={1.6} />
                </span>
                <SourceStatus
                  status={source.status}
                  ignored={source.errorIgnored}
                />
              </div>
              <ProviderBadge provider={source.provider} />
              <h2 title={source.name}>{source.name}</h2>
              <div className="source-link">
                {source.provider === "onedrive_share"
                  ? new URL(source.url).hostname
                  : `mega.nz/folder/${source.id}`}
                <button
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
                {source.provider === "onedrive_share" && (
                  <button
                    title="分享密码"
                    aria-label={`填写 ${source.name} 分享密码`}
                    disabled={source.status === "scanning"}
                    onClick={() => setPasswordSource(source)}
                  >
                    <KeyRound size={13} />
                  </button>
                )}
              </div>
              <div className="source-card-stats">
                <span>
                  <File size={14} />
                  <b>{count(source.files)}</b> 个文件
                </span>
                <span>{bytes(source.bytes)}</span>
              </div>
              {source.error && !source.errorIgnored ? (
                <div className="source-error">
                  <span>{source.error}</span>
                  <div className="source-error-actions">
                    <button onClick={() => setNotice(source)}>
                      <Info size={12} />
                      详情
                    </button>
                    <button
                      onClick={() =>
                        void action("IgnoreSourceError", source.id, true)
                      }
                    >
                      <EyeOff size={12} />
                      忽略此提示
                    </button>
                  </div>
                </div>
              ) : (
                <div className="source-scan-note">
                  <span className="online-dot" />
                  {source.lastScan
                    ? `上次更新 ${relative(source.lastScan)}`
                    : source.status === "scanning"
                      ? "正在读取文件名与目录结构…"
                      : "等待首次扫描"}
                  {!source.autoScan && (
                    <span className="manual-tag">仅手动</span>
                  )}
                  {source.errorIgnored && source.error && (
                    <button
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
                    aria-label={`监控 ${source.name}`}
                    title="监控整个来源"
                    disabled={!source.rootId}
                    onClick={() => watchSource(source)}
                  >
                    <Radio />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label={`更新 ${source.name}`}
                    title="更新索引"
                    disabled={source.status === "scanning"}
                    onClick={() => void action("ScanSource", source.id)}
                  >
                    <RefreshCw
                      className={
                        source.status === "scanning" ? "animate-spin" : ""
                      }
                    />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label={`编辑 ${source.name}`}
                    title="编辑来源"
                    disabled={source.status === "scanning"}
                    onClick={() => {
                      setEditing({ ...source });
                      setLocalError("");
                    }}
                  >
                    <Pencil />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label={`打开 ${source.name} 分享`}
                    title="打开分享"
                    onClick={() => void action("OpenSource", source.id)}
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
          ))}
          <button className="add-source-card" onClick={onAdd}>
            <span>
              <Plus size={25} />
            </span>
            <strong>添加更多来源</strong>
          </button>
        </div>
      )}
      {passwordSource && (
        <SourcePasswordDialog
          source={passwordSource}
          onClose={() => setPasswordSource(null)}
          refresh={refresh}
        />
      )}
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
      <Dialog
        open={!!editing}
        onOpenChange={(open) => {
          if (!open && !busy) setEditing(null);
        }}
        title="编辑分享来源"
      >
        {editing && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void edit();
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
            <label className="field-label mt-5" htmlFor="edit-link">
              完整分享链接
            </label>
            <textarea
              className="input text-sm"
              rows={3}
              id="edit-link"
              value={editing.url}
              onChange={(e) => setEditing({ ...editing, url: e.target.value })}
              required
              spellCheck={false}
            />
            <label className="check-label mt-5">
              <input
                type="checkbox"
                checked={editing.autoScan}
                onChange={(e) =>
                  setEditing({ ...editing, autoScan: e.target.checked })
                }
              />
              允许自动扫描此来源
            </label>
            {localError && <p className="inline-error">{localError}</p>}
            <div className="dialog-footer justify-end">
              <Button
                type="button"
                variant="outline"
                disabled={busy}
                onClick={() => setEditing(null)}
              >
                取消
              </Button>
              <Button disabled={busy} type="submit">
                {busy && <Loader2 className="animate-spin" />}保存
              </Button>
            </div>
          </form>
        )}
      </Dialog>
      <Dialog
        open={!!removing}
        onOpenChange={(open) => {
          if (!open && !busy) setRemoving(null);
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
            onClick={() => void remove()}
          >
            {busy ? <Loader2 className="animate-spin" /> : <Trash2 />}移除来源
          </Button>
        </div>
      </Dialog>
    </>
  );
}
