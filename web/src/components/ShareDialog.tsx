import { useCallback, useEffect, useRef, useState } from "react";
import { Check, Copy, Globe, Link2, Loader2, Lock, Pencil, SlidersHorizontal, X } from "lucide-react";
import { toast } from "sonner";
import {
  api, ApiError, isDiscovered, isDownloadable,
  type FileAccess, type FileNode, type Permission, type PresignedURL, type Principal, type ShareEntry,
} from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { LIFETIMES, linkDownloads, linkState, useCopyLink } from "@/lib/links";
import { LinkDialog, LinkFields, linkOptions, NO_OPTIONS, type LinkDraft } from "@/components/LinkDialog";
import { PrincipalIcon, PrincipalPicker, samePrincipal } from "@/components/PrincipalPicker";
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
 * everyone, and public links. Changes save as they're made.
 * Someone who can only view an item gets just the public link part.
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
  const link = can("files.download") && (file.is_dir || isDownloadable(file));
  // Whether a link works depends on who its maker is shared with.
  const [changes, setChanges] = useState(0);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        className="max-w-md outline-none"
        // The people part is still loading: don't start on a link control.
        onOpenAutoFocus={(e) => { e.preventDefault(); (e.currentTarget as HTMLElement).focus(); }}
      >
        <DialogHeader className="pr-6">
          <DialogTitle className="leading-snug [overflow-wrap:anywhere]">Share “{file.name}”</DialogTitle>
          {!manage && (
            <DialogDescription>
              {file.access === "full"
                ? "Your role doesn’t allow changing who it’s shared with."
                : "Only its owner can change who it’s shared with."}
            </DialogDescription>
          )}
        </DialogHeader>
        <div className="min-w-0 space-y-6">
          {manage && <People file={file} onChanged={() => { setChanges((n) => n + 1); onChanged(); }} />}
          {link && <PublicLinks file={file} changes={changes} />}
        </div>
        <DialogFooter>
          <Button onClick={onClose}>Done</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** What someone can do with an item: nothing, or a share's permission. */
type Level = "none" | Permission;
const LEVELS: Level[] = ["none", "view", "edit"];
const higher = (a: Level, b: Level) => (LEVELS.indexOf(a) >= LEVELS.indexOf(b) ? a : b);
const levelOf = (entries: ShareEntry[], who: Principal): Level =>
  entries.filter((e) => samePrincipal(e, who)).reduce<Level>((l, e) => higher(l, e.permission), "none");

