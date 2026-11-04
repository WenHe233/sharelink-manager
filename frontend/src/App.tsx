import { useCallback, useEffect, useRef, useState } from "react";
import {
  Activity,
  ArrowDownToLine,
  ArrowUpRight,
  ChevronRight,
  CircleHelp,
  Cloud,
  Database,
  FolderClosed,
  Folders,
  LayoutGrid,
  Link2,
  Loader2,
  Plus,
  Search,
  Settings2,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { ErrorPanel } from "@/components/common";
import { call, type ImportResult, type Snapshot } from "@/lib/api";
import { errorText } from "@/lib/utils";
import { DirectoryTree } from "@/components/directory-tree";
import { FilesView } from "@/components/files-view";
import { SourcesView } from "@/components/sources-view";
import { DownloadsView } from "@/components/downloads-view";
import { CloseDialog } from "@/components/close-dialog";
import { ActivityView, SettingsView } from "@/components/settings-view";

type View = "files" | "sources" | "downloads" | "activity" | "settings";
const nav = [
  { id: "files", label: "全部文件", icon: LayoutGrid },
  { id: "sources", label: "分享来源", icon: Link2 },
  { id: "downloads", label: "下载队列", icon: ArrowDownToLine },
  { id: "activity", label: "活动记录", icon: Activity },
] as const;

export default function App() {
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [error, setError] = useState("");
  const [view, setView] = useState<View>("files");
  const [sourceId, setSourceId] = useState("");
  const [folderId, setFolderId] = useState("");
  const [fileReset, setFileReset] = useState(0);
  const [importOpen, setImportOpen] = useState(false);
  const [helpOpen, setHelpOpen] = useState(false);
  const [legalOpen, setLegalOpen] = useState(false);
  const [licenses, setLicenses] = useState("");
  const [text, setText] = useState("");
  const [name, setName] = useState("");
  const [importing, setImporting] = useState(false);
  const [importErrors, setImportErrors] = useState<string[]>([]);
  const updating = useRef(false);
  const refresh = useCallback(async () => {
    if (updating.current) return;
    updating.current = true;
    try {
      setSnapshot(await call<Snapshot>("GetSnapshot"));
      setError("");
    } catch (e) {
      setError(errorText(e));
    } finally {
      updating.current = false;
    }
  }, []);
  useEffect(() => {
    void refresh();
    const timer = setInterval(() => void refresh(), 1500);
    return () => clearInterval(timer);
  }, [refresh]);
  useEffect(() => {
    const theme = snapshot?.settings.theme || "system";
    const media = window.matchMedia("(prefers-color-scheme: dark)");
    const update = () => {
      const dark = theme === "dark" || (theme === "system" && media.matches);
      document.documentElement.classList.toggle("dark", dark);
      if (window.go)
        void call("SetWindowTheme", dark ? "dark" : "light").catch((e) =>
          toast.error(errorText(e)),
        );
    };
    update();
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, [snapshot?.settings.theme]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setView("files");
        setTimeout(
          () =>
            document.querySelector<HTMLInputElement>("#file-search")?.focus(),
          50,
        );
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "n") {
        e.preventDefault();
        setImportOpen(true);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const navigate = (next: View) => {
    setView(next);
    if (next === "files") {
      setSourceId("");
      setFolderId("");
      setFileReset((n) => n + 1);
    }
  };
  const selectLocation = (id: string, nodeId = "") => {
    setSourceId(id);
    setFolderId(nodeId);
    setView("files");
  };
  const browseSource = (id: string, nodeId = "") => {
    selectLocation(id, nodeId);
    setFileReset((n) => n + 1);
  };
  const showImport = () => {
    setImportErrors([]);
    setImportOpen(true);
  };
  const handleImportResult = (result: ImportResult) => {
    if (result.added) {
      toast.success(`已添加 ${result.added} 个来源，正在读取目录`);
      void refresh();
    }
    if (result.duplicates) toast.info(`已跳过 ${result.duplicates} 个重复来源`);
    setImportErrors(result.errors || []);
    if (!result.errors?.length && (result.added || result.duplicates)) {
      setImportOpen(false);
      setText("");
      setName("");
      setView("sources");
    }
  };
  const importSources = async () => {
    setImporting(true);
    setImportErrors([]);
    try {
      handleImportResult(await call<ImportResult>("ImportSources", text, name));
    } catch (e) {
      setImportErrors([errorText(e)]);
    } finally {
      setImporting(false);
    }
  };
  const importFile = async () => {
    setImporting(true);
    try {
      handleImportResult(await call<ImportResult>("ImportSourceFile"));
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setImporting(false);
    }
  };
  const activeCount =
    snapshot?.downloads.filter((d) =>
      ["queued", "downloading", "verifying", "paused", "retry_wait"].includes(
        d.status,
      ),
    ).length || 0;
  const scanning = snapshot?.sources.some((s) => s.status === "scanning");
  const activeName =
    sourceId && view === "files"
      ? snapshot?.sources.find((s) => s.id === sourceId)?.name
      : "";
  const title =
    activeName ||
    (view === "settings" ? "偏好设置" : nav.find((n) => n.id === view)?.label);

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <button
          className="brand"
          onClick={() => navigate("files")}
          aria-label="sharelink-manager 首页"
        >
          <span className="brand-mark">
            <Folders size={23} strokeWidth={1.8} />
          </span>
          <span className="brand-name">sharelink-manager</span>
        </button>
        <button
          className="sidebar-search"
          onClick={() => {
            navigate("files");
            setTimeout(
              () =>
                document
                  .querySelector<HTMLInputElement>("#file-search")
                  ?.focus(),
              50,
            );
          }}
        >
          <Search size={15} />
          <span>搜索文件</span>
          <kbd>Ctrl K</kbd>
        </button>
        <div className="nav-label">工作空间</div>
        <nav className="nav-main" aria-label="主导航">
          {nav.map((n) => (
            <button
              key={n.id}
              className={`nav-item ${view === n.id && !activeName ? "active" : ""}`}
              onClick={() => navigate(n.id)}
            >
              <n.icon size={18} strokeWidth={1.8} />
              <span>{n.label}</span>
              {n.id === "downloads" && activeCount > 0 && (
                <span className="nav-count">{activeCount}</span>
              )}
            </button>
          ))}
        </nav>
        <div className="nav-label source-label">
          <span>我的来源</span>
          <button title="添加来源" aria-label="添加来源" onClick={showImport}>
            <Plus size={15} />
          </button>
        </div>
        <div className="sidebar-sources">
          {!snapshot ? (
            <div className="no-sources">
              <Loader2 size={18} className="animate-spin" />
              <p>正在读取来源…</p>
            </div>
          ) : snapshot.sources.length ? (
            <DirectoryTree
              sources={snapshot.sources}
              location={{
                sourceId: view === "files" ? sourceId : "",
                nodeId: folderId,
              }}
              onNavigate={browseSource}
            />
          ) : (
            <div className="no-sources">
              <FolderClosed size={19} />
              <p>还没有分享来源</p>
              <button onClick={showImport}>
                添加第一个链接 <Plus size={12} />
              </button>
            </div>
          )}
        </div>
        <div className="sidebar-bottom">
          <div className="sidebar-footer">
            <button
              className={view === "settings" ? "selected" : ""}
              onClick={() => navigate("settings")}
            >
              <Settings2 size={16} />
              偏好设置
            </button>
            <button
              aria-label="使用帮助"
              title="使用帮助"
              onClick={() => setHelpOpen(true)}
            >
              <CircleHelp size={17} />
            </button>
          </div>
        </div>
      </aside>
      <div className="workspace">
        <header className="topbar">
          <div className="breadcrumbs">
            <span>我的资料库</span>
            <ChevronRight size={13} />
            <strong>{title}</strong>
          </div>
          {scanning && (
            <div className="topbar-status">
              <Loader2 size={13} className="animate-spin" />
              <span>正在更新索引</span>
            </div>
          )}
        </header>
        <main
          className={`main-content ${view === "files" ? "file-workspace" : ""}`}
        >
          {error && (
            <ErrorPanel>
              {error}
              <Button
                size="sm"
                variant="outline"
                onClick={() => void refresh()}
              >
                重新连接
              </Button>
            </ErrorPanel>
          )}
          {snapshot?.desktop.error && (
            <ErrorPanel>{snapshot.desktop.error}</ErrorPanel>
          )}
          {!snapshot ? (
            <div className="boot-loading">
              <Loader2 className="animate-spin" size={26} />
              <span>正在打开资料库…</span>
            </div>
          ) : (
            <>
              {view === "files" && (
                <FilesView
                  snapshot={snapshot}
                  location={{ sourceId, nodeId: folderId }}
                  onNavigate={selectLocation}
                  resetToken={fileReset}
                  onAdd={showImport}
                  refresh={refresh}
                  onDownloads={() => navigate("downloads")}
                />
              )}
              {view === "sources" && (
                <SourcesView
                  snapshot={snapshot}
                  onAdd={showImport}
                  onBrowse={browseSource}
                  refresh={refresh}
                />
              )}
              {view === "downloads" && (
                <DownloadsView
                  snapshot={snapshot}
                  refresh={refresh}
                  onBrowse={() => navigate("files")}
                />
              )}
              {view === "activity" && <ActivityView snapshot={snapshot} />}
              {view === "settings" && (
                <SettingsView snapshot={snapshot} refresh={refresh} />
              )}
            </>
          )}
        </main>
      </div>
      <Dialog
        open={importOpen}
        onOpenChange={(open) => {
          if (!importing) setImportOpen(open);
        }}
        title="添加分享来源"
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void importSources();
          }}
        >
          <label className="field-label" htmlFor="source-links">
            文件夹链接 <span>支持批量添加，每行一个</span>
          </label>
          <textarea
            id="source-links"
            className="input link-input"
            rows={5}
            autoFocus
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={
              "https://mega.nz/folder/xxxxxxxx#解密密钥\nhttps://example-my.sharepoint.com/:f:/g/…"
            }
            spellCheck={false}
            required
            disabled={importing}
          />
          <label className="field-label mt-5" htmlFor="source-name">
            来源名称 <span>选填，单个链接时生效</span>
          </label>
          <input
            id="source-name"
            className="input"
            value={name}
            maxLength={120}
            onChange={(e) => setName(e.target.value)}
            placeholder="例如：设计素材、学习资料"
            disabled={importing}
          />
          <div className="hint-box">
            <Link2 size={16} />
            <span>
              支持 MEGA 和 OneDrive 企业版／SharePoint 公开分享。MEGA
              链接需保留密钥。
            </span>
          </div>
          {importErrors.length > 0 && (
            <ErrorPanel>
              <div className="import-errors">
                {importErrors.map((msg, i) => (
                  <p key={i}>{msg}</p>
                ))}
              </div>
            </ErrorPanel>
          )}
          <div className="dialog-footer">
            <Button
              type="button"
              variant="ghost"
              onClick={() => void importFile()}
              disabled={importing}
            >
              从 TXT 导入
            </Button>
            <div>
              <Button
                type="button"
                variant="outline"
                onClick={() => setImportOpen(false)}
                disabled={importing}
              >
                取消
              </Button>
              <Button type="submit" disabled={importing || !text.trim()}>
                {importing ? <Loader2 className="animate-spin" /> : <Plus />}
                添加并扫描
              </Button>
            </div>
          </div>
        </form>
      </Dialog>
      <Dialog
        open={helpOpen}
        onOpenChange={setHelpOpen}
        title="开始使用 sharelink-manager"
      >
        <div className="help-steps">
          <div>
            <span>01</span>
            <section>
              <h3>添加公开文件夹</h3>
              <p>
                粘贴 MEGA 或 OneDrive 企业版／SharePoint 公开文件夹链接，也可从
                TXT 导入。
              </p>
            </section>
          </div>
          <div>
            <span>02</span>
            <section>
              <h3>搜索、浏览与选择</h3>
              <p>
                全部文件支持跨来源搜索。进入一个来源可逐层浏览目录；勾选文件夹会包含其全部子文件。
              </p>
            </section>
          </div>
          <div>
            <span>03</span>
            <section>
              <h3>加入下载队列</h3>
              <p>
                文件保留目录层级，支持暂停和续传。完成后显示所用的校验方式。
              </p>
            </section>
          </div>
        </div>
        <div className="help-note">
          <p>
            <Cloud size={15} />
            MEGA 的传输配额仍然适用，额度不足时会保留进度。
          </p>
          <p>
            <Database size={15} />
            收起到托盘后继续扫描和下载；退出程序会保存进度。
          </p>
          <p>
            <Search size={15} />按 Ctrl + K 搜索，按 Ctrl + N 添加来源。
          </p>
        </div>
        <Button
          variant="ghost"
          className="mt-4"
          onClick={async () => {
            try {
              setLicenses(await call<string>("GetLicenses"));
              setHelpOpen(false);
              setLegalOpen(true);
            } catch (e) {
              toast.error(errorText(e));
            }
          }}
        >
          开源许可
        </Button>
        <Button
          className="w-full mt-5"
          onClick={() => {
            setHelpOpen(false);
            showImport();
          }}
        >
          添加分享来源
          <ArrowUpRight />
        </Button>
      </Dialog>
      <Dialog open={legalOpen} onOpenChange={setLegalOpen} title="开源许可">
        <pre className="legal-text">{licenses}</pre>
      </Dialog>
      <CloseDialog snapshot={snapshot} refresh={refresh} />
    </div>
  );
}
