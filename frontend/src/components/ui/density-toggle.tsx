import { Rows3, Rows4 } from "lucide-react";
import { cn } from "@/lib/utils";

export type Density = "comfortable" | "compact";

export interface DensityToggleProps {
  value: Density;
  onChange: (value: Density) => void;
  size?: "sm" | "md";
  showLabels?: boolean;
  className?: string;
  ariaLabel?: string;
}

export function applyDensity(density: Density) {
  if (typeof document === "undefined") return;
  document.documentElement.dataset.density = density;
}

const OPTIONS: readonly {
  value: Density;
  label: string;
  title: string;
  Icon: typeof Rows3;
}[] = [
  { value: "comfortable", label: "舒适", title: "舒适密度", Icon: Rows3 },
  { value: "compact", label: "紧凑", title: "紧凑密度", Icon: Rows4 },
];

export function DensityToggle({
  value,
  onChange,
  size = "sm",
  showLabels = true,
  className,
  ariaLabel = "界面密度",
}: DensityToggleProps) {
  const iconSize = size === "sm" ? 14 : 15;

  return (
    <div
      role="group"
      aria-label={ariaLabel}
      className={cn(
        "density-toggle",
        size === "sm" && "density-toggle-sm",
        className,
      )}
    >
      {OPTIONS.map(({ value: optionValue, label, title, Icon }) => {
        const active = value === optionValue;
        return (
          <button
            key={optionValue}
            type="button"
            className={cn("density-toggle-btn", active && "active")}
            aria-pressed={active}
            aria-label={title}
            title={title}
            onClick={() => {
              if (!active) onChange(optionValue);
            }}
          >
            <Icon size={iconSize} strokeWidth={1.8} aria-hidden="true" />
            {showLabels && <span>{label}</span>}
          </button>
        );
      })}
    </div>
  );
}
