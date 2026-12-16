// The sections of the settings screen that edit the general settings document
// (GET/PUT /api/settings). Each one is presentational: it renders the current
// draft and reports changes; saving belongs to SettingsView.
import { useEffect, useState } from "react";
import { HardDrive, Loader2, MemoryStick, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, type EnvLock, type Settings } from "@/api";
import { fmtSize } from "@/util";
import { useI18n } from "@/i18n";
import { useConfirm } from "@/components/ConfirmDialog";
import { RestartRow } from "@/components/RestartControl";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Progress } from "@/components/ui/progress";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  ChoiceCards,
  EnvLockIcon,
  EnvResetNote,
  ListField,
  NumberField,
  RestartBadge,
  SettingRow,
  SettingsCard,
  SwitchField,
  TextField,
} from "@/components/settings/fields";

export interface SectionProps {
  s: Settings;
  set: (next: Settings) => void;
  // FT_* variables overriding fields, by JSON path ("cache.path").
  locks: Record<string, EnvLock>;
}

export function StorageSection({ s, set, locks }: SectionProps) {
  const { t } = useI18n();
  const cache = (patch: Partial<Settings["cache"]>) => set({ ...s, cache: { ...s.cache, ...patch } });
  return (
    <>
      <SettingsCard
        title={t("card.cacheMode")}
        action={
          <span className="flex items-center gap-2">
            <EnvResetNote lock={locks["cache.mode"]} current={s.cache.mode} />
            <EnvLockIcon lock={locks["cache.mode"]} />
          </span>
        }
      >
        <ChoiceCards
          label={t("card.cacheMode")}
          value={s.cache.mode === "disk" ? "disk" : "ram"}
          onChange={(mode) => cache({ mode })}
          options={[
            { value: "ram", icon: MemoryStick, title: t("settings.ram"), help: t("settings.ramHelp") },
            { value: "disk", icon: HardDrive, title: t("settings.disk"), help: t("settings.diskHelp") },
          ]}
        />
      </SettingsCard>

      <SettingsCard title={t("card.memory")}>
        <NumberField label={t("settings.cacheSize")} help={t("settings.cacheSizeHelp")} unit={t("unit.mb")} min={1}
          lock={locks["cache.sizeMB"]}
          value={s.cache.sizeMB} onChange={(sizeMB) => cache({ sizeMB })} />
        <NumberField label={t("settings.readahead")} help={t("settings.readaheadHelp")} unit={t("unit.mb")}
          lock={locks["cache.readaheadMB"]}
          value={s.cache.readaheadMB} onChange={(readaheadMB) => cache({ readaheadMB })} />
      </SettingsCard>

      <SettingsCard title={t("card.diskFolder")}>
        <TextField label={t("settings.path")} help={t("settings.pathHelp")} value={s.cache.path}
          lock={locks["cache.path"]}
          onChange={(path) => cache({ path })} />
        <DiskUsage />
      </SettingsCard>
    </>
  );
}

export function CleanupSection({ s, set }: SectionProps) {
  const { t } = useI18n();
  const disk = (patch: Partial<Settings["disk"]>) => set({ ...s, disk: { ...s.disk, ...patch } });
  return (
    <>
      <SettingsCard title={t("card.diskLimits")}>
        <NumberField label={t("settings.diskMaxGB")} help={t("settings.diskMaxGBHelp")} unit={t("unit.gb")}
          zeroLabel={t("settings.unlimited")} value={s.disk.maxGB} onChange={(maxGB) => disk({ maxGB })} />
        <NumberField label={t("settings.graceMinutes")} help={t("settings.graceMinutesHelp")} unit={t("unit.min")}
          value={s.disk.graceMinutes} onChange={(graceMinutes) => disk({ graceMinutes })} />
      </SettingsCard>

      <SettingsCard title={t("card.autoDelete")}>
        <SwitchField label={t("settings.deleteAfterSeed")} help={t("settings.deleteAfterSeedHelp")}
          value={s.disk.deleteAfterSeed} onChange={(deleteAfterSeed) => disk({ deleteAfterSeed })} />
        <SwitchField label={t("settings.deleteAfterPlayback")} help={t("settings.deleteAfterPlaybackHelp")}
          value={s.disk.deleteAfterPlayback} onChange={(deleteAfterPlayback) => disk({ deleteAfterPlayback })} />
      </SettingsCard>

      <SettingsCard title={t("card.maintenance")}>
        <OrphanCleanup />
      </SettingsCard>
    </>
  );
}

