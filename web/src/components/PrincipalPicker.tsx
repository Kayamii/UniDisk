import { useEffect, useId, useRef, useState } from "react";
import { Search, User, Users } from "lucide-react";
import { api, type Principal } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Input } from "@/components/ui/input";

export const samePrincipal = (a: Principal, b: Principal) =>
  a.principal_kind === b.principal_kind && a.principal_id === b.principal_id;

/** The server searches users from this many characters. */
const MIN_QUERY = 2;

/**
 * PrincipalPicker finds people and roles to share with. Roles are offered as
 * soon as it's opened, people once a couple of letters are typed. Picking
 * one clears the search and closes the list; typing opens it again.
 */
export function PrincipalPicker({
  exclude, onPick, label, autoFocus,
}: {
  /** People and roles not to offer, such as those already chosen. */
  exclude: (p: Principal) => boolean;
  onPick: (p: Principal) => void;
  label: string;
  autoFocus?: boolean;
}) {
  const listId = useId();
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState(false);
  // The option chosen with the arrow keys or the pointer, if any.
  const [active, setActive] = useState<number | null>(null);
  const [found, setFound] = useState<{ q: string; people: Principal[]; roles: Principal[]; failed?: boolean } | null>(null);

  // The list closes when the user moves on. If they did so by pressing
  // something, it waits for that click to land: closing earlier would shrink
  // the dialog and move the button from under the pointer.
  const box = useRef<HTMLDivElement>(null);
  const pressing = useRef(false);
  useEffect(() => {
    if (!open) return;
    const down = (e: PointerEvent) => { pressing.current = !box.current?.contains(e.target as Node); };
    const up = () => {
      if (!pressing.current) return;
      pressing.current = false;
      setTimeout(() => setOpen(false), 50);
    };
    document.addEventListener("pointerdown", down, true);
    document.addEventListener("pointerup", up, true);
    document.addEventListener("pointercancel", up, true);
    return () => {
      document.removeEventListener("pointerdown", down, true);
      document.removeEventListener("pointerup", up, true);
      document.removeEventListener("pointercancel", up, true);
    };
  }, [open]);

  const q = query.trim();
  useEffect(() => {
    if (!open) return;
    let stale = false;
    const t = setTimeout(() => {
      api.directory(q)
        .then((d) => {
          if (stale) return;
          setFound({
            q,
            people: d.users.map((u) => ({ principal_kind: "user", principal_id: u.id, name: u.email })),
            roles: d.roles.map((r) => ({ principal_kind: "role", principal_id: r.id, name: r.name })),
          });
        })
        .catch(() => { if (!stale) setFound({ q, people: [], roles: [], failed: true }); });
    }, q ? 200 : 0);
    return () => { stale = true; clearTimeout(t); };
  }, [q, open]);

  // People from the last answer still match only if they contain what's typed now.
  const matches = (p: Principal) => p.name.toLowerCase().includes(q.toLowerCase());
  const options = [...(q.length >= MIN_QUERY ? (found?.people ?? []) : []), ...(found?.roles ?? [])]
    .filter((p) => matches(p) && !exclude(p));
  // Enter picks the first match, but only of a finished search: never
  // someone who happened to be first before anything was typed.
  const current = active != null ? Math.min(active, options.length - 1)
    : q && found?.q === q && options.length > 0 ? 0 : -1;
  const expanded = open && found !== null;
  useEffect(() => {
    if (expanded && current >= 0) document.getElementById(`${listId}-${current}`)?.scrollIntoView({ block: "nearest" });
  }, [expanded, current, listId]);
  const status = found?.failed ? "Couldn’t search. Try again."
    : q.length < MIN_QUERY ? "Type at least 2 letters to find someone by email."
    : options.length > 0 ? ""
    : found?.q === q ? `Nobody new matches “${q}”.` : "Searching…";

  function pick(p: Principal) {
    onPick(p);
    setQuery("");
    setActive(null);
    setOpen(false);
  }

  function onKeyDown(e: React.KeyboardEvent) {
    if (e.key === "Enter") {
      e.preventDefault(); // never submits the form around it
      if (open && options[current]) pick(options[current]);
      return;
    }
    if (!open) {
      if (e.key !== "ArrowDown") return;
      setOpen(true);
    } else if (e.key === "ArrowDown") setActive(Math.min(current + 1, options.length - 1));
    else if (e.key === "ArrowUp") setActive(Math.max(current - 1, 0));
    else if (e.key === "Escape") {
      setOpen(false); // the dialog around it stays (see DialogContent)
    } else return;
    e.preventDefault();
  }

  return (
    <div ref={box}>
      <div className="relative">
        <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
        <Input
          role="combobox"
          aria-label={label}
          aria-expanded={expanded}
          aria-controls={listId}
          aria-activedescendant={expanded && options[current] ? `${listId}-${current}` : undefined}
          autoComplete="off"
          placeholder="Type an email or a role…"
          className="pl-8"
          value={query}
          autoFocus={autoFocus}
          onChange={(e) => { setQuery(e.target.value); setActive(null); setOpen(true); }}
          onFocus={() => setOpen(true)}
          onClick={() => setOpen(true)}
          onBlur={() => { if (!pressing.current) setOpen(false); }}
          onKeyDown={onKeyDown}
        />
      </div>
      {expanded && (
        <div className="mt-1 max-h-52 overflow-y-auto rounded-md border bg-popover p-1 animate-in fade-in-0 duration-150">
          <ul id={listId} role="listbox" aria-label="People and roles">
            {options.map((p, i) => (
              <li
                key={`${p.principal_kind}-${p.principal_id}`}
                id={`${listId}-${i}`}
                role="option"
                aria-selected={i === current}
                className={cn(
                  "flex cursor-pointer items-center gap-2.5 rounded-sm px-2 py-2 text-sm sm:py-1.5",
                  i === current && "bg-accent"
                )}
                onMouseMove={() => setActive(i)}
                // Keeps focus in the field, so the list doesn't close first.
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => pick(p)}
              >
                <PrincipalIcon kind={p.principal_kind} />
                <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{p.name}</span>
                {p.principal_kind === "role" && <span className="text-xs text-muted-foreground">Role</span>}
              </li>
            ))}
          </ul>
          <p className="px-2 py-1.5 text-xs text-muted-foreground empty:p-0" role="status">{status}</p>
        </div>
      )}
    </div>
  );
}

export function PrincipalIcon({ kind }: { kind: Principal["principal_kind"] }) {
  const Icon = kind === "user" ? User : Users;
  return (
    <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-secondary text-muted-foreground">
      <Icon className="h-3.5 w-3.5" />
    </span>
  );
}
