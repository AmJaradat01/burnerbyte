import { toast } from "sonner";
import { deletionBlockers, describeDeletionBlockers } from "@/lib/account-deletion";
import { errorMessage } from "@/lib/errors";
import { describeDeactivation, type DeactivateResult } from "@/lib/member-actions";

/** Explains a failed admin deletion; a refusal for still holding a role
 *  nobody else does lists what to hand over first. */
export function toastDeleteUserError(err: unknown) {
  const blockers = deletionBlockers(err);
  if (blockers) {
    toast.error("This user can't be deleted yet", {
      description: describeDeletionBlockers(blockers, false).join(" "),
      duration: 10000,
    });
    return;
  }
  toast.error(errorMessage(err, "Failed to delete user"));
}

/** Reports what the server did with the user's sessions: revoked, kept
 *  because they still belong to another organization, or not revoked
 *  because revocation failed. Only the last is a warning. */
export function reportDeactivation(who: string, result: DeactivateResult) {
  const { level, title, description } = describeDeactivation(who, result);
  if (level === "success") {
    toast.success(title, { description });
    return;
  }
  toast.warning(title, { description, duration: 10000 });
}

/** A failed deactivation, with the server's reason (the last owner or the
 *  last lead of a team cannot be deactivated). */
export function toastDeactivateError(err: unknown) {
  toast.error(errorMessage(err, "Failed to deactivate user"));
}

/** The message of a failed request, or a fallback when it has none. */
export const failureText = (err: unknown, fallback: string) => (err instanceof Error ? err.message : fallback);
