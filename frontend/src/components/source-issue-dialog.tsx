import { useState } from "react";
import {
  AlertTriangle,
  ChevronDown,
  ChevronUp,
  Copy,
  Eye,
  EyeOff,
  FolderOpen,
  KeyRound,
  Loader2,
  RefreshCw,
} from "lucide-react";
import { toast } from "sonner";
import { api, copyText, type Source } from "@/lib/api";
import { errorKindLabel, errorText } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { ProviderBadge, providerSupportsPassword } from "@/components/common";

export function SourceIssueDialog({
  source,
  onClose,
  onBrowse,
  refresh,
}: {
  source: Source;
  onClose: () => void;
  onBrowse: (sourceId: string, nodeId?: string) => void;
  refresh: () => Promise<void>;
}) {
  const supportsPassword = providerSupportsPassword(source.provider);
  const [passwordOpen, setPasswordOpen] = useState(
    supportsPassword && source.failureKind === "auth",
  );
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [passwordError, setPasswordError] = useState("");
  const [busy, setBusy] = useState(false);

  const isWebDAV = source.provider === "webdav";
  const autoScanPaused =
    source.failureKind === "missing" || source.failureKind === "auth";

  const rescan = async () => {
    setBusy(true);
    try {
      await api.scanSource(source.id);
      await refresh();
      onClose();
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const toggleIgnore = async () => {
    setBusy(true);
    try {
      await api.ignoreSourceError(source.id, !source.errorIgnored);
      await refresh();
      onClose();
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const savePassword = async (value: string) => {
    setBusy(true);
    setPasswordError("");
    try {
      await api.setSourcePassword(source.id, value);
      await refresh();
      toast.success(
        value ? "密码已保存，正在重新扫描" : "已清除密码，正在重新扫描",
      );
      onClose();
    } catch (e) {
      setPasswordError(errorText(e));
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
      title="来源异常与提示"
      className="source-issues-dialog"
      footer={
        <div className="dialog-footer">
          <Button
            variant="outline"
            disabled={busy || source.status === "scanning"}
            onClick={() => void rescan()}
          >
            <RefreshCw />
            重新扫描
          </Button>
          <div>
            <Button
              variant="outline"
              disabled={busy}
              onClick={onClose}
            >
              关闭
            </Button>
            <Button disabled={busy} onClick={() => void toggleIgnore()}>
              {busy && <Loader2 className="animate-spin" />}
              {source.errorIgnored ? "恢复提醒" : "忽略此提示"}
            </Button>
          </div>
        </div>
      }
    >
      <div className="mb-3 flex items-center gap-2 flex-wrap">
        <ProviderBadge provider={source.provider} compact />
        <strong className="text-sm text-foreground">{source.name}</strong>
        {errorKindLabel(source.failureKind) && (
          <span className="error-kind-tag">
            {errorKindLabel(source.failureKind)}
          </span>
        )}
        {source.error && (
          <button
            type="button"
            className="error-copy-btn ml-auto"
            onClick={() => {
              const label = errorKindLabel(source.failureKind);
              const text = label
                ? `[${label}] ${source.name} — ${source.error}`
                : `${source.name} — ${source.error}`;
              void copyText(text)
                .then(() => toast.success("已复制错误详情"))
                .catch((e) => toast.error(errorText(e)));
            }}
          >
            <Copy size={12} />
            <span>复制错误</span>
          </button>
        )}
      </div>

      <p className="source-notice-text">{source.error}</p>

      {autoScanPaused && (
        <div className="mt-3 flex items-start gap-2 rounded-lg border border-[var(--status-warning-border)] bg-[var(--status-warning-bg)] px-3 py-2.5 text-xs text-[var(--status-warning-fg)]">
          <AlertTriangle size={15} className="mt-0.5 shrink-0" />
          <span>
            {source.failureKind === "auth"
              ? "访问密码缺失或已失效，定时自动扫描已自动暂停。填写新密码后将立即恢复扫描。"
              : "分享链接可能已被删除或取消分享，定时自动扫描已自动暂停。如链接已恢复可手动点击“重新扫描”。"}
          </span>
        </div>
      )}

      {!!source.issues?.length && (
        <div className="issue-locations">
          {source.issues.map((issue) => (
            <article key={issue.nodeId}>
              <div>
                <strong>
                  {issue.kind === "read"
                    ? "目录读取失败"
                    : `${issue.directory ? "目录" : "文件"}名称无法解密`}
                </strong>
                <code>{issue.nodeId}</code>
              </div>
              {issue.message && <p>{issue.message}</p>}
              <p>
                {source.name}
                {issue.path}
              </p>
              <Button
                variant="outline"
                size="sm"
                disabled={!source.rootId}
                onClick={() => {
                  onClose();
                  onBrowse(source.id, issue.locationId);
                }}
              >
                <FolderOpen />
                {issue.kind === "read"
                  ? "打开目录"
                  : issue.parentId === issue.locationId
                    ? "打开所在目录"
                    : "打开可读上级"}
              </Button>
            </article>
          ))}
        </div>
      )}

      {!source.issues?.length && source.status === "partial" && (
        <p className="issue-refresh-note">重新扫描后可查看异常目录位置。</p>
      )}

      {supportsPassword && (
        <div className="mt-4">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={busy || source.status === "scanning"}
            aria-expanded={passwordOpen}
            onClick={() => {
              setPasswordOpen((open) => !open);
              setPasswordError("");
            }}
          >
            <KeyRound size={14} />
            {source.hasPassword ? "更改分享密码" : "填写分享密码"}
            {passwordOpen ? <ChevronUp size={14} /> : <ChevronDown size={14} />}
          </Button>

          {passwordOpen && (
            <form
              className="inline-password-box"
              onSubmit={(e) => {
                e.preventDefault();
                if (!password) return;
                void savePassword(password);
              }}
            >
              <label className="field-label mb-1" htmlFor="inline-share-password">
                {isWebDAV ? "访问凭据（用户名:密码）" : "分享访问密码"}
              </label>
              <div className="inline-password-row">
                <div className="password-input-wrap">
                  <input
                    id="inline-share-password"
                    className="input"
                    type={showPassword ? "text" : "password"}
                    autoComplete="new-password"
                    autoFocus
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder={
                      source.hasPassword
                        ? "输入新密码以替换已保存密码"
                        : isWebDAV
                          ? "例如：username:password"
                          : "输入分享者提供的密码"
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
                <Button
                  type="submit"
                  size="sm"
                  className="h-9 shrink-0"
                  disabled={busy || !password}
                >
                  {busy ? <Loader2 className="animate-spin" /> : <KeyRound />}
                  保存并扫描
                </Button>
                {source.hasPassword && (
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-9 shrink-0"
                    disabled={busy}
                    onClick={() => void savePassword("")}
                  >
                    清除密码
                  </Button>
                )}
              </div>
              {passwordError && (
                <p className="inline-error mt-2" role="alert">
                  {passwordError}
                </p>
              )}
            </form>
          )}
        </div>
      )}
    </Dialog>
  );
}
