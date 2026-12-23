import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock("@/lib/clipboard", () => ({ copyToClipboard: vi.fn() }));

import { toast } from "sonner";
import { copyToClipboard } from "@/lib/clipboard";
import { WebhookSecretReveal } from "./webhook-secret-reveal";
import { RawKeyDisplay } from "@/components/api-keys/raw-key-display";

describe("one-time secret displays", () => {
  beforeEach(() => vi.clearAllMocks());

  it("webhook secret: warns, copies on click, shows the guidance and finishes with Done", () => {
    const onDone = vi.fn();
    render(<WebhookSecretReveal secret="whsec_abc" onDone={onDone}><p>Update your receiver now.</p></WebhookSecretReveal>);
    expect(screen.getByText("Copy this signing secret now. It won't be shown again.")).toBeInTheDocument();
    expect(screen.getByText("Update your receiver now.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "whsec_abc" }));
    expect(copyToClipboard).toHaveBeenCalledWith("whsec_abc");
    expect(toast.success).toHaveBeenCalledWith("Secret copied");
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(onDone).toHaveBeenCalled();
  });

  it("API key: copies with its own message", () => {
    render(<RawKeyDisplay rawKey="bb_123" onDone={() => {}} />);
    expect(screen.getByText("Copy this key now — it won't be shown again.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "bb_123" }));
    expect(copyToClipboard).toHaveBeenCalledWith("bb_123");
    expect(toast.success).toHaveBeenCalledWith("API key copied");
  });
});
