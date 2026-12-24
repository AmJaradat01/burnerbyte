"use client";

import { useEffect, useState } from "react";
import { Search, X } from "lucide-react";
import { useDebounce } from "@/hooks/use-debounce";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  AGE_OPTIONS, EMPTY_FILTER, TYPE_GROUPS, TYPE_LABELS, isFiltered,
  type FileFilter, type FileSort, type StorageProviderSummary, type TypeGroup,
} from "@/lib/stored-files";

// Radix Select items cannot have an empty value, so "no filter" is ALL.
const ALL = "all";

export const SORT_LABELS: Record<FileSort, string> = {
  created_desc: "Newest first",
  created_asc: "Oldest first",
  size_desc: "Largest first",
  size_asc: "Smallest first",
};

interface FileFiltersProps {
  filter: FileFilter;
  onChange: (f: FileFilter) => void;
  sort: FileSort;
  onSort: (s: FileSort) => void;
  orgs: { id: string; name: string }[];
  providers: StorageProviderSummary[];
}

/** The stored-file filters: organization, type, provider, age and name. */
export function FileFilters({ filter, onChange, sort, onSort, orgs, providers }: FileFiltersProps) {
  const [search, setSearch] = useState(filter.search);
  const debounced = useDebounce(search, 300);
  useEffect(() => {
    if (debounced !== filter.search) onChange({ ...filter, search: debounced });
    // Only the typed text drives this; the other fields are passed through.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [debounced]);

  const set = <K extends keyof FileFilter>(k: K, v: FileFilter[K]) => onChange({ ...filter, [k]: v });

  return (
    <div className="space-y-3" role="search" aria-label="Filter stored files">
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <FilterSelect id="ff-org" label="Organization" value={filter.orgId} onChange={(v) => set("orgId", v)} allLabel="All organizations"
          options={orgs.map((o) => ({ value: o.id, label: o.name }))} />
        <FilterSelect id="ff-type" label="Type" value={filter.type} onChange={(v) => set("type", v as TypeGroup | "")} allLabel="All types"
          options={TYPE_GROUPS.map((t) => ({ value: t, label: TYPE_LABELS[t] }))} />
        <FilterSelect id="ff-age" label="Age" value={filter.age} onChange={(v) => set("age", v)} allLabel="Any age"
          options={AGE_OPTIONS.filter((a) => a.value).map((a) => ({ value: a.value, label: a.label }))} />
        <FilterSelect id="ff-provider" label="Stored on" value={filter.providerId} onChange={(v) => set("providerId", v)} allLabel="Any provider"
          options={providers.map((p) => ({ value: p.id, label: p.name }))} />
      </div>
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end">
        <div className="min-w-0 flex-1 space-y-1.5">
          <Label htmlFor="ff-search" className="text-xs text-muted-foreground">File name</Label>
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
            <Input id="ff-search" type="search" value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Search file names" className="h-9 pl-8" />
          </div>
        </div>
        <div className="space-y-1.5 sm:w-44">
          <Label htmlFor="ff-sort" className="text-xs text-muted-foreground">Sort</Label>
          <Select value={sort} onValueChange={(v) => onSort(v as FileSort)}>
            <SelectTrigger id="ff-sort" className="h-9 w-full"><SelectValue /></SelectTrigger>
            <SelectContent>
              {(Object.keys(SORT_LABELS) as FileSort[]).map((s) => <SelectItem key={s} value={s}>{SORT_LABELS[s]}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
        {isFiltered(filter) && (
          <Button variant="ghost" size="sm" className="h-9 gap-1 self-start sm:self-auto" onClick={() => { setSearch(""); onChange(EMPTY_FILTER); }}>
            <X className="h-3.5 w-3.5" aria-hidden="true" /> Clear filters
          </Button>
        )}
      </div>
    </div>
  );
}

function FilterSelect({ id, label, value, onChange, allLabel, options }: {
  id: string;
  label: string;
  value: string;
  onChange: (v: string) => void;
  allLabel: string;
  options: { value: string; label: string }[];
}) {
  return (
    <div className="min-w-0 space-y-1.5">
      <Label htmlFor={id} className="text-xs text-muted-foreground">{label}</Label>
      <Select value={value || ALL} onValueChange={(v) => onChange(v === ALL ? "" : v)}>
        <SelectTrigger id={id} className="h-9 w-full"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value={ALL}>{allLabel}</SelectItem>
          {options.map((o) => <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>)}
        </SelectContent>
      </Select>
    </div>
  );
}
