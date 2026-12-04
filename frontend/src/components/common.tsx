import {
  ArrowUpRight,
  Check,
  CheckCircle2,
  CircleAlert,
  Clock,
  FolderOpen,
  HardDrive,
  KeyRound,
  Link2,
  Loader2,
  PauseCircle,
  Plus,
  Radio,
  Sparkles,
  X,
} from "lucide-react";
import type { CSSProperties, ReactNode } from "react";
import { Button } from "@/components/ui/button";
import {
  getFileIcon,
  getFileIconClass,
  normalizeFileCategory,
} from "@/lib/file-icons";
import type { Provider, ProviderInfo } from "@/lib/types";
import { cn } from "@/lib/utils";

export type BadgeTone = "green" | "amber" | "red" | "muted" | "blue";

export interface ProviderMeta {
  id: Provider;
  label: string;
  shortLabel: string;
  supportsPassword: boolean;
  supportsApiKey: boolean;
  supportsSubtree: boolean;
  tone: BadgeTone;
  badgeStyle?: CSSProperties;
  hints: string[];
}

export const PROVIDER_ORDER: readonly Provider[] = [
  "mega",
  "onedrive_share",
  "onedrive_personal",
  "gdrive",
  "nextcloud",
  "openlist",
  "webdav",
];

export const PROVIDER_META: Record<Provider, ProviderMeta> = {
  mega: {
    id: "mega",
    label: "MEGA",
    shortLabel: "MEGA",
    supportsPassword: false,
    supportsApiKey: false,
    supportsSubtree: false,
    tone: "red",
    hints: [
      "支持 https://mega.nz/folder/...#解密密钥",
      "链接必须保留 # 后的解密密钥",
    ],
  },
  onedrive_share: {
    id: "onedrive_share",
    label: "OneDrive 企业版",
    shortLabel: "OneDrive 企业",
    supportsPassword: true,
    supportsApiKey: false,
    supportsSubtree: true,
    tone: "blue",
    hints: [
      "支持 *.sharepoint.com 与 *.sharepoint.cn 公开文件夹分享链接",
      "支持带访问密码的加密分享（可直接粘贴含密码的文本）",
    ],
  },
  onedrive_personal: {
    id: "onedrive_personal",
    label: "OneDrive 个人版",
    shortLabel: "OneDrive 个人",
    supportsPassword: false,
    supportsApiKey: false,
    supportsSubtree: true,
    tone: "blue",
    badgeStyle: {
      background: "var(--file-code-bg)",
      color: "var(--file-code-fg)",
      borderColor: "var(--file-code-border)",
    },
    hints: ["支持 1drv.ms 与 onedrive.live.com 公开文件夹链接"],
  },
  gdrive: {
    id: "gdrive",
    label: "Google Drive",
    shortLabel: "Google Drive",
    supportsPassword: false,
    supportsApiKey: true,
    supportsSubtree: true,
    tone: "green",
    hints: [
      "支持 drive.google.com/drive/folders/... 公开文件夹链接",
      "无需 API Key 即可扫描；配置 Google Drive API Key 可获得更快更完整的大目录扫描",
    ],
  },
  nextcloud: {
    id: "nextcloud",
    label: "Nextcloud",
    shortLabel: "Nextcloud",
    supportsPassword: true,
    supportsApiKey: false,
    supportsSubtree: true,
    tone: "muted",
    badgeStyle: {
      background: "var(--file-image-bg)",
      color: "var(--file-image-fg)",
      borderColor: "var(--file-image-border)",
    },
    hints: [
      "支持 Nextcloud / OwnCloud /s/<token> 公开分享链接",
      "支持带密码的公开分享",
    ],
  },
  openlist: {
    id: "openlist",
    label: "OpenList",
    shortLabel: "OpenList",
    supportsPassword: true,
    supportsApiKey: false,
    supportsSubtree: true,
    tone: "amber",
    hints: [
      "支持 openlist:// / openlists:// 链接，或手动选择此类型后粘贴 http(s):// 地址",
      "支持目录密码与访问令牌",
    ],
  },
  webdav: {
    id: "webdav",
    label: "WebDAV",
    shortLabel: "WebDAV",
    supportsPassword: true,
    supportsApiKey: false,
    supportsSubtree: true,
    tone: "muted",
    hints: [
      "支持 webdav:// / dav:// 链接，或手动选择此类型后粘贴 http(s):// 目录地址",
      "如需 Basic 认证，可在密码框填写 用户名:密码",
    ],
  },
};

