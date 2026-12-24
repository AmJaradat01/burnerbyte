import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, render, screen, fireEvent, waitFor } from "@testing-library/react";
import { useState } from "react";

const nav = vi.hoisted(() => ({
  params: new URLSearchParams(),
  push: vi.fn(),
  replace: vi.fn(),
}));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: nav.push, replace: nav.replace, prefetch: vi.fn(), back: vi.fn() }),
  useSearchParams: () => nav.params,
  usePathname: () => "/settings",
}));

import { useSettingsSection } from "./use-settings-section";
import { UnsavedChangesProvider, useUnsavedChanges } from "@/components/settings/unsaved-changes";
import { visibleSections, type SettingsSectionKey } from "@/components/settings/settings-sections";

const ALL = visibleSections({ hasOrg: true, isSysAdmin: true });
const ORG_ADMIN = visibleSections({ hasOrg: true, isSysAdmin: false });

/** A form whose dirty flag the test flips, standing in for a section's form. */
function DirtyForm() {
  const [dirty, setDirty] = useState(false);
  useUnsavedChanges(dirty);
  return <button onClick={() => setDirty((d) => !d)}>{dirty ? "make clean" : "make dirty"}</button>;
}

function Harness({ sections = ALL }: { sections?: typeof ALL }) {
  const { active, select } = useSettingsSection(sections);
  return (
    <div>
      <p data-testid="active">{active}</p>
      {sections.map((s) => (
        <button key={s.key} onClick={() => select(s.key as SettingsSectionKey)}>go {s.key}</button>
      ))}
      {/* Keyed by section, so it unmounts with the section like a real form. */}
      <DirtyForm key={active ?? "none"} />
    </div>
  );
}

function renderHarness(sections = ALL) {
  const ui = () => (
    <UnsavedChangesProvider>
      <Harness sections={sections} />
    </UnsavedChangesProvider>
  );
  const r = render(ui());
  return { ...r, rerenderSame: () => r.rerender(ui()) };
}

/** Simulates browser back/forward: the URL changes without our router call. */
function setUrl(search: string) {
  nav.params = new URLSearchParams(search);
}

describe("useSettingsSection", () => {
  beforeEach(() => {
    nav.params = new URLSearchParams();
    nav.push.mockReset();
    nav.replace.mockReset();
    window.history.replaceState(null, "", "/settings");
  });

  it("opens the section named in the URL, so it survives a reload", () => {
    setUrl("section=sso");
    renderHarness();
    expect(screen.getByTestId("active")).toHaveTextContent("sso");
  });

  it("falls back to the default when the URL names a section the viewer may not open", () => {
    setUrl("section=system");
    renderHarness(ORG_ADMIN);
    expect(screen.getByTestId("active")).toHaveTextContent("general");
  });

  it("switching section pushes a history entry with ?section=", () => {
    renderHarness();
    fireEvent.click(screen.getByText("go roles"));
    expect(nav.push).toHaveBeenCalledWith("/settings?section=roles", { scroll: false });
    expect(screen.getByTestId("active")).toHaveTextContent("roles");
  });

  it("follows the URL on back/forward when nothing is dirty", () => {
    setUrl("section=sso");
    const { rerenderSame } = renderHarness();
    setUrl("section=users");
    rerenderSame();
    expect(screen.getByTestId("active")).toHaveTextContent("users");
    expect(screen.queryByText("Discard unsaved changes?")).not.toBeInTheDocument();
  });

  it("asks before switching away from a dirty form, and stays on Keep editing", () => {
    renderHarness();
    fireEvent.click(screen.getByText("make dirty"));
    fireEvent.click(screen.getByText("go sso"));
    expect(screen.getByText("Discard unsaved changes?")).toBeInTheDocument();
    expect(nav.push).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Keep editing" }));
    expect(nav.push).not.toHaveBeenCalled();
    expect(screen.getByTestId("active")).toHaveTextContent("general");
    // The form kept its state.
    expect(screen.getByText("make clean")).toBeInTheDocument();
  });

  it("switches after the user discards", async () => {
    renderHarness();
    fireEvent.click(screen.getByText("make dirty"));
    fireEvent.click(screen.getByText("go sso"));
    fireEvent.click(screen.getByRole("button", { name: "Discard changes" }));
    // The switch waits for the Back-button hold to be released.
    await waitFor(() => expect(nav.push).toHaveBeenCalledWith("/settings?section=sso", { scroll: false }));
    expect(screen.getByTestId("active")).toHaveTextContent("sso");
  });

  it("holds a back/forward step while a form is dirty, and restores the URL on Keep editing", () => {
    setUrl("section=sso");
    const { rerenderSame } = renderHarness();
    fireEvent.click(screen.getByText("make dirty"));

    setUrl("section=general"); // browser back
    rerenderSame();
    expect(screen.getByText("Discard unsaved changes?")).toBeInTheDocument();
    // The dirty section is still shown, with its edits.
    expect(screen.getByTestId("active")).toHaveTextContent("sso");
    expect(screen.getByText("make clean")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Keep editing" }));
    expect(nav.replace).toHaveBeenCalledWith("/settings?section=sso", { scroll: false });
    expect(screen.getByTestId("active")).toHaveTextContent("sso");
  });

  it("applies a held back/forward step once the user discards", async () => {
    setUrl("section=sso");
    const { rerenderSame } = renderHarness();
    fireEvent.click(screen.getByText("make dirty"));
    setUrl("section=general");
    rerenderSame();
    fireEvent.click(screen.getByRole("button", { name: "Discard changes" }));
    await waitFor(() => expect(screen.getByTestId("active")).toHaveTextContent("general"));
    expect(nav.replace).not.toHaveBeenCalled();
  });

  it("turns a #section fragment into ?section=", () => {
    window.history.replaceState(null, "", "/settings#sso");
    renderHarness();
    expect(nav.replace).toHaveBeenCalledWith("/settings?section=sso", { scroll: false });
  });

  it("accepts the old #overview fragment as System", () => {
    window.history.replaceState(null, "", "/settings#overview");
    renderHarness();
    expect(nav.replace).toHaveBeenCalledWith("/settings?section=system", { scroll: false });
  });

  it("does not ask when the form was dirty but is clean again", () => {
    renderHarness();
    fireEvent.click(screen.getByText("make dirty"));
    fireEvent.click(screen.getByText("make clean"));
    act(() => { fireEvent.click(screen.getByText("go users")); });
    expect(screen.queryByText("Discard unsaved changes?")).not.toBeInTheDocument();
    expect(nav.push).toHaveBeenCalledWith("/settings?section=users", { scroll: false });
  });
});
