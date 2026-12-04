import { useEffect, useRef, useState } from "react";
import { api } from "@/lib/api";
import { errorText } from "@/lib/utils";
import { Select } from "@/components/ui/select";

export const defaultPathTemplate =
  "{source_name} [{source_id}]/{share_path}/{filename}";

const presets = [
  { value: defaultPathTemplate, label: "按分享保留目录（默认）" },
  {
    value: "{source_name}/{share_path}/{filename}",
    label: "按分享保留目录，省略 ID",
  },
  {
    value: "{provider}/{source_name}/{share_path}/{filename}",
    label: "先按网盘分类",
  },
  {
    value: "{source_name}/{category}/{filename}",
    label: "按来源与文件分类归档",
  },
  {
    value: "{watch_name}/{relative_path}/{filename}",
    label: "按监控名称保留监控内目录",
  },
  {
    value: "{modified_year}-{modified_month}/{filename}",
    label: "按文件修改年月归档",
  },
  { value: "{date}/{filename}", label: "按入队日期归档" },
  { value: "{filename}", label: "直接保存到下载目录" },
];

const variables: readonly [string, string, boolean?][] = [
  ["source_name", "分享名称"],
  ["source_id", "来源 ID"],
  ["provider", "网盘类型，如 MEGA、OneDrive、Google Drive、Nextcloud 等"],
  ["share_path", "分享内目录，不含文件名"],
  ["relative_path", "监控目录内的子目录；手动下载时为分享内目录"],
  ["watch_name", "监控名称；留空时用目录名称；手动下载时为“手动下载”"],
  ["category", "文件分类（video / image / audio / document / archive / other）", true],
  ["filename", "文件名，含扩展名"],
  ["stem", "文件主名"],
  ["ext", "扩展名，含点号"],
  ["date", "入队日期，如 2026-11-04"],
  ["year", "入队四位年份"],
  ["month", "入队两位月份"],
  ["day", "入队两位日期"],
  ["modified_date", "文件修改日期，如 2026-11-04（无修改时间时回退为入队日期）", true],
  ["modified_year", "文件修改四位年份", true],
  ["modified_month", "文件修改两位月份", true],
];

const quickChips: readonly string[] = [
  "source_name",
  "provider",
  "share_path",
  "relative_path",
  "watch_name",
  "category",
  "modified_date",
  "modified_year",
  "modified_month",
  "date",
  "filename",
  "stem",
  "ext",
];

