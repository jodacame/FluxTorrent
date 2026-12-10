// SettingsView is the settings screen: a section list on the left (a scrolling
// strip on narrow panes) and one section at a time on the right. All sections
// but Access & security edit one draft of the settings document; a dot in the
// list marks every section with unsaved changes, and one save bar saves them.
import { useCallback, useEffect, useMemo, useState } from "react";
import { HardDrive, Languages, Network, Play, Share2, ShieldCheck, Trash2 } from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { toast } from "sonner";
import { api, emitSettingsSaved, type EnvLock, type Settings } from "@/api";
import { useI18n } from "@/i18n";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { ScrollArea } from "@/components/ui/scroll-area";
import { HelpDialog } from "@/components/HelpDialog";
import { SaveBar, SectionHeader } from "@/components/settings/fields";
import {
  CleanupSection,
  InterfaceSection,
  NetworkSection,
  PlaybackSection,
  SharingSection,
  StorageSection,
  type SectionProps,
} from "@/components/settings/sections";
import { SecuritySection } from "@/components/settings/SecuritySection";

export type SectionId = "storage" | "cleanup" | "network" | "seeding" | "playback" | "security" | "interface";

interface SectionDef {
  id: SectionId;
  icon: LucideIcon;
  // The part of the settings document the section edits, for its unsaved dot.
  slice?: (s: Settings) => unknown;
  render?: (p: SectionProps) => React.ReactNode;
}

const SECTIONS: SectionDef[] = [
  { id: "storage", icon: HardDrive, slice: (s) => s.cache, render: (p) => <StorageSection {...p} /> },
  { id: "cleanup", icon: Trash2, slice: (s) => s.disk, render: (p) => <CleanupSection {...p} /> },
  { id: "network", icon: Network, slice: (s) => s.net, render: (p) => <NetworkSection {...p} /> },
  { id: "seeding", icon: Share2, slice: (s) => s.seed, render: (p) => <SharingSection {...p} /> },
  {
    id: "playback", icon: Play,
    slice: (s) => [s.noPeersTimeoutSec, s.limits, s.compressed],
    render: (p) => <PlaybackSection {...p} />,
  },
  { id: "security", icon: ShieldCheck },
  { id: "interface", icon: Languages },
];

const isSection = (v: string | undefined): v is SectionId => SECTIONS.some((s) => s.id === v);

