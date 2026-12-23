"use client";

import Link from "next/link";
import { cn } from "@/lib/utils";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { sectionHref, type SettingsSection, type SettingsSectionKey } from "./settings-sections";

const GROUP_LABEL: Record<SettingsSection["group"], string> = {
  organization: "Organization",
  platform: "Platform",
};

/**
 * Section navigation for the settings page: a vertical list of links on large
 * screens and a select on small ones. Links are real hrefs (open in a new tab,
 * copy link), but a plain click goes through `onSelect` so the
 * unsaved-changes guard can ask first.
 */
export function SettingsNav({
  sections,
  active,
  onSelect,
}: {
  sections: SettingsSection[];
  active: SettingsSectionKey;
  onSelect: (key: SettingsSectionKey) => void;
}) {
  const groups = (["organization", "platform"] as const)
    .map((g) => ({ group: g, items: sections.filter((s) => s.group === g) }))
    .filter((g) => g.items.length > 0);
  const showGroupLabels = groups.length > 1;

  return (
    <>
      {/* Small screens: a select */}
      <div className="lg:hidden space-y-1.5">
        <Label htmlFor="settings-section-select" className="text-xs text-muted-foreground">Section</Label>
        <Select value={active} onValueChange={(v) => onSelect(v as SettingsSectionKey)}>
          <SelectTrigger id="settings-section-select" className="w-full h-10">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {sections.map((s) => (
              <SelectItem key={s.key} value={s.key}>
                <s.icon className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
                {s.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>

      {/* Large screens: a vertical list */}
      <nav aria-label="Settings sections" className="hidden lg:block">
        <div className="space-y-5">
          {groups.map(({ group, items }) => (
            <div key={group} className="space-y-1">
              {showGroupLabels && (
                <p className="px-3 pb-1 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">{GROUP_LABEL[group]}</p>
              )}
              <ul className="space-y-0.5">
                {items.map((s) => {
                  const current = s.key === active;
                  return (
                    <li key={s.key}>
                      <Link
                        href={sectionHref(s.key)}
                        scroll={false}
                        aria-current={current ? "page" : undefined}
                        onClick={(e) => {
                          if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
                          e.preventDefault();
                          onSelect(s.key);
                        }}
                        className={cn(
                          "flex items-start gap-2.5 rounded-lg px-3 py-2 text-sm transition-colors duration-150 outline-none focus-visible:ring-2 focus-visible:ring-ring",
                          current ? "bg-muted font-medium text-foreground" : "text-muted-foreground hover:bg-muted/60 hover:text-foreground",
                        )}
                      >
                        <s.icon className={cn("mt-0.5 h-4 w-4 shrink-0", current ? "text-foreground" : "text-muted-foreground")} aria-hidden="true" />
                        <span className="min-w-0">
                          <span className="block">{s.label}</span>
                          <span className="block text-xs font-normal text-muted-foreground">{s.description}</span>
                        </span>
                      </Link>
                    </li>
                  );
                })}
              </ul>
            </div>
          ))}
        </div>
      </nav>
    </>
  );
}
