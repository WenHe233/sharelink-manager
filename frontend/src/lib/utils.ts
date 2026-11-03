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
export function date(value: number) {
  return value
    ? new Date(value * 1000).toLocaleString("zh-CN", {
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      })
    : "尚未扫描";
}
export function relative(value: number) {
  if (!value) return "尚未扫描";
  const delta = Math.max(0, Math.floor(Date.now() / 1000) - value);
  if (delta < 60) return "刚刚";
  if (delta < 3600) return `${Math.floor(delta / 60)} 分钟前`;
  if (delta < 86400) return `${Math.floor(delta / 3600)} 小时前`;
  return `${Math.floor(delta / 86400)} 天前`;
}
export function errorText(error: unknown) {
  return error instanceof Error ? error.message : String(error);
}