function People({ file, onChanged }: { file: FileNode; onChanged: () => void }) {
  const { user } = useAuth();
  const [access, setAccess] = useState<FileAccess | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [status, setStatus] = useState<"saving" | "saved" | null>(null);
  // Changes show at once and are saved in order; none is dropped because an
  // earlier one is still on its way.
  const queue = useRef<Promise<void>>(Promise.resolve());
  const pending = useRef(0);
  const failed = useRef(false);

  const load = useCallback(async () => {
    try {
      const a = await api.fileAccess(file.id);
      if (pending.current === 0) setAccess(a); // else it's already outdated
      setError(null);
    } catch (e) {
      setError(message(e, "Could not load who this is shared with"));
    }
  }, [file.id]);
  useEffect(() => { load(); }, [load]);

  /** Shares with someone, or stops when permission is null. */
  function change(who: Principal, permission: Permission | null) {
    setAccess((a) => a && {
      ...a,
      entries: permission === null ? a.entries.filter((e) => !samePrincipal(e, who))
        : a.entries.some((e) => samePrincipal(e, who))
          ? a.entries.map((e) => (samePrincipal(e, who) ? { ...e, permission } : e))
          : [...a.entries, { ...who, permission, created_at: new Date().toISOString() }],
    });
    setStatus("saving");
    pending.current += 1;
    queue.current = queue.current.then(async () => {
      try {
        await (permission ? api.share(file.id, who, permission) : api.unshare(file.id, who));
      } catch (e) {
        failed.current = true;
        toast.error(message(e, "Could not save the change"));
      }
      pending.current -= 1;
      if (pending.current > 0) return;
      const ok = !failed.current; // of every change in this run
      failed.current = false;
      onChanged();
      await load(); // what's really stored, also after a failure
      if (pending.current === 0) setStatus(ok ? "saved" : null);
    });
  }

  if (error) {
    return (
      <div className="flex items-center justify-between gap-3">
        <p className="text-sm text-destructive">{error}</p>
        <Button variant="outline" size="sm" onClick={() => { setError(null); load(); }}>Try again</Button>
      </div>
    );
  }
  if (!access) {
    return (
      <div className="space-y-3">
        <Skeleton className="h-9" />
        <Skeleton className="h-24" />
      </div>
    );
  }

  // "Edit" is given on folders, and covers what's inside; files and indexed
  // content are themselves only shared to view.
  const canGiveEdit = file.is_dir && !isDiscovered(file);
  const allowed: Level[] = canGiveEdit ? LEVELS : ["none", "view"];
  const cap = (l: Level): Level => (canGiveEdit || l === "none" ? l : "view");
  const people: Principal[] = [];
  for (const e of [...access.entries, ...access.inherited]) {
    if (e.principal_kind !== "everyone" && !people.some((p) => samePrincipal(p, e))) people.push(e);
  }
  const owner = !access.owner ? null : access.owner === user?.email ? `${access.owner} (you)` : access.owner;

  // What someone gets through a folder above can't be taken away here, so
  // that's the least a row shows and offers. Whatever everyone can do,
  // each person can too. The item's own share is always shown and removable,
  // also when a folder gives as much: it stays when the folder's share goes.
  const fromFolder = (who: Principal) => {
    const l = levelOf(access.inherited, who);
    return isDiscovered(file) ? cap(l) : l;
  };
  const everyone = higher(fromFolder(EVERYONE), cap(levelOf(access.entries, EVERYONE)));
  const row = (who: Principal, atLeast: Level) => {
    const inherited = fromFolder(who);
    const least = higher(inherited, atLeast);
    const source = inherited !== "none"
      && access.inherited.find((e) => samePrincipal(e, who) && (e.permission === inherited || isDiscovered(file)))?.folder_name;
    const own = access.entries.some((e) => samePrincipal(e, who));
    return {
      inherited, own,
      value: higher(least, cap(levelOf(access.entries, who))),
      options: [least, ...allowed.filter((l) => LEVELS.indexOf(l) > LEVELS.indexOf(least))],
      hint: !source ? undefined : own ? `Shared here, and through the folder “${source}”` : `Through the folder “${source}”`,
    };
  };
  const all = row(EVERYONE, "none");

  return (
    <div className="space-y-3">
      <PrincipalPicker
        label="Share with people or roles"
        exclude={(p) => people.some((x) => samePrincipal(x, p)) || (p.principal_kind === "user" && p.name === access.owner)}
        onPick={(p) => change(p, "view")}
      />

      <div className="flex h-5 items-center justify-between text-sm">
        <h3 className="font-medium">Who can open it</h3>
        <span role="status" className="flex items-center gap-1 text-xs text-muted-foreground">
          {status === "saving" && <><Loader2 className="h-3 w-3 animate-spin" /> Saving…</>}
          {status === "saved" && <><Check className="h-3 w-3" /> Saved</>}
        </span>
      </div>

      <ul className="space-y-1">
        <Row icon={<PrincipalIcon kind="user" />} name={owner ?? "Admins"}>
          <span className="pr-3 text-sm text-muted-foreground">{owner ? "Owner" : "Always"}</span>
        </Row>
        {people.map((p) => {
          const r = row(p, everyone);
          return (
            <Row
              key={`${p.principal_kind}-${p.principal_id}`}
              icon={<PrincipalIcon kind={p.principal_kind} />}
              name={p.name}
              hint={r.hint ?? (p.principal_kind === "role" ? "Everyone with this role" : undefined)}
            >
              <LevelSelect
                label={`What ${p.name} can do`}
                value={r.value}
                // Stopping is what the button is for.
                options={r.options.filter((o) => o !== "none")}
                onChange={(v) => change(p, v === r.inherited || v === "none" ? null : v)}
              />
              {r.own && <StopButton who={p.name} here={r.inherited !== "none"} onClick={() => change(p, null)} />}
            </Row>
          );
        })}
        <Row
          icon={
            <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-secondary text-muted-foreground">
              {all.value === "none" ? <Lock className="h-3.5 w-3.5" /> : <Globe className="h-3.5 w-3.5 text-brand" />}
            </span>
          }
          name={people.length > 0 || owner ? "Everyone else" : "Everyone"}
          hint={all.hint ?? "All users of this UniDisk"}
        >
          <LevelSelect
            label="What everyone can do"
            value={all.value}
            options={all.options}
            onChange={(v) => change(EVERYONE, v === all.inherited || v === "none" ? null : v)}
          />
          {all.own && all.inherited !== "none" && (
            <StopButton who="everyone" here onClick={() => change(EVERYONE, null)} />
          )}
        </Row>
      </ul>

      <div className="space-y-1 text-xs text-muted-foreground">
        {owner && <p>Admins can always open it.</p>}
        {people.some((p) => p.principal_kind === "user") && people.some((p) => p.principal_kind === "role") && (
          <p>Someone listed here can also have access through their role.</p>
        )}
        {canGiveEdit && (
          <p>
            Sharing a folder shares everything inside it. “Can edit” lets people add, rename,
            move and delete what’s inside, if their role allows it.
          </p>
        )}
      </div>
    </div>
  );
}