export function PathPreview({
  template,
  directory,
  entryId = 0,
  watchName = "",
  onValid,
}: {
  template: string;
  directory: string;
  entryId?: number;
  watchName?: string;
  onValid?: (valid: boolean) => void;
}) {
  const [preview, setPreview] = useState("");
  const [error, setError] = useState("");
  const validRef = useRef(onValid);
  validRef.current = onValid;
  useEffect(() => {
    let live = true;
    setPreview("");
    setError("");
    validRef.current?.(false);
    const timer = setTimeout(() => {
      api
        .previewDownloadPath(template, entryId, watchName)
        .then((value) => {
          if (live) {
            setPreview(value);
            validRef.current?.(true);
          }
        })
        .catch((e) => {
          if (live) setError(errorText(e));
        });
    }, 250);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [template, entryId, watchName]);
  return (
    <div className="path-preview" aria-live="polite">
      <span>{entryId ? "首个文件的保存路径" : "示例保存路径"}</span>
      {error ? (
        <p className="inline-error" role="alert">
          {error}
        </p>
      ) : (
        <code>
          {preview
            ? `${directory.replace(/[\\/]+$/, "")}\\${preview}`
            : "正在预览…"}
        </code>
      )}
      <small>同名文件会自动加编号。新设置仅影响之后加入的任务。</small>
    </div>
  );
}

export function PathTemplateField({
  id,
  value,
  onChange,
  directory,
  inherited,
  watchName = "",
  onValid,
}: {
  id: string;
  value: string;
  onChange: (value: string) => void;
  directory: string;
  inherited?: string;
  watchName?: string;
  onValid?: (valid: boolean) => void;
}) {
  const inputRef = useRef<HTMLInputElement | null>(null);
  const effective = value || inherited || defaultPathTemplate;
  const preset =
    inherited !== undefined && !value
      ? "inherit"
      : presets.some((p) => p.value === effective)
        ? effective
        : "custom";

  const insertVariable = (varName: string) => {
    const token = `{${varName}}`;
    const input = inputRef.current;
    const base = value || effective;
    if (input && value) {
      const start = input.selectionStart ?? base.length;
      const end = input.selectionEnd ?? base.length;
      const next = base.slice(0, start) + token + base.slice(end);
      onChange(next);
      requestAnimationFrame(() => {
        input.focus();
        const cursor = start + token.length;
        input.setSelectionRange(cursor, cursor);
      });
      return;
    }
    if (varName === "filename" || varName === "stem" || varName === "ext") {
      onChange(value ? `${value}${token}` : token);
    } else {
      const trimmed = base.replace(/^\/+/, "");
      if (trimmed.includes("{filename}") || trimmed.includes("{stem}")) {
        const lastSlash = trimmed.lastIndexOf("/");
        if (lastSlash >= 0) {
          onChange(
            `${trimmed.slice(0, lastSlash)}/${token}${trimmed.slice(lastSlash)}`,
          );
          return;
        }
        onChange(`${token}/${trimmed}`);
        return;
      }
      onChange(`${token}/{filename}`);
    }
  };

  return (
    <div className="path-template-field">
      <label className="field-label" htmlFor={id}>
        下载路径模板
      </label>
      <Select
        label="路径预设"
        value={preset}
        onValueChange={(next) => {
          if (next === "inherit") onChange("");
          else if (next === "custom") onChange(effective);
          else onChange(next);
        }}
        options={[
          ...(inherited !== undefined
            ? [{ value: "inherit", label: "跟随全局设置" }]
            : []),
          ...presets,
          { value: "custom", label: "自定义模板" },
        ]}
        className="w-full"
      />
      <input
        ref={inputRef}
        id={id}
        className="input template-input"
        value={value}
        placeholder={effective}
        spellCheck={false}
        maxLength={1024}
        onChange={(e) => onChange(e.target.value)}
        aria-describedby={`${id}-help`}
      />
      <div className="watch-chips mt-2.5" aria-label="快捷插入路径变量">
        {quickChips.map((varName) => {
          const entry = variables.find(([k]) => k === varName);
          return (
            <button
              key={varName}
              type="button"
              className="tag-chip watch-chip-mono"
              title={entry?.[1] || varName}
              onClick={() => insertVariable(varName)}
            >
              {`{${varName}}`}
            </button>
          );
        })}
      </div>
      <p className="field-help" id={`${id}-help`}>
        用 / 分隔目录，末尾包含 {"{filename}"} 或 {"{stem}"}。
        {inherited !== undefined ? "留空跟随全局设置。" : "留空使用默认结构。"}
      </p>
      <PathPreview
        template={effective}
        directory={directory}
        watchName={watchName}
        onValid={onValid}
      />
      <details className="template-help">
        <summary>可用变量与填写示例（共 {variables.length} 个）</summary>
        <dl>
          {variables.map(([key, description, isNew]) => (
            <div key={key}>
              <dt>
                <code>{`{${key}}`}</code>
                {isNew && (
                  <span className="ml-1.5 text-[12px] font-medium text-primary">
                    新
                  </span>
                )}
              </dt>
              <dd>{description}</dd>
            </div>
          ))}
        </dl>
        <p>
          例如：{"{source_name}/{category}/{modified_year}-{modified_month}/{stem}{ext}"}
        </p>
        <p>
          目录变量单独占一级。入队日期取加入队列时的本机日期，修改日期取云端文件修改时间；名称中的
          Windows 非法字符会自动替换。
        </p>
      </details>
    </div>
  );
}
