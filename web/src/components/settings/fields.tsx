// Building blocks of the settings screen. A section is a stack of cards; a card
// holds rows; a row is a label + help on the left and one control on the right.
// Every control is a purpose-built wrapper so sections only describe *what* a
// setting is (its unit, what 0 means, whether it needs a restart).
import { useId } from "react";
import { Loader2, Lock, RotateCcw, Save } from "lucide-react";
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
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";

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
export function SettingRow({ label, help, htmlFor, badge, lock, current, stacked, children }: {
  label: string;
  help?: string;
  htmlFor?: string;
  badge?: React.ReactNode;
  // FT_* variable that overrides this setting, and the value being edited.
  lock?: EnvLock;
  current?: string | number;
  stacked?: boolean;
  children?: React.ReactNode;
}) {
  return (
    <div className={cn("flex gap-x-6 gap-y-2.5 px-4 py-3.5", stacked ? "flex-col" : "flex-col sm:flex-row sm:items-center")}>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <Label htmlFor={htmlFor} className="text-sm">{label}</Label>
          <EnvLockIcon lock={lock} />
          {badge}
        </div>
        {help && <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">{help}</p>}
        <EnvResetNote lock={lock} current={current} className="mt-1" />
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

// EnvLock UI: a setting an FT_* variable overrides at every boot shows a small
// lock next to its label (the tooltip explains), and — only once the user moves
// away from the variable's value — one quiet line saying it will come back.
export const isOverridden = (lock: EnvLock | undefined, current: string | number | undefined) =>
  !!lock && lock.value !== undefined && current !== undefined && String(current) !== lock.value;

export function EnvLockIcon({ lock }: { lock?: EnvLock }) {
  const { t } = useI18n();
  if (!lock) return null;
  const help = t("settings.envLockedHelp", { env: lock.env });
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span tabIndex={0} aria-label={help}
          className="inline-flex rounded-sm text-muted-foreground/60 outline-none hover:text-muted-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50">
          <Lock className="size-3.5" />
        </span>
      </TooltipTrigger>
      <TooltipContent className="max-w-xs">{help}</TooltipContent>
    </Tooltip>
  );
}

export function EnvResetNote({ lock, current, className }: { lock?: EnvLock; current?: string | number; className?: string }) {
  const { t } = useI18n();
  if (!lock || !isOverridden(lock, current)) return null;
  return (
    <p className={cn("flex items-center gap-1.5 text-xs text-amber-500/80", className)}>
      <RotateCcw className="size-3 shrink-0" />
      {t("settings.envReverts", { value: lock.value ?? "" })}
    </p>
  );
}

// NumberField is a number with its unit shown inside the input. `zeroLabel`
// names what 0 means for this setting ("Unlimited", "Off"), shown next to it.
export function NumberField({ label, help, value, unit, min = 0, step, zeroLabel, badge, lock, onChange }: {
  label: string;
  help?: string;
  value: number;
  unit?: string;
  min?: number;
  step?: number;
  zeroLabel?: string;
  badge?: React.ReactNode;
  lock?: EnvLock;
  onChange: (v: number) => void;
}) {
  const id = useId();
  return (
    <SettingRow label={label} help={help} htmlFor={id} badge={badge} lock={lock} current={value}>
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

export function TextField({ label, help, value, placeholder, lock, onChange }: {
  label: string; help?: string; value: string; placeholder?: string; lock?: EnvLock; onChange: (v: string) => void;
}) {
  const id = useId();
  return (
    <SettingRow label={label} help={help} htmlFor={id} lock={lock} current={value} stacked>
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
