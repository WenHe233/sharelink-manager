import { useState } from "react";
import {
  ArrowDownToLine,
  Check,
  CircleAlert,
  CircleCheck,
  FolderOpen,
  Gauge,
  Loader2,
  Pause,
  Play,
  RotateCw,
  Trash2,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Badge, Empty, FileIcon, SectionHeading } from "@/components/common";
import { call, type Download, type Snapshot } from "@/lib/api";
import { bytes, date, errorText } from "@/lib/utils";

const statuses: Record<string, string> = {
  queued: "等待下载",
  retry_wait: "等待重试",
  downloading: "下载中",
  verifying: "正在校验",
  paused: "已暂停",
  completed: "已完成",
  failed: "下载失败",
  canceled: "已取消",
};
function category(name: string) {
  const ext = name.split(".").pop()?.toLowerCase();
  if (["mp4", "mkv", "mov", "avi"].includes(ext || "")) return "video";
  if (["zip", "7z", "rar"].includes(ext || "")) return "archive";
  if (["jpg", "png", "webp", "gif"].includes(ext || "")) return "image";
  if (["mp3", "flac", "wav"].includes(ext || "")) return "audio";
  return "document";
}

function retryWait(d: Download) {
  const seconds = Math.max(
    0,
    Math.ceil(Math.max(d.nextRetryAt, d.retryNotBefore) - Date.now() / 1000),
  );
  if (!seconds) return "已到期，等待空闲下载位置";
  return seconds < 60
    ? `${seconds} 秒后到期`
    : `${Math.ceil(seconds / 60)} 分钟内到期`;
}

