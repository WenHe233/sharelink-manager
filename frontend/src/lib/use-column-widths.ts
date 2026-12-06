import {
  useCallback,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
} from "react";

export interface ColumnSpec {
  min: number;
  max: number;
  defaultWidth?: number;
}

type WidthMap<K extends string> = Partial<Record<K, number>>;

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value));
}

function loadWidths<K extends string>(
  storageKey: string,
  specs: Record<K, ColumnSpec>,
): WidthMap<K> {
  try {
    const raw = window.localStorage.getItem(storageKey);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    if (!parsed || typeof parsed !== "object") return {};
    const out: WidthMap<K> = {};
    for (const key of Object.keys(specs) as K[]) {
      const value = parsed[key];
      if (typeof value === "number" && Number.isFinite(value)) {
        out[key] = clamp(Math.round(value), specs[key].min, specs[key].max);
      }
    }
    return out;
  } catch {
    return {};
  }
}

function saveWidths<K extends string>(
  storageKey: string,
  widths: WidthMap<K>,
): void {
  try {
    if (Object.keys(widths).length === 0) {
      window.localStorage.removeItem(storageKey);
    } else {
      window.localStorage.setItem(storageKey, JSON.stringify(widths));
    }
  } catch {
    // Ignore storage quota/private-mode errors.
  }
}

export function useColumnWidths<K extends string>(
  storageKey: string,
  specs: Record<K, ColumnSpec>,
  flexCol?: NoInfer<K>,
) {
  const [widths, setWidths] = useState<WidthMap<K>>(() =>
    loadWidths(storageKey, specs),
  );
  const [resizingCol, setResizingCol] = useState<K | null>(null);
  const widthsRef = useRef(widths);
  widthsRef.current = widths;
  const justResizedAtRef = useRef(0);

  const commitWidths = useCallback(
    (next: WidthMap<K>) => {
      widthsRef.current = next;
      setWidths(next);
      saveWidths(storageKey, next);
    },
    [storageKey],
  );

  const resetColumn = useCallback(
    (col: K, resetAll = false) => {
      if (resetAll) {
        commitWidths({});
        return;
      }
      const next: WidthMap<K> = { ...widthsRef.current };
      delete next[col];
      // If only the auto-snapped flex column remains without explicit drag overrides,
      // return cleanly to the responsive 100% auto layout.
      if (
        flexCol &&
        col !== flexCol &&
        Object.keys(next).length === 1 &&
        next[flexCol] != null
      ) {
        delete next[flexCol];
      }
      commitWidths(next);
    },
    [commitWidths, flexCol],
  );

  const resetAll = useCallback(() => {
    commitWidths({});
  }, [commitWidths]);

  const startResize = useCallback(
    (col: K, e: ReactPointerEvent<HTMLElement>) => {
      if (e.button !== 0) return;
      e.preventDefault();
      e.stopPropagation();

      const handle = e.currentTarget as HTMLElement;
      const th = handle.closest("th");
      const table = th?.closest("table");
      if (!th) return;

      const spec = specs[col];
      const startX = e.clientX;
      const startWidth = Math.round(th.getBoundingClientRect().width);

      // Snapshot the flexible primary column width so resizing columns to its right
      // tracks the cursor 1:1 instead of shifting the left edge unexpectedly.
      let baseWidths: WidthMap<K> = { ...widthsRef.current };
      if (flexCol && col !== flexCol && baseWidths[flexCol] == null && table) {
        const flexTh = table.querySelector<HTMLElement>(
          `thead th[data-col="${flexCol}"]`,
        );
        if (flexTh) {
          const flexSpec = specs[flexCol];
          baseWidths = {
            ...baseWidths,
            [flexCol]: clamp(
              Math.round(flexTh.getBoundingClientRect().width),
              flexSpec.min,
              flexSpec.max,
            ),
          };
        }
      }

      setResizingCol(col);
      document.body.classList.add("resizing-table-col");

      let latestWidths = baseWidths;
      const onPointerMove = (moveEvent: PointerEvent) => {
        const nextWidth = clamp(
          Math.round(startWidth + (moveEvent.clientX - startX)),
          spec.min,
          spec.max,
        );
        latestWidths = { ...baseWidths, [col]: nextWidth };
        widthsRef.current = latestWidths;
        setWidths(latestWidths);
      };

      const finish = () => {
        window.removeEventListener("pointermove", onPointerMove);
        window.removeEventListener("pointerup", finish);
        window.removeEventListener("pointercancel", finish);
        document.body.classList.remove("resizing-table-col");
        setResizingCol(null);
        justResizedAtRef.current = Date.now();
        saveWidths(storageKey, latestWidths);
      };

      window.addEventListener("pointermove", onPointerMove);
      window.addEventListener("pointerup", finish);
      window.addEventListener("pointercancel", finish);
    },
    [flexCol, specs, storageKey],
  );

  const handleKeyResize = useCallback(
    (col: K, e: ReactKeyboardEvent<HTMLElement>) => {
      if (e.key === "Home" || e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        e.stopPropagation();
        resetColumn(col, e.shiftKey);
        return;
      }
      if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
      e.preventDefault();
      e.stopPropagation();

      const th = (e.currentTarget as HTMLElement).closest("th");
      const current =
        widthsRef.current[col] ??
        (th ? Math.round(th.getBoundingClientRect().width) : specs[col].defaultWidth ?? specs[col].min);
      const step = e.shiftKey ? 24 : 12;
      const delta = e.key === "ArrowRight" ? step : -step;
      const nextWidth = clamp(current + delta, specs[col].min, specs[col].max);
      commitWidths({ ...widthsRef.current, [col]: nextWidth });
    },
    [commitWidths, resetColumn, specs],
  );

  const wasJustResized = useCallback(
    () => Date.now() - justResizedAtRef.current < 220,
    [],
  );

  const getWidth = useCallback(
    (col: K): number | undefined => widths[col] ?? specs[col].defaultWidth,
    [specs, widths],
  );

  const hasCustomWidths = Object.keys(widths).length > 0;

  return {
    widths,
    resizingCol,
    hasCustomWidths,
    getWidth,
    startResize,
    handleKeyResize,
    resetColumn,
    resetAll,
    wasJustResized,
  };
}
