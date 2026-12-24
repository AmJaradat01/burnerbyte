"use client";

import { useId } from "react";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";
import { KindIcon } from "./kind-icon";

export interface KindOption {
  value: string;
  /** The kind whose icon the option shows. */
  kind: string;
  label: string;
  description: string;
  badge?: string;
}

/**
 * Picks a storage provider kind: native radio buttons, so arrow keys move
 * between the options and screen readers announce a group with its legend.
 */
export function KindPicker({ legend, options, value, onChange, disabled }: {
  legend: string;
  options: KindOption[];
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
}) {
  const name = useId();
  return (
    <fieldset className="space-y-2" disabled={disabled}>
      <legend className="text-sm font-medium leading-none">{legend}</legend>
      <div className="grid gap-2 sm:grid-cols-2">
        {options.map((o) => {
          const checked = o.value === value;
          return (
            <label
              key={o.value}
              className={cn(
                "flex cursor-pointer items-start gap-3 rounded-lg border p-3 transition-colors has-[:focus-visible]:ring-[3px] has-[:focus-visible]:ring-ring/50",
                checked ? "border-primary bg-primary/5" : "hover:bg-muted/50",
              )}
            >
              <input
                type="radio"
                name={name}
                value={o.value}
                checked={checked}
                onChange={() => onChange(o.value)}
                className="sr-only"
              />
              <KindIcon kind={o.kind} className={checked ? "border-primary/30 text-primary" : undefined} />
              <span className="min-w-0 flex-1">
                <span className="flex flex-wrap items-center gap-1.5 text-sm font-medium">
                  {o.label}
                  {o.badge && <Badge variant="info" className="text-[10px]">{o.badge}</Badge>}
                </span>
                <span className="mt-0.5 block text-xs text-muted-foreground">{o.description}</span>
              </span>
            </label>
          );
        })}
      </div>
    </fieldset>
  );
}