export function DownloadsView({
  snapshot,
  refresh,
  onBrowse,
}: {
  snapshot: Snapshot;
  refresh: () => Promise<void>;
  onBrowse: () => void;
}) {
  const [tab, setTab] = useState("all");
  const [removing, setRemoving] = useState<Download | null>(null);
  const [busy, setBusy] = useState<string[]>([]);
  const active = snapshot.downloads.filter((d) =>
    ["queued", "downloading", "verifying", "paused", "retry_wait"].includes(
      d.status,
    ),
  );
  const completed = snapshot.downloads.filter((d) => d.status === "completed");
  const failed = snapshot.downloads.filter((d) => d.status === "failed");
  const totalSpeed = snapshot.downloads.reduce(
    (sum, d) => sum + (d.status === "downloading" ? d.speed : 0),
    0,
  );
  const jobs = snapshot.downloads.filter(
    (d) =>
      tab === "all" ||
      (tab === "active" && active.includes(d)) ||
      (tab === "completed" && d.status === "completed") ||
      (tab === "failed" && d.status === "failed"),
  );
  const action = async (id: string, action: string) => {
    setBusy((b) => [...b, id]);
    try {
      await call("DownloadAction", id, action);
      await refresh();
      if (action === "remove") {
        setRemoving(null);
        toast.success("已移除任务记录");
      }
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBusy((b) => b.filter((x) => x !== id));
    }
  };
  const openFolder = async (id = "") => {
    try {
      await call("OpenDownloadFolder", id);
    } catch (e) {
      toast.error(errorText(e));
    }
  };
  const pauseAll = async () => {
    try {
      await call("PauseAll");
      await refresh();
      toast.success("已暂停全部下载");
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  return (
    <>
      <SectionHeading title="下载队列">
        <Button
          variant="outline"
          disabled={!active.some((d) => d.status !== "paused")}
          onClick={() => void pauseAll()}
        >
          <Pause />
          全部暂停
        </Button>
        <Button onClick={() => void openFolder()}>
          <FolderOpen />
          打开下载目录
        </Button>
      </SectionHeading>
      <div className="download-stats">
        <div>
          <span className="download-stat-icon">
            <ArrowDownToLine size={20} />
          </span>
          <section>
            <span>进行中的任务</span>
            <strong>
              {active.length}
              <small> 个</small>
            </strong>
          </section>
        </div>
        <div>
          <span className="download-stat-icon">
            <Gauge size={20} />
          </span>
          <section>
            <span>当前下载速度</span>
            <strong>
              {bytes(totalSpeed)}
              <small> /s</small>
            </strong>
          </section>
        </div>
        <div>
          <span className="download-stat-icon">
            <CircleCheck size={20} />
          </span>
          <section>
            <span>已完成</span>
            <strong>
              {completed.length}
              <small> 个文件</small>
            </strong>
          </section>
        </div>
      </div>
      <section className="content-card downloads-panel">
        <div className="download-tabs">
          {[
            { id: "all", label: "全部任务", count: snapshot.downloads.length },
            { id: "active", label: "进行中", count: active.length },
            { id: "completed", label: "已完成", count: completed.length },
            { id: "failed", label: "失败", count: failed.length },
          ].map((t) => (
            <button
              key={t.id}
              className={tab === t.id ? "active" : ""}
              onClick={() => setTab(t.id)}
            >
              {t.label}
              <span>{t.count}</span>
            </button>
          ))}
        </div>
        {!jobs.length ? (
          <Empty
            icon={<ArrowDownToLine size={28} />}
            title={tab === "all" ? "下载队列还是空的" : "没有这类下载任务"}
            action={
              tab === "all" ? (
                <Button variant="outline" onClick={onBrowse}>
                  去文件库选择
                </Button>
              ) : (
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => setTab("all")}
                >
                  查看全部
                </Button>
              )
            }
          />
        ) : (
          <div className="download-list">
            {jobs.map((d) => {
              const working =
                d.status === "downloading" || d.status === "verifying";
              const percent = d.size
                ? Math.min(100, (d.done / d.size) * 100)
                : d.status === "completed"
                  ? 100
                  : 0;
              return (
                <article className="download-item" key={d.id}>
                  <FileIcon category={category(d.name)} large />
                  <div className="download-item-main">
                    <div className="download-item-title">
                      <h3 title={d.name}>{d.name}</h3>
                      <Badge
                        tone={
                          d.status === "completed"
                            ? "green"
                            : d.status === "failed"
                              ? "red"
                              : working
                                ? "blue"
                                : "muted"
                        }
                      >
                        {working && (
                          <Loader2 size={11} className="animate-spin" />
                        )}
                        {d.status === "completed" && <Check size={11} />}
                        {statuses[d.status] || d.status}
                      </Badge>
                    </div>
                    <p className="download-path" title={d.path}>
                      {d.sourceName}
                      <Chevron />
                      {d.path}
                    </p>
                    <p
                      className="download-local-path"
                      title={`${d.directory}\\${d.relativePath}`}
                    >
                      保存到：{d.directory.replace(/[\\/]+$/, "")}\
                      {d.relativePath}
                    </p>
                    <div
                      className={`progress-track ${d.status === "failed" ? "progress-error" : ""} ${d.status === "paused" ? "progress-paused" : ""}`}
                      role="progressbar"
                      aria-label={`${d.name} 下载进度`}
                      aria-valuenow={Math.round(percent)}
                      aria-valuemin={0}
                      aria-valuemax={100}
                    >
                      <div style={{ width: `${percent}%` }} />
                    </div>
                    <div className="download-meta">
                      <span>
                        {bytes(d.done)} / {bytes(d.size)}
                        {working &&
                          ` · ${d.status === "verifying" ? "正在校验完整性" : bytes(d.speed) + "/s"}`}
                      </span>
                      <span>
                        {d.status === "completed"
                          ? date(d.updated)
                          : `${percent.toFixed(1)}%`}
                      </span>
                    </div>
                    {d.status === "completed" && d.verification && (
                      <p className="verification-note">
                        校验：{d.verification}
                      </p>
                    )}
                    {d.error && (
                      <div className="download-error">
                        <CircleAlert size={13} />
                        <span>{d.error}</span>
                      </div>
                    )}
                    {d.status === "retry_wait" && (
                      <p className="retry-note" aria-live="polite">
                        {d.retryCount
                          ? `等待第 ${d.retryCount} / ${snapshot.settings.retryLimit} 次自动重试`
                          : "等待服务端允许下载"}
                        ，{retryWait(d)}
                        。下次尝试：
                        {new Date(
                          Math.max(d.nextRetryAt, d.retryNotBefore) * 1000,
                        ).toLocaleString("zh-CN", { hour12: false })}
                      </p>
                    )}
                    {d.status === "failed" &&
                      d.retryCount >= snapshot.settings.retryLimit &&
                      [
                        "network",
                        "timeout",
                        "server",
                        "throttled",
                        "quota",
                      ].includes(d.errorKind) && (
                        <p className="retry-note">
                          已达到自动重试次数上限，可手动重试。
                        </p>
                      )}
                  </div>
                  <div className="download-actions">
                    {working ||
                    d.status === "queued" ||
                    d.status === "retry_wait" ? (
                      <>
                        <Button
                          variant="outline"
                          size="icon"
                          aria-label={`暂停 ${d.name}`}
                          title="暂停下载"
                          disabled={busy.includes(d.id)}
                          onClick={() => void action(d.id, "pause")}
                        >
                          <Pause />
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon"
                          aria-label={`取消 ${d.name}`}
                          title="取消任务，保留进度"
                          disabled={busy.includes(d.id)}
                          onClick={() => void action(d.id, "cancel")}
                        >
                          <X />
                        </Button>
                      </>
                    ) : d.status === "completed" ? (
                      <Button
                        variant="outline"
                        size="icon"
                        title="打开文件所在目录"
                        aria-label={`打开 ${d.name} 所在目录`}
                        onClick={() => void openFolder(d.id)}
                      >
                        <FolderOpen />
                      </Button>
                    ) : (
                      <Button
                        variant="outline"
                        size="icon"
                        aria-label={`继续 ${d.name}`}
                        title={d.status === "failed" ? "重试下载" : "继续下载"}
                        disabled={busy.includes(d.id)}
                        onClick={() => void action(d.id, "resume")}
                      >
                        {d.status === "failed" ? <RotateCw /> : <Play />}
                      </Button>
                    )}
                    {!working &&
                      d.status !== "queued" &&
                      d.status !== "retry_wait" && (
                        <Button
                          variant="ghost"
                          size="icon"
                          title="移除任务"
                          aria-label={`移除 ${d.name} 任务`}
                          onClick={() => setRemoving(d)}
                        >
                          <Trash2 />
                        </Button>
                      )}
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>
      <Dialog
        open={!!removing}
        onOpenChange={(open) => {
          if (!open) setRemoving(null);
        }}
        title="移除下载任务"
        description={
          removing?.status === "completed"
            ? "移除这条下载记录，已下载的文件会保留。"
            : "移除任务并删除它尚未完成的临时文件。下次下载将从头开始。"
        }
      >
        <div className="dialog-footer justify-end">
          <Button variant="outline" onClick={() => setRemoving(null)}>
            取消
          </Button>
          <Button
            variant="destructive"
            disabled={!!removing && busy.includes(removing.id)}
            onClick={() => removing && void action(removing.id, "remove")}
          >
            <Trash2 />
            移除任务
          </Button>
        </div>
      </Dialog>
    </>
  );
}
function Chevron() {
  return <span className="download-path-divider">/</span>;
}
