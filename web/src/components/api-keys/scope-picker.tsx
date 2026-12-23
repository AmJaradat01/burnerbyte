"use client";

import { useMemo, useState } from "react";
import { groupPermissions } from "@/lib/permission-groups";
import type { PermissionInfo } from "@/hooks/use-roles";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Badge } from "@/components/ui/badge";
import { Switch } from "@/components/ui/switch";
import { CheckCircle2, ChevronDown, ChevronRight, Search, X } from "lucide-react";

/**
 * Grouped, searchable scope switches (create and edit dialogs): one group per
 * area, each collapsible with All/None, plus All/None for every scope.
 */
export function ScopePicker({
  teamPermissions,
  selected,
  onToggle,
  onSelectAllGroup,
  onDeselectAllGroup,
}: {
  teamPermissions: PermissionInfo[];
  selected: Set<string>;
  onToggle: (key: string) => void;
  onSelectAllGroup: (keys: string[]) => void;
  onDeselectAllGroup: (keys: string[]) => void;
}) {
  const [search, setSearch] = useState("");
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());

  const groups = useMemo(() => groupPermissions(teamPermissions), [teamPermissions]);

  const filtered = useMemo(() => {
    if (!search.trim()) return groups;
    const q = search.toLowerCase();
    return groups
      .map((g) => ({
        ...g,
        permissions: g.permissions.filter(
          (p) =>
            p.label.toLowerCase().includes(q) ||
            p.key.toLowerCase().includes(q) ||
            p.description.toLowerCase().includes(q),
        ),
      }))
      .filter((g) => g.permissions.length > 0);
  }, [groups, search]);

  const toggleCollapse = (name: string) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  };

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between gap-2">
        <span className="text-sm font-medium">
          {selected.size} of {teamPermissions.length} scopes selected
        </span>
        <div className="flex gap-1">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="text-xs h-7"
            onClick={() => onSelectAllGroup(teamPermissions.map((p) => p.key))}
          >
            All
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="text-xs h-7"
            onClick={() => onDeselectAllGroup(teamPermissions.map((p) => p.key))}
          >
            None
          </Button>
        </div>
      </div>

      <div className="relative">
        <Search className="absolute left-3 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-muted-foreground" />
        <Input
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Filter scopes…"
          aria-label="Filter scopes"
          className="pl-9 h-8 text-sm"
        />
        {search && (
          <button
            type="button"
            onClick={() => setSearch("")}
            aria-label="Clear scope filter"
            className="absolute right-3 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        )}
      </div>

      <div className="rounded-lg border divide-y max-h-[40vh] overflow-y-auto">
        {filtered.map((group) => {
          const isCollapsed = collapsed.has(group.key);
          const enabledInGroup = group.permissions.filter((p) => selected.has(p.key)).length;
          const groupKeys = group.permissions.map((p) => p.key);

          return (
            <div key={group.key}>
              <div className="flex items-center justify-between px-4 py-2.5 bg-muted/40 sticky top-0 z-10">
                <button
                  type="button"
                  className="flex items-center gap-2 text-sm font-medium hover:text-foreground"
                  onClick={() => toggleCollapse(group.key)}
                >
                  {isCollapsed ? (
                    <ChevronRight className="h-3.5 w-3.5" />
                  ) : (
                    <ChevronDown className="h-3.5 w-3.5" />
                  )}
                  {group.name}
                  <Badge variant="secondary" className="text-[10px] ml-1">
                    {enabledInGroup}/{group.permissions.length}
                  </Badge>
                </button>
                <div className="flex gap-1">
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="text-[10px] h-6 px-2"
                    onClick={() => onSelectAllGroup(groupKeys)}
                  >
                    All
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="text-[10px] h-6 px-2"
                    onClick={() => onDeselectAllGroup(groupKeys)}
                  >
                    None
                  </Button>
                </div>
              </div>

              {!isCollapsed &&
                group.permissions.map((perm) => {
                  const checked = selected.has(perm.key);
                  return (
                    <div
                      key={perm.key}
                      className={`flex items-center justify-between px-4 py-3 ${checked ? "bg-primary/5" : ""}`}
                    >
                      <div className="min-w-0 flex-1 pr-4">
                        <div className="flex items-center gap-2">
                          {checked && (
                            <CheckCircle2 className="h-3.5 w-3.5 text-success shrink-0" />
                          )}
                          <span className="text-sm font-medium">{perm.label}</span>
                          <code className="text-[10px] text-muted-foreground font-mono ml-auto hidden sm:inline">
                            {perm.key}
                          </code>
                        </div>
                        <p className="text-xs text-muted-foreground mt-0.5">{perm.description}</p>
                      </div>
                      <Switch aria-label={perm.label} checked={checked} onCheckedChange={() => onToggle(perm.key)} />
                    </div>
                  );
                })}
            </div>
          );
        })}
        {filtered.length === 0 && (
          <div className="px-4 py-6 text-center text-sm text-muted-foreground">
            No scopes match your search.
          </div>
        )}
      </div>
    </div>
  );
}
