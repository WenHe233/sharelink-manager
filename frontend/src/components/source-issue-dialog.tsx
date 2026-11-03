import { useState } from "react";
import { FolderOpen, Loader2, RefreshCw, KeyRound } from "lucide-react";
import { toast } from "sonner";
import { call, type Source } from "@/lib/api";
import { errorText } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { SourcePasswordDialog } from "@/components/source-password-dialog";
import { Dialog } from "@/components/ui/dialog";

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
  const [passwordOpen, setPasswordOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const act = async (name: string, ...args: unknown[]) => {
    setBusy(true);
    try {
      await call(name, ...args);
      await refresh();
      onClose();
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open && !busy) onClose();
        }}
        title="来源提示"
        className="source-issues-dialog"
      >
        <p className="source-notice-text">{source.error}</p>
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
        {source.provider === "onedrive_share" && (
          <Button
            className="mt-4"
            variant="outline"
            disabled={busy || source.status === "scanning"}
            onClick={() => setPasswordOpen(true)}
          >
            <KeyRound />
            填写或更改分享密码
          </Button>
        )}
        <div className="dialog-footer">
          <Button
            variant="outline"
            disabled={busy}
            onClick={() => void act("ScanSource", source.id)}
          >
            <RefreshCw />
            重新扫描
          </Button>
          <Button
            disabled={busy}
            onClick={() =>
              void act("IgnoreSourceError", source.id, !source.errorIgnored)
            }
          >
            {busy && <Loader2 className="animate-spin" />}
            {source.errorIgnored ? "恢复提醒" : "忽略此提示"}
          </Button>
        </div>
      </Dialog>
      {passwordOpen && (
        <SourcePasswordDialog
          source={source}
          onClose={() => setPasswordOpen(false)}
          refresh={async () => {
            await refresh();
            onClose();
          }}
        />
      )}
    </>
  );
}
