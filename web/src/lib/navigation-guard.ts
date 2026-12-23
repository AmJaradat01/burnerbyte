/**
 * One place that in-app navigation asks before it leaves the current view.
 *
 * A page with unsaved changes (see UnsavedChangesProvider) registers a guard
 * while it is mounted. Navigation code in the shell (command palette,
 * notifications, organization switcher, empty and not-found states) runs its
 * navigation through `guardNavigation`, usually via `useGuardedRouter`, so the
 * page can ask the user first. With no guard registered, or nothing unsaved,
 * the navigation runs straight away.
 */

export interface GuardOptions {
  /**
   * Leave without asking: the unsaved changes are dropped (for example after
   * the organization itself was deleted, when there is nothing left to save).
   */
  discard?: boolean;
}

export type NavigationGuard = (proceed: () => void, options: GuardOptions) => void;

let current: NavigationGuard | null = null;

/** Registers the page's guard; returns the function that removes it again. */
export function setNavigationGuard(guard: NavigationGuard): () => void {
  current = guard;
  return () => {
    if (current === guard) current = null;
  };
}

/** Runs `proceed` once the current page, if it guards anything, lets it. */
export function guardNavigation(proceed: () => void, options: GuardOptions = {}): void {
  if (current) current(proceed, options);
  else proceed();
}
