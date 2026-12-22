import { useCallback, useEffect, useState } from "react";
import { Check, Copy, Globe, Link2, Loader2, Lock, X } from "lucide-react";
import { toast } from "sonner";
import {
  api, ApiError, isDiscovered, isDownloadable,
  type FileAccess, type FileNode, type Permission, type PresignedURL, type Principal,
} from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { PrincipalIcon, PrincipalPicker } from "@/components/PrincipalPicker";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";

const EVERYONE: Principal = { principal_kind: "everyone", principal_id: 0, name: "Everyone" };
const message = (e: unknown, fallback: string) => (e instanceof ApiError ? e.message : fallback);

/**
 * ShareDialog is the one place for who can open an item: people and roles,
 * everyone, and (for files) public links. Changes save as they're made.
 * Someone who can only view a file gets just the public link part.
 */
export function ShareDialog({
  file, onClose, onChanged,
}: {
  file: FileNode;
  onClose: () => void;
  /** Sharing changed, so lists showing it are out of date. */
  onChanged: () => void;
}) {
  const { can } = useAuth();
  const manage = file.access === "full" && can("files.upload");
  const link = can("files.download") && isDownloadable(file);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        className="max-w-md outline-none"
        // The people part is still loading: don't start on a link control.
        onOpenAutoFocus={(e) => { e.preventDefault(); (e.currentTarget as HTMLElement).focus(); }}
      >
        <DialogHeader className="pr-6">
          <DialogTitle className="leading-snug [overflow-wrap:anywhere]">Share “{file.name}”</DialogTitle>
          {!manage && <DialogDescription>Only its owner can change who it’s shared with.</DialogDescription>}
        </DialogHeader>
        <div className="min-w-0 space-y-6">
          {manage && <People file={file} onChanged={onChanged} />}
          {link && <PublicLinks file={file} />}
        </div>
        <DialogFooter>
          <Button onClick={onClose}>Done</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function People({ file, onChanged }: { file: FileNode; onChanged: () => void }) {
  const { user } = useAuth();
  const [access, setAccess] = useState<FileAccess | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);

  const load = useCallback(
    () => api.fileAccess(file.id).then(setAccess).catch((e) => setError(message(e, "Could not load who this is shared with"))),
    [file.id]
  );
  useEffect(() => { load(); }, [load]);

  /** Shares with someone, or stops when permission is null, and saves. */
  async function change(who: Principal, permission: Permission | null) {
    setBusy(true);
    setSaved(false);
    try {
      await (permission ? api.share(file.id, who, permission) : api.unshare(file.id, who));
      setSaved(true);
      onChanged();
    } catch (e) {
      toast.error(message(e, "Could not save the change"));
    }
    await load(); // shows what's really stored, also after a failure
    setBusy(false);
  }

  if (error) return <p className="text-sm text-destructive">{error}</p>;
  if (!access) {
    return (
      <div className="space-y-3">
        <Skeleton className="h-9" />
        <Skeleton className="h-24" />
      </div>
    );
  }

  // "Edit" is about what's inside a folder; files and indexed content only
  // have "view".
  const canGiveEdit = file.is_dir && !isDiscovered(file);
  const everyone = access.entries.find((e) => e.principal_kind === "everyone");
  const people = access.entries.filter((e) => e.principal_kind !== "everyone");
  const owner = !access.owner ? null : access.owner === user?.email ? `${access.owner} (you)` : access.owner;
  const above = [...new Set(access.inherited.map((e) => e.folder_id))].map((id) => {
    const entries = access.inherited.filter((e) => e.folder_id === id);
    return { id, folder: entries[0].folder_name, names: entries.map((e) => e.name) };
  });

  return (
    <div className="space-y-3">
      <PrincipalPicker
        label="Share with people or roles"
        exclude={people}
        onPick={(p) => { if (!busy) change(p, "view"); }}
      />

      <div className="flex h-5 items-center justify-between text-sm">
        <h3 className="font-medium">Who can open it</h3>
        <span role="status" className="flex items-center gap-1 text-xs text-muted-foreground">
          {busy ? <><Loader2 className="h-3 w-3 animate-spin" /> Saving…</>
            : saved && <><Check className="h-3 w-3" /> Saved</>}
        </span>
      </div>

      <ul className="space-y-1">
        <Row icon={<PrincipalIcon kind="user" />} name={owner ?? "Admins"}>
          <span className="pr-3 text-sm text-muted-foreground">{owner ? "Owner" : "Always"}</span>
        </Row>
        {people.map((p) => (
          <Row
            key={`${p.principal_kind}-${p.principal_id}`}
            icon={<PrincipalIcon kind={p.principal_kind} />}
            name={p.name}
            hint={p.principal_kind === "role" ? "Everyone with this role" : undefined}
          >
            {canGiveEdit ? (
              <PermissionSelect
                label={`What ${p.name} can do`}
                value={p.permission}
                disabled={busy}
                options={["view", "edit"]}
                onChange={(v) => change(p, v as Permission)}
              />
            ) : (
              <span className="text-sm text-muted-foreground">Can view</span>
            )}
            <Button
              variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8"
              aria-label={`Stop sharing with ${p.name}`} title="Stop sharing"
              disabled={busy} onClick={() => change(p, null)}
            >
              <X className="h-4 w-4" />
            </Button>
          </Row>
        ))}
        <Row
          icon={
            <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-secondary text-muted-foreground">
              {everyone ? <Globe className="h-3.5 w-3.5 text-brand" /> : <Lock className="h-3.5 w-3.5" />}
            </span>
          }
          name="Everyone else"
          hint="All users of this UniDisk"
        >
          <PermissionSelect
            label="What everyone can do"
            value={everyone?.permission ?? "none"}
            disabled={busy}
            options={canGiveEdit ? ["none", "view", "edit"] : ["none", "view"]}
            onChange={(v) => change(EVERYONE, v === "none" ? null : (v as Permission))}
          />
        </Row>
      </ul>

      {above.map((a) => (
        <p key={a.id} className="rounded-md bg-muted px-3 py-2 text-xs text-muted-foreground [overflow-wrap:anywhere]">
          Also open to <span className="text-foreground">{listNames(a.names)}</span>, because it’s inside
          the shared folder “{a.folder}”.
        </p>
      ))}
      {canGiveEdit && (
        <p className="text-xs text-muted-foreground">
          Sharing a folder shares everything inside it. “Can edit” lets people add, rename and
          delete what’s inside.
        </p>
      )}
    </div>
  );
}

