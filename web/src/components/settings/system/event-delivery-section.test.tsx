import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithClient } from "@/test/query";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

import { api } from "@/lib/api";
import { EventDeliverySection } from "./event-delivery-section";

const get = api.get as unknown as ReturnType<typeof vi.fn>;
const post = api.post as unknown as ReturnType<typeof vi.fn>;
const del = api.del as unknown as ReturnType<typeof vi.fn>;

const deadEvent = {
  id: "0b6c2a1e-1111-4222-8333-944455556666",
  event: "email.received",
  aggregate_id: "9d1e2f3a-1111-4222-8333-944455556666",
  org_id: "7a7a7a7a-1111-4222-8333-944455556666",
  org_name: "Acme",
  pending: ["webhook", "realtime"],
  status: "dead",
  attempts: 14,
  next_attempt_at: new Date().toISOString(),
  last_error: "realtime: redis: connection refused",
  created_at: new Date(Date.now() - 26 * 3600_000).toISOString(),
};

function serve(dead: object[], counts = { pending: 2, overdue: 0, dead: dead.length }) {
  get.mockImplementation(async (path: string) => {
    if (path === "/admin/outbox") return counts;
    if (path.startsWith("/admin/outbox/dead")) {
      return { data: dead, total: dead.length, page: 1, per_page: 10, total_pages: 1 };
    }
    throw new Error("unexpected " + path);
  });
}

describe("EventDeliverySection", () => {
  beforeEach(() => {
    get.mockReset();
    post.mockReset();
    del.mockReset();
  });

  it("shows a healthy outbox with nothing undelivered", async () => {
    serve([]);
    renderWithClient(<EventDeliverySection />);
    const region = screen.getByRole("region", { name: "Event delivery" });
    expect(await within(region).findByText("Every event is delivered")).toBeInTheDocument();
    expect(await screen.findByText("No undelivered events")).toBeInTheDocument();
  });

  it("lists an undelivered event and retries it", async () => {
    serve([deadEvent]);
    post.mockResolvedValue({ ...deadEvent, status: "pending", attempts: 0 });
    renderWithClient(<EventDeliverySection />);
    expect(await screen.findByText("1 event could not be delivered and needs your attention")).toBeInTheDocument();
    const list = await screen.findByRole("list", { name: "Undelivered events" });
    expect(within(list).getByText("· Acme")).toBeInTheDocument();
    expect(within(list).getByText("Webhook")).toBeInTheDocument();
    expect(within(list).getByText("Live update")).toBeInTheDocument();
    expect(within(list).getByText("realtime: redis: connection refused")).toBeInTheDocument();

    await userEvent.click(within(list).getByRole("button", { name: /^Retry Email received event/ }));
    await waitFor(() => expect(post).toHaveBeenCalledWith(`/admin/outbox/${deadEvent.id}/retry`));
  });

  it("discards an event only after confirmation", async () => {
    serve([deadEvent]);
    del.mockResolvedValue(undefined);
    renderWithClient(<EventDeliverySection />);
    const list = await screen.findByRole("list", { name: "Undelivered events" });
    await userEvent.click(within(list).getByRole("button", { name: /^Discard Email received event/ }));
    expect(del).not.toHaveBeenCalled();
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/webhook, live update/)).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(del).toHaveBeenCalledWith(`/admin/outbox/${deadEvent.id}`));
  });

  it("shows an error with a retry when the status cannot load", async () => {
    get.mockRejectedValue(new Error("boom"));
    renderWithClient(<EventDeliverySection />);
    expect(await screen.findByText("Failed to load event delivery status")).toBeInTheDocument();
    expect(await screen.findByText("Failed to load undelivered events")).toBeInTheDocument();
  });
});
