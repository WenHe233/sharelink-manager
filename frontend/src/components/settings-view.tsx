import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MutableRefObject,
} from "react";
import {
  ArrowDownToLine,
  Bell,
  CalendarClock,
  Check,
  CircleAlert,
  DatabaseBackup,
  Download as DownloadIcon,
  Eye,
  EyeOff,
  FolderOpen,
  Globe,
  HardDrive,
  Laptop,
  Loader2,
  Moon,
  Palette,
  RotateCcw,
  Save,
  ShieldCheck,
  Sun,
  Upload,
  Wifi,
} from "lucide-react";
import { toast } from "sonner";
import { Select } from "@/components/ui/select";
import { Button } from "@/components/ui/button";
import {
  DensityToggle,
  applyDensity,
  type Density,
} from "@/components/ui/density-toggle";
import { SectionHeading } from "@/components/common";
import {
  api,
  type BackupImportResult,
  type ProxyTestResult,
  type Settings,
  type Snapshot,
  type Theme,
} from "@/lib/api";
import { cn, errorText } from "@/lib/utils";
import { PathTemplateField } from "@/components/path-template-field";

export { ActivityView, type ActivityViewProps } from "./activity-view";

export interface SettingsViewProps {
  snapshot: Snapshot;
  refresh: () => Promise<void>;
  density?: Density;
  onDensityChange?: (d: Density) => void;
  onThemeChange?: (t: Theme) => void;
  onDirtyChange?: (dirty: boolean) => void;
  saveRef?: MutableRefObject<(() => Promise<boolean>) | null>;
}

type NumericField = "concurrent" | "downloadLimitKiBps" | "retryLimit" | "scanHours";

interface NumericDrafts {
  concurrent: string;
  downloadLimitKiBps: string;
  retryLimit: string;
  scanHours: string;
}

const CONCURRENT_PRESETS = [1, 2, 3, 4] as const;
const SCAN_HOUR_PRESETS = [
  { value: 0, label: "关闭" },
  { value: 1, label: "1 小时" },
  { value: 6, label: "6 小时" },
  { value: 24, label: "24 小时" },
  { value: 168, label: "每周" },
] as const;

function toNumericDrafts(s: Settings): NumericDrafts {
  return {
    concurrent: String(s.concurrent),
    downloadLimitKiBps: String(s.downloadLimitKiBps),
    retryLimit: String(s.retryLimit),
    scanHours: String(s.scanHours),
  };
}

function parseIntDraft(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed || !/^\d+$/.test(trimmed)) return null;
  const num = Number(trimmed);
  return Number.isSafeInteger(num) ? num : null;
}

function comparableForm(s: Settings) {
  return {
    downloadDir: s.downloadDir,
    pathTemplate: s.pathTemplate,
    autoRetry: s.autoRetry,
    resumeOnStartup: s.resumeOnStartup,
    skipSingleFileConfirm: !!s.skipSingleFileConfirm,
    closeBehavior: s.closeBehavior,
    scanOnStartup: s.scanOnStartup,
    proxyUrl: s.proxyUrl,
    googleDriveAPIKey: s.googleDriveAPIKey || "",
    notifyOnComplete: !!s.notifyOnComplete,
    notifyOnWatch: !!s.notifyOnWatch,
    notifyOnError: !!s.notifyOnError,
  };
}

function applyThemePreview(theme: Theme) {
  if (typeof document === "undefined") return;
  const media = window.matchMedia("(prefers-color-scheme: dark)");
  const dark = theme === "dark" || (theme === "system" && media.matches);
  document.documentElement.classList.toggle("dark", dark);
}

