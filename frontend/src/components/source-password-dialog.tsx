import { useState } from "react";
import { KeyRound, Loader2 } from "lucide-react";
import { toast } from "sonner";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { call, type Source } from "@/lib/api";
import { errorText } from "@/lib/utils";

export function SourcePasswordDialog({
  source,
  onClose,
  refresh,
}: {
  source: Source;
  onClose: () => void;
  refresh: () => Promise<void>;
}) {
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const save = async (value: string) => {
    setBusy(true);
    setError("");
    try {
      await call("SetSourcePassword", source.id, value);
      await refresh();
      toast.success("已保存，正在重新扫描");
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
      title="分享密码"
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void save(password);
        }}
      >
        <p className="password-source-name">{source.name}</p>
        <label className="field-label" htmlFor="share-password">
          密码
        </label>
        <input
          id="share-password"
          className="input"
          type="password"
          autoComplete="new-password"
          autoFocus
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          placeholder={
            source.hasPassword
              ? "输入新密码以替换已保存的密码"
              : "输入分享者提供的密码"
          }
          disabled={busy}
          maxLength={4096}
        />
        {error && (
          <p className="inline-error mt-3" role="alert">
            {error}
          </p>
        )}
        <div className="dialog-footer">
          {source.hasPassword ? (
            <Button
              type="button"
              variant="ghost"
              disabled={busy}
              onClick={() => void save("")}
            >
              清除密码
            </Button>
          ) : (
            <span />
          )}
          <div>
            <Button
              type="button"
              variant="outline"
              disabled={busy}
              onClick={onClose}
            >
              取消
            </Button>
            <Button disabled={busy || !password}>
              {busy ? <Loader2 className="animate-spin" /> : <KeyRound />}
              保存并扫描
            </Button>
          </div>
        </div>
      </form>
    </Dialog>
  );
}