export function NetworkSection({ s, set, locks }: SectionProps) {
  const { t } = useI18n();
  const net = (patch: Partial<Settings["net"]>) => set({ ...s, net: { ...s.net, ...patch } });
  const restart = <RestartBadge />;
  return (
    <>
      <SettingsCard title={t("card.speed")}>
        <NumberField label={t("settings.downLimit")} help={t("settings.downLimitHelp")} unit={t("unit.kbps")}
          zeroLabel={t("settings.unlimited")} value={s.net.downKbps} onChange={(downKbps) => net({ downKbps })} />
        <NumberField label={t("settings.upLimit")} help={t("settings.upLimitHelp")} unit={t("unit.kbps")}
          zeroLabel={t("settings.unlimited")} value={s.net.upKbps} onChange={(upKbps) => net({ upKbps })} />
      </SettingsCard>

      <SettingsCard title={t("card.connection")}>
        <NumberField label={t("settings.btPort")} help={t("settings.btPortHelp")} min={1}
          badge={restart} lock={locks["net.btPort"]}
          value={s.net.btPort} onChange={(btPort) => net({ btPort: Math.min(65535, Math.round(btPort)) })} />
        <NumberField label={t("settings.maxConns")} help={t("settings.maxConnsHelp")} min={1}
          value={s.net.maxConns} onChange={(maxConns) => net({ maxConns })} />
        <NumberField label={t("settings.disconnectTimeout")} help={t("settings.disconnectTimeoutHelp")} unit={t("unit.sec")}
          zeroLabel={t("settings.off")} value={s.net.disconnectTimeoutSec}
          onChange={(disconnectTimeoutSec) => net({ disconnectTimeoutSec })} />
        <SwitchField label={t("settings.dht")} help={t("settings.dhtHelp")} badge={restart}
          value={s.net.dht} onChange={(dht) => net({ dht })} />
        <SwitchField label={t("settings.encrypt")} help={t("settings.encryptHelp")} badge={restart}
          value={s.net.encryptHeaders} onChange={(encryptHeaders) => net({ encryptHeaders })} />
        <SwitchField label={t("settings.utp")} help={t("settings.utpHelp")} badge={restart}
          value={s.net.utp} onChange={(utp) => net({ utp })} />
        <SwitchField label={t("settings.ipv6")} help={t("settings.ipv6Help")} badge={restart}
          value={s.net.ipv6} onChange={(ipv6) => net({ ipv6 })} />
      </SettingsCard>

      <SettingsCard title={t("card.trackers")}>
        <SwitchField label={t("settings.trackersAutoAdd")} help={t("settings.trackersAutoAddHelp")}
          value={s.trackers.autoAdd} onChange={(autoAdd) => set({ ...s, trackers: { ...s.trackers, autoAdd } })} />
        {s.trackers.autoAdd && (
          <ListField label={t("settings.trackerList")} help={t("settings.trackerListHelp")}
            placeholder="udp://tracker.example.org:1337/announce"
            value={s.trackers.list} onChange={(list) => set({ ...s, trackers: { ...s.trackers, list } })} />
        )}
      </SettingsCard>

      <SettingsCard title={t("card.restart")}>
        <RestartRow />
      </SettingsCard>
    </>
  );
}