export function SettingsView({
  snapshot,
  refresh,
  density,
  onDensityChange,
  onThemeChange,
  onDirtyChange,
  saveRef,
}: SettingsViewProps) {
  const [form, setForm] = useState<Settings>(() => ({ ...snapshot.settings }));
  const [drafts, setDrafts] = useState<NumericDrafts>(() =>
    toNumericDrafts(snapshot.settings),
  );
  const [touched, setTouched] = useState<Record<NumericField, boolean>>({
    concurrent: false,
    downloadLimitKiBps: false,
    retryLimit: false,
    scanHours: false,
  });

  // Instant appearance & OS startup controls (decoupled from form dirty state)
  const [activeTheme, setActiveTheme] = useState<Theme>(
    snapshot.settings.theme || "system",
  );
  const [localDensity, setLocalDensity] = useState<Density>(
    snapshot.settings.density || "compact",
  );
  const [launchAtStartup, setLaunchAtStartup] = useState<boolean>(
    !!snapshot.settings.launchAtStartup,
  );
  const [startupBusy, setStartupBusy] = useState(false);

  // Network & backup helpers
  const [showApiKey, setShowApiKey] = useState(false);
  const [detectingProxy, setDetectingProxy] = useState(false);
  const [testingProxy, setTestingProxy] = useState(false);
  const [proxyTestResult, setProxyTestResult] =
    useState<ProxyTestResult | null>(null);
  const [backupBusy, setBackupBusy] = useState<"" | "export" | "import" | "db">(
    "",
  );
  const [lastImportResult, setLastImportResult] =
    useState<BackupImportResult | null>(null);

  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [pathValid, setPathValid] = useState(false);

  const activeDensity: Density = density ?? localDensity;

  useEffect(() => {
    setActiveTheme(snapshot.settings.theme || "system");
  }, [snapshot.settings.theme]);

  useEffect(() => {
    if (density === undefined) {
      setLocalDensity(snapshot.settings.density || "compact");
    }
  }, [density, snapshot.settings.density]);

  // Keep closeBehavior in sync when changed from CloseDialog
  useEffect(() => {
    setForm((previous) => ({
      ...previous,
      closeBehavior: snapshot.settings.closeBehavior,
    }));
  }, [snapshot.settings.closeBehavior]);

  // Read authoritative OS startup flag on mount
  useEffect(() => {
    if (!snapshot.desktop.available) return;
    let live = true;
    api
      .getLaunchAtStartup()
      .then((enabled) => {
        if (live) setLaunchAtStartup(enabled);
      })
      .catch(() => {
        // Fallback silently to snapshot.settings.launchAtStartup
      });
    return () => {
      live = false;
    };
  }, [snapshot.desktop.available]);

  // Parse and validate all 4 numeric drafts
  const parsedNumbers = useMemo(() => {
    const concurrent = parseIntDraft(drafts.concurrent);
    const downloadLimitKiBps = parseIntDraft(drafts.downloadLimitKiBps);
    const retryLimit = parseIntDraft(drafts.retryLimit);
    const scanHours = parseIntDraft(drafts.scanHours);

    const concurrentValid =
      concurrent !== null && concurrent >= 1 && concurrent <= 4;
    const limitValid = downloadLimitKiBps !== null && downloadLimitKiBps >= 0;
    const retryValid =
      !form.autoRetry ||
      (retryLimit !== null && retryLimit >= 1 && retryLimit <= 20);
    const scanValid = scanHours !== null && scanHours >= 0 && scanHours <= 168;

    return {
      concurrent,
      downloadLimitKiBps,
      retryLimit,
      scanHours,
      concurrentValid,
      limitValid,
      retryValid,
      scanValid,
      allValid: concurrentValid && limitValid && retryValid && scanValid,
    };
  }, [drafts, form.autoRetry]);

  // Dirty calculation (strictly excludes instant theme, density, launchAtStartup)
  const dirty = useMemo(() => {
    const baseChanged =
      JSON.stringify(comparableForm(form)) !==
      JSON.stringify(comparableForm(snapshot.settings));
    if (baseChanged) return true;
    return (
      drafts.concurrent.trim() !== String(snapshot.settings.concurrent) ||
      drafts.downloadLimitKiBps.trim() !==
        String(snapshot.settings.downloadLimitKiBps) ||
      drafts.retryLimit.trim() !== String(snapshot.settings.retryLimit) ||
      drafts.scanHours.trim() !== String(snapshot.settings.scanHours)
    );
  }, [form, drafts, snapshot.settings]);

  const canSave = dirty && pathValid && parsedNumbers.allValid;

  const update = <K extends keyof Settings>(key: K, value: Settings[K]) => {
    setForm((f) => ({ ...f, [key]: value }));
    setSaved(false);
    if (key === "proxyUrl") {
      setProxyTestResult(null);
    }
  };

  const updateNumericDraft = (field: NumericField, raw: string) => {
    setDrafts((prev) => ({ ...prev, [field]: raw }));
    setSaved(false);
  };

  const markTouched = (field: NumericField) => {
    setTouched((prev) => (prev[field] ? prev : { ...prev, [field]: true }));
  };

  const discard = useCallback(() => {
    setForm({ ...snapshot.settings });
    setDrafts(toNumericDrafts(snapshot.settings));
    setTouched({
      concurrent: false,
      downloadLimitKiBps: false,
      retryLimit: false,
      scanHours: false,
    });
    setProxyTestResult(null);
    setSaved(false);
  }, [snapshot.settings]);

  const save = useCallback(async (): Promise<boolean> => {
    setTouched({
      concurrent: true,
      downloadLimitKiBps: true,
      retryLimit: true,
      scanHours: true,
    });
    if (!pathValid || !parsedNumbers.allValid) {
      toast.error("请先修正表单中的无效数值或路径模板");
      return false;
    }
    if (!dirty) return true;

    const payload: Settings = {
      ...form,
      concurrent: parsedNumbers.concurrent ?? snapshot.settings.concurrent,
      downloadLimitKiBps:
        parsedNumbers.downloadLimitKiBps ??
        snapshot.settings.downloadLimitKiBps,
      retryLimit: parsedNumbers.retryLimit ?? snapshot.settings.retryLimit,
      scanHours: parsedNumbers.scanHours ?? snapshot.settings.scanHours,
      theme: activeTheme,
      density: activeDensity,
      launchAtStartup,
    };

    setSaving(true);
    try {
      await api.saveSettings(payload);
      const savedSnapshot = await api.getSnapshot();
      setForm({ ...savedSnapshot.settings });
      setDrafts(toNumericDrafts(savedSnapshot.settings));
      setTouched({
        concurrent: false,
        downloadLimitKiBps: false,
        retryLimit: false,
        scanHours: false,
      });
      await refresh();
      setSaved(true);
      toast.success("设置已保存");
      return true;
    } catch (e) {
      toast.error(errorText(e));
      return false;
    } finally {
      setSaving(false);
    }
  }, [
    dirty,
    form,
    pathValid,
    parsedNumbers,
    snapshot.settings,
    activeTheme,
    activeDensity,
    launchAtStartup,
    refresh,
  ]);

  // Keep saveRef populated for App.tsx "保存并离开" guard
  const saveLatestRef = useRef(save);
  saveLatestRef.current = save;
  useEffect(() => {
    if (!saveRef) return;
    saveRef.current = () => saveLatestRef.current();
    return () => {
      saveRef.current = null;
    };
  }, [saveRef]);

  // Notify parent of dirty state changes (and clear on unmount)
  useEffect(() => {
    onDirtyChange?.(dirty);
  }, [dirty, onDirtyChange]);
  useEffect(() => {
    return () => {
      onDirtyChange?.(false);
    };
  }, [onDirtyChange]);

  // Ctrl+S shortcut & beforeunload guard
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s") {
        e.preventDefault();
        if (!saving && dirty) {
          void saveLatestRef.current();
        }
      }
    };
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      if (dirty) e.preventDefault();
    };
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("beforeunload", onBeforeUnload);
    };
  }, [dirty, saving]);

  // Instant Theme switcher (decoupled from dirty)
  const handleThemeSelect = async (next: Theme) => {
    const prev = activeTheme;
    setActiveTheme(next);
    applyThemePreview(next);
    if (onThemeChange) {
      onThemeChange(next);
      return;
    }
    try {
      await api.setTheme(next);
      await refresh();
    } catch (e) {
      setActiveTheme(prev);
      applyThemePreview(prev);
      toast.error(errorText(e));
    }
  };

  // Instant Density switcher (decoupled from dirty)
  const handleDensitySelect = async (next: Density) => {
    const prev = activeDensity;
    if (onDensityChange) {
      onDensityChange(next);
      return;
    }
    setLocalDensity(next);
    applyDensity(next);
    try {
      await api.setDensity(next);
      await refresh();
    } catch (e) {
      setLocalDensity(prev);
      applyDensity(prev);
      toast.error(errorText(e));
    }
  };

  // Instant Launch-at-startup toggle
  const handleStartupToggle = async (enabled: boolean) => {
    const prev = launchAtStartup;
    setLaunchAtStartup(enabled);
    setStartupBusy(true);
    try {
      await api.setLaunchAtStartup(enabled);
      await refresh();
      toast.success(enabled ? "已开启开机静默自启动" : "已关闭开机自启动");
    } catch (e) {
      setLaunchAtStartup(prev);
      toast.error(errorText(e));
    } finally {
      setStartupBusy(false);
    }
  };

  const chooseDirectory = async () => {
    try {
      const dir = await api.chooseDownloadDirectory();
      if (dir) update("downloadDir", dir);
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const openDataFolder = async () => {
    try {
      await api.openDataFolder();
    } catch (e) {
      toast.error(errorText(e));
    }
  };

  const handleDetectSystemProxy = async () => {
    setDetectingProxy(true);
    try {
      const detected = (await api.detectSystemProxy()).trim();
      if (!detected) {
        toast.info("未检测到已启用的系统代理");
        return;
      }
      update("proxyUrl", detected);
      toast.success(`已读取系统代理：${detected}`);
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setDetectingProxy(false);
    }
  };

  const handleTestProxy = async () => {
    setTestingProxy(true);
    setProxyTestResult(null);
    try {
      const result = await api.testProxy(form.proxyUrl.trim());
      setProxyTestResult(result);
      if (result.ok) {
        toast.success(result.message || `连接成功（延迟 ${result.latencyMs} ms）`);
      } else {
        toast.error(result.message || "代理连通性测试失败");
      }
    } catch (e) {
      const msg = errorText(e);
      setProxyTestResult({
        ok: false,
        latencyMs: 0,
        status: 0,
        message: msg,
      });
      toast.error(msg);
    } finally {
      setTestingProxy(false);
    }
  };

  const handleExportJSON = async () => {
    setBackupBusy("export");
    try {
      const destPath = await api.chooseBackupPath("json");
      if (!destPath) return;
      await api.exportBackupToFile(destPath);
      toast.success(`配置备份已导出到：${destPath}`);
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBackupBusy("");
    }
  };

  const handleImportJSON = async () => {
    setBackupBusy("import");
    try {
      const raw = await api.chooseJSONImportFile();
      if (!raw) return;
      const res = await api.importBackupJSON(raw);
      setLastImportResult(res);
      const fresh = await api.getSnapshot();
      setForm({ ...fresh.settings });
      setDrafts(toNumericDrafts(fresh.settings));
      setActiveTheme(fresh.settings.theme || "system");
      if (density === undefined) {
        setLocalDensity(fresh.settings.density || "compact");
      }
      await refresh();
      const summary = `导入完成：新增来源 ${res.sourcesAdded} 个（跳过 ${res.sourcesSkipped}）、新增监控 ${res.watchesAdded} 条（跳过 ${res.watchesSkipped}）${res.settingsApplied ? "，已应用偏好设置" : ""}`;
      if (res.warnings?.length) {
        toast.warning(`${summary}，含 ${res.warnings.length} 条提示`);
      } else {
        toast.success(summary);
      }
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBackupBusy("");
    }
  };

  const handleBackupDB = async () => {
    setBackupBusy("db");
    try {
      const destPath = await api.chooseBackupPath("db");
      if (!destPath) return;
      await api.backupDatabase(destPath);
      toast.success(`SQLite 数据库热备份已保存到：${destPath}`);
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setBackupBusy("");
    }
  };

  // Error display rules: never flash red while a field is freshly cleared mid-typing until blur or save
  const showConcurrentError =
    !parsedNumbers.concurrentValid &&
    (touched.concurrent || drafts.concurrent.trim() !== "");
  const showLimitError =
    !parsedNumbers.limitValid &&
    (touched.downloadLimitKiBps || drafts.downloadLimitKiBps.trim() !== "");
  const showRetryError =
    form.autoRetry &&
    !parsedNumbers.retryValid &&
    (touched.retryLimit || drafts.retryLimit.trim() !== "");
  const showScanError =
    !parsedNumbers.scanValid &&
    (touched.scanHours || drafts.scanHours.trim() !== "");

  const hasMaskedProxyCredentials = form.proxyUrl.includes("******");

  const speedConversionHint =
    parsedNumbers.limitValid && parsedNumbers.downloadLimitKiBps !== null
      ? parsedNumbers.downloadLimitKiBps === 0
        ? "不限速"
        : `≈ ${(parsedNumbers.downloadLimitKiBps / 1024).toFixed(2)} MB/s`
      : "";

  return (
    <>
      <SectionHeading title="偏好设置">
        <Button
          disabled={saving || !canSave}
          onClick={() => void save()}
        >
          {saving ? (
            <Loader2 className="animate-spin" />
          ) : saved && !dirty ? (
            <Check />
          ) : (
            <Save />
          )}
          {saved && !dirty ? "已保存" : "保存设置"}
        </Button>
      </SectionHeading>

      <div className="settings-layout">
        <div className="settings-main">
          {/* 下载与传输 */}
          <section className="settings-card">
            <div className="settings-card-title">
              <ArrowDownToLine size={19} />
              <h2>下载与交互</h2>
            </div>

            <div className="settings-field">
              <label htmlFor="download-dir">保存位置</label>
              <div className="directory-field">
                <input
                  id="download-dir"
                  className="input"
                  value={form.downloadDir}
                  onChange={(e) => update("downloadDir", e.target.value)}
                />
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => void chooseDirectory()}
                >
                  <FolderOpen />
                  选择目录
                </Button>
              </div>
            </div>

            <PathTemplateField
              id="download-template"
              value={form.pathTemplate}
              onChange={(value) => update("pathTemplate", value)}
              directory={form.downloadDir}
              onValid={setPathValid}
            />

            <div className="setting-row">
              <div>
                <label htmlFor="skip-single-confirm">
                  单文件点击直接加入队列（跳过确认弹窗）
                </label>
                <p>
                  开启后，在文件列表点击单个文件下载按钮时直接按默认目录与模板入队，多选或文件夹仍保留确认弹窗。
                </p>
              </div>
              <input
                id="skip-single-confirm"
                type="checkbox"
                role="switch"
                className="switch"
                checked={!!form.skipSingleFileConfirm}
                onChange={(e) =>
                  update("skipSingleFileConfirm", e.target.checked)
                }
              />
            </div>

            <div className="setting-row">
              <div>
                <label htmlFor="concurrent">同时下载数</label>
                <p>允许 1 至 4 个并发文件下载。</p>
                <div className="mt-2 flex flex-wrap gap-1.5">
                  {CONCURRENT_PRESETS.map((n) => {
                    const active = parsedNumbers.concurrent === n;
                    return (
                      <button
                        key={n}
                        type="button"
                        className={cn("tag-chip", active && "active")}
                        aria-pressed={active}
                        onClick={() => updateNumericDraft("concurrent", String(n))}
                      >
                        {n} 个
                      </button>
                    );
                  })}
                </div>
              </div>
              <div className="number-setting">
                <input
                  id="concurrent"
                  className="input"
                  inputMode="numeric"
                  value={drafts.concurrent}
                  onChange={(e) =>
                    updateNumericDraft("concurrent", e.target.value)
                  }
                  onBlur={() => markTouched("concurrent")}
                />
                <span>个文件</span>
              </div>
            </div>
            {showConcurrentError && (
              <p className="inline-error settings-validation" role="alert">
                同时下载数需为 1 至 4 的整数。
              </p>
            )}

            <div className="setting-row">
              <div>
                <label htmlFor="download-limit">总下载限速</label>
                <p>所有下载共享，0 表示不限速，保存后立即生效。</p>
              </div>
              <div className="flex flex-col items-end gap-1">
                <div className="number-setting">
                  <input
                    id="download-limit"
                    className="input"
                    inputMode="numeric"
                    value={drafts.downloadLimitKiBps}
                    onChange={(e) =>
                      updateNumericDraft("downloadLimitKiBps", e.target.value)
                    }
                    onBlur={() => markTouched("downloadLimitKiBps")}
                  />
                  <span>KiB/s</span>
                </div>
                {speedConversionHint && (
                  <span className="text-[12px] text-muted-foreground tabular-nums">
                    {speedConversionHint}
                  </span>
                )}
              </div>
            </div>
            {showLimitError && (
              <p className="inline-error settings-validation" role="alert">
                总下载限速需为非负整数（KiB/s）。
              </p>
            )}

            <div className="setting-row">
              <div>
                <label htmlFor="auto-retry">临时故障自动重试</label>
                <p>网络中断、限流或配额不足时等待后自动重试。</p>
              </div>
              <input
                id="auto-retry"
                type="checkbox"
                role="switch"
                className="switch"
                checked={form.autoRetry}
                onChange={(e) => update("autoRetry", e.target.checked)}
              />
            </div>

            <div className="setting-row">
              <div>
                <label htmlFor="retry-limit">最多自动重试次数</label>
                <p>逐步延长等待时间（1 至 20 次）；达到上限后可手动重试。</p>
              </div>
              <div className="number-setting">
                <input
                  id="retry-limit"
                  className="input"
                  inputMode="numeric"
                  value={drafts.retryLimit}
                  disabled={!form.autoRetry}
                  onChange={(e) =>
                    updateNumericDraft("retryLimit", e.target.value)
                  }
                  onBlur={() => markTouched("retryLimit")}
                />
                <span>次</span>
              </div>
            </div>
            {showRetryError && (
              <p className="inline-error settings-validation" role="alert">
                最多自动重试次数需为 1 至 20 的整数。
              </p>
            )}

            <div className="setting-row">
              <div>
                <label htmlFor="resume-startup">启动时恢复未完成下载</label>
                <p>仅恢复退出前的任务；手动暂停或取消的任务保持原状态。</p>
              </div>
              <input
                id="resume-startup"
                type="checkbox"
                role="switch"
                className="switch"
                checked={form.resumeOnStartup}
                onChange={(e) => update("resumeOnStartup", e.target.checked)}
              />
            </div>
          </section>

          {/* 索引更新 */}
          <section className="settings-card">
            <div className="settings-card-title">
              <CalendarClock size={19} />
              <h2>索引更新</h2>
            </div>

            <div className="setting-row">
              <div>
                <label htmlFor="scan-hours">自动扫描间隔</label>
                <p>0 表示关闭自动扫描，范围 0 至 168 小时。</p>
                <div className="mt-2 flex flex-wrap gap-1.5">
                  {SCAN_HOUR_PRESETS.map((preset) => {
                    const active = parsedNumbers.scanHours === preset.value;
                    return (
                      <button
                        key={preset.value}
                        type="button"
                        className={cn("tag-chip", active && "active")}
                        aria-pressed={active}
                        onClick={() =>
                          updateNumericDraft("scanHours", String(preset.value))
                        }
                      >
                        {preset.label}
                      </button>
                    );
                  })}
                </div>
              </div>
              <div className="number-setting">
                <input
                  id="scan-hours"
                  className="input"
                  inputMode="numeric"
                  value={drafts.scanHours}
                  onChange={(e) =>
                    updateNumericDraft("scanHours", e.target.value)
                  }
                  onBlur={() => markTouched("scanHours")}
                />
                <span>小时</span>
              </div>
            </div>
            {showScanError && (
              <p className="inline-error settings-validation" role="alert">
                自动扫描间隔需为 0 至 168 的整数（0 表示关闭）。
              </p>
            )}

            <div className="setting-row">
              <div>
                <label htmlFor="startup-scan">启动时检查到期来源</label>
                <p>程序启动后自动刷新已超过扫描间隔的分享来源。</p>
              </div>
              <input
                type="checkbox"
                role="switch"
                className="switch"
                id="startup-scan"
                checked={form.scanOnStartup}
                onChange={(e) => update("scanOnStartup", e.target.checked)}
              />
            </div>
          </section>

          {/* 网络与代理 */}
          <section className="settings-card">
            <div className="settings-card-title">
              <Wifi size={19} />
              <h2>网络与代理</h2>
            </div>

            <div className="settings-field">
              <label htmlFor="proxy-url">代理地址</label>
              <p>
                支持 http://、https://、socks5://；留空则使用系统环境变量代理。
              </p>
              <input
                id="proxy-url"
                className="input"
                placeholder="例如：http://127.0.0.1:7890 或 socks5://127.0.0.1:10808"
                value={form.proxyUrl}
                onChange={(e) => update("proxyUrl", e.target.value)}
                spellCheck={false}
                autoComplete="off"
              />
              {hasMaskedProxyCredentials && (
                <p className="field-help flex items-center gap-1.5">
                  <ShieldCheck size={14} className="shrink-0 text-primary" />
                  已通过 Windows DPAPI 加密保存代理凭据（已脱敏显示）。保持不变会保留原有账号密码。
                </p>
              )}
              <div className="mt-3 flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={detectingProxy}
                  onClick={() => void handleDetectSystemProxy()}
                >
                  {detectingProxy ? (
                    <Loader2 className="animate-spin" />
                  ) : (
                    <Globe />
                  )}
                  读取系统代理
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={testingProxy}
                  onClick={() => void handleTestProxy()}
                >
                  {testingProxy ? (
                    <Loader2 className="animate-spin" />
                  ) : (
                    <Wifi />
                  )}
                  测试连通性
                </Button>
                {proxyTestResult && (
                  <span
                    className={cn(
                      "badge",
                      proxyTestResult.ok ? "badge-green" : "badge-red",
                    )}
                    role="status"
                  >
                    {proxyTestResult.ok ? (
                      <Check size={12} />
                    ) : (
                      <CircleAlert size={12} />
                    )}
                    {proxyTestResult.ok
                      ? `连通正常 · HTTP ${proxyTestResult.status} · ${proxyTestResult.latencyMs} ms`
                      : proxyTestResult.message}
                  </span>
                )}
              </div>
            </div>

            <div className="settings-field border-t border-border">
              <label htmlFor="gdrive-api-key">
                Google Drive API Key（选填）
              </label>
              <p>
                配置后可显著提升 Google Drive 公开文件夹的扫描速度与 API 配额，留空时自动回退公开页面解析。
              </p>
              <div className="password-input-wrap mt-2.5">
                <input
                  id="gdrive-api-key"
                  type={showApiKey ? "text" : "password"}
                  className="input !mt-0"
                  placeholder="AIza..."
                  value={form.googleDriveAPIKey || ""}
                  onChange={(e) => update("googleDriveAPIKey", e.target.value)}
                  spellCheck={false}
                  autoComplete="off"
                />
                <button
                  type="button"
                  className="password-toggle-btn"
                  aria-label={showApiKey ? "隐藏 API Key" : "显示 API Key"}
                  title={showApiKey ? "隐藏" : "显示"}
                  onClick={() => setShowApiKey((v) => !v)}
                >
                  {showApiKey ? <EyeOff size={15} /> : <Eye size={15} />}
                </button>
              </div>
            </div>
          </section>

          {/* 桌面与通知 */}
          <section className="settings-card">
            <div className="settings-card-title">
              <Bell size={19} />
              <h2>桌面与通知</h2>
            </div>

            {snapshot.desktop.available && (
              <>
                <div className="setting-row">
                  <div>
                    <label htmlFor="launch-at-startup">
                      开机静默自启动（最小化到托盘）
                    </label>
                    <p>
                      登录 Windows 后自动在后台启动并收起到系统托盘，立即生效。
                    </p>
                  </div>
                  <input
                    id="launch-at-startup"
                    type="checkbox"
                    role="switch"
                    className="switch"
                    checked={launchAtStartup}
                    disabled={startupBusy}
                    onChange={(e) =>
                      void handleStartupToggle(e.target.checked)
                    }
                  />
                </div>

                <div className="setting-row">
                  <div>
                    <label htmlFor="close-behavior">关闭窗口时</label>
                    <p>后台运行时，扫描、监控和下载会继续；可从托盘菜单退出。</p>
                  </div>
                  <Select
                    id="close-behavior"
                    label="关闭窗口时"
                    value={form.closeBehavior}
                    onValueChange={(v) =>
                      update("closeBehavior", v as Settings["closeBehavior"])
                    }
                    options={[
                      { value: "ask", label: "询问我" },
                      {
                        value: "tray",
                        label: "收起到托盘",
                        disabled: !snapshot.desktop.trayAvailable,
                      },
                      { value: "exit", label: "退出程序" },
                    ]}
                  />
                </div>
              </>
            )}

            <div className="setting-row">
              <div>
                <label htmlFor="notify-complete">下载完成时发送托盘通知</label>
                <p>任务全部完成或单个文件校验通过后弹出桌面气泡提醒。</p>
              </div>
              <input
                id="notify-complete"
                type="checkbox"
                role="switch"
                className="switch"
                checked={!!form.notifyOnComplete}
                onChange={(e) => update("notifyOnComplete", e.target.checked)}
              />
            </div>

            <div className="setting-row">
              <div>
                <label htmlFor="notify-watch">目录监控入队时发送通知</label>
                <p>监控规则检测到新增或更新文件并加入下载队列时提醒。</p>
              </div>
              <input
                id="notify-watch"
                type="checkbox"
                role="switch"
                className="switch"
                checked={!!form.notifyOnWatch}
                onChange={(e) => update("notifyOnWatch", e.target.checked)}
              />
            </div>

            <div className="setting-row">
              <div>
                <label htmlFor="notify-error">扫描或下载出错时发送通知</label>
                <p>来源失效、访问需密码或下载失败达到重试上限时提醒。</p>
              </div>
              <input
                id="notify-error"
                type="checkbox"
                role="switch"
                className="switch"
                checked={!!form.notifyOnError}
                onChange={(e) => update("notifyOnError", e.target.checked)}
              />
            </div>
          </section>

          {/* 外观 */}
          <section className="settings-card">
            <div className="settings-card-title">
              <Palette size={19} />
              <h2>外观</h2>
            </div>

            <div className="settings-field">
              <span className="field-label" id="theme-group-label">
                界面主题 <span>切换后即时生效</span>
              </span>
              <div
                className="theme-options !py-2"
                role="group"
                aria-labelledby="theme-group-label"
              >
                {(
                  [
                    { id: "light", label: "浅色", icon: Sun },
                    { id: "dark", label: "深色", icon: Moon },
                    { id: "system", label: "跟随系统", icon: Laptop },
                  ] as const
                ).map((t) => {
                  const selected = activeTheme === t.id;
                  return (
                    <button
                      key={t.id}
                      type="button"
                      aria-pressed={selected}
                      className={selected ? "active" : ""}
                      onClick={() => void handleThemeSelect(t.id)}
                    >
                      <t.icon size={19} />
                      {t.label}
                      {selected && <Check size={14} />}
                    </button>
                  );
                })}
              </div>
            </div>

            <div className="setting-row">
              <div>
                <span className="block text-[13px] font-medium text-foreground">
                  界面密度
                </span>
                <p>即时调整文件列表、下载卡片和监控条目的行高与间距。</p>
              </div>
              <DensityToggle
                size="md"
                value={activeDensity}
                onChange={(next) => void handleDensitySelect(next)}
              />
            </div>
          </section>

          {/* 数据备份与配置迁移 */}
          <section className="settings-card">
            <div className="settings-card-title">
              <DatabaseBackup size={19} />
              <h2>数据备份与配置迁移</h2>
            </div>

            <div className="setting-row">
              <div>
                <span className="block text-[13px] font-medium text-foreground">
                  配置导出与导入（JSON）
                </span>
                <p>
                  导出所有分享来源、目录监控规则与非敏感偏好设置（不含密码与代理凭据），方便多设备迁移。
                </p>
              </div>
              <div className="flex shrink-0 flex-wrap items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={!!backupBusy}
                  onClick={() => void handleExportJSON()}
                >
                  {backupBusy === "export" ? (
                    <Loader2 className="animate-spin" />
                  ) : (
                    <DownloadIcon />
                  )}
                  导出配置 (JSON)
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={!!backupBusy}
                  onClick={() => void handleImportJSON()}
                >
                  {backupBusy === "import" ? (
                    <Loader2 className="animate-spin" />
                  ) : (
                    <Upload />
                  )}
                  导入配置 (JSON)
                </Button>
              </div>
            </div>

            {lastImportResult && (
              <div className="pb-4 text-[12px] text-muted-foreground">
                <div className="rounded-lg border border-border bg-muted px-3 py-2.5">
                  <strong className="text-foreground">最近一次导入结果：</strong>
                  新增来源 {lastImportResult.sourcesAdded} 个（跳过{" "}
                  {lastImportResult.sourcesSkipped} 个），新增监控{" "}
                  {lastImportResult.watchesAdded} 条（跳过{" "}
                  {lastImportResult.watchesSkipped} 条）
                  {lastImportResult.settingsApplied ? "，已应用偏好设置" : ""}。
                  {lastImportResult.warnings?.length > 0 && (
                    <ul className="mt-1.5 list-disc pl-4 text-destructive">
                      {lastImportResult.warnings.map((w, i) => (
                        <li key={i}>{w}</li>
                      ))}
                    </ul>
                  )}
                </div>
              </div>
            )}

            <div className="setting-row">
              <div>
                <span className="block text-[13px] font-medium text-foreground">
                  在线热备份数据库（SQLite）
                </span>
                <p>
                  使用 SQLite VACUUM INTO 生成完整一致性快照，无需退出应用或暂停下载。
                </p>
              </div>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={!!backupBusy}
                onClick={() => void handleBackupDB()}
              >
                {backupBusy === "db" ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <DatabaseBackup />
                )}
                在线热备份数据库 (SQLite)
              </Button>
            </div>
          </section>
        </div>

        <aside className="settings-side">
          <div className="settings-info">
            <span className="info-icon">
              <HardDrive size={24} />
            </span>
            <h3>数据目录</h3>
            <code>{snapshot.dataDir}</code>
            <Button
              type="button"
              variant="outline"
              className="w-full"
              onClick={() => void openDataFolder()}
            >
              <FolderOpen />
              打开数据目录
            </Button>
          </div>
          <div className="about-card">
            <strong>sharelink-manager</strong>
            <span>版本 {snapshot.version}</span>
          </div>
          {dirty && (
            <div className="unsaved-note">
              <CircleAlert size={15} className="shrink-0" />
              有未保存的设置更改
            </div>
          )}
        </aside>
      </div>

      {dirty && (
        <div className="sticky-save-bar" role="region" aria-label="未保存的设置操作栏">
          <div className="sticky-save-bar-info">
            <CircleAlert size={16} className="shrink-0" />
            <span>有未保存的设置更改</span>
          </div>
          <div className="sticky-save-bar-actions">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={saving}
              onClick={discard}
            >
              <RotateCcw />
              放弃更改
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={saving || !canSave}
              onClick={() => void save()}
            >
              {saving ? <Loader2 className="animate-spin" /> : <Save />}
              保存设置 (Ctrl+S)
            </Button>
          </div>
        </div>
      )}
    </>
  );
}
