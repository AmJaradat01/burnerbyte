"use client";

import { useEffect, useRef, type MouseEvent } from "react";
import { cn } from "@/lib/utils";

interface SelectCheckboxProps {
  checked: boolean;
  /** Shown as a dash: part of the page is selected. */
  indeterminate?: boolean;
  /** Receives whether Shift was held, for range selection. */
  onToggle: (shift: boolean) => void;
  label: string;
  className?: string;
  disabled?: boolean;
}

/**
 * A native checkbox (keyboard and screen readers handle it as one) that
 * reports Shift on click for range selection and supports the mixed state.
 * The click does not reach the row underneath, which may open the item.
 */
export function SelectCheckbox({ checked, indeterminate = false, onToggle, label, className, disabled }: SelectCheckboxProps) {
  const ref = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (ref.current) ref.current.indeterminate = indeterminate && !checked;
  }, [indeterminate, checked]);
  return (
    <input
      ref={ref}
      type="checkbox"
      checked={checked}
      disabled={disabled}
      aria-label={label}
      aria-checked={indeterminate && !checked ? "mixed" : checked}
      onChange={() => { /* handled on click so Shift can be read */ }}
      onClick={(e: MouseEvent<HTMLInputElement>) => {
        e.stopPropagation();
        onToggle(e.shiftKey);
      }}
      onKeyDown={(e) => e.stopPropagation()}
      className={cn(
        "h-4 w-4 shrink-0 cursor-pointer rounded border-border accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary disabled:cursor-not-allowed",
        className,
      )}
    />
  );
}
