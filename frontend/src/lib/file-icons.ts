import {
  Archive,
  File,
  FileCode2,
  FileImage,
  FileText,
  Folder,
  Music2,
  Video,
  type LucideIcon,
} from "lucide-react";

export type FileCategory =
  | "folder"
  | "video"
  | "audio"
  | "image"
  | "archive"
  | "document"
  | "code"
  | "other";

export const FILE_CATEGORIES: readonly FileCategory[] = [
  "folder",
  "document",
  "video",
  "image",
  "audio",
  "archive",
  "code",
  "other",
];

export const FILE_CATEGORY_LABELS: Record<FileCategory, string> = {
  folder: "文件夹",
  video: "视频",
  audio: "音频",
  image: "图片",
  archive: "压缩包",
  document: "文档",
  code: "代码",
  other: "其他",
};

export const FILE_CATEGORY_ICONS: Record<FileCategory, LucideIcon> = {
  folder: Folder,
  video: Video,
  audio: Music2,
  image: FileImage,
  archive: Archive,
  document: FileText,
  code: FileCode2,
  other: File,
};

const KNOWN_CATEGORIES = new Set<string>(FILE_CATEGORIES);

const EXTENSION_CATEGORY_GROUPS: Record<
  Exclude<FileCategory, "folder" | "other">,
  readonly string[]
> = {
  video: [
    ".mp4",
    ".mkv",
    ".avi",
    ".mov",
    ".webm",
    ".m4v",
    ".wmv",
    ".flv",
    ".mpg",
    ".mpeg",
    ".m2ts",
    ".mts",
    ".vob",
    ".3gp",
    ".rmvb",
    ".rm",
    ".ogv",
    ".f4v",
    ".asf",
  ],
  audio: [
    ".mp3",
    ".flac",
    ".wav",
    ".aac",
    ".m4a",
    ".ogg",
    ".oga",
    ".opus",
    ".ape",
    ".wma",
    ".alac",
    ".aiff",
    ".aif",
    ".mid",
    ".midi",
    ".dsf",
    ".wv",
    ".mka",
  ],
  image: [
    ".jpg",
    ".jpeg",
    ".png",
    ".gif",
    ".webp",
    ".avif",
    ".bmp",
    ".svg",
    ".heic",
    ".heif",
    ".ico",
    ".psd",
    ".tif",
    ".tiff",
    ".raw",
    ".cr2",
    ".nef",
    ".arw",
    ".dng",
    ".jxl",
    ".dds",
    ".tga",
    ".exr",
  ],
  archive: [
    ".zip",
    ".rar",
    ".7z",
    ".tar",
    ".gz",
    ".tgz",
    ".bz2",
    ".tbz2",
    ".xz",
    ".txz",
    ".zst",
    ".zstd",
    ".lz4",
    ".lzma",
    ".cab",
    ".iso",
    ".dmg",
    ".img",
    ".pkg",
    ".deb",
    ".rpm",
    ".apk",
    ".jar",
    ".war",
    ".cbz",
    ".cbr",
  ],
  document: [
    ".pdf",
    ".epub",
    ".mobi",
    ".azw3",
    ".txt",
    ".md",
    ".markdown",
    ".rst",
    ".doc",
    ".docx",
    ".xls",
    ".xlsx",
    ".ppt",
    ".pptx",
    ".odt",
    ".ods",
    ".odp",
    ".rtf",
    ".csv",
    ".tsv",
    ".srt",
    ".ass",
    ".ssa",
    ".vtt",
    ".sub",
    ".nfo",
    ".log",
  ],
  code: [
    ".ts",
    ".tsx",
    ".js",
    ".jsx",
    ".mjs",
    ".cjs",
    ".go",
    ".py",
    ".pyw",
    ".rs",
    ".java",
    ".kt",
    ".kts",
    ".c",
    ".h",
    ".cpp",
    ".cc",
    ".cxx",
    ".hpp",
    ".cs",
    ".php",
    ".rb",
    ".swift",
    ".m",
    ".mm",
    ".scala",
    ".sh",
    ".bash",
    ".zsh",
    ".fish",
    ".ps1",
    ".psm1",
    ".bat",
    ".cmd",
    ".sql",
    ".html",
    ".htm",
    ".css",
    ".scss",
    ".sass",
    ".less",
    ".vue",
    ".svelte",
    ".astro",
    ".json",
    ".jsonc",
    ".json5",
    ".yaml",
    ".yml",
    ".toml",
    ".xml",
    ".ini",
    ".cfg",
    ".conf",
    ".env",
    ".lua",
    ".r",
    ".dart",
    ".zig",
    ".nim",
    ".ex",
    ".exs",
    ".erl",
    ".clj",
    ".hs",
    ".ml",
    ".proto",
    ".graphql",
    ".gql",
    ".gradle",
    ".cmake",
    ".nix",
    ".tf",
    ".hcl",
    ".dockerfile",
  ],
};

const EXTENSION_TO_CATEGORY = new Map<string, FileCategory>();
for (const [category, extensions] of Object.entries(
  EXTENSION_CATEGORY_GROUPS,
)) {
  for (const ext of extensions) {
    EXTENSION_TO_CATEGORY.set(ext, category as FileCategory);
  }
}

const SPECIAL_CODE_FILENAMES = new Set([
  "dockerfile",
  "makefile",
  "gnumakefile",
  "cmakelists.txt",
  "justfile",
  "go.mod",
  "go.sum",
  "cargo.toml",
  "cargo.lock",
  "package.json",
  "package-lock.json",
  "tsconfig.json",
  ".gitignore",
  ".editorconfig",
]);

/**
 * Extracts the normalized lowercase extension (including leading dot) from a
 * file name or path. Returns an empty string when no extension is present.
 */
export function getFileExtension(name: string): string {
  const base = name.split(/[\\/]/).pop()?.trim() ?? "";
  if (!base) return "";
  const dot = base.lastIndexOf(".");
  if (dot <= 0 || dot === base.length - 1) return "";
  return base.slice(dot).toLowerCase();
}

/**
 * Infers a unified FileCategory from a file name (or path) and optional
 * directory flag.
 */
export function inferFileCategory(
  name: string,
  directory = false,
): FileCategory {
  if (directory) return "folder";
  const base = name.split(/[\\/]/).pop()?.trim().toLowerCase() ?? "";
  if (!base) return "other";
  if (SPECIAL_CODE_FILENAMES.has(base)) return "code";
  const ext = getFileExtension(base);
  if (!ext) return "other";
  return EXTENSION_TO_CATEGORY.get(ext) ?? "other";
}

/**
 * Resolves a backend category string together with an optional file name.
 * Keeps explicit non-"other" backend categories intact while refining "other"
 * or missing categories via extension lookup (e.g. code/zst files).
 */
export function normalizeFileCategory(
  category?: string | null,
  name?: string,
  directory = false,
): FileCategory {
  if (directory || category === "folder") return "folder";
  if (category && KNOWN_CATEGORIES.has(category) && category !== "other") {
    return category as FileCategory;
  }
  if (name) {
    return inferFileCategory(name, directory);
  }
  return "other";
}

export function getFileIcon(
  category?: string | null,
  name?: string,
  directory = false,
): LucideIcon {
  return FILE_CATEGORY_ICONS[normalizeFileCategory(category, name, directory)];
}

export function getFileIconClass(
  category?: string | null,
  name?: string,
  directory = false,
): string {
  return `file-${normalizeFileCategory(category, name, directory)}`;
}
