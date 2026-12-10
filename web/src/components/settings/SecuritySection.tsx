// SecuritySection edits the opt-in access control: strict mode, the player key
// and the network rules. It has its own document and endpoint (/api/security),
// so it keeps its own draft and save bar; the player key acts at once.
import { useEffect, useState } from "react";
import { Copy, Eye, EyeOff, KeyRound, RefreshCw, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, setStreamToken, type Security } from "@/api";
import { copyText } from "@/util";
import { useI18n } from "@/i18n";
import { useConfirm } from "@/components/ConfirmDialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ListField, SaveBar, SettingsCard, SwitchField } from "@/components/settings/fields";

const clean = (list: string[]) => list.map((v) => v.trim()).filter(Boolean);

type Editable = Pick<Security, "strict" | "trustedNetworks" | "allowedNetworks" | "trustedProxies">;

const differs = (a: Editable, b: Editable) =>
  a.strict !== b.strict ||
  clean(a.trustedNetworks).join() !== b.trustedNetworks.join() ||
  clean(a.allowedNetworks).join() !== b.allowedNetworks.join() ||
  clean(a.trustedProxies).join() !== b.trustedProxies.join();

export function SecuritySection({ onDirtyChange }: { onDirtyChange: (dirty: boolean) => void }) {
  const { t } = useI18n();
  const confirm = useConfirm();
  const [sec, setSec] = useState<Security | null>(null);
  const [draft, setDraft] = useState<Security | null>(null);
  const [error, setError] = useState(false);
  const [busy, setBusy] = useState(false);

  const apply = (next: Security) => {
    setSec(next);
    // Keep unsaved network edits when only the key changed.
    setDraft((d) => (d && sec && differs(d, sec) ? { ...next, ...pickEditable(d) } : next));
    setStreamToken(next);
  };

  useEffect(() => {
    let live = true;
    api.getSecurity()
      .then((v) => { if (live) { setSec(v); setDraft(v); setStreamToken(v); } })
      .catch(() => live && setError(true));
    return () => { live = false; };
  }, []);

  const dirty = !!sec && !!draft && differs(draft, sec);
  useEffect(() => onDirtyChange(dirty), [dirty, onDirtyChange]);

  if (error) {
    return <p className="rounded-xl border bg-card px-4 py-6 text-sm text-muted-foreground">{t("security.loadError")}</p>;
  }
  if (!sec || !draft) return <div className="h-40 animate-pulse rounded-xl border bg-card" />;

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
      async () => {
        const next = await api.putSecurity({
          strict: draft.strict,
          trustedNetworks: clean(draft.trustedNetworks),
          allowedNetworks: clean(draft.allowedNetworks),
          trustedProxies: clean(draft.trustedProxies),
        });
        setDraft(next);
        return next;
      },
      "security.saved"
    );

  const rotate = async () => {
    if (sec.playerKey && !(await confirm({
      title: t("security.rotateTitle"), description: t("security.rotateConfirm"), confirmLabel: t("security.rotate"),
    }))) return;
    run(api.rotatePlayerKey, "security.keyCreated");
  };
  const remove = async () => {
    if (!(await confirm({
      title: t("security.removeTitle"), description: t("security.removeConfirm"),
      confirmLabel: t("security.remove"), destructive: true,
    }))) return;
    run(api.deletePlayerKey, "security.keyRemoved");
  };

  return (
    <>
      <SettingsCard
        title={t("card.players")}
        action={
          <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
            {t("security.yourIP")}
            <Badge variant="secondary" className="font-mono font-normal">{sec.yourIP}</Badge>
          </span>
        }
      >
        <SwitchField
          label={t("security.strict")}
          help={sec.authConfigured ? t("security.strictHelp") : t("security.strictNeedsAuth")}
          value={draft.strict}
          disabled={!sec.authConfigured && !draft.strict}
          onChange={(strict) => setDraft({ ...draft, strict })}
        />
      </SettingsCard>

      <PlayerKey sec={sec} busy={busy} onRotate={rotate} onRemove={remove} />

      <SettingsCard title={t("card.networks")}>
        <ListField label={t("security.trusted")} help={t("security.trustedHelp")} placeholder="192.168.1.0/24"
          value={draft.trustedNetworks} onChange={(trustedNetworks) => setDraft({ ...draft, trustedNetworks })} />
        <ListField label={t("security.allowed")} help={t("security.allowedHelp")} placeholder="10.8.0.0/24"
          value={draft.allowedNetworks} onChange={(allowedNetworks) => setDraft({ ...draft, allowedNetworks })} />
      </SettingsCard>

      <SettingsCard title={t("card.proxy")}>
        <ListField label={t("security.proxies")} help={t("security.proxiesHelp")}
          placeholder={sec.defaultTrustedProxies.join("\n")}
          value={draft.trustedProxies} onChange={(trustedProxies) => setDraft({ ...draft, trustedProxies })} />
      </SettingsCard>

      <SaveBar dirty={dirty} saving={busy && dirty} saveLabel={t("security.save")} onSave={save} onDiscard={() => setDraft(sec)} />
    </>
  );
}

function pickEditable(s: Editable): Editable {
  const { strict, trustedNetworks, allowedNetworks, trustedProxies } = s;
  return { strict, trustedNetworks, allowedNetworks, trustedProxies };
}

// PlayerKey shows the key (hidden by default), the ready-to-paste server
// address, and the actions to create, replace or remove it.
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
    <SettingsCard
      title={t("security.playerKey")}
      action={
        <div className="flex gap-1.5">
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
      }
    >
      <div className="flex flex-col gap-2.5 px-4 py-3.5">
        <p className="text-xs leading-relaxed text-muted-foreground">{t("security.playerKeyHelp")}</p>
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
            <KeyRow label={t("security.baseUrl")} value={`${location.origin}/k/${shown ? key : "…"}`}
              onCopy={() => copy(`${location.origin}/k/${key}`)} />
            <p className="text-xs leading-relaxed text-muted-foreground">{t("security.usage")}</p>
          </>
        ) : (
          <p className="rounded-md border border-dashed px-3 py-2.5 text-xs text-muted-foreground">{t("security.noKey")}</p>
        )}
      </div>
    </SettingsCard>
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
