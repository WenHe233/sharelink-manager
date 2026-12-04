import { useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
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
import { PathTemplateField } from "@/components/path-template-field";
import {
  api,
  type Directory,
  type Snapshot,
  type Watch,
  type WatchPreview,
} from "@/lib/api";
import { bytes, cn, errorText } from "@/lib/utils";

export type WatchTarget = { sourceId: string; nodeId: string; path: string };

export interface WatchDialogProps {
  snapshot: Snapshot;
  target: WatchTarget;
  existing?: Watch;
  onClose: () => void;
  onSaved: () => Promise<void>;
}

const MB = 1024 * 1024;
const LARGE_MATCH_COUNT = 10;
const LARGE_MATCH_BYTES = 500 * MB;

const CATEGORY_OPTIONS: readonly {
  id: string;
  label: string;
  title: string;
}[] = [
  { id: "video", label: "视频", title: "视频文件（mp4 / mkv / webm 等）" },
  { id: "audio", label: "音频", title: "音频文件（mp3 / flac / m4a 等）" },
  { id: "image", label: "图片", title: "图片文件（jpg / png / webp 等）" },
  { id: "archive", label: "压缩包", title: "压缩包与镜像（zip / 7z / tar / iso 等）" },
  { id: "document", label: "文档", title: "文档与字幕（pdf / epub / txt / srt 等）" },
  { id: "other", label: "其他", title: "代码、可执行文件及其他格式" },
];

const VALID_CATEGORIES = new Set(CATEGORY_OPTIONS.map((c) => c.id));

function bytesToMBString(value?: number): string {
  if (!value || value <= 0) return "";
  const mb = value / MB;
  return Number.isInteger(mb) ? String(mb) : String(Number(mb.toFixed(2)));
}

function parseMBString(raw: string): { valid: boolean; bytes: number } {
  const trimmed = raw.trim();
  if (!trimmed) return { valid: true, bytes: 0 };
  const num = Number(trimmed);
  if (!Number.isFinite(num) || num < 0) return { valid: false, bytes: 0 };
  return { valid: true, bytes: Math.round(num * MB) };
}

function sameCategories(a: string[], b?: string[]): boolean {
  const left = [...a].sort();
  const right = [...(b || [])].filter((c) => VALID_CATEGORIES.has(c)).sort();
  if (left.length !== right.length) return false;
  return left.every((v, i) => v === right[i]);
}

export function WatchDialog({
  snapshot,
  target,
  existing,
  onClose,
  onSaved,
}: WatchDialogProps) {
  const [sourceId, setSourceId] = useState(target.sourceId);
  const [nodeId, setNodeId] = useState(target.nodeId);
  const [path, setPath] = useState(target.path);
  const [name, setName] = useState(existing?.name || "");
  const [pattern, setPattern] = useState(existing?.pattern || "");
  const [excludePattern, setExcludePattern] = useState(
    existing?.excludePattern || "",
  );
  const [useRegex, setUseRegex] = useState(existing?.useRegex || false);
  const [matchTarget, setMatchTarget] = useState<"name" | "path">(
    existing?.matchTarget || "name",
  );
  const [categories, setCategories] = useState<string[]>(() =>
    (existing?.categories || []).filter((c) => VALID_CATEGORIES.has(c)),
  );
  const [minSizeDraft, setMinSizeDraft] = useState(() =>
    bytesToMBString(existing?.minSize),
  );
  const [maxSizeDraft, setMaxSizeDraft] = useState(() =>
    bytesToMBString(existing?.maxSize),
  );
  const [pathTemplate, setPathTemplate] = useState(
    existing?.pathTemplate || "",
  );
  const [pathValid, setPathValid] = useState(false);
  const [preview, setPreview] = useState<WatchPreview | null>(null);
  const [previewError, setPreviewError] = useState("");
  const [directory, setDirectory] = useState(
    existing?.downloadDir || snapshot.settings.downloadDir,
  );
  const [interval, setIntervalValue] = useState(
    existing?.intervalMinutes || 30,
  );
  const [includeExisting, setIncludeExisting] = useState(
    existing?.initialized ? false : existing?.includeExisting || false,
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [picker, setPicker] = useState(false);
  const [crumbs, setCrumbs] = useState<
    { id: string; name: string; path: string }[]
  >([]);
  const [loadingCrumbs, setLoadingCrumbs] = useState(false);
  const [children, setChildren] = useState<Directory[]>([]);
  const [loadingChildren, setLoadingChildren] = useState(false);
  const [filter, setFilter] = useState("");

  const source = snapshot.sources.find((s) => s.id === sourceId);
  const parent = crumbs.at(-1)?.id || source?.rootId || "";

  const minParsed = useMemo(() => parseMBString(minSizeDraft), [minSizeDraft]);
  const maxParsed = useMemo(() => parseMBString(maxSizeDraft), [maxSizeDraft]);
  const sizeError = useMemo(() => {
    if (!minParsed.valid || !maxParsed.valid) {
      return "文件大小需为非负数字（单位 MB）";
    }
    if (maxParsed.bytes > 0 && minParsed.bytes > maxParsed.bytes) {
      return "最小文件大小不能大于最大文件大小";
    }
    return "";
  }, [minParsed, maxParsed]);

  const identityChanged =
    !!existing &&
    (sourceId !== existing.sourceId ||
      nodeId !== existing.nodeId ||
      pattern.trim() !== (existing.pattern || "") ||
      excludePattern.trim() !== (existing.excludePattern || "") ||
      useRegex !== existing.useRegex ||
      matchTarget !== existing.matchTarget ||
      minParsed.bytes !== (existing.minSize || 0) ||
      maxParsed.bytes !== (existing.maxSize || 0) ||
      !sameCategories(categories, existing.categories));

  const categoriesKey = useMemo(() => [...categories].sort().join(","), [categories]);

  // Live preview of matching files & total bytes
  useEffect(() => {
    if (sizeError) {
      setPreview(null);
      setPreviewError(sizeError);
      return;
    }
    let live = true;
    setPreview(null);
    setPreviewError("");
    const timer = setTimeout(() => {
      api
        .previewWatch({
          sourceId,
          nodeId,
          pattern,
          excludePattern,
          useRegex,
          matchTarget,
          categories,
          minSize: minParsed.bytes,
          maxSize: maxParsed.bytes,
        })
        .then((value) => {
          if (live) setPreview(value);
        })
        .catch((e) => {
          if (live) setPreviewError(errorText(e));
        });
    }, 320);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [
    sourceId,
    nodeId,
    pattern,
    excludePattern,
    useRegex,
    matchTarget,
    categoriesKey,
    minParsed.bytes,
    maxParsed.bytes,
    sizeError,
    source?.lastScan,
  ]);

  // Load directory children when picker is open and crumbs are ready
  useEffect(() => {
    if (!picker || loadingCrumbs || !sourceId || !parent) return;
    let live = true;
    setLoadingChildren(true);
    setError("");
    api
      .listDirectories(sourceId, parent)
      .then((d) => {
        if (live) setChildren(d);
      })
      .catch((e) => {
        if (live) setError(errorText(e));
      })
      .finally(() => {
        if (live) setLoadingChildren(false);
      });
    return () => {
      live = false;
    };
  }, [picker, loadingCrumbs, sourceId, parent]);

  const togglePicker = async () => {
    if (picker) {
      setPicker(false);
      return;
    }
    setFilter("");
    setPicker(true);
    if (!sourceId || !nodeId || !source || nodeId === source.rootId) {
      setCrumbs([]);
      return;
    }
    setLoadingCrumbs(true);
    try {
      const dirs = await api.directoryPath(sourceId, nodeId);
      setCrumbs(
        dirs.slice(1).map((d) => ({ id: d.id, name: d.name, path: d.path })),
      );
    } catch {
      setCrumbs([]);
    } finally {
      setLoadingCrumbs(false);
    }
  };

  const toggleCategory = (catId: string) => {
    setCategories((prev) =>
      prev.includes(catId) ? prev.filter((c) => c !== catId) : [...prev, catId],
    );
  };

  const choose = async () => {
    try {
      const value = await api.chooseDownloadDirectory();
      if (value) setDirectory(value);
    } catch (e) {
      setError(errorText(e));
    }
  };

  const save = async () => {
    if (sizeError) {
      setError(sizeError);
      return;
    }
    setBusy(true);
    setError("");
    try {
      await api.saveWatch({
        ...existing,
        id: existing?.id || "",
        sourceId,
        nodeId,
        path,
        name,
        pattern,
        excludePattern,
        useRegex,
        matchTarget,
        categories,
        minSize: minParsed.bytes,
        maxSize: maxParsed.bytes,
        pathTemplate,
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

  const matchedCount = preview ? (preview.matchedCount ?? preview.matched) : 0;
  const matchedBytes = preview?.matchedBytes || 0;
  const showLargeMatchWarning =
    includeExisting &&
    (!existing?.initialized || identityChanged) &&
    !!preview &&
    (matchedCount >= LARGE_MATCH_COUNT || matchedBytes >= LARGE_MATCH_BYTES);

  const canSubmit =
    !busy &&
    !!source?.rootId &&
    !!nodeId &&
    pathValid &&
    !sizeError &&
    !!preview &&
    !previewError;

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
      title={existing ? "编辑目录监控" : "添加目录监控"}
      className="watch-editor-dialog"
      footer={
        <div className="dialog-footer justify-end">
          <Button
            type="button"
            variant="outline"
            onClick={onClose}
            disabled={busy}
          >
            取消
          </Button>
          <Button type="submit" form="watch-editor-form" disabled={!canSubmit}>
            {busy ? <Loader2 className="animate-spin" /> : <RefreshCw />}
            {existing ? "保存" : "开始监控"}
          </Button>
        </div>
      }
    >
      <form
        id="watch-editor-form"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <label className="field-label" htmlFor="watch-name">
          监控名称 <span>选填</span>
        </label>
        <input
          id="watch-name"
          className="input"
          value={name}
          maxLength={120}
          placeholder="例如：每周教程"
          onChange={(e) => setName(e.target.value)}
        />

        <label className="field-label" htmlFor="watch-source">
          分享来源
        </label>
        <Select
          id="watch-source"
          label="监控来源"
          value={sourceId}
          onValueChange={(id) => {
            const s = snapshot.sources.find((item) => item.id === id);
            if (!s) return;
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

        <label className="field-label mt-5" htmlFor="watch-folder-btn">
          监控目录
        </label>
        <Button
          id="watch-folder-btn"
          type="button"
          variant="outline"
          className="watch-folder-button"
          onClick={() => void togglePicker()}
        >
          <FolderOpen />
          <span>{path === "/" ? "整个来源" : path}</span>
          <ChevronRight
            className={cn(
              "transition-transform",
              picker && "rotate-90",
            )}
          />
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
              id="watch-dir-filter"
              className="input"
              aria-label="筛选子目录"
              placeholder="筛选子目录"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
            />
            <div className="directory-picker-list">
              {loadingCrumbs || loadingChildren ? (
                <div className="flex items-center gap-2 py-3 px-2 text-[12px] text-muted-foreground">
                  <Loader2 className="animate-spin" size={16} />
                  <span>正在加载目录…</span>
                </div>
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
              {!loadingCrumbs && !loadingChildren && !children.length && (
                <span className="muted">没有子目录</span>
              )}
            </div>
            <Button
              type="button"
              size="sm"
              disabled={loadingCrumbs}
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

        <section className="watch-filter-section">
          <div className="filter-heading">
            <label className="field-label" htmlFor="watch-pattern">
              包含规则 <span>选填</span>
            </label>
            <label className="check-label" htmlFor="watch-use-regex">
              <input
                id="watch-use-regex"
                type="checkbox"
                className="checkbox"
                checked={useRegex}
                onChange={(e) => setUseRegex(e.target.checked)}
              />
              使用正则表达式
            </label>
          </div>
          <textarea
            id="watch-pattern"
            className="input"
            rows={2}
            value={pattern}
            maxLength={4096}
            spellCheck={false}
            onChange={(e) => setPattern(e.target.value)}
            placeholder={
              useRegex
                ? "例如：(?i)\\.(mp4|mkv)$"
                : "每行一个关键词，例如：教程"
            }
            aria-describedby="watch-pattern-help"
          />

          <label
            className="field-label mt-4"
            htmlFor="watch-exclude-pattern"
          >
            排除规则 <span>选填</span>
          </label>
          <textarea
            id="watch-exclude-pattern"
            className="input"
            rows={2}
            value={excludePattern}
            maxLength={4096}
            spellCheck={false}
            onChange={(e) => setExcludePattern(e.target.value)}
            placeholder={
              useRegex
                ? "例如：(?i)(sample|trailer|预告)"
                : "每行一个排除关键词，例如：预告片、样片"
            }
            aria-describedby="watch-exclude-help"
          />
          <p className="field-help" id="watch-exclude-help">
            命中的文件会被自动跳过，无需编写 RE2 不支持的负向前瞻即可干净过滤预告片、样片或广告文件。
          </p>

          <div className="filter-target">
            <label htmlFor="watch-match-target">匹配范围</label>
            <Select
              id="watch-match-target"
              label="匹配范围"
              value={matchTarget}
              onValueChange={(v) => setMatchTarget(v as "name" | "path")}
              options={[
                { value: "name", label: "文件名" },
                { value: "path", label: "分享内相对路径" },
              ]}
            />
          </div>
          <p className="field-help" id="watch-pattern-help">
            {useRegex
              ? "留空匹配全部。正则默认区分大小写，添加 (?i) 可忽略大小写；包含与排除规则共用正则模式与匹配范围。"
              : "留空匹配全部；包含任一行关键词即可，忽略大小写。空格属于关键词本身。"}
          </p>

          <div className="mt-4 pt-3 border-t border-border">
            <div className="flex items-center justify-between gap-2 mb-2">
              <span className="field-label !mb-0" id="watch-categories-label">
                文件分类筛选 <span>留空不限分类</span>
              </span>
              {categories.length > 0 && (
                <button
                  type="button"
                  className="text-[12px] text-primary hover:underline"
                  onClick={() => setCategories([])}
                >
                  清空分类
                </button>
              )}
            </div>
            <div
              className="flex flex-wrap gap-2"
              role="group"
              aria-labelledby="watch-categories-label"
            >
              {CATEGORY_OPTIONS.map((cat) => {
                const selected = categories.includes(cat.id);
                return (
                  <button
                    key={cat.id}
                    type="button"
                    className={cn("tag-chip", selected && "active")}
                    aria-pressed={selected}
                    title={cat.title}
                    onClick={() => toggleCategory(cat.id)}
                  >
                    {cat.label}
                  </button>
                );
              })}
            </div>
          </div>

          <div className="mt-4 pt-3 border-t border-border">
            <span className="field-label">
              文件大小范围 <span>选填，单位 MB</span>
            </span>
            <div className="grid grid-cols-2 gap-3">
              <div>
                <label
                  htmlFor="watch-min-size"
                  className="block text-[12px] text-muted-foreground mb-1"
                >
                  最小大小（MB）
                </label>
                <input
                  id="watch-min-size"
                  className="input"
                  inputMode="decimal"
                  placeholder="不限"
                  value={minSizeDraft}
                  onChange={(e) => setMinSizeDraft(e.target.value)}
                />
              </div>
              <div>
                <label
                  htmlFor="watch-max-size"
                  className="block text-[12px] text-muted-foreground mb-1"
                >
                  最大大小（MB）
                </label>
                <input
                  id="watch-max-size"
                  className="input"
                  inputMode="decimal"
                  placeholder="不限"
                  value={maxSizeDraft}
                  onChange={(e) => setMaxSizeDraft(e.target.value)}
                />
              </div>
            </div>
            {sizeError && (
              <p className="inline-error" role="alert">
                {sizeError}
              </p>
            )}
          </div>

          <div className="match-preview" aria-live="polite">
            {previewError ? (
              <p className="inline-error" role="alert">
                {previewError}
              </p>
            ) : preview ? (
              <>
                <strong>
                  当前索引匹配 {matchedCount} / {preview.total} 个文件，共{" "}
                  {bytes(matchedBytes)}
                </strong>
                {!!preview.samples.length && (
                  <ul>
                    {preview.samples.map((file) => (
                      <li key={file.id} title={file.path}>
                        {file.path}（{bytes(file.size)}）
                      </li>
                    ))}
                  </ul>
                )}
                <small>
                  {matchedCount > 5 ? "仅显示前 5 个示例。" : ""}
                  预览包含已有文件，实际入队还会检查基线与下载记录。
                </small>
              </>
            ) : (
              <span>正在检查筛选条件…</span>
            )}
          </div>
        </section>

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

        <PathTemplateField
          id="watch-template"
          value={pathTemplate}
          onChange={setPathTemplate}
          directory={directory}
          inherited={snapshot.settings.pathTemplate}
          watchName={
            name ||
            (path === "/" ? source?.name : path.split("/").at(-1)) ||
            "监控目录"
          }
          onValid={setPathValid}
        />

        {(!existing?.initialized || identityChanged) && (
          <label
            className="check-label mt-5"
            htmlFor="watch-include-existing"
          >
            <input
              id="watch-include-existing"
              type="checkbox"
              className="checkbox"
              checked={includeExisting}
              onChange={(e) => setIncludeExisting(e.target.checked)}
            />
            同时下载当前匹配的已有文件
          </label>
        )}

        {showLargeMatchWarning && (
          <div className="unsaved-note mt-3" role="status">
            <AlertTriangle size={15} className="shrink-0" />
            <span>
              注意：已勾选“同时下载已有文件”，保存后将立即把当前匹配的{" "}
              <strong>{matchedCount}</strong> 个文件（共{" "}
              <strong>{bytes(matchedBytes)}</strong>）加入下载队列。
            </span>
          </div>
        )}

        <p className="watch-scope">
          {identityChanged
            ? "监控目标或筛选条件已修改，保存后重新建立基线。"
            : "包含全部子目录。"}
          未勾选下载已有文件时，首次仅建立基线；之后新增或内容更新且匹配的文件会自动下载。
        </p>

        {error && (
          <p className="inline-error" role="alert">
            {error}
          </p>
        )}
      </form>
    </Dialog>
  );
}
