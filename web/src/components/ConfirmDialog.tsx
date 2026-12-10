// ConfirmProvider gives the whole app one styled, translated confirmation
// dialog in place of the browser's confirm(): `if (await confirm({...}))`.
import { createContext, useCallback, useContext, useRef, useState } from "react";
import { AlertTriangle } from "lucide-react";
import { useI18n } from "@/i18n";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

export interface ConfirmOptions {
  title: string;
  description?: string;
  // The action the confirm button performs ("Delete", "Restart"), never "OK".
  confirmLabel: string;
  cancelLabel?: string;
  // Destructive actions get a red button and a warning icon.
  destructive?: boolean;
}

type Confirm = (opts: ConfirmOptions) => Promise<boolean>;

const ConfirmContext = createContext<Confirm | null>(null);

export function ConfirmProvider({ children }: { children: React.ReactNode }) {
  const { t } = useI18n();
  const [opts, setOpts] = useState<ConfirmOptions | null>(null);
  const [open, setOpen] = useState(false);
  const resolver = useRef<((ok: boolean) => void) | null>(null);

  const settle = (ok: boolean) => {
    resolver.current?.(ok);
    resolver.current = null;
    setOpen(false);
  };

  const confirm = useCallback<Confirm>((next) => {
    resolver.current?.(false); // a newer question replaces an unanswered one
    setOpts(next);
    setOpen(true);
    return new Promise<boolean>((resolve) => {
      resolver.current = resolve;
    });
  }, []);

  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      <Dialog open={open} onOpenChange={(o) => !o && settle(false)}>
        {opts && (
          <DialogContent showCloseButton={false} className="sm:max-w-md">
            <DialogHeader className="flex-row items-start gap-3 text-left">
              {opts.destructive && (
                <span className="grid size-9 shrink-0 place-items-center rounded-full bg-destructive/15 text-destructive">
                  <AlertTriangle className="size-4.5" />
                </span>
              )}
              <div className="flex min-w-0 flex-col gap-1.5">
                <DialogTitle className="leading-snug break-words">{opts.title}</DialogTitle>
                {opts.description ? (
                  <DialogDescription className="leading-relaxed">{opts.description}</DialogDescription>
                ) : (
                  <DialogDescription className="sr-only">{opts.title}</DialogDescription>
                )}
              </div>
            </DialogHeader>
            <DialogFooter>
              <Button variant="outline" onClick={() => settle(false)}>
                {opts.cancelLabel ?? t("confirm.cancel")}
              </Button>
              <Button
                variant={opts.destructive ? "destructive" : "default"}
                onClick={() => settle(true)}
                autoFocus={!opts.destructive}
              >
                {opts.confirmLabel}
              </Button>
            </DialogFooter>
          </DialogContent>
        )}
      </Dialog>
    </ConfirmContext.Provider>
  );
}

// useConfirm returns the app's confirm(); it must be used under ConfirmProvider.
export function useConfirm(): Confirm {
  const confirm = useContext(ConfirmContext);
  if (!confirm) throw new Error("useConfirm must be used inside <ConfirmProvider>");
  return confirm;
}
