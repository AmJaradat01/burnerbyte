"use client";

import { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { useRouter } from "next/navigation";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { TriangleExclamationPoint } from "lucide-react";
import { HistorySentinel } from "@/lib/history-sentinel";
import { setNavigationGuard } from "@/lib/navigation-guard";

interface UnsavedChangesContextValue {
  /** Marks one form (by id) dirty or clean. */
  setDirty: (id: string, dirty: boolean) => void;
  /** Whether any registered form has unsaved changes right now. */
  hasUnsavedChanges: () => boolean;
  /**
   * Runs `proceed` straight away when nothing is dirty; otherwise asks first
   * and runs it only if the user chooses to discard. `onStay` runs when they
   * keep editing instead.
   */
  confirmDiscard: (proceed: () => void, onStay?: () => void) => void;
}

interface PendingLeave {
  proceed: () => void;
  onStay?: () => void;
}

const UnsavedChangesContext = createContext<UnsavedChangesContextValue | null>(null);
// Whether the "Discard unsaved changes?" question is on screen. Kept apart
// from the guard's context so opening it re-renders only the forms that ask.
const AskingContext = createContext(false);

/**
 * Whether the page is asking the user to keep or discard their unsaved
 * changes. A form that saves by itself (autosave) holds its save meanwhile:
 * the user is being asked about exactly those changes, and saving them
 * behind the question would make "Discard changes" discard nothing.
 */
export function useLeaveQuestionOpen(): boolean {
  return useContext(AskingContext);
}

/**
 * Registers a form's dirty state with the nearest UnsavedChangesProvider.
 * Outside a provider it does nothing, so a form component can be used on any
 * page. The registration is dropped when the form unmounts.
 */
export function useUnsavedChanges(dirty: boolean) {
  const ctx = useContext(UnsavedChangesContext);
  const id = useId();
  const setDirty = ctx?.setDirty;
  useEffect(() => {
    if (!setDirty) return;
    setDirty(id, dirty);
    return () => setDirty(id, false);
  }, [setDirty, id, dirty]);
}

/** Access to the guard for navigation code (section switches). */
export function useUnsavedChangesGuard(): UnsavedChangesContextValue {
  const ctx = useContext(UnsavedChangesContext);
  if (!ctx) throw new Error("useUnsavedChangesGuard must be used inside UnsavedChangesProvider");
  return ctx;
}

/** The guard when inside an UnsavedChangesProvider, otherwise null (a dialog used on any page). */
export function useOptionalUnsavedChangesGuard(): UnsavedChangesContextValue | null {
  return useContext(UnsavedChangesContext);
}

/** Whether a click on this anchor would navigate away from the current page. */
export function isLeavingLink(anchor: HTMLAnchorElement, event: MouseEvent, current: Location): boolean {
  if (event.defaultPrevented || event.button !== 0) return false;
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return false;
  const target = anchor.getAttribute("target");
  if (target && target !== "_self") return false;
  if (anchor.hasAttribute("download")) return false;
  const href = anchor.getAttribute("href");
  if (!href || href.startsWith("#")) return false;
  const url = new URL(anchor.href, current.href);
  if (url.origin !== current.origin) return true;
  return url.pathname !== current.pathname;
}

/**
 * Tracks unsaved form changes for a page and protects them. While nothing is
 * dirty it does nothing; once a form is dirty:
 *  - `confirmDiscard` asks before an in-page switch (the section nav);
 *  - in-app links that leave the page are held until the user confirms;
 *  - navigation started in code anywhere in the app (command palette,
 *    notifications, organization switcher; see useGuardedRouter) asks first;
 *  - the browser's Back and Forward buttons ask first (see HistorySentinel);
 *  - reloading, closing the tab or following an external link triggers the
 *    browser's own "leave site?" prompt.
 * Saving (the form reports itself clean again) or discarding turns all of it
 * off and leaves browser history as it was.
 */
export function UnsavedChangesProvider({ children }: { children: ReactNode }) {
  const router = useRouter();
  const dirtyIds = useRef(new Set<string>());
  const [pending, setPendingState] = useState<PendingLeave | null>(null);
  // Mirrors `pending` so the dialog's close handlers see the current request
  // even when two of them fire in the same event (action click, then close).
  const pendingRef = useRef<PendingLeave | null>(null);
  const setPending = useCallback((p: PendingLeave | null) => {
    pendingRef.current = p;
    setPendingState(p);
  }, []);

  const sentinel = useRef<HistorySentinel | null>(null);

  const setDirty = useCallback((id: string, dirty: boolean) => {
    const before = dirtyIds.current.size;
    if (dirty) dirtyIds.current.add(id);
    else dirtyIds.current.delete(id);
    const after = dirtyIds.current.size;
    if (before === 0 && after > 0) void sentinel.current?.arm();
    else if (before > 0 && after === 0) void sentinel.current?.disarm();
  }, []);
  const hasUnsavedChanges = useCallback(() => dirtyIds.current.size > 0, []);
  const confirmDiscard = useCallback((proceed: () => void, onStay?: () => void) => {
    if (dirtyIds.current.size === 0) proceed();
    else setPending({ proceed, onStay });
  }, [setPending]);

  // Drops the edits and the Back-button hold, then leaves.
  const discardAndProceed = useCallback((proceed: () => void) => {
    dirtyIds.current.clear();
    const release = sentinel.current?.disarm() ?? Promise.resolve();
    void release.then(proceed);
  }, []);

  useEffect(() => {
    const s = new HistorySentinel(window, ({ proceed, stay }) => {
      if (dirtyIds.current.size === 0) proceed();
      else setPending({ proceed, onStay: stay });
    });
    sentinel.current = s;
    s.start();
    if (dirtyIds.current.size > 0) void s.arm();
    const unregister = setNavigationGuard((proceed, { discard }) => {
      if (discard) discardAndProceed(proceed);
      else confirmDiscard(proceed);
    });
    return () => {
      unregister();
      s.stop();
      sentinel.current = null;
    };
  }, [confirmDiscard, discardAndProceed, setPending]);

  useEffect(() => {
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      if (dirtyIds.current.size === 0) return;
      e.preventDefault();
      // Older browsers need returnValue set to show the prompt.
      e.returnValue = "";
    };
    const onClick = (e: MouseEvent) => {
      if (dirtyIds.current.size === 0) return;
      const anchor = (e.target as Element | null)?.closest?.("a");
      if (!anchor || !isLeavingLink(anchor, e, window.location)) return;
      const url = new URL(anchor.href, window.location.href);
      e.preventDefault();
      e.stopPropagation();
      setPending({
        proceed: () => {
          if (url.origin === window.location.origin) router.push(`${url.pathname}${url.search}${url.hash}`);
          else window.location.assign(url.href);
        },
      });
    };
    window.addEventListener("beforeunload", onBeforeUnload);
    // Capture phase on the document runs before React's own handlers (and so
    // before next/link navigates).
    document.addEventListener("click", onClick, true);
    return () => {
      window.removeEventListener("beforeunload", onBeforeUnload);
      document.removeEventListener("click", onClick, true);
    };
  }, [router, setPending]);

  const value = useMemo(() => ({ setDirty, hasUnsavedChanges, confirmDiscard }), [setDirty, hasUnsavedChanges, confirmDiscard]);

  const stay = () => {
    const p = pendingRef.current;
    if (!p) return;
    setPending(null);
    p.onStay?.();
  };
  const discard = () => {
    const p = pendingRef.current;
    setPending(null);
    // The forms being left unmount with the navigation; until then they would
    // still count as dirty and re-prompt.
    if (p) discardAndProceed(p.proceed);
    else dirtyIds.current.clear();
  };

  return (
    <UnsavedChangesContext.Provider value={value}>
      <AskingContext.Provider value={pending !== null}>{children}</AskingContext.Provider>
      <AlertDialog open={pending !== null} onOpenChange={(open) => { if (!open) stay(); }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle className="flex items-center gap-2">
              <TriangleExclamationPoint className="h-5 w-5 text-warning" aria-hidden="true" />
              Discard unsaved changes?
            </AlertDialogTitle>
            <AlertDialogDescription>
              You have changes on this page that have not been saved. If you leave now, they are lost.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel className="border">Keep editing</AlertDialogCancel>
            <AlertDialogAction onClick={discard} className="bg-destructive text-destructive-foreground hover:bg-destructive/90">
              Discard changes
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </UnsavedChangesContext.Provider>
  );
}
