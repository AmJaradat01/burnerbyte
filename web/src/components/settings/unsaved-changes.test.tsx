import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, render, screen, fireEvent, waitFor } from "@testing-library/react";
import { useState } from "react";

const nav = vi.hoisted(() => ({ push: vi.fn() }));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: nav.push, replace: vi.fn(), prefetch: vi.fn(), back: vi.fn() }),
}));

import { UnsavedChangesProvider, isLeavingLink, useUnsavedChanges } from "./unsaved-changes";
import { guardNavigation } from "@/lib/navigation-guard";
import { SENTINEL_KEY } from "@/lib/history-sentinel";

function Form({ initiallyDirty = false }: { initiallyDirty?: boolean }) {
  const [dirty, setDirty] = useState(initiallyDirty);
  useUnsavedChanges(dirty);
  return <button onClick={() => setDirty((d) => !d)}>toggle</button>;
}

function Page({ dirty, showForm = true }: { dirty: boolean; showForm?: boolean }) {
  return (
    <UnsavedChangesProvider>
      {showForm && <Form initiallyDirty={dirty} />}
      {/* A plain anchor: the guard intercepts clicks at the document, whatever renders the link. */}
      {/* eslint-disable-next-line @next/next/no-html-link-for-pages */}
      <a href="/domains">Domains</a>
      <a href="/settings?section=sso">Same page</a>
      <a href="https://example.com/docs" target="_blank" rel="noreferrer">Docs</a>
    </UnsavedChangesProvider>
  );
}

function fireBeforeUnload() {
  const e = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(e);
  return e;
}

describe("UnsavedChangesProvider", () => {
  beforeEach(() => {
    nav.push.mockReset();
    window.history.replaceState(null, "", "/settings");
  });

  it("lets the page unload when nothing is dirty", () => {
    render(<Page dirty={false} />);
    expect(fireBeforeUnload().defaultPrevented).toBe(false);
  });

  it("asks the browser to confirm reload or close while a form is dirty", () => {
    render(<Page dirty />);
    expect(fireBeforeUnload().defaultPrevented).toBe(true);
  });

  it("stops asking once the dirty form unmounts", () => {
    const { rerender } = render(<Page dirty />);
    rerender(<Page dirty showForm={false} />);
    expect(fireBeforeUnload().defaultPrevented).toBe(false);
  });

  it("holds an in-app link that leaves the page and navigates after Discard", async () => {
    render(<Page dirty />);
    const click = fireEvent.click(screen.getByText("Domains"));
    expect(click).toBe(false); // default prevented
    expect(screen.getByText("Discard unsaved changes?")).toBeInTheDocument();
    expect(nav.push).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Discard changes" }));
    // After the Back-button hold is released.
    await waitFor(() => expect(nav.push).toHaveBeenCalledWith("/domains"));
  });

  it("stays on the page when the user keeps editing", () => {
    render(<Page dirty />);
    fireEvent.click(screen.getByText("Domains"));
    fireEvent.click(screen.getByRole("button", { name: "Keep editing" }));
    expect(nav.push).not.toHaveBeenCalled();
    expect(fireBeforeUnload().defaultPrevented).toBe(true);
  });

  it("does not hold links when nothing is dirty, nor same-page or new-tab links", () => {
    render(<Page dirty={false} />);
    fireEvent.click(screen.getByText("Domains"));
    expect(screen.queryByText("Discard unsaved changes?")).not.toBeInTheDocument();
  });

  it("leaves same-page (section) and new-tab links alone even when dirty", () => {
    render(<Page dirty />);
    fireEvent.click(screen.getByText("Same page"));
    fireEvent.click(screen.getByText("Docs"));
    expect(screen.queryByText("Discard unsaved changes?")).not.toBeInTheDocument();
  });
});

