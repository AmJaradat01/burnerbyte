import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, waitFor } from "@testing-library/react";

const nav = vi.hoisted(() => ({ replace: vi.fn() }));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: nav.replace, prefetch: vi.fn(), back: vi.fn() }),
}));

import StorageSettingsRedirect from "./page";

describe("/settings/storage", () => {
  beforeEach(() => vi.clearAllMocks());

  it("forwards an old link to the storage section", async () => {
    window.history.replaceState(null, "", "/settings/storage");
    render(<StorageSettingsRedirect />);
    await waitFor(() => expect(nav.replace).toHaveBeenCalledWith("/settings?section=storage"));
  });

  it("passes a re-authentication outcome on to the section", async () => {
    window.history.replaceState(null, "", "/settings/storage?reauth=ok");
    render(<StorageSettingsRedirect />);
    await waitFor(() => expect(nav.replace).toHaveBeenCalledWith("/settings?reauth=ok&section=storage"));
  });
});
