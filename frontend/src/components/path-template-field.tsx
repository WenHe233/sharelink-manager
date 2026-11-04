import { useEffect, useRef, useState } from "react";
import { call } from "@/lib/api";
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
    value: "{watch_name}/{relative_path}/{filename}",
    label: "按监控名称保留监控内目录",
  },
  { value: "{date}/{filename}", label: "按入队日期归档" },
  { value: "{filename}", label: "直接保存到下载目录" },
];
const variables = [
  ["source_name", "分享名称"],
  ["source_id", "来源 ID"],
  ["provider", "网盘类型，MEGA 或 OneDrive"],
  ["share_path", "分享内目录，不含文件名"],
  ["relative_path", "监控目录内的子目录；手动下载时为分享内目录"],
  ["watch_name", "监控名称；留空时用目录名称；手动下载时为“手动下载”"],
  ["filename", "文件名，含扩展名"],
  ["stem", "文件主名"],
  ["ext", "扩展名，含点号"],
  ["date", "入队日期，如 2026-11-04"],
  ["year", "四位年份"],
  ["month", "两位月份"],
  ["day", "两位日期"],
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
      call<string>("PreviewDownloadPath", template, entryId, watchName)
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
  const effective = value || inherited || defaultPathTemplate;
  const preset =
    inherited !== undefined && !value
      ? "inherit"
      : presets.some((p) => p.value === effective)
        ? effective
        : "custom";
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
        id={id}
        className="input template-input"
        value={value}
        placeholder={effective}
        spellCheck={false}
        maxLength={1024}
        onChange={(e) => onChange(e.target.value)}
        aria-describedby={`${id}-help`}
      />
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
        <summary>可用变量与填写示例</summary>
        <dl>
          {variables.map(([key, description]) => (
            <div key={key}>
              <dt>
                <code>{`{${key}}`}</code>
              </dt>
              <dd>{description}</dd>
            </div>
          ))}
        </dl>
        <p>例如：{"{source_name}/{year}-{month}/{stem}{ext}"}</p>
        <p>
          目录变量单独占一级。日期取加入队列时的本机日期；名称中的 Windows
          非法字符会自动替换。
        </p>
      </details>
    </div>
  );
}
