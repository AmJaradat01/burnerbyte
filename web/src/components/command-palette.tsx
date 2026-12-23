"use client";

import { useEffect, useState, useCallback, useRef, type ElementType } from "react";
import { useGuardedRouter } from "@/hooks/use-guarded-router";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useAuthStore } from "@/stores/auth-store";
import { useManageNav } from "@/hooks/use-manage-nav";
import { MANAGE_NAV } from "@/components/layout/nav-items";
import type { NavHref } from "@/lib/permissions";
import {
  Home,
  Inbox,
  User,
  Monitor,
  Plus,
  LogOut,
} from "lucide-react";

export interface CommandItem {
  label: string;
  icon: ElementType;
  group: "Navigation" | "Actions";
  path?: string;
  action?: string;
}

/** Pages every signed-in user can open. */
const personalItems: CommandItem[] = [
  { label: "Home", path: "/", icon: Home, group: "Navigation" },
  { label: "Inboxes", path: "/inboxes", icon: Inbox, group: "Navigation" },
  { label: "Profile", path: "/profile", icon: User, group: "Navigation" },
  { label: "Profile Sessions", path: "/profile/sessions", icon: Monitor, group: "Navigation" },
];

/**
 * The palette lists exactly the management pages the navigation shows, so it
 * never offers a page the user would only be turned away from.
 */
export function buildPaletteItems(manageHrefs: readonly NavHref[]): CommandItem[] {
  const manage: CommandItem[] = manageHrefs.map((href) => ({
    label: MANAGE_NAV[href].label,
    path: href,
    icon: MANAGE_NAV[href].icon,
    group: "Navigation",
  }));
  return [...manage, ...personalItems, ...actionItems];
}

const actionItems: CommandItem[] = [
  { label: "Create Inbox", path: "/inboxes", icon: Plus, group: "Actions", action: "create-inbox" },
  { label: "Sign Out", icon: LogOut, group: "Actions", action: "logout" },
];

/** Recently used command labels. The palette only renders on the client
 *  (the app shell mounts it after the auth bootstrap), so reading storage
 *  in the state initializer cannot cause a hydration mismatch. */
function readRecents(): string[] {
  if (typeof window === "undefined") return [];
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem("cmd-recents") ?? "[]");
    return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === "string").slice(0, 5) : [];
  } catch {
    // Corrupt or inaccessible storage: start with no recents.
    return [];
  }
}

/** Window event that opens the palette from a button elsewhere in the app
 *  (the not-found page, for one). */
export const OPEN_COMMAND_PALETTE_EVENT = "bb:open-command-palette";

/** Opens the command palette of the app shell. */
export function openCommandPalette(): void {
  window.dispatchEvent(new Event(OPEN_COMMAND_PALETTE_EVENT));
}

