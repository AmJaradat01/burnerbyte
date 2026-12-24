import { describe, it, expect, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { UserRow } from "./user-row";
import { UserAdminControls, UserDangerActions } from "./user-detail-sections";
import { OWNER_DELETE_REASON, OWNER_DEMOTE_REASON, type MergedUser } from "./user-model";
import type { UserEditForm } from "@/lib/user-edit";

const u = { id: "o", email: "owner@acme.test", display_name: "Olive", is_system_admin: true, email_verified: true, created_at: "2026-12-01T00:00:00Z", org_role: "owner" } as MergedUser;
const actions = { onChangeRole: vi.fn(), onDeactivate: vi.fn(), onForceLogout: vi.fn(), onDelete: vi.fn() };

function row(isPlatformOwner: boolean) {
  return render(
    <table><tbody>
      <UserRow user={u} isYou={false} isPlatformOwner={isPlatformOwner} isAdmin canManageMembers={false} canDeactivate={false} orgRoles={[]} actions={actions} />
    </tbody></table>,
  );
}

describe("the platform owner in the users list", () => {
  it("is labelled, and cannot be deleted, with the reason", () => {
    row(true);
    expect(screen.getByText("Owner")).toBeInTheDocument();
    const del = screen.getByRole("button", { name: /Delete user \(unavailable/ });
    expect(del).toBeDisabled();
    expect(del.closest("[title]")).toHaveAttribute("title", OWNER_DELETE_REASON);
  });

  it("any other admin can be deleted", () => {
    row(false);
    expect(screen.queryByText("Owner")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete user" })).toBeEnabled();
  });

  it("the details keep the owner a system admin and undeletable, saying why", () => {
    const form = { emailVerified: true, isSystemAdmin: true, authMethodLock: "any", maxSessions: "" } as UserEditForm;
    render(<>
      <UserAdminControls form={form} setField={vi.fn()} isYou={false} isPlatformOwner sessionsError={null} />
      <UserDangerActions user={u} isPlatformOwner onForceLogout={vi.fn()} onDelete={vi.fn()} />
    </>);
    expect(screen.getByRole("switch", { name: "System admin" })).toBeDisabled();
    expect(screen.getByText(OWNER_DEMOTE_REASON)).toBeInTheDocument();
    const del = screen.getByRole("button", { name: /Delete User/ });
    expect(del).toBeDisabled();
    expect(del).toHaveAccessibleDescription(OWNER_DELETE_REASON);
  });
});
