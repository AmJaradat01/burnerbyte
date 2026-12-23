"use client";

import type { KeyboardEvent } from "react";
import { flushSync } from "react-dom";
import { cn } from "@/lib/utils";
import { addDays, addMonths, monthGrid } from "@/lib/analytics-range";

const WEEKDAYS = [
  ["Mo", "Monday"], ["Tu", "Tuesday"], ["We", "Wednesday"], ["Th", "Thursday"],
  ["Fr", "Friday"], ["Sa", "Saturday"], ["Su", "Sunday"],
] as const;

function longDate(iso: string): string {
  return new Intl.DateTimeFormat("en-US", { timeZone: "UTC", weekday: "long", month: "long", day: "numeric", year: "numeric" }).format(new Date(`${iso}T00:00:00Z`));
}

export function monthTitle(iso: string): string {
  return new Intl.DateTimeFormat("en-US", { timeZone: "UTC", month: "long", year: "numeric" }).format(new Date(`${iso}T00:00:00Z`));
}

export interface RangeCalendarProps {
  /** First day of the month to show. */
  month: string;
  from: string | null;
  to: string | null;
  /** Day under the pointer or keyboard focus while the end is being picked. */
  preview: string | null;
  focused: string;
  min: string | null;
  max: string;
  /** Days after this cannot end the range (the longest span from `from`). */
  maxEnd: string | null;
  onSelect: (day: string) => void;
  onFocus: (day: string) => void;
  onPreview: (day: string | null) => void;
}

/**
 * One month of the custom range picker: a grid of day buttons with a single
 * tab stop (the focused day). Arrow keys move by day and week, Home and End
 * to the start and end of the week, Page Up and Page Down by month; Enter
 * or Space picks the day. Days outside [min, max] are disabled.
 */
export function RangeCalendar({ month, from, to, preview, focused, min, max, maxEnd, onSelect, onFocus, onPreview }: RangeCalendarProps) {
  const weeks = monthGrid(month);
  const lo = from;
  const hi = to ?? (from && preview && preview >= from ? preview : null);

  const disabled = (day: string) =>
    day > max || (min !== null && day < min) || (from !== null && to === null && maxEnd !== null && day > maxEnd);

  const move = (day: string) => {
    let next = day;
    if (next > max) next = max;
    if (min && next < min) next = min;
    // Render the move (the day may be in another month) before the next
    // key arrives, then put focus on the new day's button.
    flushSync(() => {
      onFocus(next);
      if (from && !to) onPreview(next);
    });
    document.querySelector<HTMLButtonElement>(`[data-calendar-day="${next}"]`)?.focus();
  };

  const onKeyDown = (e: KeyboardEvent<HTMLButtonElement>, day: string) => {
    const weekday = (new Date(`${day}T00:00:00Z`).getUTCDay() + 6) % 7;
    const keys: Record<string, () => string> = {
      ArrowLeft: () => addDays(day, -1),
      ArrowRight: () => addDays(day, 1),
      ArrowUp: () => addDays(day, -7),
      ArrowDown: () => addDays(day, 7),
      Home: () => addDays(day, -weekday),
      End: () => addDays(day, 6 - weekday),
      PageUp: () => clampToMonth(addMonths(day, e.shiftKey ? -12 : -1), day),
      PageDown: () => clampToMonth(addMonths(day, e.shiftKey ? 12 : 1), day),
    };
    const fn = keys[e.key];
    if (fn) {
      e.preventDefault();
      move(fn());
    }
  };

  return (
    <table role="grid" aria-label={monthTitle(month)} className="border-collapse" onMouseLeave={() => onPreview(null)}>
      <thead>
        <tr>
          {WEEKDAYS.map(([short, long]) => (
            <th key={short} scope="col" abbr={long} className="h-8 w-9 text-center text-[11px] font-medium text-muted-foreground">
              {short}
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {weeks.map((week, wi) => (
          <tr key={wi}>
            {week.map((day, di) => {
              if (!day) return <td key={di} className="h-9 w-9" />;
              const isDisabled = disabled(day);
              const isStart = day === lo;
              const isEnd = hi !== null && day === hi;
              const inRange = lo !== null && hi !== null && day > lo && day < hi;
              const isToday = day === max;
              return (
                <td
                  key={di}
                  className={cn("h-9 w-9 p-0 text-center", (inRange || ((isStart || isEnd) && lo !== hi && hi !== null)) && "bg-primary/10",
                    isStart && hi !== null && lo !== hi && "rounded-l-md", isEnd && lo !== hi && "rounded-r-md")}
                  aria-selected={isStart || isEnd || inRange}
                  role="gridcell"
                >
                  <button
                    type="button"
                    data-calendar-day={day}
                    tabIndex={day === focused ? 0 : -1}
                    disabled={isDisabled}
                    aria-label={`${longDate(day)}${isToday ? ", today" : ""}${isStart ? ", range start" : ""}${isEnd ? ", range end" : ""}`}
                    aria-pressed={isStart || isEnd}
                    onClick={() => onSelect(day)}
                    onMouseEnter={() => { if (from && !to && !isDisabled) onPreview(day); }}
                    onFocus={() => { if (day !== focused) onFocus(day); }}
                    onKeyDown={(e) => onKeyDown(e, day)}
                    className={cn(
                      "h-9 w-9 rounded-md text-sm tabular-nums outline-none transition-colors",
                      "focus-visible:ring-[3px] focus-visible:ring-ring/50",
                      "disabled:cursor-not-allowed disabled:text-muted-foreground/40",
                      !isDisabled && !isStart && !isEnd && "hover:bg-accent",
                      (isStart || isEnd) && "bg-primary text-primary-foreground font-semibold",
                      isToday && !isStart && !isEnd && "font-semibold underline underline-offset-4",
                    )}
                  >
                    {Number(day.slice(8))}
                  </button>
                </td>
              );
            })}
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/** The same day of the month in target's month, or its last day. */
function clampToMonth(target: string, day: string): string {
  const want = Number(day.slice(8));
  const last = new Date(Date.UTC(Number(target.slice(0, 4)), Number(target.slice(5, 7)), 0)).getUTCDate();
  return `${target.slice(0, 8)}${String(Math.min(want, last)).padStart(2, "0")}`;
}
