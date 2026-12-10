// SecuritySection edits the opt-in access control: strict mode, the player key
// and the network rules. It saves through its own endpoint (/api/security), so
// the general "Save" of the settings page never touches it.
import { useEffect, useState } from "react";
import { Copy, Eye, EyeOff, KeyRound, Loader2, RefreshCw, Save, ShieldCheck, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, setStreamToken, type Security } from "@/api";
import { copyText } from "@/util";
import { useI18n } from "@/i18n";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Group, ListField, SwitchField } from "@/components/SettingsFields";

const clean = (list: string[]) => list.map((v) => v.trim()).filter(Boolean);

export function SecuritySection() {
  const { t } = useI18n();
  const [sec, setSec] = useState<Security | null>(null);
  const [draft, setDraft] = useState<Security | null>(null);
  const [error, setError] = useState(false);
  const [busy, setBusy] = useState(false);

  const apply = (next: Security) => {
    setSec(next);
    setDraft(next);
    setStreamToken(next);
  };

  useEffect(() => {
    api.getSecurity().then(apply).catch(() => setError(true));
  }, []);

  if (error) {
    return (
      <Group title={t("security.title")}>
        <p className="text-xs text-muted-foreground">{t("security.loadError")}</p>
      </Group>
    );
  }
  if (!sec || !draft) return null;

  const run = async (op: () => Promise<Security>, done: string) => {
    setBusy(true);
    try {
      apply(await op());
      toast.success(t(done));
    } catch (e) {
      toast.error(t("toast.saveError", { msg: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  };

  const save = () =>
    run(
      () =>
        api.putSecurity({
          strict: draft.strict,
          trustedNetworks: clean(draft.trustedNetworks),
          allowedNetworks: clean(draft.allowedNetworks),
          trustedProxies: clean(draft.trustedProxies),
        }),
      "security.saved"
    );

  const rotate = () => {
    if (sec.playerKey && !confirm(t("security.rotateConfirm"))) return;
    run(api.rotatePlayerKey, "security.keyCreated");
  };
  const remove = () => {
    if (!confirm(t("security.removeConfirm"))) return;
    run(api.deletePlayerKey, "security.keyRemoved");
  };

  const dirty =
    draft.strict !== sec.strict ||
    clean(draft.trustedNetworks).join() !== sec.trustedNetworks.join() ||
    clean(draft.allowedNetworks).join() !== sec.allowedNetworks.join() ||
    clean(draft.trustedProxies).join() !== sec.trustedProxies.join();

  return (
    <Group title={t("security.title")}>
      <p className="flex items-center gap-2 text-xs text-muted-foreground">
        <ShieldCheck className="size-4 shrink-0" />
        {t("security.yourIP")} <code className="text-foreground">{sec.yourIP}</code>
      </p>

      <SwitchField
        label={t("security.strict")}
        help={sec.authConfigured ? t("security.strictHelp") : t("security.strictNeedsAuth")}
        value={draft.strict}
        disabled={!sec.authConfigured && !draft.strict}
        onChange={(v) => setDraft({ ...draft, strict: v })}
      />

      <PlayerKey sec={sec} busy={busy} onRotate={rotate} onRemove={remove} />

      <ListField
        id="sec-trusted"
        label={t("security.trusted")}
        help={t("security.trustedHelp")}
        placeholder="192.168.1.0/24"
        value={draft.trustedNetworks}
        onChange={(v) => setDraft({ ...draft, trustedNetworks: v })}
      />
      <ListField
        id="sec-allowed"
        label={t("security.allowed")}
        help={t("security.allowedHelp")}
        placeholder="10.8.0.0/24"
        value={draft.allowedNetworks}
        onChange={(v) => setDraft({ ...draft, allowedNetworks: v })}
      />
      <ListField
        id="sec-proxies"
        label={t("security.proxies")}
        help={t("security.proxiesHelp")}
        placeholder={sec.defaultTrustedProxies.join("\n")}
        value={draft.trustedProxies}
        onChange={(v) => setDraft({ ...draft, trustedProxies: v })}
      />

      <div className="flex justify-end">
        <Button size="sm" onClick={save} disabled={busy || !dirty}>
          {busy ? <Loader2 className="animate-spin" data-icon="inline-start" /> : <Save data-icon="inline-start" />}
          {t("security.save")}
        </Button>
      </div>
    </Group>
  );
}

// PlayerKey shows the key (hidden by default), ready-to-paste addresses for
// players, and the actions to create, replace or remove it.
function PlayerKey({ sec, busy, onRotate, onRemove }: {
  sec: Security; busy: boolean; onRotate: () => void; onRemove: () => void;
}) {
  const { t } = useI18n();
  const [shown, setShown] = useState(false);
  const key = sec.playerKey;

  const copy = async (text: string) => {
    if (await copyText(text)) toast.success(t("security.copied"));
    else toast.error(t("toast.copyFailed"));
  };

  return (
    <div className="flex flex-col gap-2 rounded-md border bg-card/40 px-3 py-2.5">
      <div className="flex items-center justify-between gap-4">
        <div>
          <Label className="text-sm">{t("security.playerKey")}</Label>
          <p className="text-xs text-muted-foreground">{t("security.playerKeyHelp")}</p>
        </div>
        <div className="flex shrink-0 gap-1.5">
          <Button variant="outline" size="sm" onClick={onRotate} disabled={busy}>
            {key ? <RefreshCw data-icon="inline-start" /> : <KeyRound data-icon="inline-start" />}
            {key ? t("security.rotate") : t("security.create")}
          </Button>
          {key && (
            <Button variant="outline" size="sm" onClick={onRemove} disabled={busy} aria-label={t("security.remove")}>
              <Trash2 />
            </Button>
          )}
        </div>
      </div>

      {key ? (
        <>
          <KeyRow
            label={t("security.key")}
            value={shown ? key : "•".repeat(24)}
            onCopy={() => copy(key)}
            extra={
              <Button variant="ghost" size="icon" className="size-7" onClick={() => setShown(!shown)}
                aria-label={shown ? t("security.hide") : t("security.show")}>
                {shown ? <EyeOff /> : <Eye />}
              </Button>
            }
          />
          <KeyRow label={t("security.baseUrl")} value={`${location.origin}/k/${shown ? key : "…"}`} onCopy={() => copy(`${location.origin}/k/${key}`)} />
          <p className="text-xs text-muted-foreground">{t("security.usage")}</p>
        </>
      ) : (
        <p className="text-xs text-muted-foreground">{t("security.noKey")}</p>
      )}
    </div>
  );
}

function KeyRow({ label, value, onCopy, extra }: { label: string; value: string; onCopy: () => void; extra?: React.ReactNode }) {
  const { t } = useI18n();
  return (
    <div className="flex items-center gap-2">
      <span className="w-24 shrink-0 text-xs text-muted-foreground">{label}</span>
      <code className="min-w-0 flex-1 truncate rounded bg-muted px-2 py-1 font-mono text-xs">{value}</code>
      {extra}
      <Button variant="ghost" size="icon" className="size-7" onClick={onCopy} aria-label={t("security.copy")}>
        <Copy />
      </Button>
    </div>
  );
}
