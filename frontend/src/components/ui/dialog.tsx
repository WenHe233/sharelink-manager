import * as DialogPrimitive from "@radix-ui/react-dialog";
import { X } from "lucide-react";
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

export interface DialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: string;
  children: ReactNode;
  footer?: ReactNode;
  className?: string;
}

export function Dialog({
  open,
  onOpenChange,
  title,
  description,
  children,
  footer,
  className,
}: DialogProps) {
  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="dialog-overlay fixed inset-0 z-40 backdrop-blur-[3px]" />
        <DialogPrimitive.Content
          className={cn(
            "dialog-content fixed left-1/2 top-1/2 z-50 flex max-h-[88vh] w-[min(560px,calc(100vw-40px))] flex-col overflow-hidden rounded-2xl border bg-background shadow-2xl",
            className,
          )}
        >
          <div
            className={cn(
              "dialog-header relative shrink-0 px-6 pt-6",
              footer ? "border-b border-border pb-4" : "pb-3",
            )}
          >
            <DialogPrimitive.Title className="pr-9 text-lg font-semibold leading-snug tracking-tight text-foreground">
              {title}
            </DialogPrimitive.Title>
            <DialogPrimitive.Description
              className={
                description
                  ? "mt-2 text-[13px] leading-relaxed text-muted-foreground"
                  : "sr-only"
              }
            >
              {description || title}
            </DialogPrimitive.Description>
            <DialogPrimitive.Close
              className="absolute right-4 top-4 grid size-8 place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              aria-label="关闭"
            >
              <X size={17} />
            </DialogPrimitive.Close>
          </div>
          <div
            className={cn(
              "dialog-body min-h-0 flex-1 overflow-y-auto px-6",
              footer ? "py-4" : "pt-2 pb-6",
            )}
          >
            {children}
          </div>
          {footer && (
            <div className="dialog-pinned-footer shrink-0 border-t border-border bg-background px-6 py-4">
              {footer}
            </div>
          )}
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
