import { useEffect, useState } from "react";
import { Loader2, MonitorDown, LogOut } from "lucide-react";
import { api, type Snapshot } from "@/lib/api";
import { errorText } from "@/lib/utils";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";

export function CloseDialog({
  snapshot,
  refresh,
  open: controlledOpen,
  onOpenChange,
}: {
  snapshot: Snapshot | null;
  refresh: () => Promise<void>;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
}) {
  const [internalOpen, setInternalOpen] = useState(false);
  const [remember, setRemember] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const isControlled = controlledOpen !== undefined;
  const open = isControlled ? controlledOpen : internalOpen;
  const setOpen = (next: boolean) => {
    if (isControlled) onOpenChange?.(next);
    else setInternalOpen(next);
  };

  useEffect(() => {
    if (isControlled) return;
    return api.subscribe("window:close-request", () => {
      setError("");
      setInternalOpen(true);
      void refresh();
    });
  }, [isControlled, refresh]);

  useEffect(() => {
    if (snapshot?.desktop.closeRequested) {
      setError("");
      setOpen(true);
    }
  }, [snapshot?.desktop.closeRequested]);

  const choose = async (action: "tray" | "exit" | "cancel") => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await api.resolveClose(action, remember);
      setOpen(false);
      if (action !== "exit") await refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) void choose("cancel");
      }}
      title="关闭窗口"
      description="后台运行会继续监控、下载和重试；退出会保存进度并停止任务。"
    >
      <label className="check-label">
        <input
          type="checkbox"
          className="checkbox"
          checked={remember}
          onChange={(e) => setRemember(e.target.checked)}
          disabled={busy}
        />
        记住选择，下次不再询问
      </label>
      <p className="field-help">之后可在偏好设置中修改关闭窗口的行为。</p>
      {(error || snapshot?.desktop.error) && (
        <p className="inline-error" role="alert">
          {error || snapshot?.desktop.error}
        </p>
      )}
      <div className="dialog-footer close-dialog-actions">
        <Button
          variant="ghost"
          disabled={busy}
          onClick={() => void choose("cancel")}
        >
          取消
        </Button>
        <div>
          <Button
            variant="outline"
            disabled={busy}
            onClick={() => void choose("exit")}
          >
            <LogOut />
            退出
          </Button>
          <Button
            disabled={busy || !snapshot?.desktop.trayAvailable}
            onClick={() => void choose("tray")}
          >
            {busy ? <Loader2 className="animate-spin" /> : <MonitorDown />}
            后台运行
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
