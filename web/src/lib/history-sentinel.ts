/**
 * Holds the browser's Back and Forward buttons while a page has unsaved
 * changes.
 *
 * When armed, it pushes one extra history entry for the current URL (the
 * sentinel). Pressing Back then lands on the real entry underneath, which has
 * the same URL, so nothing on screen changes; the popstate is caught before
 * the router sees it and `onLeave` is asked what to do:
 *  - `stay` pushes the sentinel again, so the next Back is caught too;
 *  - `proceed` takes the step the user asked for (one more Back).
 * A jump of several entries at once (the Back button's history menu) is
 * caught the same way: `stay` returns to the sentinel and `proceed` lets the
 * router show the entry the browser already moved to.
 *
 * Disarming (the changes were saved or discarded) removes the sentinel again
 * with a Back of its own that the router never sees, so history is left as it
 * was. A sentinel left behind by a reload is removed on the next `start`.
 *
 * The popstate listener is registered for the capture phase on window, which
 * runs before the router's own listener, so a held step never reaches it.
 */

export const SENTINEL_KEY = "__bbUnsavedSentinel";

export interface LeaveRequest {
  /** Take the history step the user asked for. */
  proceed: () => void;
  /** Keep the page: undo the step and hold Back again. */
  stay: () => void;
}

interface NavigationLike {
  currentEntry?: { index: number } | null;
}

/** How long to wait for a popstate the sentinel caused before giving up on it. */
const SETTLE_MS = 1000;

export class HistorySentinel {
  private armed = false;
  private baseHref = "";
  private sentinelIndex: number | null = null;
  private sentinelState: Record<string, unknown> = {};
  private ignore = 0;
  private waiters: Array<() => void> = [];
  private queue: Promise<void> = Promise.resolve();
  private started = false;

  constructor(
    private readonly win: Window,
    private readonly onLeave: (request: LeaveRequest) => void,
  ) {}

  /** Whether the sentinel is the current history entry. */
  get isArmed(): boolean {
    return this.armed;
  }

  start(): void {
    if (this.started) return;
    this.started = true;
    this.win.addEventListener("popstate", this.onPopState, true);
    // A reload while armed leaves the sentinel as the current entry.
    if (this.isSentinelState(this.win.history.state)) {
      this.enqueue(() => this.stepBack());
    }
  }

  stop(): void {
    if (!this.started) return;
    this.started = false;
    this.win.removeEventListener("popstate", this.onPopState, true);
    // Whatever was waiting for a popstate will not get one from us now.
    this.waiters.splice(0).forEach((resolve) => resolve());
    this.ignore = 0;
  }

  /** Pushes the sentinel (once). Resolves when it is in place. */
  arm(): Promise<void> {
    return this.enqueue(async () => {
      if (this.armed || !this.started) return;
      this.pushSentinel();
    });
  }

  /** Removes the sentinel if it is there. Resolves once history is back as it was. */
  disarm(): Promise<void> {
    return this.enqueue(async () => {
      if (!this.armed) return;
      this.armed = false;
      if (this.isSentinelState(this.win.history.state)) await this.stepBack();
    });
  }

  private enqueue(op: () => Promise<void> | void): Promise<void> {
    const next = this.queue.then(op, op);
    this.queue = next.catch(() => undefined);
    return next;
  }

  private navigationIndex(): number | null {
    const nav = (this.win as unknown as { navigation?: NavigationLike }).navigation;
    const index = nav?.currentEntry?.index;
    return typeof index === "number" ? index : null;
  }

  private isSentinelState(state: unknown): boolean {
    return !!state && typeof state === "object" && SENTINEL_KEY in (state as Record<string, unknown>);
  }

  private pushSentinel(): void {
    const { history, location } = this.win;
    this.baseHref = location.href;
    // Keep the router's own state on the entry so that, should it ever see
    // this entry, it restores the same page.
    this.sentinelState = { ...(history.state ?? {}), [SENTINEL_KEY]: true };
    history.pushState(this.sentinelState, "", location.href);
    this.sentinelIndex = this.navigationIndex();
    this.armed = true;
  }

  /** A history step the router must not see; resolves when it has happened. */
  private traverse(step: () => void): Promise<void> {
    return new Promise((resolve) => {
      let done = false;
      const finish = () => {
        if (done) return;
        done = true;
        resolve();
      };
      this.ignore += 1;
      this.waiters.push(finish);
      step();
      // Should the browser not fire popstate (nothing to go back to), do not
      // hang: drop the expectation after a while.
      setTimeout(() => {
        if (done) return;
        const i = this.waiters.indexOf(finish);
        if (i >= 0) {
          this.waiters.splice(i, 1);
          this.ignore = Math.max(0, this.ignore - 1);
        }
        finish();
      }, SETTLE_MS);
    });
  }

  private stepBack(): Promise<void> {
    return this.traverse(() => this.win.history.back());
  }

  private readonly onPopState = (event: PopStateEvent) => {
    if (this.ignore > 0) {
      this.ignore -= 1;
      event.stopImmediatePropagation();
      this.waiters.shift()?.();
      return;
    }
    if (!this.armed) return;

    // The user left the sentinel. Hold the step until they decide.
    event.stopImmediatePropagation();
    this.armed = false;
    const index = this.navigationIndex();
    const atBase = this.win.location.href === this.baseHref
      && (index === null || this.sentinelIndex === null || index === this.sentinelIndex - 1);
    const sentinelIndex = this.sentinelIndex;
    const baseHref = this.baseHref;
    const sentinelState = this.sentinelState;
    const landedState = event.state;

    this.onLeave({
      stay: () => {
        void this.enqueue(async () => {
          if (atBase) {
            this.pushSentinel();
          } else if (index !== null && sentinelIndex !== null) {
            await this.traverse(() => this.win.history.go(sentinelIndex - index));
            this.armed = true;
          } else {
            // Without the Navigation API the distance is unknown: put the
            // page's URL back on top instead.
            this.win.history.pushState(sentinelState, "", baseHref);
            this.baseHref = baseHref;
            this.sentinelIndex = null;
            this.armed = true;
          }
        });
      },
      proceed: () => {
        if (atBase) {
          this.win.history.back();
        } else {
          // The browser already moved; let the router catch up.
          this.win.dispatchEvent(new PopStateEvent("popstate", { state: landedState }));
        }
      },
    });
  };
}
