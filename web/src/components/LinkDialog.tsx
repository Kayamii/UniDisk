import { useEffect, useId, useState, type ReactNode } from "react";
import { Loader2 } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type LinkEvent, type LinkOptions, type PresignedURL } from "@/lib/api";
import { LIFETIMES, linkState } from "@/lib/links";
import { formatAgo } from "@/lib/providers";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";

/** The choices for a link besides how long it works, as typed. */
export interface LinkDraft {
  label: string;
  protect: boolean;
  password: string;
  limit: boolean;
  downloads: string;
}

export const NO_OPTIONS: LinkDraft = { label: "", protect: false, password: "", limit: false, downloads: "" };

/** What to send for a draft, or what's missing in it. */
export function linkOptions(d: LinkDraft, existing?: PresignedURL): LinkOptions | string {
  const options: LinkOptions = { label: d.label.trim() };
  if (!d.protect) options.password = "";
  else if (d.password) {
    const bytes = new TextEncoder().encode(d.password).length;
    if (bytes < 4) return "The password needs at least 4 characters.";
    if (bytes > 72) return "The password is too long.";
    options.password = d.password;
  } else if (!existing?.has_password) return "Enter a password, or untick it.";
  if (!d.limit) options.max_downloads = 0;
  else {
    const n = Number(d.downloads);
    if (!Number.isInteger(n) || n < 1 || n > 1_000_000) return "Enter how many downloads, from 1 to 1,000,000.";
    options.max_downloads = n;
  }
  return options;
}

/** LinkFields are the options that a public link can have. */
export function LinkFields({ draft, onChange, existing }: {
  draft: LinkDraft; onChange: (d: LinkDraft) => void; existing?: PresignedURL;
}) {
  const id = useId();
  const set = (part: Partial<LinkDraft>) => onChange({ ...draft, ...part });
  return (
    <div className="space-y-4">
      <Option id={`${id}p`} label="Ask for a password" checked={draft.protect} onChange={(protect) => set({ protect })}>
        <Input
          aria-label="Password" type="text" autoComplete="off" autoCapitalize="none" spellCheck={false} maxLength={72}
          placeholder={existing?.has_password ? "Leave empty to keep the current one" : "At least 4 characters"}
          value={draft.password} onChange={(e) => set({ password: e.target.value })}
        />
        <p className="text-xs text-muted-foreground">
          {existing?.has_password ? "Whoever has the link needs the new one after a change." : "Send it separately. It can’t be shown again later."}
        </p>
      </Option>
      <Option id={`${id}l`} label="Limit the downloads" checked={draft.limit} onChange={(limit) => set({ limit })}>
        <Input
          aria-label="Number of downloads" type="number" inputMode="numeric" min={1} max={1_000_000} placeholder="10" className="w-32"
          aria-describedby={existing ? `${id}u` : undefined}
          value={draft.downloads} onChange={(e) => set({ downloads: e.target.value })}
        />
        {existing && (
          <p id={`${id}u`} className="text-xs text-muted-foreground">
            {existing.downloads === 0 ? "In total. There were none so far."
              : draft.downloads && Number(draft.downloads) <= existing.downloads
                ? `There were ${existing.downloads} already, so the link stops working.`
                : `In total, with the ${existing.downloads} there were already.`}
          </p>
        )}
      </Option>
      <div className="space-y-2">
        <Label htmlFor={`${id}n`}>Note <span className="font-normal text-muted-foreground">(only for you)</span></Label>
        <Input id={`${id}n`} maxLength={100} placeholder="Who it’s for" value={draft.label} onChange={(e) => set({ label: e.target.value })} />
      </div>
    </div>
  );
}

/** A choice that shows its details once it's ticked. */
export function Option({ id, label, checked, onChange, children }: {
  id: string; label: string; checked: boolean; onChange: (on: boolean) => void; children?: ReactNode;
}) {
  return (
    <div className="space-y-2">
      <label htmlFor={id} className="flex min-h-6 cursor-pointer items-center gap-2 text-sm font-medium">
        <input id={id} type="checkbox" className="h-4 w-4 rounded border-input accent-primary" checked={checked}
          onChange={(e) => onChange(e.target.checked)} />
        {label}
      </label>
      {checked && children && <div className="space-y-1.5 pl-6">{children}</div>}
    </div>
  );
}

