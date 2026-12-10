// Shared building blocks of the settings screens: a titled group and one row
// per field type (label + help on the left, control on the right).
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Label } from "@/components/ui/label";
import { Separator } from "@/components/ui/separator";
import { Textarea } from "@/components/ui/textarea";

export function Group({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section className="rounded-lg border bg-card p-4">
      <h3 className="mb-1 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">{title}</h3>
      <Separator className="mb-3" />
      <div className="flex flex-col gap-3">{children}</div>
    </section>
  );
}

function FieldText({ label, help, htmlFor }: { label: string; help: string; htmlFor?: string }) {
  return (
    <div>
      <Label htmlFor={htmlFor} className="text-sm">{label}</Label>
      <p className="text-xs text-muted-foreground">{help}</p>
    </div>
  );
}

export function NumField({ label, help, value, onChange }: { label: string; help: string; value: number; onChange: (v: number) => void }) {
  return (
    <div className="flex items-center justify-between gap-4">
      <FieldText label={label} help={help} />
      <Input type="number" value={value} onChange={(e) => onChange(Number(e.target.value))} className="h-8 w-28 text-right tabular" />
    </div>
  );
}

export function TextField({ label, help, value, onChange }: { label: string; help: string; value: string; onChange: (v: string) => void }) {
  return (
    <div className="flex items-center justify-between gap-4">
      <FieldText label={label} help={help} />
      <Input value={value} onChange={(e) => onChange(e.target.value)} className="h-8 w-56 font-mono text-xs" />
    </div>
  );
}

export function SwitchField({ label, help, value, onChange, disabled }: {
  label: string; help: string; value: boolean; onChange: (v: boolean) => void; disabled?: boolean;
}) {
  return (
    <div className="flex items-center justify-between gap-4">
      <FieldText label={label} help={help} />
      <Switch checked={value} onCheckedChange={onChange} disabled={disabled} />
    </div>
  );
}

// ListField edits a list of short values, one per line (networks, addresses).
export function ListField({ id, label, help, value, placeholder, onChange }: {
  id: string; label: string; help: string; value: string[]; placeholder?: string; onChange: (v: string[]) => void;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <FieldText label={label} help={help} htmlFor={id} />
      <Textarea
        id={id}
        rows={3}
        spellCheck={false}
        value={value.join("\n")}
        placeholder={placeholder}
        onChange={(e) => onChange(e.target.value.split("\n"))}
        className="font-mono text-xs"
      />
    </div>
  );
}
