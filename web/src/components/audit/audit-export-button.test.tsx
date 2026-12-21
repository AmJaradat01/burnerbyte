import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { screen, waitFor, fireEvent } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

const toastMock = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn() }));
vi.mock("sonner", () => ({ toast: toastMock }));
vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn() }, getAccessToken: vi.fn(() => "tok") };
});

import { api } from "@/lib/api";
import { AuditExportButton } from "./audit-export-button";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import type { User } from "@/types";

function choose(format: "CSV" | "JSON") {
  fireEvent.pointerDown(screen.getByRole("button", { name: /export/i }), { button: 0, ctrlKey: false });
  fireEvent.click(screen.getByRole("menuitem", { name: format }));
}

describe("AuditExportButton", () => {
  const fetchMock = vi.fn();
  beforeEach(() => {
    vi.stubGlobal("fetch", fetchMock);
    fetchMock.mockReset();
    Object.values(toastMock).forEach((f) => f.mockReset());
    (api.get as ReturnType<typeof vi.fn>).mockReset().mockResolvedValue({});
    URL.createObjectURL = vi.fn(() => "blob:x");
    URL.revokeObjectURL = vi.fn();
    useAuthStore.setState({ user: { id: "u", is_system_admin: false } as User });
    useOrgStore.setState({ permissions: ["org.audit.view", "org.audit.export"], roleLoaded: true });
  });
  afterEach(() => vi.unstubAllGlobals());

  it("is hidden without org.audit.export", () => {
    useOrgStore.setState({ permissions: ["org.audit.view"] });
    renderWithClient(<AuditExportButton orgId="o1" filters={{}} />);
    expect(screen.queryByRole("button", { name: /export/i })).toBeNull();
  });

  it("downloads with the filters and warns when the server truncated", async () => {
    fetchMock.mockResolvedValue(new Response("a,b\n", { status: 200, headers: { "X-Truncated": "true" } }));
    renderWithClient(<AuditExportButton orgId="o1" filters={{ action: "team.created" }} />);
    choose("CSV");
    await waitFor(() => expect(toastMock.warning).toHaveBeenCalled());
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toMatch(/\/orgs\/o1\/audit\/export\?format=csv&action=team.created$/);
    expect(init.headers).toEqual({ Authorization: "Bearer tok" });
  });

  it("refreshes the session once on 401 and retries", async () => {
    fetchMock
      .mockResolvedValueOnce(new Response("{}", { status: 401 }))
      .mockResolvedValueOnce(new Response("[]", { status: 200 }));
    renderWithClient(<AuditExportButton orgId="o1" filters={{}} />);
    choose("JSON");
    await waitFor(() => expect(toastMock.success).toHaveBeenCalledWith("Audit log exported as JSON"));
    expect(api.get).toHaveBeenCalledWith("/auth/me");
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("shows the server error", async () => {
    fetchMock.mockResolvedValue(new Response(JSON.stringify({ error: "forbidden" }), { status: 403 }));
    renderWithClient(<AuditExportButton orgId="o1" filters={{}} />);
    choose("CSV");
    await waitFor(() => expect(toastMock.error).toHaveBeenCalledWith("forbidden"));
  });
});
