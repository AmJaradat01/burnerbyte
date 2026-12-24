"use client";

import { useId, useState } from "react";
import { CalendarDays, ChevronLeft, ChevronRight } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "@/lib/utils";
import {
  MAX_RANGE_DAYS, RANGE_PRESETS, addDays, addMonths, firstOfMonth, formatDay, isIsoDate,
  validateCustomRange, type RangeState,
} from "@/lib/analytics-range";
import { RangeCalendar, monthTitle } from "./range-calendar";

export interface RangePickerProps {
  value: RangeState;
  onChange: (next: RangeState) => void;
  /** Today in the analytics time zone (YYYY-MM-DD). */
  today: string;
  /** First selectable day (start of the retention window), if limited. */
  earliest: string | null;
}

/**
 * Preset buttons (24h ... 12m) and a "Custom" button that opens a two-month
 * calendar (one month on narrow screens) with date fields for typing.
 */
export function RangePicker({ value, onChange, today, earliest }: RangePickerProps) {
  const [open, setOpen] = useState(false);
  const custom = value.preset === "custom" ? value : null;

  return (
    <div role="group" aria-label="Date range" className="flex flex-wrap items-center gap-2">
      <div className="inline-flex rounded-md border bg-background p-0.5">
        {RANGE_PRESETS.map((p) => {
          const active = value.preset === p.value;
          return (
            <button
              key={p.value}
              type="button"
              aria-pressed={active}
              // Starts with the visible abbreviation, so speech input that
              // names what is on screen ("24h") still finds it.
              aria-label={`${p.label}, ${p.long}`}
              title={p.long}
              onClick={() => onChange({ preset: p.value })}
              className={cn(
                "h-7 min-w-9 rounded-[5px] px-2 text-xs sm:min-w-10 sm:px-2.5 font-medium tabular-nums transition-colors outline-none",
                "focus-visible:ring-[3px] focus-visible:ring-ring/50",
                active ? "bg-primary text-primary-foreground shadow-sm" : "text-muted-foreground hover:bg-accent hover:text-foreground",
              )}
            >
              {p.label}
            </button>
          );
        })}
      </div>
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <Button
            variant={custom ? "default" : "outline"}
            size="sm"
            className="h-8 gap-1.5 text-xs"
            aria-pressed={!!custom}
            aria-label={custom ? `Custom range: ${formatDay(custom.from, true)} to ${formatDay(custom.to, true)}. Change` : "Custom range"}
          >
            <CalendarDays className="h-3.5 w-3.5" aria-hidden="true" />
            {custom ? `${formatDay(custom.from, custom.from.slice(0, 4) !== custom.to.slice(0, 4))} – ${formatDay(custom.to, true)}` : "Custom"}
          </Button>
        </PopoverTrigger>
        <PopoverContent align="end" className="w-auto max-w-[calc(100vw-1.5rem)] p-3">
          {open && (
            <CustomRangeForm
              initial={custom}
              today={today}
              earliest={earliest}
              onCancel={() => setOpen(false)}
              onApply={(from, to) => { onChange({ preset: "custom", from, to }); setOpen(false); }}
            />
          )}
        </PopoverContent>
      </Popover>
    </div>
  );
}

