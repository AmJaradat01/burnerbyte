"use client";

import { useEffect, useRef, useState } from "react";
import { LoaderCircle } from "lucide-react";
import { api } from "@/lib/api";
import { Input } from "@/components/ui/input";
import { useDebounce } from "@/hooks/use-debounce";

export interface MemberSuggestion {
  user_id: string;
  email: string;
  display_name: string;
}

/**
 * Email input with org-member suggestions. Members already in the team are
 * excluded server-side (exclude_team); `exclude` drops further addresses.
 */
export function MemberSearchInput({
  orgId,
  teamId,
  value,
  onChange,
  onPick,
  exclude = [],
  onEnter,
  placeholder = "Type to search org members...",
}: {
  orgId: string;
  teamId?: string;
  value: string;
  onChange: (v: string) => void;
  onPick: (s: MemberSuggestion) => void;
  exclude?: string[];
  onEnter?: () => void;
  placeholder?: string;
}) {
  const [suggestions, setSuggestions] = useState<MemberSuggestion[]>([]);
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [failed, setFailed] = useState(false);
  const boxRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const query = useDebounce(value.trim(), 300);
  const excludeKey = exclude.join(",");

  useEffect(() => {
    if (!query) return;
    let cancelled = false;
    const params: Record<string, string> = { q: query };
    if (teamId) params.exclude_team = teamId;
    const skip = new Set(excludeKey ? excludeKey.split(",") : []);
    api
      .get<MemberSuggestion[]>(`/orgs/${orgId}/members/search`, params)
      .then((res) => {
        if (cancelled) return;
        setSuggestions((res ?? []).filter((r) => !skip.has(r.email)));
        setFailed(false);
      })
      .catch(() => {
        if (!cancelled) {
          setSuggestions([]);
          setFailed(true);
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [query, orgId, teamId, excludeKey]);

  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      if (!boxRef.current?.contains(e.target as Node) && !inputRef.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, []);

  return (
    <div className="relative">
      <Input
        ref={inputRef}
        value={value}
        onChange={(e) => {
          onChange(e.target.value);
          if (e.target.value.trim()) {
            setLoading(true);
            setOpen(true);
          } else {
            setOpen(false);
          }
        }}
        onFocus={() => { if (value.trim()) setOpen(true); }}
        onKeyDown={(e) => { if (e.key === "Enter" && onEnter) { e.preventDefault(); onEnter(); } }}
        placeholder={placeholder}
        autoComplete="off"
        aria-autocomplete="list"
      />
      {open && value.trim() && (
        <div ref={boxRef} className="absolute z-50 mt-1 w-full rounded-md border bg-popover shadow-lg max-h-56 overflow-auto" role="listbox">
          {loading ? (
            <div className="flex items-center justify-center py-4"><LoaderCircle className="h-4 w-4 animate-spin text-muted-foreground" /></div>
          ) : failed ? (
            <div className="px-3 py-3 text-sm text-destructive text-center">Failed to search members</div>
          ) : suggestions.length === 0 ? (
            <div className="px-3 py-3 text-sm text-muted-foreground text-center">No matching members</div>
          ) : (
            suggestions.map((s) => (
              <button
                key={s.user_id}
                type="button"
                role="option"
                aria-selected={false}
                className="flex items-center gap-3 w-full px-3 py-2 text-left hover:bg-accent transition-colors duration-150"
                onMouseDown={(e) => { e.preventDefault(); onPick(s); setOpen(false); }}
              >
                <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-muted text-xs font-semibold text-muted-foreground">
                  {(s.display_name || s.email || "?").charAt(0).toUpperCase()}
                </div>
                <div className="min-w-0 flex-1">
                  <p className="text-sm font-medium truncate">{s.display_name || "—"}</p>
                  <p className="text-xs text-muted-foreground truncate">{s.email}</p>
                </div>
              </button>
            ))
          )}
        </div>
      )}
    </div>
  );
}