/** Removes the item's own share; `here` when a folder above still gives access. */
function StopButton({ who, here, onClick }: { who: string; here: boolean; onClick: () => void }) {
  return (
    <Button
      variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8"
      aria-label={here ? `Remove the share made here for ${who}` : `Stop sharing with ${who}`}
      title={here ? "Remove the share made here" : "Stop sharing"}
      onClick={onClick}
    >
      <X className="h-4 w-4" />
    </Button>
  );
}

function Row({ icon, name, hint, children }: {
  icon: React.ReactNode; name: string; hint?: string; children: React.ReactNode;
}) {
  return (
    <li className="flex min-h-10 items-center gap-2.5">
      {icon}
      <span className="min-w-0 flex-1">
        <span className="block text-sm [overflow-wrap:anywhere]">{name}</span>
        {hint && <span className="block text-xs text-muted-foreground [overflow-wrap:anywhere]">{hint}</span>}
      </span>
      <span className="flex shrink-0 items-center gap-1">{children}</span>
    </li>
  );
}

const LEVEL_LABEL: Record<Level, string> = { none: "Can’t open", view: "Can view", edit: "Can edit" };

/** A choice of levels, or just the level when there's nothing to choose. */
function LevelSelect({ label, value, options, onChange }: {
  label: string; value: Level; options: Level[]; onChange: (v: Level) => void;
}) {
  if (options.length < 2) return <span className="pr-3 text-sm text-muted-foreground">{LEVEL_LABEL[value]}</span>;
  return (
    <Select value={value} onValueChange={(v) => onChange(v as Level)}>
      <SelectTrigger aria-label={label} className="h-10 w-[7.5rem] sm:h-8"><SelectValue /></SelectTrigger>
      <SelectContent>
        {options.map((o) => <SelectItem key={o} value={o}>{LEVEL_LABEL[o]}</SelectItem>)}
      </SelectContent>
    </Select>
  );
}