function CustomRangeForm({ initial, today, earliest, onCancel, onApply }: {
  initial: { from: string; to: string } | null;
  today: string;
  earliest: string | null;
  onCancel: () => void;
  onApply: (from: string, to: string) => void;
}) {
  const ids = useId();
  const [from, setFrom] = useState<string | null>(initial?.from ?? null);
  const [to, setTo] = useState<string | null>(initial?.to ?? null);
  const [preview, setPreview] = useState<string | null>(null);
  const [focused, setFocused] = useState<string>(initial?.to ?? today);
  // The right-hand month of the pair; one month shows on narrow screens.
  const [month, setMonth] = useState(firstOfMonth(initial?.to ?? today));
  const [touched, setTouched] = useState(false);

  const prevMonth = addMonths(month, -1);
  const canBack = !earliest || firstOfMonth(earliest) < prevMonth;
  const canForward = month < firstOfMonth(today);
  const maxEnd = from && !to ? minDay(addDays(from, MAX_RANGE_DAYS - 1), today) : null;
  const error = from && to ? validateCustomRange(from, to, { today, earliest }) : null;

  const select = (day: string) => {
    setTouched(true);
    if (!from || to) {
      setFrom(day);
      setTo(null);
      setPreview(null);
    } else if (day < from) {
      setTo(from);
      setFrom(day);
    } else {
      setTo(day);
    }
  };

  const focusDay = (day: string) => {
    setFocused(day);
    const m = firstOfMonth(day);
    if (m > month) setMonth(m);
    else if (m < prevMonth) setMonth(addMonths(m, 1));
  };

  const typed = (which: "from" | "to", v: string) => {
    setTouched(true);
    if (!isIsoDate(v)) {
      if (which === "from") setFrom(null);
      else setTo(null);
      return;
    }
    if (which === "from") setFrom(v);
    else setTo(v);
    focusDay(v);
  };

  const status = !from
    ? "Pick the first day of the range."
    : !to
      ? `Starts ${formatDay(from, true)}. Pick the last day.`
      : `${formatDay(from, true)} to ${formatDay(to, true)} selected.`;

  const calendarProps = { from, to, preview, focused, min: earliest, max: today, maxEnd, onSelect: select, onFocus: focusDay, onPreview: setPreview };

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        setTouched(true);
        if (from && to && !error) onApply(from, to);
      }}
      className="space-y-3"
      aria-label="Custom date range"
    >
      <div className="flex items-center justify-between gap-2">
        <Button type="button" variant="ghost" size="icon-sm" disabled={!canBack} onClick={() => setMonth(prevMonth)} aria-label="Previous month">
          <ChevronLeft className="h-4 w-4" aria-hidden="true" />
        </Button>
        <div className="flex flex-1 justify-around text-sm font-medium" aria-hidden="true">
          <span className="hidden sm:inline">{monthTitle(prevMonth)}</span>
          <span>{monthTitle(month)}</span>
        </div>
        <Button type="button" variant="ghost" size="icon-sm" disabled={!canForward} onClick={() => setMonth(addMonths(month, 1))} aria-label="Next month">
          <ChevronRight className="h-4 w-4" aria-hidden="true" />
        </Button>
      </div>
      <div className="flex items-start gap-4">
        <div className="hidden sm:block">
          <RangeCalendar month={prevMonth} {...calendarProps} />
        </div>
        <RangeCalendar month={month} {...calendarProps} />
      </div>
      <p className="text-xs text-muted-foreground" role="status" aria-live="polite">{status}</p>
      <div className="grid grid-cols-2 gap-2">
        <div className="space-y-1">
          <Label htmlFor={`${ids}-from`} className="text-xs">From</Label>
          <Input id={`${ids}-from`} type="date" className="h-8 text-xs" value={from ?? ""} min={earliest ?? undefined} max={today}
            onChange={(e) => typed("from", e.target.value)} aria-describedby={error ? `${ids}-err` : undefined} aria-invalid={touched && !!error} />
        </div>
        <div className="space-y-1">
          <Label htmlFor={`${ids}-to`} className="text-xs">To</Label>
          <Input id={`${ids}-to`} type="date" className="h-8 text-xs" value={to ?? ""} min={from ?? earliest ?? undefined} max={today}
            onChange={(e) => typed("to", e.target.value)} aria-describedby={error ? `${ids}-err` : undefined} aria-invalid={touched && !!error} />
        </div>
      </div>
      {touched && error && <p id={`${ids}-err`} className="text-xs text-destructive" role="alert">{error}</p>}
      <p className="text-[11px] text-muted-foreground">
        Up to {MAX_RANGE_DAYS} days{earliest ? `, from ${formatDay(earliest, true)} on` : ""}.
      </p>
      <div className="flex justify-end gap-2">
        <Button type="button" variant="ghost" size="sm" onClick={onCancel}>Cancel</Button>
        <Button type="submit" size="sm" disabled={!from || !to || !!error}>Apply</Button>
      </div>
    </form>
  );
}

function minDay(a: string, b: string): string {
  return a < b ? a : b;
}
