import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}
export function bytes(value: number) {
  if (!value) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  const index = Math.min(
    Math.floor(Math.log(value) / Math.log(1024)),
    units.length - 1,
  );
  return `${(value / 1024 ** index).toLocaleString("zh-CN", { maximumFractionDigits: index < 2 ? 0 : 2 })} ${units[index]}`;
}
export function count(value: number) {
  return value.toLocaleString("zh-CN");
}
function pad2(n: number): string {
  return String(n).padStart(2, "0");
}

export function fullDate(value: number, fallback = "—"): string {
  if (!value) return fallback;
  const d = new Date(value * 1000);
  if (Number.isNaN(d.getTime())) return fallback;
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
}

export function date(value: number, fallback = "—"): string {
  if (!value) return fallback;
  const d = new Date(value * 1000);
  if (Number.isNaN(d.getTime())) return fallback;
  const mdhm = `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  return d.getFullYear() === new Date().getFullYear()
    ? mdhm
    : `${d.getFullYear()}-${mdhm}`;
}

export function relative(value: number, fallback = "尚未扫描"): string {
  if (!value) return fallback;
  const delta = Math.max(0, Math.floor(Date.now() / 1000) - value);
  if (delta < 60) return "刚刚";
  if (delta < 3600) return `${Math.floor(delta / 60)} 分钟前`;
  if (delta < 86400) return `${Math.floor(delta / 3600)} 小时前`;
  const days = Math.floor(delta / 86400);
  if (days < 7) return `${days} 天前`;
  return date(value, fallback);
}
export function errorText(error: unknown) {
  return error instanceof Error ? error.message : String(error);
}

const ERROR_KIND_LABELS: Record<string, string> = {
  network: "网络故障",
  timeout: "连接超时",
  server: "服务端异常",
  throttled: "触发限流",
  quota: "配额受限",
  auth: "权限不足",
  missing: "资源失效",
  changed: "文件已变",
  integrity: "校验失败",
  local: "本地错误",
  protocol: "协议异常",
  unknown: "未知错误",
};

export function errorKindLabel(kind?: string): string {
  if (!kind) return "";
  return ERROR_KIND_LABELS[kind] ?? "";
}
