"use client";

import { useEffect, useState, useCallback, useRef } from "react";

/**
 * A shortcut handler. Return false when the key was not acted on (nothing to
 * move to, nothing to close) so the event keeps its default behaviour —
 * e.g. ArrowDown still scrolls the page.
 */
type ShortcutHandler = () => void | boolean;

interface ShortcutMap {
  [key: string]: ShortcutHandler;
}

// Something that owns the keyboard while it is open: a modal dialog, an
// alert dialog or an open menu / listbox (Radix renders these with roles).
const KEYBOARD_OWNER_SELECTOR = [
  '[role="dialog"][aria-modal="true"]',
  '[role="alertdialog"]',
  '[role="menu"]',
  '[role="listbox"]',
].join(", ");

const EDITABLE_SELECTOR = [
  "input",
  "textarea",
  "select",
  '[contenteditable]:not([contenteditable="false"])',
  '[role="textbox"]',
  '[role="combobox"]',
  '[role="searchbox"]',
  '[role="spinbutton"]',
  '[role="slider"]',
].join(", ");

/**
 * Whether a global (page-level) shortcut must leave this key event alone.
 * Shared by every page-level key handler so they all agree on when the
 * keyboard belongs to something else.
 */
export function shouldIgnoreShortcut(e: KeyboardEvent): boolean {
  if (e.defaultPrevented || e.isComposing) return true;
  if (e.metaKey || e.ctrlKey || e.altKey) return true;
  // Shift is part of printable shortcuts ("?"), but Shift+Arrow / Shift+Tab
  // and friends are selection and focus gestures, not ours.
  if (e.shiftKey && e.key.length > 1) return true;

  const target = e.target instanceof Element ? e.target : null;
  if (target) {
    if (target.closest(EDITABLE_SELECTOR)) return true;
    if ((target as HTMLElement).isContentEditable) return true;
    if (target.closest(KEYBOARD_OWNER_SELECTOR)) return true;
  }
  // Focus can sit on <body> while a modal is open (e.g. after a click on its
  // overlay); the open dialog or menu still owns the keyboard.
  if (typeof document !== "undefined" && document.querySelector(KEYBOARD_OWNER_SELECTOR)) return true;
  return false;
}

export function useKeyboardShortcuts(shortcuts: ShortcutMap) {
  // Keep the latest map in a ref so the keydown listener is registered once
  // instead of re-attached on every render when callers pass an inline object.
  const shortcutsRef = useRef(shortcuts);
  useEffect(() => { shortcutsRef.current = shortcuts; });

  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (shouldIgnoreShortcut(e)) return;
      const fn = shortcutsRef.current[e.key];
      if (!fn) return;
      // Only claim the key when the shortcut actually did something.
      if (fn() !== false) e.preventDefault();
    };
    window.addEventListener("keydown", handler);
    return () => window.removeEventListener("keydown", handler);
  }, []);
}

export function useShortcutHelp() {
  const [open, setOpen] = useState(false);
  const toggle = useCallback(() => setOpen((v) => !v), []);
  return { open, setOpen, toggle };
}
