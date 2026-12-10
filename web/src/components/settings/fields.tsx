// Building blocks of the settings screen. A section is a stack of cards; a card
// holds rows; a row is a label + help on the left and one control on the right.
// Every control is a purpose-built wrapper so sections only describe *what* a
// setting is (its unit, what 0 means, whether it needs a restart).
import { useId } from "react";
import { Loader2, Lock, RotateCcw, Save, TriangleAlert } from "lucide-react";
import type { LucideIcon } from "lucide-react";
import type { EnvLock } from "@/api";
import { useI18n } from "@/i18n";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";

export function SectionHeader({ icon: Icon, title, description }: { icon: LucideIcon; title: string; description: string }) {
  return (
    <header className="flex items-start gap-3">
      <span className="grid size-9 shrink-0 place-items-center rounded-lg border bg-card text-primary">
        <Icon className="size-4.5" />
      </span>
      <div className="min-w-0">
        <h2 className="text-base font-semibold leading-tight">{title}</h2>
        <p className="mt-0.5 text-sm text-muted-foreground">{description}</p>
      </div>
    </header>
  );
}

// SettingsCard groups related rows under a small title; rows are separated by
// hairlines so a card reads as one unit.
export function SettingsCard({ title, action, children }: { title: string; action?: React.ReactNode; children: React.ReactNode }) {
  return (
    <section className="rounded-xl border bg-card">
      <div className="flex min-h-11 items-center gap-2 border-b px-4 py-2">
        <h3 className="text-[13px] font-medium">{title}</h3>
        {action && <div className="ml-auto">{action}</div>}
      </div>
      <div className="flex flex-col divide-y">{children}</div>
    </section>
  );
}