// section comes from the URL (#/settings/<section>); an unknown one shows the first.
export function SettingsView({ section: requested, onSection }: { section?: string; onSection: (id: SectionId) => void }) {
  const { t } = useI18n();
  const [saved, setSaved] = useState<Settings | null>(null);
  const [draft, setDraft] = useState<Settings | null>(null);
  const [loadError, setLoadError] = useState(false);
  const [saving, setSaving] = useState(false);
  const [securityDirty, setSecurityDirty] = useState(false);
  const [locks, setLocks] = useState<Record<string, EnvLock>>({});
  const active: SectionId = isSection(requested) ? requested : "storage";

  const load = useCallback(() => {
    setLoadError(false);
    api.getSettings()
      .then((s) => { setSaved(s); setDraft(s); })
      .catch(() => setLoadError(true));
  }, []);
  useEffect(load, [load]);
  useEffect(() => {
    // Optional information: without it the fields just show no lock badge.
    api.getSettingsEnv()
      .then(({ locked }) => setLocks(Object.fromEntries(locked.map((l) => [l.field, l]))))
      .catch(() => {});
  }, []);

  // Which sections hold unsaved changes of the settings document.
  const dirty = useMemo(() => {
    const out = new Set<SectionId>();
    if (!saved || !draft) return out;
    for (const sec of SECTIONS) {
      if (sec.slice && JSON.stringify(sec.slice(saved)) !== JSON.stringify(sec.slice(draft))) out.add(sec.id);
    }
    if (securityDirty) out.add("security");
    return out;
  }, [saved, draft, securityDirty]);

  const save = async () => {
    if (!draft) return;
    setSaving(true);
    try {
      await api.putSettings(draft);
      setSaved(draft);
      emitSettingsSaved();
      toast.success(t("toast.saved"));
    } catch (e) {
      toast.error(t("toast.saveError", { msg: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  };

  const section = SECTIONS.find((s) => s.id === active) ?? SECTIONS[0];
  const settingsDirty = [...dirty].some((id) => id !== "security");

  return (
    <div className="@container flex h-full flex-col">
      <div className="flex shrink-0 items-center gap-1 border-b bg-card/60 px-4 py-3">
        <h1 className="text-sm font-semibold">{t("nav.settings")}</h1>
        <HelpDialog />
      </div>

      <div className="flex min-h-0 flex-1 flex-col @3xl:flex-row">
        <SectionNav active={active} dirty={dirty} onSelect={onSection} />

        <ScrollArea className="min-h-0 flex-1">
          <div className="mx-auto flex max-w-3xl flex-col gap-5 p-4 sm:p-6">
            <SectionHeader icon={section.icon} title={t(`section.${section.id}`)} description={t(`section.${section.id}Desc`)} />

            {section.id === "security" ? (
              <SecuritySection onDirtyChange={setSecurityDirty} />
            ) : section.id === "interface" ? (
              <InterfaceSection />
            ) : loadError ? (
              <div className="flex flex-col items-start gap-3 rounded-xl border bg-card px-4 py-5">
                <p className="text-sm text-muted-foreground">{t("settings.loadError")}</p>
                <Button variant="outline" size="sm" onClick={load}>{t("settings.retry")}</Button>
              </div>
            ) : !draft ? (
              <div className="flex flex-col gap-5" aria-busy>
                <div className="h-32 animate-pulse rounded-xl border bg-card" />
                <div className="h-48 animate-pulse rounded-xl border bg-card" />
              </div>
            ) : (
              section.render?.({ s: draft, set: setDraft, locks })
            )}

            {section.id !== "security" && (
              <SaveBar dirty={settingsDirty} saving={saving} onSave={save} onDiscard={() => setDraft(saved)} />
            )}
          </div>
        </ScrollArea>
      </div>
    </div>
  );
}

// SectionNav lists the sections: a vertical column on wide panes, a horizontal
// scrolling strip on narrow ones. A dot marks sections with unsaved changes.
function SectionNav({ active, dirty, onSelect }: {
  active: SectionId; dirty: Set<SectionId>; onSelect: (id: SectionId) => void;
}) {
  const { t } = useI18n();
  return (
    <nav
      aria-label={t("settings.sections")}
      className="shrink-0 overflow-x-auto border-b bg-card/30 @3xl:w-56 @3xl:overflow-visible @3xl:border-b-0 @3xl:border-r"
    >
      <ul className="flex gap-1 p-2 @3xl:flex-col @3xl:p-3">
        {SECTIONS.map(({ id, icon: Icon }) => {
          const current = id === active;
          return (
            <li key={id} className="shrink-0">
              <button
                type="button"
                aria-current={current ? "page" : undefined}
                onClick={() => onSelect(id)}
                className={cn(
                  "flex w-full items-center gap-2.5 rounded-md px-3 py-2 text-sm whitespace-nowrap transition-colors outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50",
                  current ? "bg-accent font-medium text-accent-foreground" : "text-muted-foreground hover:bg-accent/50 hover:text-foreground"
                )}
              >
                <Icon className={cn("size-4 shrink-0", current && "text-primary")} />
                <span>{t(`section.${id}`)}</span>
                {dirty.has(id) && (
                  <span className="ml-auto size-1.5 shrink-0 rounded-full bg-amber-500" aria-label={t("settings.unsaved")} />
                )}
              </button>
            </li>
          );
        })}
      </ul>
    </nav>
  );
}
