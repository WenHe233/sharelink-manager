import { useEffect, useState } from "react";
import {
  Activity,
  ArrowDownToLine,
  CalendarClock,
  Check,
  CircleAlert,
  CircleCheck,
  FolderOpen,
  HardDrive,
  Laptop,
  Loader2,
  Moon,
  Palette,
  Save,
  Sun,
  Wifi,
} from "lucide-react";
import { toast } from "sonner";
import { Select } from "@/components/ui/select";
import { Button } from "@/components/ui/button";
import { Empty, SectionHeading } from "@/components/common";
import { call, type Settings, type Snapshot } from "@/lib/api";
import { date, errorText } from "@/lib/utils";
import { PathTemplateField } from "@/components/path-template-field";

export function SettingsView({
  snapshot,
  refresh,
}: {
  snapshot: Snapshot;
  refresh: () => Promise<void>;
}) {
  const [form, setForm] = useState<Settings>({ ...snapshot.settings });
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [pathValid, setPathValid] = useState(false);
  const dirty = JSON.stringify(form) !== JSON.stringify(snapshot.settings);
  const update = <K extends keyof Settings>(key: K, value: Settings[K]) => {
    setForm((f) => ({ ...f, [key]: value }));
    setSaved(false);
  };
  const save = async () => {
    setSaving(true);
    try {
      await call("SaveSettings", form);
      const savedSnapshot = await call<Snapshot>("GetSnapshot");
      setForm({ ...savedSnapshot.settings });
      await refresh();
      setSaved(true);
      toast.success("设置已保存");
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setSaving(false);
    }
  };
  const choose = async () => {
    try {
      const dir = await call<string>("ChooseDownloadDirectory");
      if (dir) update("downloadDir", dir);
    } catch (e) {
      toast.error(errorText(e));
    }
  };
  const dataFolder = async () => {
    try {
      await call("OpenDataFolder");
    } catch (e) {
      toast.error(errorText(e));
    }
  };
  useEffect(() => {
    const beforeUnload = (e: BeforeUnloadEvent) => {
      if (dirty) e.preventDefault();
    };
    window.addEventListener("beforeunload", beforeUnload);
    return () => window.removeEventListener("beforeunload", beforeUnload);
  }, [dirty]);

  return (
    <>
      <SectionHeading title="偏好设置">
        <Button
          disabled={saving || !dirty || !pathValid}
          onClick={() => void save()}
        >
          {saving ? (
            <Loader2 className="animate-spin" />
          ) : saved ? (
            <Check />
          ) : (
            <Save />
          )}
          {saved && !dirty ? "已保存" : "保存设置"}
        </Button>
      </SectionHeading>
      <div className="settings-layout">
        <div className="settings-main">
          <section className="settings-card">
            <div className="settings-card-title">
              <ArrowDownToLine size={19} />
              <h2>下载</h2>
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
                <Button variant="outline" onClick={() => void choose()}>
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
                <label htmlFor="concurrent">同时下载数</label>
              </div>
              <Select
                id="concurrent"
                label="同时下载数"
                className="compact-select"
                value={String(form.concurrent)}
                onValueChange={(v) => update("concurrent", Number(v))}
                options={[1, 2, 3, 4].map((n) => ({
                  value: String(n),
                  label: `${n} 个文件`,
                }))}
              />
            </div>
          </section>
          <section className="settings-card">
            <div className="settings-card-title">
              <CalendarClock size={19} />
              <h2>索引更新</h2>
            </div>
            <div className="setting-row">
              <div>
                <label htmlFor="scan-hours">自动扫描间隔</label>
              </div>
              <Select
                id="scan-hours"
                label="自动扫描间隔"
                className="compact-select"
                value={String(form.scanHours)}
                onValueChange={(v) => update("scanHours", Number(v))}
                options={[0, 1, 3, 6, 12, 24, 48, 168].map((n) => ({
                  value: String(n),
                  label: n ? `每 ${n} 小时` : "关闭",
                }))}
              />
            </div>
            <div className="setting-row">
              <div>
                <label htmlFor="startup-scan">启动时检查到期来源</label>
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
          <section className="settings-card">
            <div className="settings-card-title">
              <Wifi size={19} />
              <h2>网络</h2>
            </div>
            <div className="settings-field">
              <label htmlFor="proxy-url">代理地址</label>
              <p>留空使用环境变量代理</p>
              <input
                id="proxy-url"
                className="input"
                placeholder="例如：http://127.0.0.1:7890"
                value={form.proxyUrl}
                onChange={(e) => update("proxyUrl", e.target.value)}
                spellCheck={false}
                autoComplete="off"
              />
            </div>
          </section>
          <section className="settings-card">
            <div className="settings-card-title">
              <Palette size={19} />
              <h2>外观</h2>
            </div>
            <div className="theme-options">
              {[
                { id: "light", label: "浅色", icon: Sun },
                { id: "dark", label: "深色", icon: Moon },
                { id: "system", label: "跟随系统", icon: Laptop },
              ].map((t) => (
                <button
                  key={t.id}
                  className={form.theme === t.id ? "active" : ""}
                  onClick={() => update("theme", t.id as Settings["theme"])}
                >
                  <t.icon size={20} />
                  {t.label}
                  {form.theme === t.id && <Check size={14} />}
                </button>
              ))}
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
              variant="outline"
              className="w-full"
              onClick={() => void dataFolder()}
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
              <CircleAlert size={15} />
              有未保存的设置
            </div>
          )}
        </aside>
      </div>
    </>
  );
}

export function ActivityView({ snapshot }: { snapshot: Snapshot }) {
  return (
    <>
      <SectionHeading title="活动记录" />
      <section className="content-card activity-card">
        <div className="activity-title">
          <Activity size={17} />
          <h2>最近活动</h2>
          <span>显示最近 100 条</span>
        </div>
        {!snapshot.activities.length ? (
          <Empty icon={<Activity size={28} />} title="还没有活动记录" />
        ) : (
          <div className="activity-list">
            {snapshot.activities.map((item) => (
              <article
                className={`activity-item activity-${item.kind}`}
                key={item.id}
              >
                <span className="activity-symbol">
                  {item.kind === "error" ? (
                    <CircleAlert size={17} />
                  ) : item.kind === "download" ? (
                    <ArrowDownToLine size={17} />
                  ) : (
                    <CircleCheck size={17} />
                  )}
                </span>
                <div>
                  <h3>{item.message}</h3>
                  <span>{item.sourceName}</span>
                </div>
                <time>{date(item.time)}</time>
              </article>
            ))}
          </div>
        )}
      </section>
    </>
  );
}