// SettingRow lays out one setting. `stacked` puts the control under the text,
// for wide controls (lists, paths).
export function SettingRow({ label, help, htmlFor, badge, stacked, children }: {
  label: string;
  help?: string;
  htmlFor?: string;
  badge?: React.ReactNode;
  stacked?: boolean;
  children?: React.ReactNode;
}) {
  return (
    <div className={cn("flex gap-x-6 gap-y-2.5 px-4 py-3.5", stacked ? "flex-col" : "flex-col sm:flex-row sm:items-center")}>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <Label htmlFor={htmlFor} className="text-sm">{label}</Label>
          {badge}
        </div>
        {help && <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">{help}</p>}
      </div>
      {children && <div className={cn("shrink-0", stacked && "w-full")}>{children}</div>}
    </div>
  );
}

// RestartBadge marks client-level options that only take effect on restart.
export function RestartBadge() {
  const { t } = useI18n();
  return <Badge variant="outline" className="font-normal text-muted-foreground">{t("settings.restartBadge")}</Badge>;
}

// EnvBadge marks a setting that an FT_* variable overrides at every boot.
// While the field holds the variable's value it is a quiet note; once the user
// changes it, it warns that the change only lasts until the next restart.
export function EnvBadge({ lock, current }: { lock?: EnvLock; current: string | number }) {
  const { t } = useI18n();
  if (!lock) return null;
  const overridden = lock.value !== undefined && String(current) !== lock.value;
  const help = t("settings.envLockedHelp", { env: lock.env });
  return overridden ? (
    <Badge variant="outline" className="border-amber-500/40 font-normal text-amber-600 dark:text-amber-400" title={help}>
      <TriangleAlert /> {t("settings.envReverts", { env: lock.env, value: lock.value ?? "" })}
    </Badge>
  ) : (
    <Badge variant="outline" className="font-normal text-muted-foreground" title={help}>
      <Lock /> {t("settings.envLocked", { env: lock.env })}
    </Badge>
  );
}

// NumberField is a number with its unit shown inside the input. `zeroLabel`
// names what 0 means for this setting ("Unlimited", "Off"), shown next to it.
export function NumberField({ label, help, value, unit, min = 0, step, zeroLabel, badge, onChange }: {
  label: string;
  help?: string;
  value: number;
  unit?: string;
  min?: number;
  step?: number;
  zeroLabel?: string;
  badge?: React.ReactNode;
  onChange: (v: number) => void;
}) {
  const id = useId();
  return (
    <SettingRow label={label} help={help} htmlFor={id} badge={badge}>
      <div className="flex items-center gap-2.5 sm:justify-end">
        {zeroLabel && value === 0 && <span className="text-xs text-muted-foreground">{zeroLabel}</span>}
        <div className="relative w-32">
          <Input
            id={id}
            type="number"
            inputMode="decimal"
            min={min}
            step={step}
            value={Number.isFinite(value) ? value : ""}
            onChange={(e) => {
              const v = e.target.valueAsNumber;
              onChange(Number.isFinite(v) ? Math.max(min, v) : min);
            }}
            className={cn("h-8 text-right tabular", unit && "pr-12")}
          />
          {unit && (
            <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center text-xs text-muted-foreground">
              {unit}
            </span>
          )}
        </div>
      </div>
    </SettingRow>
  );
}

export function TextField({ label, help, value, placeholder, badge, onChange }: {
  label: string; help?: string; value: string; placeholder?: string; badge?: React.ReactNode; onChange: (v: string) => void;
}) {
  const id = useId();
  return (
    <SettingRow label={label} help={help} htmlFor={id} badge={badge} stacked>
      <Input id={id} value={value} placeholder={placeholder} spellCheck={false}
        onChange={(e) => onChange(e.target.value)} className="h-8 font-mono text-xs" />
    </SettingRow>
  );
}

export function SwitchField({ label, help, value, disabled, badge, onChange }: {
  label: string; help?: string; value: boolean; disabled?: boolean; badge?: React.ReactNode; onChange: (v: boolean) => void;
}) {
  const id = useId();
  return (
    <SettingRow label={label} help={help} htmlFor={id} badge={badge}>
      <Switch id={id} checked={value} onCheckedChange={onChange} disabled={disabled} />
    </SettingRow>
  );
}

// ListField edits a list of short values, one per line (networks, addresses).
export function ListField({ label, help, value, placeholder, onChange }: {
  label: string; help?: string; value: string[]; placeholder?: string; onChange: (v: string[]) => void;
}) {
  const id = useId();
  return (
    <SettingRow label={label} help={help} htmlFor={id} stacked>
      <Textarea id={id} rows={3} spellCheck={false} value={value.join("\n")} placeholder={placeholder}
        onChange={(e) => onChange(e.target.value.split("\n"))} className="font-mono text-xs" />
    </SettingRow>
  );
}

export interface Choice<T extends string> {
  value: T;
  icon: LucideIcon;
  title: string;
  help: string;
}

// ChoiceCards is a radio group drawn as cards, for a choice that changes how
// the app works (and deserves more than a dropdown).
export function ChoiceCards<T extends string>({ label, value, options, onChange }: {
  label: string; value: T; options: Choice<T>[]; onChange: (v: T) => void;
}) {
  return (
    <div role="radiogroup" aria-label={label} className="grid gap-3 p-4 sm:grid-cols-2">
      {options.map(({ value: v, icon: Icon, title, help }) => {
        const active = v === value;
        return (
          <button
            key={v}
            type="button"
            role="radio"
            aria-checked={active}
            onClick={() => onChange(v)}
            className={cn(
              "flex gap-3 rounded-lg border p-3.5 text-left transition-colors outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50",
              active ? "border-primary bg-primary/10" : "hover:bg-accent/50"
            )}
          >
            <Icon className={cn("mt-0.5 size-4.5 shrink-0", active ? "text-primary" : "text-muted-foreground")} />
            <span className="min-w-0">
              <span className="block text-sm font-medium">{title}</span>
              <span className="block text-xs text-muted-foreground">{help}</span>
            </span>
            <span
              aria-hidden
              className={cn(
                "ml-auto mt-0.5 size-4 shrink-0 rounded-full border-2",
                active ? "border-primary bg-primary shadow-[inset_0_0_0_2px_var(--color-card)]" : "border-muted-foreground/40"
              )}
            />
          </button>
        );
      })}
    </div>
  );
}

// SaveBar appears at the bottom of a section while it has unsaved changes.
export function SaveBar({ dirty, saving, saveLabel, onSave, onDiscard }: {
  dirty: boolean; saving: boolean; saveLabel?: string; onSave: () => void; onDiscard: () => void;
}) {
  const { t } = useI18n();
  if (!dirty && !saving) return null;
  return (
    <div className="sticky bottom-0 z-10 -mx-4 mt-2 border-t bg-background/90 px-4 py-3 backdrop-blur sm:-mx-6 sm:px-6">
      <div className="flex items-center gap-2" role="status">
        <span className="size-2 shrink-0 rounded-full bg-amber-500" aria-hidden />
        <span className="text-sm">{t("settings.unsaved")}</span>
        <div className="ml-auto flex gap-2">
          <Button variant="ghost" size="sm" onClick={onDiscard} disabled={saving}>
            <RotateCcw data-icon="inline-start" /> {t("settings.discard")}
          </Button>
          <Button size="sm" onClick={onSave} disabled={saving}>
            {saving ? <Loader2 className="animate-spin" data-icon="inline-start" /> : <Save data-icon="inline-start" />}
            {saving ? t("settings.saving") : (saveLabel ?? t("settings.save"))}
          </Button>
        </div>
      </div>
    </div>
  );
}
