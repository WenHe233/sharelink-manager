import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { cn } from "@/lib/utils";

export type ContextMenuActionItem = {
  type?: "item";
  id?: string;
  label: string;
  icon?: ReactNode;
  shortcut?: string;
  danger?: boolean;
  disabled?: boolean;
  onSelect: () => void;
};

export type ContextMenuSeparatorItem = {
  type: "separator";
  id?: string;
};

export type ContextMenuLabelItem = {
  type: "label";
  id?: string;
  label: string;
};

export type ContextMenuItem =
  | ContextMenuActionItem
  | ContextMenuSeparatorItem
  | ContextMenuLabelItem;

export interface ContextMenuPosition {
  x: number;
  y: number;
}

export interface ContextMenuProps {
  open: boolean;
  position: ContextMenuPosition | null;
  items: ContextMenuItem[];
  onClose: () => void;
  ariaLabel?: string;
  className?: string;
}

const VIEWPORT_MARGIN = 8;

const TEXT_INPUT_TYPES = new Set([
  "",
  "text",
  "search",
  "url",
  "tel",
  "email",
  "password",
  "number",
  "date",
  "time",
  "datetime-local",
  "month",
  "week",
]);

function isActionItem(item: ContextMenuItem): item is ContextMenuActionItem {
  return item.type !== "separator" && item.type !== "label";
}

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false;
  if (
    target.closest(
      'textarea, [contenteditable="true"], [contenteditable=""], [data-allow-native-context-menu]',
    )
  ) {
    return true;
  }
  if (target instanceof HTMLElement && target.isContentEditable) {
    return true;
  }
  const input = target.closest("input");
  if (input instanceof HTMLInputElement) {
    return TEXT_INPUT_TYPES.has((input.type || "").toLowerCase());
  }
  return false;
}

function hasTextSelectionAt(target: EventTarget | null): boolean {
  const selection = window.getSelection();
  if (!selection || selection.isCollapsed) return false;
  if (!selection.toString().trim()) return false;
  if (target instanceof Node) {
    try {
      return selection.containsNode(target, true);
    } catch {
      return false;
    }
  }
  return false;
}

/**
 * Blocks the default browser/WebView2 context menu on shell chrome surfaces
 * while preserving native copy/paste menus inside text inputs, textareas,
 * contenteditable elements, and active text selections.
 */
export function useGlobalContextMenuGuard(enabled = true) {
  useEffect(() => {
    if (!enabled) return;
    const onContextMenu = (event: MouseEvent) => {
      if (event.defaultPrevented) return;
      if (
        isEditableElement(event.target) ||
        hasTextSelectionAt(event.target)
      ) {
        return;
      }
      event.preventDefault();
    };
    document.addEventListener("contextmenu", onContextMenu);
    return () => document.removeEventListener("contextmenu", onContextMenu);
  }, [enabled]);
}

/**
 * Convenience state controller for opening/closing a desktop context menu
 * bound to a row/card payload.
 */
export function useContextMenu<T = undefined>() {
  const [state, setState] = useState<{
    x: number;
    y: number;
    data: T;
  } | null>(null);

  const openMenu = useCallback((event: ReactMouseEvent, data: T) => {
    event.preventDefault();
    event.stopPropagation();
    setState({ x: event.clientX, y: event.clientY, data });
  }, []);

  const closeMenu = useCallback(() => {
    setState(null);
  }, []);

  return {
    menu: state,
    open: state !== null,
    position: state ? { x: state.x, y: state.y } : null,
    data: state?.data,
    openMenu,
    closeMenu,
  };
}

