// Restart of the server from the UI: one hook owns the flow (ask, restart,
// wait for the server to come back, reload) and the "pending" state; the header
// button and the Settings row are two views of it.
import { useCallback, useEffect, useState } from "react";
import { Loader2, Power } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, onSettingsSaved, type RestartStatus } from "@/api";
import { useI18n } from "@/i18n";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useConfirm } from "@/components/ConfirmDialog";
import { SettingRow } from "@/components/settings/fields";

const WAIT_MS = 90_000;
const POLL_MS = 1500;

export function useRestart() {
  const { t } = useI18n();
  const confirm = useConfirm();
  const [status, setStatus] = useState<RestartStatus | null>(null);
  const [busy, setBusy] = useState(false);

  const refresh = useCallback(() => {
    api.getRestart().then(setStatus).catch(() => setStatus(null));
  }, []);

  useEffect(() => {
    refresh();
    return onSettingsSaved(refresh);
  }, [refresh]);

  const run = async () => {
    const ok = await confirm({
      title: t("restart.title"),
      description: t("restart.confirm"),
      confirmLabel: t("restart.action"),
    });
    if (!ok) return;
    setBusy(true);
    const before = await api.health().then((h) => h.uptime).catch(() => undefined);
    try {
      await api.restart();
    } catch (e) {
      setBusy(false);
      const code = e instanceof ApiError ? e.status : 0;
      toast.error(code === 403 ? t("restart.needsAuth") : t("restart.failed", { msg: (e as Error).message }));
      return;
    }
    const id = toast.loading(t("restart.waiting"));
    const deadline = Date.now() + WAIT_MS;
    let wentDown = false;
    while (Date.now() < deadline) {
      await new Promise((r) => setTimeout(r, POLL_MS));
      const uptime = await api.health().then((h) => h.uptime).catch(() => undefined);
      if (uptime === undefined) {
        wentDown = true;
        continue;
      }
      // Back when the server was seen down, or its uptime went backwards.
      if (wentDown || before === undefined || uptime < before) {
        window.location.reload();
        return;
      }
    }
    toast.error(t("restart.timeout"), { id });
    setBusy(false);
  };

  return {
    available: status?.available ?? false,
    pending: status?.pending ?? [],
    busy,
    run,
  };
}

// RestartHeaderButton sits in the app header. It is quiet until a saved
// setting needs a restart; then it shows an amber dot and a short label.
export function RestartHeaderButton() {
  const { t } = useI18n();
  const { available, pending, busy, run } = useRestart();
  if (!available) return null;
  const needed = pending.length > 0;
  const label = needed ? t("restart.pending") : t("restart.title");
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant="ghost"
          size={needed ? "sm" : "icon"}
          className={cn("relative h-8", !needed && "size-8", needed && "text-amber-500 hover:text-amber-400")}
          onClick={run}
          disabled={busy}
          aria-label={label}
        >
          {busy ? <Loader2 className="size-4 animate-spin" /> : <Power className="size-4" />}
          {needed && <span className="hidden md:inline">{t("restart.pendingShort")}</span>}
          {needed && (
            <span aria-hidden className="absolute top-1 right-1 size-1.5 rounded-full bg-amber-500 md:hidden" />
          )}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}

// RestartRow is the same action inside Settings, with its explanation.
export function RestartRow() {
  const { t } = useI18n();
  const { pending, busy, run } = useRestart();
  return (
    <SettingRow label={t("restart.title")} help={pending.length ? t("restart.pending") : t("restart.help")}>
      <Button variant={pending.length ? "default" : "outline"} size="sm" onClick={run} disabled={busy}>
        {busy ? <Loader2 className="animate-spin" data-icon="inline-start" /> : <Power data-icon="inline-start" />}
        {t("restart.action")}
      </Button>
    </SettingRow>
  );
}
