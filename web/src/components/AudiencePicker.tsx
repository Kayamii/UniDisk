import { useId } from "react";
import { Globe, Lock, UserPlus, X } from "lucide-react";
import type { Visibility } from "@/lib/api";
import { cn } from "@/lib/utils";
import { PrincipalPicker, samePrincipal } from "@/components/PrincipalPicker";

const CHOICES = [
  { mode: "private", Icon: Lock, title: "Only me", hint: "Admins can always see everything." },
  { mode: "everyone", Icon: Globe, title: "Everyone", hint: "All users of this UniDisk." },
  { mode: "custom", Icon: UserPlus, title: "Specific people or roles", hint: "You choose who." },
] as const;

/** AudiencePicker asks who can see something new. */
export function AudiencePicker({
  value, onChange, folder,
}: {
  value: Visibility;
  onChange: (v: Visibility) => void;
  /** For folders, people can also be allowed to change what's inside. */
  folder?: boolean;
}) {
  const name = useId();
  return (
    <fieldset className="space-y-3">
      <legend className="mb-2 text-sm font-medium">Who can see it?</legend>
      <div className="divide-y rounded-lg border">
        {CHOICES.map(({ mode, Icon, title, hint }) => (
          <label
            key={mode}
            className={cn(
              "flex cursor-pointer items-center gap-3 px-3 py-2.5 transition-colors duration-150 first:rounded-t-lg last:rounded-b-lg hover:bg-accent/40 has-[:focus-visible]:ring-1 has-[:focus-visible]:ring-ring",
              value.mode === mode && "bg-accent/60"
            )}
          >
            <Icon className={cn("h-4 w-4 shrink-0 text-muted-foreground", value.mode === mode && "text-brand")} />
            <span className="min-w-0 flex-1">
              <span className="block text-sm font-medium">{title}</span>
              <span className="block text-xs text-muted-foreground">{hint}</span>
            </span>
            <input
              type="radio"
              name={name}
              value={mode}
              checked={value.mode === mode}
              onChange={() => onChange({ ...value, mode })}
              className="h-4 w-4 accent-[hsl(var(--brand))] outline-none"
            />
          </label>
        ))}
      </div>

      {value.mode === "custom" && (
        <div className="space-y-2">
          {value.people.length > 0 && (
            <ul className="flex flex-wrap gap-1.5">
              {value.people.map((p) => (
                <li
                  key={`${p.principal_kind}-${p.principal_id}`}
                  className="flex max-w-full items-center gap-1 rounded-md bg-secondary py-0.5 pl-2.5 pr-0.5 text-sm"
                >
                  <span className="min-w-0 [overflow-wrap:anywhere]">{p.name}</span>
                  <button
                    type="button"
                    aria-label={`Remove ${p.name}`}
                    className="rounded p-1.5 text-muted-foreground hover:text-foreground"
                    onClick={() => onChange({ ...value, people: value.people.filter((x) => !samePrincipal(x, p)) })}
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </li>
              ))}
            </ul>
          )}
          <PrincipalPicker
            label="Add people or roles"
            exclude={(p) => value.people.some((x) => samePrincipal(x, p))}
            onPick={(p) => onChange({ ...value, people: [...value.people, p] })}
            autoFocus
          />
        </div>
      )}

      {folder && value.mode !== "private" && (
        <label className="flex cursor-pointer items-start gap-2.5 text-sm">
          <input
            type="checkbox"
            checked={value.permission === "edit"}
            onChange={(e) => onChange({ ...value, permission: e.target.checked ? "edit" : "view" })}
            className="mt-0.5 h-4 w-4 accent-[hsl(var(--brand))]"
          />
          They can also add, rename, move and delete things inside, if their role allows it
        </label>
      )}
    </fieldset>
  );
}
