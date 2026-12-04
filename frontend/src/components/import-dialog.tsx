import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type DragEvent,
} from "react";
import {
  AlertTriangle,
  CheckCircle2,
  ClipboardPaste,
  Eye,
  EyeOff,
  FileUp,
  FolderSearch,
  KeyRound,
  Link2,
  Loader2,
  Plus,
  RefreshCw,
  Upload,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import {
  Badge,
  ErrorPanel,
  FALLBACK_PROVIDERS,
  providerSupportsPassword,
} from "@/components/common";
import {
  api,
  type ImportDuplicate,
  type ImportResult,
  type ProviderInfo,
} from "@/lib/api";
import { cn, errorText } from "@/lib/utils";

export interface ImportDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  providers?: ProviderInfo[];
  initialText?: string;
  onImported?: (result: ImportResult) => void;
  onLocateSource?: (sourceId: string) => void;
  refresh: () => Promise<void>;
}

const URL_EXTRACT_RE =
  /\b(?:https?|openlists?|webdavs?|davs?):\/\/[^\s<>"'`，。；！？）】》]+/gi;

const KNOWN_SHARE_HOST_RE =
  /(?:mega\.nz|sharepoint\.com|sharepoint\.cn|1drv\.ms|onedrive\.live\.com|drive\.google\.com|\/s\/|^(?:openlists?|webdavs?|davs?):\/\/)/i;

function detectClipboardUrls(raw: string): string[] {
  const matches = raw.match(URL_EXTRACT_RE) || [];
  const unique = Array.from(new Set(matches.map((u) => u.trim())));
  return unique.filter((u) => KNOWN_SHARE_HOST_RE.test(u));
}

export function ImportDialog({
  open,
  onOpenChange,
  providers: providersProp,
  initialText,
  onImported,
  onLocateSource,
  refresh,
}: ImportDialogProps) {
  const [loadedProviders, setLoadedProviders] =
    useState<ProviderInfo[]>(FALLBACK_PROVIDERS);
  const [provider, setProvider] = useState("");
  const [text, setText] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [importing, setImporting] = useState(false);
  const [rescanningId, setRescanningId] = useState<string | null>(null);
  const [result, setResult] = useState<ImportResult | null>(null);
  const [submitError, setSubmitError] = useState("");
  const [clipboardText, setClipboardText] = useState("");
  const [clipboardCount, setClipboardCount] = useState(0);
  const [dragActive, setDragActive] = useState(false);
  const dragDepthRef = useRef(0);
  const textareaRef = useRef<HTMLTextAreaElement>(null);

  const providers =
    providersProp && providersProp.length > 0 ? providersProp : loadedProviders;

  useEffect(() => {
    if (!open || (providersProp && providersProp.length > 0)) return;
    let live = true;
    api
      .listProviders()
      .then((list) => {
        if (live && list?.length) setLoadedProviders(list);
      })
      .catch(() => {
        // Keep fallback metadata silently when offline or unavailable.
      });
    return () => {
      live = false;
    };
  }, [open, providersProp]);

  useEffect(() => {
    if (!open) {
      setDragActive(false);
      dragDepthRef.current = 0;
      return;
    }
    setSubmitError("");
    setResult(null);
    setShowPassword(false);
    if (initialText) {
      setText(initialText);
    }
    let live = true;
    const probeClipboard = async () => {
      setClipboardText("");
      setClipboardCount(0);
      try {
        if (!navigator.clipboard?.readText) return;
        const clip = (await navigator.clipboard.readText())?.trim();
        if (!live || !clip) return;
        const detected = detectClipboardUrls(clip);
        if (detected.length > 0) {
          setClipboardText(clip);
          setClipboardCount(detected.length);
        }
      } catch {
        // Clipboard permission denied or unsupported in current host; ignore safely.
      }
    };
    void probeClipboard();
    return () => {
      live = false;
    };
  }, [open, initialText]);

  const selectedProviderInfo = useMemo(
    () => providers.find((p) => p.id === provider) || null,
    [providers, provider],
  );

  const canUsePassword =
    provider === "" ||
    selectedProviderInfo?.supportsPassword ||
    providerSupportsPassword(provider);

  const providerOptions = useMemo(
    () => [
      { value: "", label: "自动识别（推荐）" },
      ...providers.map((p) => ({ value: p.id, label: p.displayName })),
    ],
    [providers],
  );

  const handleImportResult = useCallback(
    async (res: ImportResult) => {
      const normalized: ImportResult = {
        added: res.added || 0,
        addedIds: res.addedIds || [],
        duplicates: res.duplicates || [],
        errors: res.errors || [],
      };
      setResult(normalized);
      if (normalized.added > 0) {
        toast.success(`已添加 ${normalized.added} 个来源，正在扫描目录`);
        await refresh();
        onImported?.(normalized);
      }
      const hasIssues =
        normalized.duplicates.length > 0 || normalized.errors.length > 0;
      if (normalized.added > 0 && !hasIssues) {
        setText("");
        setPassword("");
        setResult(null);
        onOpenChange(false);
      } else if (normalized.added > 0 && hasIssues) {
        setPassword("");
      } else if (
        normalized.added === 0 &&
        normalized.duplicates.length > 0 &&
        normalized.errors.length === 0
      ) {
        toast.info(`发现 ${normalized.duplicates.length} 个已存在的来源`);
      }
    },
    [onImported, onOpenChange, refresh],
  );

  const submit = async () => {
    if (!text.trim() || importing) return;
    setImporting(true);
    setSubmitError("");
    setResult(null);
    try {
      const res = await api.importWithOptions(text, provider, password);
      await handleImportResult(res);
    } catch (e) {
      setSubmitError(errorText(e));
    } finally {
      setImporting(false);
    }
  };

  const importTxtFile = async () => {
    if (importing) return;
    setImporting(true);
    setSubmitError("");
    try {
      const res = await api.importSourceFile();
      if (
        !res.added &&
        !res.duplicates?.length &&
        !res.errors?.length
      ) {
        return;
      }
      await handleImportResult(res);
    } catch (e) {
      setSubmitError(errorText(e));
    } finally {
      setImporting(false);
    }
  };

  const fillFromClipboard = () => {
    if (!clipboardText) return;
    setText((prev) =>
      prev.trim() ? `${prev.trim()}\n${clipboardText}` : clipboardText,
    );
    setClipboardText("");
    setClipboardCount(0);
    setTimeout(() => textareaRef.current?.focus(), 0);
  };

  const handleDragEnter = (e: DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current += 1;
    setDragActive(true);
  };

  const handleDragOver = (e: DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    if (!dragActive) setDragActive(true);
  };

  const handleDragLeave = (e: DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) setDragActive(false);
  };

  const handleDrop = async (e: DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current = 0;
    setDragActive(false);

    const files = Array.from(e.dataTransfer.files || []);
    if (files.length > 0) {
      const chunks: string[] = [];
      for (const file of files) {
        if (file.size > 1024 * 1024) {
          toast.error(`文件 “${file.name}” 超过 1 MiB，已跳过`);
          continue;
        }
        try {
          const content = (await file.text()).trim();
          if (content) chunks.push(content);
        } catch {
          toast.error(`无法读取文件 “${file.name}”`);
        }
      }
      if (chunks.length > 0) {
        const merged = chunks.join("\n");
        setText((prev) => (prev.trim() ? `${prev.trim()}\n${merged}` : merged));
        toast.success(`已从拖入的 ${chunks.length} 个文件载入链接`);
      }
      return;
    }

    const droppedText = (
      e.dataTransfer.getData("text/uri-list") ||
      e.dataTransfer.getData("text/plain") ||
      ""
    ).trim();
    if (droppedText) {
      setText((prev) =>
        prev.trim() ? `${prev.trim()}\n${droppedText}` : droppedText,
      );
    }
  };

  const rescanDuplicate = async (dup: ImportDuplicate) => {
    setRescanningId(dup.existingSourceId);
    try {
      await api.scanSource(dup.existingSourceId);
      await refresh();
      toast.success(`已开始刷新 “${dup.existingSourceName}”`);
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setRescanningId(null);
    }
  };

  const showClipboardBanner =
    clipboardCount > 0 && (!text.trim() || !text.includes(clipboardText));

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!importing) onOpenChange(next);
      }}
      title="添加分享来源"
      description="支持 7 大主流网盘与自建服务，可直接粘贴聊天或论坛中的整段分享文本，自动提取链接与访问密码。"
      className="w-[min(640px,calc(100vw-40px))]"
      footer={
        <div className="dialog-footer">
          <Button
            type="button"
            variant="ghost"
            onClick={() => void importTxtFile()}
            disabled={importing}
          >
            <FileUp />
            从 TXT 导入
          </Button>
          <div>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={importing}
            >
              {result &&
              (result.added > 0 || result.duplicates.length > 0) &&
              !result.errors.length
                ? "完成"
                : "取消"}
            </Button>
            <Button
              type="submit"
              form="smart-import-form"
              disabled={importing || !text.trim()}
            >
              {importing ? <Loader2 className="animate-spin" /> : <Plus />}
              添加并扫描
            </Button>
          </div>
        </div>
      }
    >
      <form
        id="smart-import-form"
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
        onDragEnter={handleDragEnter}
        onDragOver={handleDragOver}
        onDragLeave={handleDragLeave}
        onDrop={(e) => void handleDrop(e)}
        className={cn(
          "rounded-xl transition-colors",
          dragActive && "drop-zone-active p-2 -m-2",
        )}
      >
        {showClipboardBanner && (
          <div className="mb-4 flex items-center justify-between gap-3 rounded-lg border border-[var(--status-info-border)] bg-[var(--status-info-bg)] px-3.5 py-2.5 text-xs text-[var(--status-info-fg)]">
            <div className="flex items-center gap-2 min-w-0">
              <ClipboardPaste size={15} className="shrink-0" />
              <span className="truncate">
                检测到剪贴板中有 {clipboardCount} 个支持的分享链接
              </span>
            </div>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 shrink-0 bg-background text-foreground"
              onClick={fillFromClipboard}
            >
              从剪贴板填入
            </Button>
          </div>
        )}

        <div className="mb-4">
          <label className="field-label" htmlFor="import-provider">
            网盘类型
            <span>自建 OpenList / WebDAV 使用普通 http(s) 地址时请手动指定</span>
          </label>
          <Select
            id="import-provider"
            label="网盘类型"
            value={provider}
            onValueChange={setProvider}
            options={providerOptions}
            className="w-full"
            disabled={importing}
          />
        </div>

        <label className="field-label" htmlFor="smart-import-links">
          分享链接或整段文本
          <span>支持批量粘贴、拖入 .txt 文件或链接</span>
        </label>
        <div className="relative">
          <textarea
            ref={textareaRef}
            id="smart-import-links"
            className="input link-input min-h-[124px]"
            rows={5}
            autoFocus
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={
              "直接粘贴任意包含链接的文本，例如：\n资源合集 https://mega.nz/folder/xxxxxxxx#解密密钥\n设计素材 https://example-my.sharepoint.com/:f:/g/... 密码：1234\n也支持 Google Drive、OneDrive 个人版、Nextcloud、OpenList 与 WebDAV"
            }
            spellCheck={false}
            required
            disabled={importing}
          />
          {dragActive && (
            <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center gap-1.5 rounded-lg bg-background/85 text-sm font-medium text-[var(--green)]">
              <Upload size={22} />
              <span>松开即可载入 .txt 文件或分享链接</span>
            </div>
          )}
        </div>

        {canUsePassword && (
          <div className="mt-4">
            <label className="field-label" htmlFor="smart-import-password">
              <KeyRound size={14} className="text-muted-foreground" />
              分享密码 / 访问凭据
              <span>
                {provider === "webdav"
                  ? "选填；Basic 认证可填 用户名:密码"
                  : "选填；若文本已含“密码：xxx”会自动提取，此处填写将优先使用"}
              </span>
            </label>
            <div className="password-input-wrap">
              <input
                id="smart-import-password"
                className="input"
                type={showPassword ? "text" : "password"}
                autoComplete="new-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder={
                  provider === "webdav"
                    ? "例如：user:pass 或留空"
                    : "加密分享可提前填写密码，免去首次扫描失败"
                }
                disabled={importing}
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
          </div>
        )}

        <div className="hint-box mb-3">
          <Link2 size={16} className="shrink-0" />
          <div className="space-y-1">
            {selectedProviderInfo && selectedProviderInfo.hints.length > 0 ? (
              selectedProviderInfo.hints.map((hint, idx) => (
                <p key={idx}>{hint}</p>
              ))
            ) : (
              <p>
                自动支持 MEGA（需含 # 密钥）、OneDrive 企业版/个人版、Google
                Drive、Nextcloud、OpenList 与 WebDAV；会自动清理中文标点并去重。
              </p>
            )}
          </div>
        </div>

        {submitError && <ErrorPanel>{submitError}</ErrorPanel>}

        {result && (
          <div className="space-y-3 mt-3" aria-live="polite">
            {result.added > 0 && (
              <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--status-success-border)] bg-[var(--status-success-bg)] px-3.5 py-2.5 text-xs text-[var(--status-success-fg)]">
                <span className="flex items-center gap-2 font-medium">
                  <CheckCircle2 size={15} />
                  已成功添加 {result.added} 个来源并开始后台扫描
                </span>
                <button
                  type="button"
                  className="underline underline-offset-2 font-medium"
                  onClick={() => {
                    setText("");
                    setResult(null);
                  }}
                >
                  清空并继续
                </button>
              </div>
            )}

            {result.duplicates.length > 0 && (
              <div className="rounded-lg border border-[var(--status-warning-border)] bg-[var(--status-warning-bg)] p-3 text-xs">
                <div className="mb-2 flex items-center gap-1.5 font-semibold text-[var(--status-warning-fg)]">
                  <AlertTriangle size={14} />
                  <span>
                    已跳过 {result.duplicates.length} 个重复来源（本地已存在）
                  </span>
                </div>
                <div className="max-h-44 space-y-2 overflow-y-auto">
                  {result.duplicates.map((dup, index) => (
                    <div
                      key={`${dup.existingSourceId}-${index}`}
                      className="flex items-center justify-between gap-2 rounded-md border border-border bg-background px-2.5 py-2"
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2 flex-wrap">
                          <strong className="truncate text-foreground">
                            {dup.existingSourceName || dup.existingSourceId}
                          </strong>
                          {dup.tokenDiffers && (
                            <Badge tone="amber" title="新链接的参数或密钥与现有记录不同，如需更换请前往编辑来源">
                              参数/密钥不同
                            </Badge>
                          )}
                        </div>
                        <p
                          className="mt-0.5 truncate font-mono text-[12px] text-muted-foreground select-text"
                          title={dup.url}
                        >
                          {dup.url}
                        </p>
                      </div>
                      <div className="flex items-center gap-1 shrink-0">
                        {onLocateSource && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-7 px-2"
                            onClick={() => {
                              onOpenChange(false);
                              onLocateSource(dup.existingSourceId);
                            }}
                          >
                            <FolderSearch size={13} />
                            定位该来源
                          </Button>
                        )}
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          className="h-7 px-2"
                          disabled={rescanningId === dup.existingSourceId}
                          onClick={() => void rescanDuplicate(dup)}
                        >
                          <RefreshCw
                            size={13}
                            className={
                              rescanningId === dup.existingSourceId
                                ? "animate-spin"
                                : ""
                            }
                          />
                          刷新
                        </Button>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {result.errors.length > 0 && (
              <ErrorPanel>
                <div className="font-semibold text-xs">
                  以下 {result.errors.length} 条未能导入：
                </div>
                <div className="import-errors space-y-1 text-xs">
                  {result.errors.map((msg, i) => (
                    <p key={i}>{msg}</p>
                  ))}
                </div>
              </ErrorPanel>
            )}
          </div>
        )}
      </form>
    </Dialog>
  );
}
