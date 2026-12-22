import { describe, it, expect } from "vitest";
import { bulkInviteReasonLabel } from "./invite-results";

describe("bulkInviteReasonLabel", () => {
  it("explains that an existing pending invite was kept", () => {
    expect(bulkInviteReasonLabel("already_invited")).toMatch(/pending invite.*kept/);
    expect(bulkInviteReasonLabel("already_member")).toBe("already a member");
    expect(bulkInviteReasonLabel("duplicate_in_request")).toBe("listed more than once");
  });

  it("passes server messages through", () => {
    expect(bulkInviteReasonLabel("invalid email domain")).toBe("invalid email domain");
  });
});