export const FALLBACK_PROVIDERS: ProviderInfo[] = PROVIDER_ORDER.map((id) => {
  const m = PROVIDER_META[id];
  return {
    id: m.id,
    displayName: m.label,
    supportsPassword: m.supportsPassword,
    supportsApiKey: m.supportsApiKey,
    supportsSubtree: m.supportsSubtree,
    hints: m.hints,
  };
});

export function normalizeProviderId(provider?: string | null): Provider | null {
  const raw = (provider || "").trim().toLowerCase();
  if (!raw) return null;
  if (raw === "onedrive") return "onedrive_share";
  if (raw in PROVIDER_META) return raw as Provider;
  return null;
}

export function getProviderMeta(provider?: string | null): ProviderMeta {
  const normalized = normalizeProviderId(provider);
  if (normalized) return PROVIDER_META[normalized];
  return {
    id: "webdav",
    label: provider || "未知网盘",
    shortLabel: provider || "未知",
    supportsPassword: false,
    supportsApiKey: false,
    supportsSubtree: false,
    tone: "muted",
    hints: [],
  };
}

export function providerSupportsPassword(provider?: string | null): boolean {
  const normalized = normalizeProviderId(provider);
  return normalized ? PROVIDER_META[normalized].supportsPassword : false;
}

export function formatSourceHost(source: {
  provider: string;
  url: string;
  id: string;
}): string {
  const normalized = normalizeProviderId(source.provider);
  if (normalized === "mega") {
    return `mega.nz/folder/${source.id}`;
  }
  try {
    const parsed = new URL(source.url);
    const path = parsed.pathname.replace(/\/+$/, "");
    if (path && path !== "/") {
      const compactPath = path.length > 34 ? `${path.slice(0, 34)}…` : path;
      return `${parsed.host}${compactPath}`;
    }
    return parsed.host || source.url;
  } catch {
    return source.url;
  }
}

export function FileIcon({
  category,
  name,
  directory = false,
  large = false,
  className,
}: {
  category?: string | null;
  name?: string;
  directory?: boolean;
  large?: boolean;
  className?: string;
}) {
  const resolved = normalizeFileCategory(category, name, directory);
  const Icon = getFileIcon(resolved, name, directory);
  const categoryClass = getFileIconClass(resolved, name, directory);
  return (
    <span
      className={cn(
        "file-icon",
        categoryClass,
        large && "file-icon-large",
        className,
      )}
      aria-hidden="true"
    >
      <Icon size={large ? 22 : 18} strokeWidth={1.65} />
    </span>
  );
}

export function Badge({
  children,
  tone = "muted",
  className,
  title,
  style,
}: {
  children: ReactNode;
  tone?: BadgeTone;
  className?: string;
  title?: string;
  style?: CSSProperties;
}) {
  return (
    <span
      className={cn("badge", `badge-${tone}`, className)}
      title={title}
      style={style}
    >
      {children}
    </span>
  );
}

export function ProviderBadge({
  provider,
  compact = false,
  className,
}: {
  provider: string;
  compact?: boolean;
  className?: string;
}) {
  const meta = getProviderMeta(provider);
  return (
    <Badge
      tone={meta.tone}
      style={meta.badgeStyle}
      title={meta.label}
      className={className}
    >
      {compact ? meta.shortLabel : meta.label}
    </Badge>
  );
}

