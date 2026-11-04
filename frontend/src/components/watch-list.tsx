import { useState } from "react";
import {
  CircleAlert,
  Loader2,
  Pause,
  Pencil,
  Play,
  Plus,
  Radio,
  RefreshCw,
  Trash2,
} from "lucide-react";
import { toast } from "sonner";
import { Badge } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { call, type Snapshot, type Watch } from "@/lib/api";
import { errorText, relative } from "@/lib/utils";

export function WatchList({
  snapshot,
  onAdd,
  onEdit,
  refresh,
  hideTitle = false,
}: {
  snapshot: Snapshot;
  onAdd: () => void;
  onEdit: (w: Watch) => void;
  refresh: () => Promise<void>;
  hideTitle?: boolean;
}) {
  const [busy, setBusy] = useState("");
  const [removing, setRemoving] = useState<Watch | null>(null);
  const action = async (w: Watch, action: string) => {
    setBusy(w.id);
    try {
      await call("WatchAction", w.id, action);
      await refresh();
      if (action === "remove") setRemoving(null);
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBusy("");
    }
  };
  return (
    <section className="watch-section">
      <div
        className={`watch-section-heading ${hideTitle ? "watch-heading-compact" : ""}`}
      >
        {!hideTitle && (
          <h2>
            <Radio size={18} />
            目录监控<span>{snapshot.watches.length}</span>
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
      <div className="content-card">
        {!snapshot.watches.length ? (
          <div className="watch-empty">暂无监控</div>
        ) : (
          snapshot.watches.map((w) => {
            const scanning =
              snapshot.sources.find((s) => s.id === w.sourceId)?.status ===
              "scanning";
            return (
              <article key={w.id} className="watch-item">
                <span className="watch-icon">
                  <Radio size={20} />
                </span>
                <div className="watch-details">
                  <div>
                    <h3 title={w.path}>
                      {w.name || w.sourceName}
                      <span> / {w.path === "/" ? "整个来源" : w.path}</span>
                    </h3>
                    <Badge
                      tone={!w.enabled ? "muted" : w.error ? "amber" : "green"}
                    >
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
                  <p title={w.downloadDir}>{w.downloadDir}</p>
                  {w.name && <p>来源：{w.sourceName}</p>}
                  <p title={w.pattern}>
                    {w.pattern
                      ? `${w.useRegex ? "正则" : "关键词"}匹配${w.matchTarget === "path" ? "路径" : "文件名"}：${w.pattern.replace(/\n/g, "；")}`
                      : "下载全部新增或更新文件"}
                  </p>
                  <p title={w.pathTemplate || snapshot.settings.pathTemplate}>
                    路径：{w.pathTemplate || "跟随全局设置"}
                  </p>
                  <div className="watch-meta">
                    <span>
                      {w.intervalMinutes < 60
                        ? `每 ${w.intervalMinutes} 分钟`
                        : `每 ${w.intervalMinutes / 60} 小时`}
                    </span>
                    <span>
                      {w.lastCheck
                        ? `上次检查 ${relative(w.lastCheck)}`
                        : "等待首次检查"}
                    </span>
                    <span>已加入 {w.totalAdded} 个下载</span>
                  </div>
                  {w.error && w.enabled && (
                    <div className="watch-error">
                      <CircleAlert size={13} />
                      {w.error}
                    </div>
                  )}
                </div>
                <div className="watch-actions">
                  <Button
                    variant="ghost"
                    size="icon"
                    title="立即检查"
                    aria-label={`检查监控 ${w.id}`}
                    disabled={busy === w.id || !w.enabled || scanning}
                    onClick={() => void action(w, "scan")}
                  >
                    <RefreshCw className={scanning ? "animate-spin" : ""} />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    title={w.enabled ? "暂停监控" : "继续监控"}
                    aria-label={`${w.enabled ? "暂停" : "继续"}监控 ${w.id}`}
                    disabled={busy === w.id}
                    onClick={() =>
                      void action(w, w.enabled ? "pause" : "resume")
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
                    title="编辑监控"
                    aria-label={`编辑监控 ${w.id}`}
                    onClick={() => onEdit(w)}
                  >
                    <Pencil />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    title="移除监控"
                    aria-label={`移除监控 ${w.id}`}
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
      <Dialog
        open={!!removing}
        onOpenChange={(open) => {
          if (!open) setRemoving(null);
        }}
        title="移除目录监控"
        description="已加入队列的下载任务会保留。"
      >
        <div className="dialog-footer justify-end">
          <Button variant="outline" onClick={() => setRemoving(null)}>
            取消
          </Button>
          <Button
            variant="destructive"
            disabled={!!removing && busy === removing.id}
            onClick={() => removing && void action(removing, "remove")}
          >
            移除监控
          </Button>
        </div>
      </Dialog>
    </section>
  );
}
