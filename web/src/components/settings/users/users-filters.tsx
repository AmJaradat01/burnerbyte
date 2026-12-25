"use client";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Users } from "lucide-react";
import { MAX_USER_SEARCH, type UsersFilter } from "./user-model";

const linkClass = (active: boolean) => `hover:text-foreground transition-colors duration-150 ${active ? "font-semibold text-foreground" : ""}`;

/**
 * The counts line under the header. Each count but the pending invites is a
 * toggle for the matching filter; "N users" clears it.
 */
export function UsersSummary({ isAdmin, total, members, nonMembers, unverified, pending, filter, onFilterChange }: {
  isAdmin: boolean;
  total: number;
  members: number;
  nonMembers: number;
  unverified: number;
  pending: number;
  filter: UsersFilter;
  onFilterChange: (filter: UsersFilter) => void;
}) {
  const toggle = (f: UsersFilter) => onFilterChange(filter === f ? "all" : f);
  return (
    <p className="text-sm text-muted-foreground tabular-nums">
      <button className={linkClass(filter === "all")} onClick={() => onFilterChange("all")}>{total} user{total !== 1 ? "s" : ""}</button>
      {" · "}
      <button className={linkClass(filter === "members")} onClick={() => toggle("members")}>{members} member{members !== 1 ? "s" : ""}</button>
      {isAdmin && <>{" · "}<button className={linkClass(filter === "non-members")} onClick={() => toggle("non-members")}>{nonMembers} no org</button></>}
      {" · "}{pending} pending
      {isAdmin && <>{" · "}<button className={linkClass(filter === "unverified")} onClick={() => toggle("unverified")}>{unverified} unverified</button></>}
    </p>
  );
}

/** The search field, the active filter and the number of results. */
export function UsersSearchBar({ search, onSearchChange, filter, onFilterChange, results, loading = false }: {
  search: string;
  onSearchChange: (search: string) => void;
  filter: UsersFilter;
  onFilterChange: (filter: UsersFilter) => void;
  /** Matches of the search and the filter across every page. */
  results: number;
  /** A search or filter is being applied; results is the previous answer. */
  loading?: boolean;
}) {
  return (
    <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between" role="search">
      <div className="relative flex-1 max-w-md">
        <Input
          type="search"
          aria-label="Search users"
          placeholder="Search by name, email, or full ID…"
          value={search}
          maxLength={MAX_USER_SEARCH}
          onChange={(e) => { onSearchChange(e.target.value); }}
          className="pl-9 pr-16 [&::-webkit-search-cancel-button]:hidden"
        />
        <Users className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-muted-foreground pointer-events-none" />
        {(search || filter !== "all") && (
          <Button variant="ghost" size="sm" className="absolute right-1 top-1/2 -translate-y-1/2 h-7 text-xs" onClick={() => { onSearchChange(""); onFilterChange("all"); }}>Clear</Button>
        )}
      </div>
      <div className="flex items-center gap-2">
        {filter !== "all" && (
          <Badge variant="secondary" className="gap-1 text-xs capitalize">{filter.replace("-", " ")} <button onClick={() => onFilterChange("all")} className="ml-1 hover:text-foreground" aria-label="Remove filter">×</button></Badge>
        )}
        <span className="text-xs text-muted-foreground tabular-nums min-w-[5.5rem] text-right" role="status" aria-live="polite">
          {loading ? "Searching…" : `${results} result${results !== 1 ? "s" : ""}`}
        </span>
      </div>
    </div>
  );
}
