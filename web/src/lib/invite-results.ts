/** Human-readable text for a bulk-invite skip or failure reason. */
export function bulkInviteReasonLabel(reason: string): string {
  switch (reason) {
    case "already_invited":
      return "already has a pending invite to this organization (kept as is; resend or revoke it)";
    case "already_member":
      return "already a member";
    case "duplicate_in_request":
      return "listed more than once";
    default:
      return reason;
  }
}