/** LinkDialog changes a public link, and shows how it was used. */
export function LinkDialog({ link, onClose, onSaved }: {
  link: PresignedURL; onClose: () => void; onSaved: (l: PresignedURL) => void;
}) {
  const [draft, setDraft] = useState<LinkDraft>({
    label: link.label, protect: link.has_password, password: "",
    limit: link.max_downloads != null, downloads: link.max_downloads?.toString() ?? "",
  });
  const [hours, setHours] = useState("keep");
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);

  async function save() {
    const options = linkOptions(draft, link);
    if (typeof options === "string") return setProblem(options);
    if (hours !== "keep") options.expires_in_hours = Number(hours);
    setBusy(true);
    try {
      onSaved(await api.changePresigned(link.id, options));
      toast.success("Link changed");
      onClose();
    } catch (e) {
      setProblem(e instanceof ApiError ? e.message : "Could not change the link");
      setBusy(false);
    }
  }

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-md">
        <DialogHeader className="pr-6">
          <DialogTitle className="leading-snug [overflow-wrap:anywhere]">Link to “{link.file_name}”</DialogTitle>
          <DialogDescription>The address stays the same.</DialogDescription>
        </DialogHeader>
        <form id="link-form" className="min-w-0 space-y-4" onSubmit={(e) => { e.preventDefault(); void save(); }}>
          <div className="space-y-2">
            <Label id="link-time">How long it works</Label>
            <Select value={hours} onValueChange={setHours}>
              <SelectTrigger aria-labelledby="link-time"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="keep">{linkTime(link)}</SelectItem>
                {LIFETIMES.filter((l) => l.hours > 0 || link.expires_at).map((l) => (
                  <SelectItem key={l.hours} value={String(l.hours)}>{l.hours > 0 ? `${l.label} from now` : l.label}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <LinkFields draft={draft} existing={link} onChange={(d) => { setDraft(d); setProblem(""); }} />
          {problem && <p role="alert" className="text-sm text-destructive">{problem}</p>}
        </form>
        <Activity link={link} />
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button type="submit" form="link-form" disabled={busy}>{busy ? "Saving…" : "Save"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Its time, whatever else may be the matter with it. */
const linkTime = (l: PresignedURL) => linkState({ ...l, status: l.status === "expired" ? "expired" : "working" });

const CLIENT: Record<LinkEvent["client"], string> = { computer: "on a computer", phone: "on a phone", program: "with a program" };

function Activity({ link }: { link: PresignedURL }) {
  const [events, setEvents] = useState<LinkEvent[] | "failed" | null>(null);
  useEffect(() => {
    let stale = false;
    api.presignedActivity(link.id).then((e) => { if (!stale) setEvents(e); }, () => { if (!stale) setEvents("failed"); });
    return () => { stale = true; };
  }, [link.id]);
  return (
    <section aria-label="How it was used" className="min-w-0 space-y-2 border-t pt-4">
      <h3 className="text-sm font-medium">How it was used</h3>
      {events === null && <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" aria-label="Loading" />}
      {events === "failed" && <p className="text-sm text-destructive">Couldn’t load it.</p>}
      {events?.length === 0 && <p className="text-sm text-muted-foreground">Nobody has opened it in the last 90 days.</p>}
      {Array.isArray(events) && events.length > 0 && (
        <ul className="max-h-40 space-y-2 overflow-y-auto text-sm" tabIndex={0} aria-label="Uses, the latest first">
          {events.map((e, i) => (
            <li key={i} className="[overflow-wrap:anywhere]">
              Visitor {e.visitor} {e.kind === "opened" ? "opened the link" : <>downloaded {e.name}</>}
              <span className="block text-xs text-muted-foreground" title={new Date(e.at).toLocaleString()}>
                {formatAgo(e.at)}, {CLIENT[e.client]}
              </span>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