export function ContextMenu({
  open,
  position,
  items,
  onClose,
  ariaLabel = "上下文菜单",
  className,
}: ContextMenuProps) {
  const menuRef = useRef<HTMLDivElement>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const [coords, setCoords] = useState<{
    left: number;
    top: number;
    origin: string;
  } | null>(null);
  const [activeIndex, setActiveIndex] = useState<number>(-1);

  const enabledIndices = useMemo(() => {
    const indices: number[] = [];
    items.forEach((item, index) => {
      if (isActionItem(item) && !item.disabled) {
        indices.push(index);
      }
    });
    return indices;
  }, [items]);

  // Reset highlight & clamp inside viewport whenever menu opens or moves
  useLayoutEffect(() => {
    if (!open || !position) {
      setCoords(null);
      setActiveIndex(-1);
      return;
    }

    const menuEl = menuRef.current;
    if (!menuEl) {
      setCoords({ left: position.x, top: position.y, origin: "top left" });
      return;
    }

    const rect = menuEl.getBoundingClientRect();
    const vw = window.innerWidth;
    const vh = window.innerHeight;

    let left = position.x;
    let top = position.y;
    let flippedX = false;
    let flippedY = false;

    if (left + rect.width > vw - VIEWPORT_MARGIN) {
      left = Math.max(VIEWPORT_MARGIN, position.x - rect.width);
      flippedX = true;
    }
    if (left + rect.width > vw - VIEWPORT_MARGIN) {
      left = Math.max(VIEWPORT_MARGIN, vw - rect.width - VIEWPORT_MARGIN);
    }
    if (left < VIEWPORT_MARGIN) {
      left = VIEWPORT_MARGIN;
    }

    if (top + rect.height > vh - VIEWPORT_MARGIN) {
      top = Math.max(VIEWPORT_MARGIN, position.y - rect.height);
      flippedY = true;
    }
    if (top + rect.height > vh - VIEWPORT_MARGIN) {
      top = Math.max(VIEWPORT_MARGIN, vh - rect.height - VIEWPORT_MARGIN);
    }
    if (top < VIEWPORT_MARGIN) {
      top = VIEWPORT_MARGIN;
    }

    setCoords({
      left,
      top,
      origin: `${flippedY ? "bottom" : "top"} ${flippedX ? "right" : "left"}`,
    });
    setActiveIndex(-1);
  }, [open, position, items]);

  // Focus menu on open and restore previous focus on close
  useEffect(() => {
    if (!open || !position) return;
    previousFocusRef.current =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null;
    menuRef.current?.focus({ preventScroll: true });

    return () => {
      const prev = previousFocusRef.current;
      if (
        prev &&
        prev.isConnected &&
        (document.activeElement === document.body ||
          document.activeElement === null ||
          menuRef.current?.contains(document.activeElement))
      ) {
        prev.focus({ preventScroll: true });
      }
    };
  }, [open, position]);

  // Close on outside click, Escape, scroll, resize, or window blur
  useEffect(() => {
    if (!open || !position) return;

    const onPointerDown = (event: MouseEvent) => {
      if (
        menuRef.current &&
        event.target instanceof Node &&
        menuRef.current.contains(event.target)
      ) {
        return;
      }
      onClose();
    };

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        onClose();
      }
    };

    const onScroll = (event: Event) => {
      if (
        menuRef.current &&
        event.target instanceof Node &&
        menuRef.current.contains(event.target)
      ) {
        return;
      }
      onClose();
    };

    const onWindowChange = () => onClose();

    document.addEventListener("mousedown", onPointerDown, true);
    document.addEventListener("keydown", onKeyDown, true);
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", onWindowChange);
    window.addEventListener("blur", onWindowChange);

    return () => {
      document.removeEventListener("mousedown", onPointerDown, true);
      document.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", onWindowChange);
      window.removeEventListener("blur", onWindowChange);
    };
  }, [open, position, onClose]);

  const handleTrigger = useCallback(
    (item: ContextMenuActionItem) => {
      if (item.disabled) return;
      onClose();
      item.onSelect();
    },
    [onClose],
  );

  const handleMenuKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (!enabledIndices.length) {
      if (event.key === "Escape" || event.key === "Tab") {
        event.preventDefault();
        onClose();
      }
      return;
    }

    const currentPos = enabledIndices.indexOf(activeIndex);

    if (event.key === "ArrowDown") {
      event.preventDefault();
      const next =
        currentPos === -1
          ? enabledIndices[0]
          : enabledIndices[(currentPos + 1) % enabledIndices.length];
      setActiveIndex(next);
      return;
    }

    if (event.key === "ArrowUp") {
      event.preventDefault();
      const next =
        currentPos === -1
          ? enabledIndices[enabledIndices.length - 1]
          : enabledIndices[
              (currentPos - 1 + enabledIndices.length) % enabledIndices.length
            ];
      setActiveIndex(next);
      return;
    }

    if (event.key === "Home") {
      event.preventDefault();
      setActiveIndex(enabledIndices[0]);
      return;
    }

    if (event.key === "End") {
      event.preventDefault();
      setActiveIndex(enabledIndices[enabledIndices.length - 1]);
      return;
    }

    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      const targetIndex = activeIndex >= 0 ? activeIndex : enabledIndices[0];
      const item = items[targetIndex];
      if (item && isActionItem(item)) {
        handleTrigger(item);
      }
      return;
    }

    if (event.key === "Escape" || event.key === "Tab") {
      event.preventDefault();
      onClose();
    }
  };

  if (!open || !position) return null;

  const style = coords
    ? {
        left: `${coords.left}px`,
        top: `${coords.top}px`,
        transformOrigin: coords.origin,
      }
    : {
        left: `${position.x}px`,
        top: `${position.y}px`,
        visibility: "hidden" as const,
      };

  return createPortal(
    <div
      ref={menuRef}
      role="menu"
      aria-label={ariaLabel}
      tabIndex={-1}
      style={style}
      className={cn("context-menu", className)}
      onKeyDown={handleMenuKeyDown}
      onContextMenu={(event) => event.preventDefault()}
    >
      {items.map((item, index) => {
        if (item.type === "separator") {
          return (
            <div
              key={item.id ?? `sep-${index}`}
              role="separator"
              className="context-menu-separator"
            />
          );
        }

        if (item.type === "label") {
          return (
            <div
              key={item.id ?? `label-${index}`}
              role="presentation"
              className="context-menu-heading"
            >
              {item.label}
            </div>
          );
        }

        const highlighted = activeIndex === index && !item.disabled;

        return (
          <button
            key={item.id ?? `item-${index}-${item.label}`}
            type="button"
            role="menuitem"
            tabIndex={-1}
            disabled={item.disabled}
            aria-disabled={item.disabled || undefined}
            data-highlighted={highlighted ? "true" : undefined}
            className={cn("context-menu-item", item.danger && "danger")}
            onMouseEnter={() => {
              if (!item.disabled) setActiveIndex(index);
            }}
            onMouseLeave={() => {
              if (activeIndex === index) setActiveIndex(-1);
            }}
            onClick={() => handleTrigger(item)}
          >
            {item.icon && (
              <span className="context-menu-icon" aria-hidden="true">
                {item.icon}
              </span>
            )}
            <span className="context-menu-label">{item.label}</span>
            {item.shortcut && (
              <span className="context-menu-shortcut" aria-hidden="true">
                {item.shortcut}
              </span>
            )}
          </button>
        );
      })}
    </div>,
    document.body,
  );
}