export function SourceStatus({
  status,
  ignored = false,
  failureKind,
}: {
  status: string;
  ignored?: boolean;
  failureKind?: string;
}) {
  if (ignored && status !== "scanning") return <Badge>已忽略提示</Badge>;
  if (status === "partial")
    return (
      <Badge tone="amber">
        <CircleAlert size={11} />
        部分可用
      </Badge>
    );
  if (status === "scanning")
    return (
      <Badge tone="blue">
        <Loader2 size={11} className="animate-spin" />
        扫描中
      </Badge>
    );
  if (status === "error") {
    const label =
      failureKind === "auth"
        ? "需要密码"
        : failureKind === "missing"
          ? "链接失效"
          : "扫描失败";
    return (
      <Badge tone="red">
        {failureKind === "auth" ? (
          <KeyRound size={11} />
        ) : (
          <CircleAlert size={11} />
        )}
        {label}
      </Badge>
    );
  }
  if (status === "ready")
    return (
      <Badge tone="green">
        <Check size={11} />
        已更新
      </Badge>
    );
  return <Badge>等待扫描</Badge>;
}

export function DownloadStatusChip({
  status,
  onReveal,
  className,
}: {
  status?: string | null;
  onReveal?: () => void;
  className?: string;
}) {
  if (!status || status === "canceled") return null;

  if (status === "completed") {
    if (onReveal) {
      return (
        <button
          type="button"
          className={cn(
            "download-status-chip badge-green hover:opacity-90 cursor-pointer",
            className,
          )}
          title="点击在资源管理器中定位已下载文件"
          onClick={(e) => {
            e.stopPropagation();
            onReveal();
          }}
        >
          <CheckCircle2 size={12} />
          已下载
        </button>
      );
    }
    return (
      <span className={cn("download-status-chip badge-green", className)}>
        <CheckCircle2 size={12} />
        已下载
      </span>
    );
  }

  if (status === "downloading" || status === "verifying") {
    return (
      <span className={cn("download-status-chip badge-blue", className)}>
        <Loader2 size={12} className="animate-spin" />
        {status === "verifying" ? "校验中" : "下载中"}
      </span>
    );
  }

  if (status === "queued") {
    return (
      <span className={cn("download-status-chip badge-blue", className)}>
        <Clock size={12} />
        排队中
      </span>
    );
  }

  if (status === "paused") {
    return (
      <span className={cn("download-status-chip badge-muted", className)}>
        <PauseCircle size={12} />
        已暂停
      </span>
    );
  }

  if (status === "retry_wait") {
    return (
      <span className={cn("download-status-chip badge-amber", className)}>
        <Clock size={12} />
        等待重试
      </span>
    );
  }

  if (status === "error") {
    return (
      <span className={cn("download-status-chip badge-red", className)}>
        <CircleAlert size={12} />
        下载失败
      </span>
    );
  }

  return null;
}

export function Empty({
  icon,
  title,
  description,
  action,
}: {
  icon?: ReactNode;
  title: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <div className="empty-state">
      <div className="empty-icon">
        {icon || <FolderOpen size={28} strokeWidth={1.4} />}
      </div>
      <h3>{title}</h3>
      {description && <p>{description}</p>}
      {action}
    </div>
  );
}

