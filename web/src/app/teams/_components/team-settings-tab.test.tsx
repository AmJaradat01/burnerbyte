import { describe, it, expect, vi } from "vitest";
import { screen } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { TeamSettingsTab } from "./team-settings-tab";
import type { Team } from "@/types";

const team = {
  id: "t1",
  org_id: "o1",
  name: "Platform",
  slug: "platform",
  settings: { attachments_enabled: "disabled" },
} as Team;

function render(canEditAttachments: boolean) {
  renderWithClient(
    <TeamSettingsTab
      orgId="o1"
      team={team}
      canEdit
      canEditAttachments={canEditAttachments}
      canArchive={false}
      canDelete={false}
      canTransfer={false}
      onChanged={() => {}}
      onGone={() => {}}
    />,
  );
}

describe("TeamSettingsTab attachments", () => {
  it("lets an org admin (org.domains.manage) change the team's attachment policy", () => {
    render(true);
    const select = screen.getByRole("combobox", { name: "Attachments" });
    expect(select).not.toBeDisabled();
    expect(select).toHaveTextContent("Disabled");
    expect(screen.queryByText(/Set by org admins/)).toBeNull();
  });

  it("shows a team lead the policy read-only", () => {
    render(false);
    const select = screen.getByRole("combobox", { name: "Attachments" });
    expect(select).toBeDisabled();
    expect(select).toHaveTextContent("Disabled");
    expect(screen.getByText(/Set by org admins/)).toBeInTheDocument();
  });
});