function listNames(names: string[]): string {
  const lower = names.map((n) => (n === "Everyone" ? "everyone" : n));
  return lower.length > 3 ? `${lower.slice(0, 3).join(", ")} and ${lower.length - 3} more` : lower.join(", ");
}

function Row({ icon, name, hint, children }: {
  icon: React.ReactNode; name: string; hint?: string; children: React.ReactNode;
}) {
  return (
    <li className="flex min-h-10 items-center gap-2.5">
      {icon}
      <span className="min-w-0 flex-1">
        <span className="block truncate text-sm" title={name}>{name}</span>
        {hint && <span className="block text-xs text-muted-foreground">{hint}</span>}
      </span>
      <span className="flex shrink-0 items-center gap-1">{children}</span>
    </li>
  );
}

const PERMISSION_LABEL: Record<string, string> = { none: "Can’t open", view: "Can view", edit: "Can edit" };

function PermissionSelect({ label, value, options, disabled, onChange }: {
  label: string; value: string; options: string[]; disabled: boolean; onChange: (v: string) => void;
}) {
  return (
    <Select value={value} onValueChange={onChange} disabled={disabled}>
      <SelectTrigger aria-label={label} className="h-10 w-[7.5rem] sm:h-8"><SelectValue /></SelectTrigger>
      <SelectContent>
        {options.map((o) => <SelectItem key={o} value={o}>{PERMISSION_LABEL[o]}</SelectItem>)}
      </SelectContent>
    </Select>
  );
}