export function SharingSection({ s, set }: SectionProps) {
  const { t } = useI18n();
  const seed = (patch: Partial<Settings["seed"]>) => set({ ...s, seed: { ...s.seed, ...patch } });
  return (
    <>
      <SettingsCard title={t("card.general")}>
        <SwitchField label={t("settings.seedEnabled")} help={t("settings.seedEnabledHelp")}
          value={s.seed.enabled} onChange={(enabled) => seed({ enabled })} />
        {s.seed.enabled && (
          <>
            <NumberField label={t("settings.shareRatio")} help={t("settings.shareRatioHelp")} unit={t("unit.ratio")}
              step={0.1} zeroLabel={t("settings.unlimited")} value={s.seed.maxRatio}
              onChange={(maxRatio) => seed({ maxRatio })} />
            <NumberField label={t("settings.shareDays")} help={t("settings.shareDaysHelp")} unit={t("unit.days")}
              zeroLabel={t("settings.unlimited")} value={Math.round(s.seed.maxMinutes / 1440)}
              onChange={(d) => seed({ maxMinutes: Math.round(d) * 1440 })} />
          </>
        )}
        <SwitchField label={t("settings.dropAfter")} help={t("settings.dropAfterHelp")}
          value={s.seed.dropAfterPlayback} onChange={(dropAfterPlayback) => seed({ dropAfterPlayback })} />
      </SettingsCard>

      <SettingsCard title={t("card.private")}>
        <SwitchField label={t("settings.privateAuto")} help={t("settings.privateAutoHelp")}
          value={s.seed.privateAuto} onChange={(privateAuto) => seed({ privateAuto })} />
        {s.seed.privateAuto && (
          <>
            <NumberField label={t("settings.privateRatio")} help={t("settings.privateRatioHelp")} unit={t("unit.ratio")}
              step={0.1} zeroLabel={t("settings.unlimited")} value={s.seed.privateMaxRatio}
              onChange={(privateMaxRatio) => seed({ privateMaxRatio })} />
            <NumberField label={t("settings.privateHours")} help={t("settings.privateHoursHelp")} unit={t("unit.hours")}
              zeroLabel={t("settings.unlimited")} value={Math.round(s.seed.privateMaxMinutes / 60)}
              onChange={(h) => seed({ privateMaxMinutes: Math.round(h) * 60 })} />
            <SwitchField label={t("settings.privateDownloadAll")} help={t("settings.privateDownloadAllHelp")}
              value={s.seed.privateDownloadAll} onChange={(privateDownloadAll) => seed({ privateDownloadAll })} />
          </>
        )}
      </SettingsCard>
    </>
  );
}

export function PlaybackSection({ s, set }: SectionProps) {
  const { t } = useI18n();
  return (
    <>
      <SettingsCard title={t("card.sources")}>
        <NumberField label={t("settings.noPeers")} help={t("settings.noPeersHelp")} unit={t("unit.sec")} min={1}
          value={s.noPeersTimeoutSec} onChange={(noPeersTimeoutSec) => set({ ...s, noPeersTimeoutSec })} />
        <NumberField label={t("settings.releaseDelay")} help={t("settings.releaseDelayHelp")} unit={t("unit.sec")}
          zeroLabel={t("settings.releaseAtOnce")}
          value={s.releaseDelaySec} onChange={(releaseDelaySec) => set({ ...s, releaseDelaySec })} />
        <NumberField label={t("settings.maxActive")} help={t("settings.maxActiveHelp")} min={1}
          value={s.limits.maxActiveTorrents} onChange={(maxActiveTorrents) => set({ ...s, limits: { ...s.limits, maxActiveTorrents } })} />
        <SwitchField label={t("settings.countSeeding")} help={t("settings.countSeedingHelp")}
          value={!!s.limits.countSeeding} onChange={(countSeeding) => set({ ...s, limits: { ...s.limits, countSeeding } })} />
      </SettingsCard>

      <SettingsCard title={t("card.releases")}>
        <SwitchField label={t("settings.rejectCompressed")} help={t("settings.rejectCompressedHelp")}
          value={s.compressed.reject} onChange={(reject) => set({ ...s, compressed: { reject } })} />
      </SettingsCard>
    </>
  );
}

