import { useState } from "react";
import { Eye, EyeOff, KeyRound, Loader2 } from "lucide-react";
import { toast } from "sonner";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { ProviderBadge } from "@/components/common";
import { api, type Source } from "@/lib/api";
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
  const [showPassword, setShowPassword] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const isWebDAV = source.provider === "webdav";

  const save = async (value: string) => {
    setBusy(true);
    setError("");
    try {
      await api.setSourcePassword(source.id, value);
      await refresh();
      toast.success(value ? "密码已保存，正在重新扫描" : "已清除密码，正在重新扫描");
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
      title={isWebDAV ? "访问凭据 / 密码" : "分享密码"}
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void save(password);
        }}
      >
        <div className="password-source-name flex items-center gap-2 flex-wrap">
          <ProviderBadge provider={source.provider} compact />
          <span>{source.name}</span>
        </div>
        <label className="field-label" htmlFor="share-password">
          {isWebDAV ? "认证凭据" : "访问密码"}
          {isWebDAV && <span>Basic 认证请填写 用户名:密码</span>}
        </label>
        <div className="password-input-wrap">
          <input
            id="share-password"
            className="input"
            type={showPassword ? "text" : "password"}
            autoComplete="new-password"
            autoFocus
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder={
              source.hasPassword
                ? "输入新密码以替换已保存的密码"
                : isWebDAV
                  ? "例如：username:password"
                  : "输入分享者提供的访问密码"
            }
            disabled={busy}
            maxLength={4096}
          />
          <button
            type="button"
            className="password-toggle-btn"
            aria-label={showPassword ? "隐藏密码" : "显示密码"}
            title={showPassword ? "隐藏密码" : "显示密码"}
            onClick={() => setShowPassword((v) => !v)}
          >
            {showPassword ? <EyeOff size={15} /> : <Eye size={15} />}
          </button>
        </div>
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
            <Button type="submit" disabled={busy || !password}>
              {busy ? <Loader2 className="animate-spin" /> : <KeyRound />}
              保存并扫描
            </Button>
          </div>
        </div>
      </form>
    </Dialog>
  );
}