const LIFETIMES = [
  { hours: "24", label: "For 1 day" },
  { hours: "168", label: "For 7 days" },
  { hours: "720", label: "For 30 days" },
  { hours: "0", label: "Until I remove it" },
];

/** PublicLinks makes and removes links that work without an account. */
function PublicLinks({ file }: { file: FileNode }) {
  const [links, setLinks] = useState<PresignedURL[]>([]);
  const [hours, setHours] = useState("168");
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState<number | null>(null);

  useEffect(() => {
    api.presigned()
      .then((all) => setLinks(all.filter((l) =>
        l.file_id === file.id && (!l.expires_at || Date.parse(l.expires_at) > Date.now()))))
      .catch(() => {}); // links can still be made without the list
  }, [file.id]);

  async function copy(l: PresignedURL) {
    try {
      await navigator.clipboard.writeText(l.url);
      setCopied(l.id);
      setTimeout(() => setCopied((c) => (c === l.id ? null : c)), 2000);
    } catch {
      // Browsers block the clipboard on plain http: the link is selectable.
      toast.error("Couldn’t copy automatically. Select the link and copy it.");
    }
  }

  async function create() {
    setBusy(true);
    try {
      const l = await api.createPresigned(file.id, Number(hours));
      setLinks((all) => [l, ...all]);
      await copy(l);
    } catch (e) {
      toast.error(message(e, "Could not create the link"));
    } finally {
      setBusy(false);
    }
  }

  async function remove(l: PresignedURL) {
    setBusy(true);
    try {
      await api.deletePresigned(l.id);
      setLinks((all) => all.filter((x) => x.id !== l.id));
    } catch (e) {
      toast.error(message(e, "Could not remove the link"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="space-y-3 border-t pt-5">
      <div>
        <h3 className="flex items-center gap-1.5 text-sm font-medium"><Link2 className="h-4 w-4" /> Public link</h3>
        <p className="text-xs text-muted-foreground">Anyone with the link can download it, no account needed.</p>
      </div>
      {links.map((l) => (
        <div key={l.id} className="flex items-center gap-1 rounded-md border py-1 pl-3 pr-1">
          <span className="min-w-0 flex-1">
            <span className="block select-all truncate font-mono text-xs" title={l.url}>{l.url}</span>
            <span className="block text-xs text-muted-foreground">
              {l.expires_at ? `Works until ${new Date(l.expires_at).toLocaleDateString(undefined, { dateStyle: "medium" })}` : "Never expires"}
              {l.downloads > 0 && ` · ${l.downloads} ${l.downloads === 1 ? "download" : "downloads"}`}
            </span>
          </span>
          <Button variant="ghost" size="sm" className="h-10 sm:h-8" onClick={() => copy(l)}>
            {copied === l.id ? <Check /> : <Copy />}
            {copied === l.id ? "Copied" : "Copy"}
          </Button>
          <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8" disabled={busy}
            aria-label="Remove this link" title="Remove this link" onClick={() => remove(l)}>
            <X className="h-4 w-4" />
          </Button>
        </div>
      ))}
      <div className="flex gap-2">
        <Select value={hours} onValueChange={setHours}>
          <SelectTrigger aria-label="How long the link works" className="flex-1"><SelectValue /></SelectTrigger>
          <SelectContent>
            {LIFETIMES.map((l) => <SelectItem key={l.hours} value={l.hours}>{l.label}</SelectItem>)}
          </SelectContent>
        </Select>
        <Button variant="outline" onClick={create} disabled={busy}>
          {links.length > 0 ? "Create another" : "Create link"}
        </Button>
      </div>
    </section>
  );
}