describe("UnsavedChangesProvider: code-driven navigation and the Back button", () => {
  const settle = () => new Promise((r) => setTimeout(r, 30));
  const onSentinel = () => !!window.history.state?.[SENTINEL_KEY];
  let routerSaw: string[];
  const router = () => routerSaw.push(window.location.pathname);

  beforeEach(() => {
    nav.push.mockReset();
    window.history.replaceState(null, "", "/domains");
    window.history.pushState({ page: "settings" }, "", "/settings");
    routerSaw = [];
    window.addEventListener("popstate", router);
    return () => window.removeEventListener("popstate", router);
  });

  it("lets code-driven navigation through when nothing is dirty", () => {
    render(<Page dirty={false} />);
    const proceed = vi.fn();
    guardNavigation(proceed);
    expect(proceed).toHaveBeenCalledOnce();
    expect(onSentinel()).toBe(false);
  });

  it("asks before code-driven navigation while dirty, and goes on Discard", async () => {
    render(<Page dirty />);
    const proceed = vi.fn();
    act(() => guardNavigation(proceed));
    expect(screen.getByText("Discard unsaved changes?")).toBeInTheDocument();
    expect(proceed).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Discard changes" }));
    await waitFor(() => expect(proceed).toHaveBeenCalledOnce());
    // The Back-button hold is gone before the navigation runs.
    expect(onSentinel()).toBe(false);
    expect(routerSaw).toEqual([]);
  });

  it("keeps the page when the user keeps editing after code-driven navigation", async () => {
    render(<Page dirty />);
    const proceed = vi.fn();
    act(() => guardNavigation(proceed));
    fireEvent.click(screen.getByRole("button", { name: "Keep editing" }));
    await settle();
    expect(proceed).not.toHaveBeenCalled();
    expect(onSentinel()).toBe(true);
  });

  it("leaves without asking when told to discard", async () => {
    render(<Page dirty />);
    const proceed = vi.fn();
    guardNavigation(proceed, { discard: true });
    expect(screen.queryByText("Discard unsaved changes?")).not.toBeInTheDocument();
    await waitFor(() => expect(proceed).toHaveBeenCalledOnce());
    expect(fireBeforeUnload().defaultPrevented).toBe(false);
  });

  it("stops guarding once unmounted", () => {
    const { unmount } = render(<Page dirty />);
    unmount();
    const proceed = vi.fn();
    guardNavigation(proceed);
    expect(proceed).toHaveBeenCalledOnce();
  });

  it("holds the Back button only while a form is dirty", async () => {
    render(<Page dirty={false} />);
    await settle();
    expect(onSentinel()).toBe(false);
    fireEvent.click(screen.getByText("toggle")); // dirty
    await settle();
    expect(onSentinel()).toBe(true);
    fireEvent.click(screen.getByText("toggle")); // saved: clean again
    await settle();
    expect(onSentinel()).toBe(false);
    expect(window.location.pathname).toBe("/settings");
    expect(routerSaw).toEqual([]);
  });

  it("asks on Back while dirty; Keep editing holds the next Back too", async () => {
    render(<Page dirty />);
    await settle();
    window.history.back();
    await settle();
    expect(screen.getByText("Discard unsaved changes?")).toBeInTheDocument();
    expect(routerSaw).toEqual([]);
    fireEvent.click(screen.getByRole("button", { name: "Keep editing" }));
    await settle();
    expect(onSentinel()).toBe(true);
    window.history.back();
    await settle();
    expect(screen.getByText("Discard unsaved changes?")).toBeInTheDocument();
    expect(routerSaw).toEqual([]);
  });

  it("goes back on Discard after Back while dirty", async () => {
    render(<Page dirty />);
    await settle();
    window.history.back();
    await settle();
    fireEvent.click(screen.getByRole("button", { name: "Discard changes" }));
    await settle();
    expect(routerSaw).toEqual(["/domains"]);
    expect(window.location.pathname).toBe("/domains");
  });
});

describe("isLeavingLink", () => {
  const loc = new URL("http://localhost:3000/settings?section=general") as unknown as Location;
  const a = (href: string, attrs: Record<string, string> = {}) => {
    const el = document.createElement("a");
    el.setAttribute("href", href);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
    return el;
  };
  const click = (init: MouseEventInit = {}) => new MouseEvent("click", { button: 0, ...init });

  it("is true for another path or another origin", () => {
    expect(isLeavingLink(a("/domains"), click(), loc)).toBe(true);
    expect(isLeavingLink(a("https://example.com/"), click(), loc)).toBe(true);
  });

  it("is false for the same path, fragments, new tabs, downloads and modified clicks", () => {
    expect(isLeavingLink(a("/settings?section=sso"), click(), loc)).toBe(false);
    expect(isLeavingLink(a("#top"), click(), loc)).toBe(false);
    expect(isLeavingLink(a("/domains", { target: "_blank" }), click(), loc)).toBe(false);
    expect(isLeavingLink(a("/file.csv", { download: "" }), click(), loc)).toBe(false);
    expect(isLeavingLink(a("/domains"), click({ metaKey: true }), loc)).toBe(false);
    expect(isLeavingLink(a("/domains"), click({ button: 1 }), loc)).toBe(false);
  });
});