export function OnboardingCard({
  downloadDir,
  onAdd,
  secondaryAction,
}: {
  downloadDir?: string;
  onAdd: () => void;
  secondaryAction?: ReactNode;
}) {
  return (
    <div className="onboarding-card">
      <div className="onboarding-header">
        <span className="summary-icon shrink-0">
          <Sparkles size={20} />
        </span>
        <div>
          <h2>欢迎使用 ShareLink Manager</h2>
          <p>
            跨网盘聚合管理公开分享文件夹：集中索引、秒级搜索、批量下载与自动追更，本地数据完全归您掌控。
          </p>
        </div>
      </div>
      <div className="flex flex-wrap gap-1.5 mb-5" aria-label="支持的网盘类型">
        {PROVIDER_ORDER.map((provider) => (
          <ProviderBadge key={provider} provider={provider} />
        ))}
      </div>
      <div className="onboarding-grid">
        <div className="onboarding-step">
          <strong className="flex items-center gap-1.5">
            <Link2 size={14} className="text-[var(--green)]" />
            智能粘贴与批量导入
          </strong>
          <p>
            直接粘贴聊天记录或论坛文本，自动识别 7 大网盘链接并提取同行/下行的分享密码，支持拖拽 TXT。
          </p>
        </div>
        <div className="onboarding-step">
          <strong className="flex items-center gap-1.5">
            <Radio size={14} className="text-[var(--green)]" />
            目录监控自动追更
          </strong>
          <p>
            为常更新的分享目录设置包含/排除规则与大小筛选，定时自动发现新文件并加入下载队列。
          </p>
        </div>
        <div className="onboarding-step">
          <strong className="flex items-center gap-1.5">
            <HardDrive size={14} className="text-[var(--green)]" />
            断点续传与校验
          </strong>
          <p>
            自动保留原目录结构或按模板归档，下载完成后校验完整性，收起到托盘也能持续工作。
          </p>
        </div>
      </div>
      {downloadDir && (
        <div className="onboarding-path" title={downloadDir}>
          <span className="text-muted-foreground font-sans shrink-0">
            当前默认下载目录
          </span>
          <span className="truncate">{downloadDir}</span>
        </div>
      )}
      <div className="onboarding-footer">
        <span className="text-xs text-muted-foreground">
          快捷键：Ctrl + N 添加来源 · Ctrl + K 搜索文件
        </span>
        <div className="flex items-center gap-2">
          {secondaryAction}
          <Button onClick={onAdd}>
            <Plus />
            添加第一个分享来源
          </Button>
        </div>
      </div>
    </div>
  );
}

export function CheckBox({
  checked,
  onChange,
  label,
  mixed,
  onClick,
}: {
  checked: boolean;
  onChange: () => void;
  label: string;
  mixed?: boolean;
  onClick?: (e: React.MouseEvent<HTMLInputElement>) => void;
}) {
  return (
    <input
      type="checkbox"
      className="checkbox"
      checked={checked}
      ref={(el) => {
        if (el) el.indeterminate = !!mixed;
      }}
      onChange={onChange}
      onClick={onClick}
      aria-label={label}
    />
  );
}

export interface AppHeaderProps {
  title: ReactNode;
  meta?: ReactNode;
  leading?: ReactNode;
  status?: ReactNode;
  children?: ReactNode;
  className?: string;
}

export function AppHeader({
  title,
  meta,
  leading,
  status,
  children,
  className,
}: AppHeaderProps) {
  return (
    <header className={cn("app-header", className)}>
      <div className="app-header-left">
        {leading}
        <h1 className="app-header-title">{title}</h1>
        {meta && <span className="app-header-meta">{meta}</span>}
      </div>
      {(status || children) && (
        <div className="app-header-actions">
          {status}
          {children}
        </div>
      )}
    </header>
  );
}

export function SectionHeading({
  title,
  description,
  meta,
  compact = true,
  className,
  children,
}: {
  title: string;
  description?: string;
  meta?: ReactNode;
  compact?: boolean;
  className?: string;
  children?: ReactNode;
}) {
  return (
    <div
      className={cn(
        "section-heading",
        compact && "min-h-8 mb-3",
        className,
      )}
    >
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2.5 min-w-0">
          <h1 className={cn(compact && "text-[17px] leading-snug")}>{title}</h1>
          {meta && (
            <span className="text-xs text-muted-foreground truncate">
              {meta}
            </span>
          )}
        </div>
        {description && <p className="mt-0.5 text-xs">{description}</p>}
      </div>
      {children && <div className="heading-actions">{children}</div>}
    </div>
  );
}

export function ExternalMark() {
  return <ArrowUpRight size={14} />;
}

export function ErrorPanel({
  children,
  onClose,
}: {
  children: ReactNode;
  onClose?: () => void;
}) {
  return (
    <div className="error-panel" role="alert">
      <CircleAlert size={17} className="shrink-0" />
      <div>{children}</div>
      {onClose && (
        <button onClick={onClose} aria-label="关闭错误提示">
          <X size={15} />
        </button>
      )}
    </div>
  );
}
