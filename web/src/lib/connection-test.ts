import { ApiError } from "@/lib/api";

/** The outcome of a setup-wizard "Test Connection" call. */
export interface ConnectionTestResult {
  success: boolean;
  message: string;
  response_time: string;
  /**
   * The server would not test this host (it is on a private network and no
   * admin exists yet). The settings are fine to save; it is not a failure.
   */
  notTested?: boolean;
}

/** Turns a failed test request into a result the wizard can show. */
export function connectionTestResultFromError(err: unknown): ConnectionTestResult {
  if (err instanceof ApiError && (err.data as { code?: string } | undefined)?.code === "private_address") {
    return { success: false, notTested: true, message: err.message, response_time: "" };
  }
  return { success: false, message: err instanceof Error ? err.message : "Test failed", response_time: "" };
}
