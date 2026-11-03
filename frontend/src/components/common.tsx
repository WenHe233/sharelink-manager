import {
  Archive,
  ArrowUpRight,
  Check,
  CircleAlert,
  File,
  FileImage,
  FileText,
  Folder,
  FolderOpen,
  Loader2,
  Music2,
  Video,
  X,
} from "lucide-react";
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

export function FileIcon({
  category,
  large = false,
}: {
  category: string;
  large?: boolean;
}) {
  const Icon =
    (
      {
        folder: Folder,
        video: Video,
        image: FileImage,
        document: FileText,
        archive: Archive,
        audio: Music2,
      } as Record<string, typeof File>
    )[category] || File;
  return (
    <span
      className={cn(
        "file-icon",
        `file-${category}`,
        large && "file-icon-large",
      )}
    >
      <Icon size={large ? 23 : 19} strokeWidth={1.65} />
    </span>
  );
}
export function Badge({
  children,
  tone = "muted",
}: {
  children: ReactNode;
  tone?: "green" | "amber" | "red" | "muted" | "blue";
}) {
  return <span className={`badge badge-${tone}`}>{children}</span>;
}
export function SourceStatus({
  status,
  ignored = false,
}: {
  status: string;
  ignored?: boolean;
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
  if (status === "error")
    return (
      <Badge tone="red">
        <CircleAlert size={11} />
        扫描失败
      </Badge>
    );
  if (status === "ready")
    return (
      <Badge tone="green">
        <Check size={11} />
        已更新
      </Badge>
    );
  return <Badge>等待扫描</Badge>;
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
export function CheckBox({
  checked,
  onChange,
  label,
  mixed,
}: {
  checked: boolean;
  onChange: () => void;
  label: string;
  mixed?: boolean;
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
      aria-label={label}
    />
  );
}
export function SectionHeading({
  title,
  description,
  children,
}: {
  title: string;
  description?: string;
  children?: ReactNode;
}) {
  return (
    <div className="section-heading">
      <div>
        <h1>{title}</h1>
        {description && <p>{description}</p>}
      </div>
      <div className="heading-actions">{children}</div>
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
    <div className="error-panel">
      <CircleAlert size={17} />
      <div>{children}</div>
      {onClose && (
        <button onClick={onClose} aria-label="关闭错误提示">
          <X size={15} />
        </button>
      )}
    </div>
  );
}

export function ProviderBadge({ provider }: { provider: string }) {
  return (
    <Badge tone={provider === "onedrive_share" ? "blue" : "muted"}>
      {provider === "onedrive_share" ? "OneDrive" : "MEGA"}
    </Badge>
  );
}
