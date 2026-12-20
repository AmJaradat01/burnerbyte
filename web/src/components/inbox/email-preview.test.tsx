import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { EmailPreview } from "./email-preview";
import type { Email } from "@/types";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

function email(over: Partial<Email> = {}): Email {
  return {
    id: "e1",
    inbox_id: "i1",
    from_address: "Sender <sender@example.com>",
    to_address: "me@example.com",
    subject: "Hello",
    body_text: "hello",
    body_html: '<p>Hi <a href="https://example.com/x">link</a> <img src="https://t.example/p.gif"></p>',
    headers: {},
    is_read: true,
    received_at: new Date().toISOString(),
    attachments: [],
    ...over,
  } as unknown as Email;
}

const handlers = { onBack: vi.fn(), onToggleRead: vi.fn(), onDelete: vi.fn() };

describe("EmailPreview HTML iframe", () => {
  it("sandboxes the message so links can open in a new tab but scripts cannot run", () => {
    render(<EmailPreview {...handlers} email={email()} />);
    const frame = screen.getByTitle("Email content");
    const tokens = (frame.getAttribute("sandbox") ?? "").split(/\s+/);
    expect(tokens).toEqual(expect.arrayContaining(["allow-popups", "allow-popups-to-escape-sandbox"]));
    expect(tokens).not.toContain("allow-scripts");
    expect(tokens).not.toContain("allow-same-origin");
    const doc = frame.getAttribute("srcdoc") ?? "";
    expect(doc).toContain('<base target="_blank">');
    expect(doc).toContain('rel="noopener noreferrer"');
  });

  it("offers Load images for remote content and switches the policy to https on opt-in", () => {
    render(<EmailPreview {...handlers} email={email({ body_html: '<img srcset="https://t.example/a.png 2x">' } as Partial<Email>)} />);
    expect(screen.getByText(/remote images blocked/i)).toBeInTheDocument();
    expect(screen.getByTitle("Email content").getAttribute("srcdoc")).toContain("img-src data:");
    fireEvent.click(screen.getByRole("button", { name: /load images/i }));
    expect(screen.queryByText(/remote images blocked/i)).not.toBeInTheDocument();
    expect(screen.getByTitle("Email content").getAttribute("srcdoc")).toContain("img-src https: data:");
  });

  it("explains that plain-http images stay blocked after opting in", () => {
    render(<EmailPreview {...handlers} email={email({ body_html: '<img src="http://t.example/p.gif">' } as Partial<Email>)} />);
    fireEvent.click(screen.getByRole("button", { name: /load images/i }));
    expect(screen.getByText(/insecure HTTP and stay blocked/i)).toBeInTheDocument();
  });
});
