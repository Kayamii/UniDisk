import type { AccountRef } from "@/lib/api";
import { providerTitle } from "@/lib/providers";
import { hasFilters, NO_FILTERS, type FolderSort, type SearchFilters } from "@/lib/search";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";

type Option = [value: string, label: string];

export const TYPES: Option[] = [
  ["any", "Any type"], ["folder", "Folders"], ["document", "Documents"], ["image", "Images"],
  ["video", "Videos"], ["audio", "Audio"], ["archive", "Archives"], ["other", "Other files"],
];
const MB = 1024 ** 2;
const SIZES: Option[] = [
  ["0", "Any size"], [String(MB), "Over 1 MB"], [String(10 * MB), "Over 10 MB"],
  [String(100 * MB), "Over 100 MB"], [String(1024 * MB), "Over 1 GB"],
];
const DATES: Option[] = [
  ["0", "Any time"], ["1", "Last 24 hours"], ["7", "Last 7 days"], ["30", "Last 30 days"], ["365", "Last year"],
];
const SORTS: Option[] = [
  ["name", "Name, A to Z"], ["name-desc", "Name, Z to A"], ["newest", "Newest first"], ["oldest", "Oldest first"],
  ["largest", "Largest first"], ["smallest", "Smallest first"],
];

/**
 * The places to search in: each account by name for those who manage them,
 * otherwise by provider.
 */
function places(accounts: AccountRef[]): Option[] {
  const ids = new Map<string, number[]>();
  for (const a of accounts) {
    const name = a.display_name || providerTitle(a.provider);
    ids.set(name, [...(ids.get(name) ?? []), a.id]);
  }
  return [["", "Any storage"], ...[...ids].map(([name, list]): Option => [list.join(), name])];
}

/** SearchFilterBar narrows down and orders a search. */
export function SearchFilterBar({
  filters, onChange, accounts,
}: { filters: SearchFilters; onChange: (f: SearchFilters) => void; accounts: AccountRef[] }) {
  const set = (change: Partial<SearchFilters>) => onChange({ ...filters, ...change });
  const where = places(accounts);
  return (
    <div role="group" aria-label="Search filters" className="grid grid-cols-2 gap-2 animate-in fade-in-0 duration-150 sm:flex sm:flex-wrap sm:items-center">
      <Filter label="Type" options={TYPES} value={filters.type} onChange={(v) => set({ type: v as SearchFilters["type"] })} />
      {where.length > 2 && (
        <Filter
          label="Where"
          options={where}
          value={filters.accounts.join()}
          onChange={(v) => set({ accounts: v ? v.split(",").map(Number) : [] })}
        />
      )}
      <Filter label="Size" options={SIZES} value={String(filters.minSize)} onChange={(v) => set({ minSize: Number(v) })} />
      <Filter label="Modified" options={DATES} value={String(filters.days)} onChange={(v) => set({ days: Number(v) })} />
      <Filter label="Order" options={SORTS} value={filters.sort} onChange={(v) => set({ sort: v as SearchFilters["sort"] })} />
      {hasFilters(filters) && (
        <Button variant="ghost" size="sm" onClick={() => onChange({ ...NO_FILTERS, sort: filters.sort })}>
          Clear filters
        </Button>
      )}
    </div>
  );
}

/** FolderControls orders the folder on screen, and narrows it down to a type. */
export function FolderControls({ sort, onSort, type, onType }: {
  sort: FolderSort; onSort: (s: FolderSort) => void;
  type: SearchFilters["type"]; onType: (t: SearchFilters["type"]) => void;
}) {
  return (
    <div role="group" aria-label="This folder" className="ml-auto grid w-full grid-cols-2 gap-2 sm:flex sm:w-auto">
      <Filter label="Show" options={TYPES} value={type} onChange={(v) => onType(v as SearchFilters["type"])} />
      <Filter label="Order" options={[...SORTS, ["type", "Type"]]} value={sort} onChange={(v) => onSort(v as FolderSort)} />
    </div>
  );
}

function Filter({
  label, options, value, onChange,
}: { label: string; options: Option[]; value: string; onChange: (v: string) => void }) {
  // Radix reserves "" for "nothing chosen".
  const key = (v: string) => v || "all";
  const chosen = label !== "Order" && value !== options[0][0];
  return (
    <Select value={key(value)} onValueChange={(v) => onChange(v === "all" ? "" : v)}>
      <SelectTrigger
        aria-label={label}
        className={cn("h-8 min-w-0 gap-1.5 text-xs sm:w-auto [&>span]:truncate", chosen ? "border-brand/60 bg-brand/10" : "text-muted-foreground")}
      >
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {options.map(([v, text]) => (
          <SelectItem key={v} value={key(v)}>{text}</SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