// InterfaceSection only holds browser-side preferences: they apply at once and
// are not part of the server settings.
export function InterfaceSection() {
  const { t, lang, setLang, locales } = useI18n();
  return (
    <SettingsCard title={t("card.general")}>
      <SettingRow label={t("settings.language")} help={t("settings.languageHelp")}>
        <Select value={lang} onValueChange={setLang}>
          <SelectTrigger className="h-8 w-44" aria-label={t("settings.language")}><SelectValue /></SelectTrigger>
          <SelectContent>
            {locales.map((l) => (
              <SelectItem key={l.code} value={l.code}>{l.name}</SelectItem>
            ))}
          </SelectContent>
        </Select>
      </SettingRow>
    </SettingsCard>
  );
}

// DiskUsage shows how full the volume of the download folder is.
function DiskUsage() {
  const { t } = useI18n();
  const [d, setD] = useState<Awaited<ReturnType<typeof api.disk>> | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let live = true;
    api.disk().then((v) => live && setD(v)).catch(() => live && setFailed(true));
    return () => { live = false; };
  }, []);

  if (failed) return null;
  if (!d) return <div className="px-4 py-3.5"><div className="h-9 animate-pulse rounded-md bg-muted" /></div>;
  if (!d.available || !d.totalBytes) {
    return (
      <p className="px-4 py-3.5 text-xs text-muted-foreground">
        {t("settings.diskUnavailable")}: <code>{d.path}</code>
      </p>
    );
  }
  const used = d.usedBytes ?? 0;
  const pct = Math.round((used / d.totalBytes) * 100);
  return (
    <div className="flex flex-col gap-2 px-4 py-3.5">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-xs">
        <HardDrive className="size-3.5 self-center text-muted-foreground" />
        <span className="tabular font-medium">{fmtSize(used)} {t("settings.diskUsed")}</span>
        <span className="tabular text-muted-foreground">{fmtSize(d.freeBytes ?? 0)} {t("settings.diskFree")}</span>
        <span className="ml-auto tabular text-muted-foreground">{pct}% {t("settings.diskOf")} {fmtSize(d.totalBytes)}</span>
      </div>
      <Progress value={pct} aria-label={t("settings.diskUsed")} className={cn("h-1.5", pct > 90 && "[&>*]:bg-destructive")} />
    </div>
  );
}

// OrphanCleanup scans for on-disk files that have no torrent in the listing
// (pre-existing leftovers, client "rem", delete-without-files) and removes them
// on demand, after previewing how many and how much they weigh.
function OrphanCleanup() {
  const { t } = useI18n();
  const confirm = useConfirm();
  const [busy, setBusy] = useState(false);

  const run = async () => {
    setBusy(true);
    try {
      const { items, totalBytes } = await api.listOrphans();
      if (!items.length) {
        toast.info(t("cleanup.none"));
        return;
      }
      const ok = await confirm({
        title: t("cleanup.confirmTitle", { count: items.length }),
        description: t("cleanup.confirm", { size: fmtSize(totalBytes) }),
        confirmLabel: t("cleanup.delete"),
        destructive: true,
      });
      if (!ok) return;
      const { removed, freedBytes } = await api.cleanOrphans();
      toast.success(t("cleanup.done", { count: removed, size: fmtSize(freedBytes) }));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <SettingRow label={t("cleanup.orphans")} help={t("cleanup.orphansHelp")}>
      <Button variant="outline" size="sm" onClick={run} disabled={busy}>
        {busy ? <Loader2 className="animate-spin" data-icon="inline-start" /> : <Trash2 data-icon="inline-start" />}
        {t("cleanup.scan")}
      </Button>
    </SettingRow>
  );
}