/** PublicLinks makes and removes links that work without an account. */
function PublicLinks({ file, changes }: { file: FileNode; changes: number }) {
  const { user } = useAuth();
  const [links, setLinks] = useState<PresignedURL[]>([]);
  const [loaded, setLoaded] = useState<"loading" | "yes" | "failed">("loading");
  const [hours, setHours] = useState("168");
  const [draft, setDraft] = useState<LinkDraft | null>(null); // null: no options
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const [editing, setEditing] = useState<PresignedURL | null>(null);
  const { copied, copy } = useCopyLink();

  const removed = useRef(new Set<number>());

  const load = useCallback(() => {
    let stale = false;
    api.presigned(file.id)
      .then((all) => {
        if (stale) return;
        const current = all.filter((l) => !removed.current.has(l.id) && l.status !== "expired");
        // One made while the list was loading may not be in it.
        setLinks((made) => [...made.filter((m) => !current.some((l) => l.id === m.id)), ...current]);
        setLoaded("yes");
      })
      .catch(() => { if (!stale) setLoaded("failed"); });
    return () => { stale = true; };
  }, [file.id]);
  useEffect(() => load(), [load, changes]);

  async function create() {
    const options = draft ? linkOptions(draft) : {};
    if (typeof options === "string") return setProblem(options);
    setBusy(true);
    try {
      const l = await api.createPresigned(file.id, { ...options, expires_in_hours: Number(hours) });
      setLinks((all) => [l, ...all]);
      setDraft(null);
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
      removed.current.add(l.id);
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
        <p className="text-xs text-muted-foreground">
          {file.is_dir
            ? "Anyone with the link can look at what’s in this folder and download it, also what’s added later. No account needed."
            : "Anyone with the link can download it, no account needed."}
        </p>
      </div>
      {loaded === "loading" && links.length === 0 && <Skeleton className="h-11" />}
      {loaded === "failed" && (
        <div className="flex items-center justify-between gap-3">
          <p className="text-sm text-destructive">Couldn’t load the links that already exist.</p>
          <Button variant="outline" size="sm" onClick={() => { setLoaded("loading"); load(); }}>Try again</Button>
        </div>
      )}
      {links.map((l) => (
        <div key={l.id} className="flex flex-wrap items-center justify-end gap-1 rounded-md border py-1 pl-3 pr-1 sm:flex-nowrap">
          <span className="min-w-0 basis-full pt-1 sm:flex-1 sm:basis-0 sm:pt-0">
            {l.label && <span className="block truncate text-sm" title={l.label}>{l.label}</span>}
            <span className="block select-all truncate font-mono text-xs" title={l.url}>{l.url}</span>
            <span className="block text-xs text-muted-foreground">
              {[linkState(l), l.has_password && "password", linkDownloads(l),
                l.created_by && l.created_by !== user?.email && `made by ${l.created_by}`].filter(Boolean).join(" · ")}
            </span>
          </span>
          {l.status === "working" && (
            <Button variant="ghost" size="sm" className="h-10 sm:h-8" onClick={() => copy(l)}>
              {copied === l.id ? <Check /> : <Copy />}
              {copied === l.id ? "Copied" : "Copy"}
            </Button>
          )}
          <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8"
            aria-label="Change this link" title="Change this link" onClick={() => setEditing(l)}>
            <Pencil className="h-4 w-4" />
          </Button>
          <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8" disabled={busy}
            aria-label="Remove this link" title="Remove this link" onClick={() => remove(l)}>
            <X className="h-4 w-4" />
          </Button>
        </div>
      ))}
      {draft && (
        <div className="rounded-md border p-3">
          <LinkFields draft={draft} onChange={(d) => { setDraft(d); setProblem(""); }} />
          {problem && <p role="alert" className="mt-3 text-sm text-destructive">{problem}</p>}
        </div>
      )}
      <div className="flex gap-2">
        <Select value={hours} onValueChange={setHours}>
          <SelectTrigger aria-label="How long the link works" className="min-w-0 flex-1"><SelectValue /></SelectTrigger>
          <SelectContent>
            {LIFETIMES.map((l) => <SelectItem key={l.hours} value={String(l.hours)}>{l.label}</SelectItem>)}
          </SelectContent>
        </Select>
        <Button variant={draft ? "default" : "outline"} onClick={create} disabled={busy}>
          {links.length > 0 ? "Create another" : "Create link"}
        </Button>
      </div>
      <Button
        variant="ghost" size="sm" className="-ml-2 h-10 text-muted-foreground sm:h-8" aria-expanded={!!draft}
        onClick={() => { setDraft(draft ? null : NO_OPTIONS); setProblem(""); }}
      >
        <SlidersHorizontal className="h-4 w-4" />
        {draft ? "Without password, limit and note" : "Password, limit and note"}
      </Button>
      {editing && (
        <LinkDialog
          link={editing}
          onClose={() => setEditing(null)}
          onSaved={(l) => setLinks((all) => all.map((x) => (x.id === l.id ? { ...l, created_by: x.created_by } : x)))}
        />
      )}
    </section>
  );
}