export function CommandPalette() {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [selectedIndex, setSelectedIndex] = useState(0);
  const [recents, setRecents] = useState<string[]>(readRecents);
  const router = useGuardedRouter();
  const manageHrefs = useManageNav();
  const logout = useAuthStore((s) => s.logout);
  const listRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key === "k") {
        e.preventDefault();
        setOpen((v) => !v);
      }
    };
    const openPalette = () => setOpen(true);
    window.addEventListener("keydown", handler);
    window.addEventListener(OPEN_COMMAND_PALETTE_EVENT, openPalette);
    return () => {
      window.removeEventListener("keydown", handler);
      window.removeEventListener(OPEN_COMMAND_PALETTE_EVENT, openPalette);
    };
  }, []);

  const allItems = buildPaletteItems(manageHrefs);

  const filtered = allItems.filter((item) =>
    item.label.toLowerCase().includes(query.toLowerCase())
  );

  // Group filtered items by category
  const navFiltered = filtered.filter((item) => item.group === "Navigation");
  const actionFiltered = filtered.filter((item) => item.group === "Actions");
  const groupedFiltered = [...navFiltered, ...actionFiltered];

  const executeItem = useCallback(
    (item: CommandItem) => {
      // Track recent
      const updated = [item.label, ...recents.filter((r) => r !== item.label)].slice(0, 5);
      setRecents(updated);
      // Recents are a convenience; a full or blocked storage must not break navigation.
      try { localStorage.setItem("cmd-recents", JSON.stringify(updated)); } catch { /* storage unavailable */ }

      if (item.action === "logout") {
        logout();
      } else if (item.path) {
        router.push(item.path);
      }
      setOpen(false);
      setQuery("");
      setSelectedIndex(0);
    },
    [router, logout, recents]
  );

  // Clear query when dialog closes
  const handleOpenChange = useCallback((v: boolean) => {
    setOpen(v);
    if (!v) { setQuery(""); setSelectedIndex(0); }
  }, []);

  // Scroll selected item into view
  useEffect(() => {
    const el = listRef.current?.querySelector("[data-selected='true']") as HTMLElement | undefined;
    el?.scrollIntoView({ block: "nearest" });
  }, [selectedIndex]);

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setSelectedIndex((i) => Math.min(i + 1, groupedFiltered.length - 1));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setSelectedIndex((i) => Math.max(i - 1, 0));
    } else if (e.key === "Enter" && groupedFiltered.length > 0) {
      // The Enter is used up here: it must not go on to press a button that
      // takes focus meanwhile (the unsaved-changes prompt).
      e.preventDefault();
      executeItem(groupedFiltered[selectedIndex]);
    }
  };

  let itemIndex = 0;

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className="max-w-md p-0">
        <DialogTitle className="sr-only">Command palette</DialogTitle>
        <Input
          placeholder="Search pages… (⌘K)"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            // A new query means a new result list: start at its first item.
            setSelectedIndex(0);
          }}
          className="border-0 border-b rounded-none focus-visible:ring-2 focus-visible:ring-ring/40"
          autoFocus
          onKeyDown={handleKeyDown}
          role="combobox"
          aria-expanded={groupedFiltered.length > 0}
          aria-controls="cmd-listbox"
          aria-activedescendant={groupedFiltered.length > 0 ? `cmd-option-${selectedIndex}` : undefined}
          aria-autocomplete="list"
        />
        <div id="cmd-listbox" role="listbox" aria-label="Commands" className="max-h-64 overflow-auto" ref={listRef}>
          {/* Recent actions when no query */}
          {!query && recents.length > 0 && (
            <>
              <div className="px-4 py-1.5 text-[10px] font-semibold text-muted-foreground/50 uppercase tracking-widest">
                Recent
              </div>
              {recents.map((label) => {
                const item = allItems.find((i) => i.label === label);
                if (!item) return null;
                const idx = itemIndex++;
                const Icon = item.icon;
                return (
                  <button
                    key={`recent-${item.label}`}
                    id={`cmd-option-${idx}`}
                    role="option"
                    aria-selected={idx === selectedIndex}
                    data-selected={idx === selectedIndex}
                    onClick={() => executeItem(item)}
                    onMouseEnter={() => setSelectedIndex(idx)}
                    className={`w-full text-left px-4 py-2.5 text-sm transition-colors duration-150 flex items-center gap-2.5 ${
                      idx === selectedIndex ? "bg-primary/10 text-primary" : "hover:bg-muted"
                    }`}
                  >
                    <Icon className="h-4 w-4 shrink-0" />
                    {item.label}
                  </button>
                );
              })}
            </>
          )}
          {navFiltered.length > 0 && (
            <>
              <div className="px-4 py-1.5 text-[10px] font-semibold text-muted-foreground/50 uppercase tracking-widest">
                Navigation
              </div>
              {navFiltered.map((item) => {
                const idx = itemIndex++;
                const Icon = item.icon;
                return (
                  <button
                    key={item.label}
                    id={`cmd-option-${idx}`}
                    role="option"
                    aria-selected={idx === selectedIndex}
                    data-selected={idx === selectedIndex}
                    onClick={() => executeItem(item)}
                    onMouseEnter={() => setSelectedIndex(idx)}
                    className={`w-full text-left px-4 py-2.5 text-sm transition-colors duration-150 flex items-center gap-2.5 ${
                      idx === selectedIndex ? "bg-primary/10 text-primary" : "hover:bg-muted"
                    }`}
                  >
                    <Icon className="h-4 w-4 shrink-0" />
                    {item.label}
                  </button>
                );
              })}
            </>
          )}
          {actionFiltered.length > 0 && (
            <>
              <div className="px-4 py-1.5 text-[10px] font-semibold text-muted-foreground/50 uppercase tracking-widest">
                Actions
              </div>
              {actionFiltered.map((item) => {
                const idx = itemIndex++;
                const Icon = item.icon;
                return (
                  <button
                    key={item.label}
                    id={`cmd-option-${idx}`}
                    role="option"
                    aria-selected={idx === selectedIndex}
                    data-selected={idx === selectedIndex}
                    onClick={() => executeItem(item)}
                    onMouseEnter={() => setSelectedIndex(idx)}
                    className={`w-full text-left px-4 py-2.5 text-sm transition-colors duration-150 flex items-center gap-2.5 ${
                      idx === selectedIndex ? "bg-primary/10 text-primary" : "hover:bg-muted"
                    }`}
                  >
                    <Icon className="h-4 w-4 shrink-0" />
                    {item.label}
                  </button>
                );
              })}
            </>
          )}
          {groupedFiltered.length === 0 && (
            <p className="px-4 py-3 text-sm text-muted-foreground">No results</p>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
