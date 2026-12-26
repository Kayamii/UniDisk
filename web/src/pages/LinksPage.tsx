import { useEffect, useRef, useState } from "react";
import { Check, Copy, Link2, Link2Off, LockKeyhole, Pencil } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type PresignedURL } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { fileIcon } from "@/lib/fileIcon";
import { linkDownloads, linkState, moment, useCopyLink } from "@/lib/links";
import { formatAgo } from "@/lib/providers";
import { cn } from "@/lib/utils";
import { useConfirm } from "@/components/ConfirmDialog";
import { LinkDialog } from "@/components/LinkDialog";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/segmented";
import { Skeleton } from "@/components/ui/skeleton";

type Whose = "mine" | "all";
type Show = "working" | "ended";

/** LinksPage lists the public links: the user's own, or everyone's. */
export function LinksPage() {
  const { can, user } = useAuth();
  const confirm = useConfirm();
  const makes = can("files.download");
  const manages = can("shares.manage");
  const [whose, setWhose] = useState<Whose>(makes ? "mine" : "all");
  const [show, setShow] = useState<Show>("working");
  const [list, setList] = useState<{ whose: Whose; links: PresignedURL[] } | null>(null);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<PresignedURL | null>(null);
  const [busy, setBusy] = useState<number | null>(null);
  const { copied, copy } = useCopyLink();
  const lastLoad = useRef(0);

  async function load(whose: Whose) {
    const run = ++lastLoad.current;
    try {
      const links = await api.allPresigned(whose === "all");
      if (run !== lastLoad.current) return;
      setList({ whose, links });
      setError("");
    } catch (e) {
      if (run === lastLoad.current) setError(e instanceof ApiError ? e.message : "Couldn’t load the links.");
    }
  }
  useEffect(() => { void load(whose); }, [whose]);

  async function revoke(l: PresignedURL) {
    if (!(await confirm({
      title: l.file_name ? `Revoke the link to “${l.file_name}”?` : "Revoke this link?",
      description: "It stops working at once, for everyone who has it. That can’t be undone, but a new link can be made.",
      confirmLabel: "Revoke link", destructive: true,
    }))) return;
    setBusy(l.id);
    try {
      await api.deletePresigned(l.id);
      toast.success("Link revoked");
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Could not revoke the link");
    }
    await load(whose);
    setBusy(null);
  }

  const links = list?.whose === whose ? list.links : null;
  const working = links?.filter((l) => l.status === "working") ?? [];
  const ended = links?.filter((l) => l.status !== "working") ?? [];
  const shown = show === "working" ? working : ended;

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight">Public links</h1>
        <p className="text-sm text-muted-foreground">Whoever has one can download without an account.</p>
      </div>

      <div className="flex flex-wrap items-center gap-3">
        <Segmented
          label="Which links" value={show} onChange={setShow}
          options={[
            { value: "working", label: links ? `Working (${working.length})` : "Working" },
            { value: "ended", label: links ? `Ended (${ended.length})` : "Ended" },
          ]}
        />
        {makes && manages && (
          <Segmented label="Whose links" value={whose} onChange={setWhose}
            options={[{ value: "mine", label: "Mine" }, { value: "all", label: "Everyone’s" }]} />
        )}
      </div>

      {error && (
        <div className="flex items-center gap-3">
          <p role="alert" className="text-sm text-destructive">{error}</p>
          <Button variant="outline" size="sm" onClick={() => { setError(""); void load(whose); }}>Try again</Button>
        </div>
      )}
      {!links && !error && <Skeleton className="h-32 w-full" />}
      {links && shown.length === 0 && (
        <div className="flex flex-col items-center gap-3 rounded-lg border border-dashed px-4 py-16 text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-full bg-muted">
            <Link2 className="h-6 w-6 text-muted-foreground" />
          </div>
          <div>
            <p className="text-sm font-medium">{show === "working" ? "No working links" : "No ended links"}</p>
            <p className="text-sm text-muted-foreground">
              {show === "ended" ? "Links that expired, were used up or revoked show up here."
                : makes ? "Open the menu of a file or folder and choose Share or Public link to make one."
                  : "Links that people make show up here."}
            </p>
          </div>
        </div>
      )}
      {links && shown.length > 0 && (
        <ul aria-label="Links" className="divide-y rounded-lg border">
          {shown.map((l) => {
            const { Icon, tint } = fileIcon({ name: l.file_name, is_dir: l.is_dir });
            const name = l.file_name || "Something you can’t open now";
            const about = [
              linkState(l), linkDownloads(l),
              l.last_used_at ? `last used ${formatAgo(l.last_used_at)}` : "never used",
              whose === "all" && l.created_by && (l.created_by === user?.email ? "made by you" : `made by ${l.created_by}`),
            ].filter(Boolean).join(" · ");
            return (
              <li key={l.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3 sm:flex-nowrap">
                <Icon className={cn("h-4 w-4 shrink-0", tint)} />
                <div className="min-w-0 flex-1 basis-40">
                  <p className="flex items-center gap-1.5 text-sm font-medium">
                    <span className="truncate" title={name}>{name}</span>
                    {l.has_password && (
                      <span title="Has a password" className="shrink-0 text-muted-foreground">
                        <LockKeyhole className="h-3.5 w-3.5" aria-hidden />
                        <span className="sr-only">Has a password</span>
                      </span>
                    )}
                  </p>
                  {l.label && <p className="text-sm [overflow-wrap:anywhere]">{l.label}</p>}
                  <p className="text-xs text-muted-foreground [overflow-wrap:anywhere]" title={`Made ${moment(l.created_at)}`}>{about}</p>
                </div>
                {l.status !== "revoked" && (
                  <div className="ml-auto flex shrink-0 items-center gap-1">
                    {l.status === "working" && l.can_change && (
                      <Button variant="ghost" size="sm" className="h-10 sm:h-8" onClick={() => copy(l)} aria-label={`Copy the link to ${l.file_name}`}>
                        {copied === l.id ? <Check /> : <Copy />}
                        {copied === l.id ? "Copied" : "Copy"}
                      </Button>
                    )}
                    {l.can_change && makes && (
                      <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8" title="Change"
                        aria-label={`Change the link to ${l.file_name}`} onClick={() => setEditing(l)}>
                        <Pencil className="h-4 w-4" />
                      </Button>
                    )}
                    <Button variant="ghost" size="icon" className="h-10 w-10 sm:h-8 sm:w-8" title="Revoke" disabled={busy === l.id}
                      aria-label={`Revoke the link to ${name}`} onClick={() => revoke(l)}>
                      <Link2Off className="h-4 w-4" />
                    </Button>
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {editing && <LinkDialog link={editing} onClose={() => setEditing(null)} onSaved={() => load(whose)} />}
    </div>
  );
}
