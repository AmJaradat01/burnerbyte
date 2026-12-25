import { describe, it, expect, afterEach } from "vitest";
import { render, screen } from "@testing-library/react";
import { OfflineBanner } from "./offline-banner";
import { useAuthStore } from "@/stores/auth-store";

describe("OfflineBanner", () => {
  afterEach(() => useAuthStore.setState({ reconnecting: false }));

  it("renders nothing while online and connected", () => {
    const { container } = render(<OfflineBanner />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows the reconnecting notice on the opaque warning tint, with an icon", () => {
    useAuthStore.setState({ reconnecting: true });
    render(<OfflineBanner />);
    const banner = screen.getByRole("status");
    expect(banner).toHaveTextContent("Reconnecting to the server");
    expect(banner.className).toContain("bg-warning-tint");
    expect(banner.className).toContain("text-warning-foreground");
    expect(banner.className).not.toMatch(/amber/);
    expect(banner.querySelector("svg[aria-hidden='true']")).not.toBeNull();
  });
});
