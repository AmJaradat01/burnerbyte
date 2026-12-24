import { describe, it, expect, vi, beforeEach } from "vitest";
import { useEffect } from "react";
import { render, screen, waitFor, fireEvent } from "@testing-library/react";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn() } };
});

import { api, ApiError } from "@/lib/api";
import { SetupStorageStep, useSetupStorage, type SetupStorageState } from "./storage-step";

const mocked = api as unknown as Record<"get" | "post", ReturnType<typeof vi.fn>>;
const OK = { success: true, message: "Connected", kind: "s3", response_time: "40ms", steps: ["bucket", "put", "get", "list", "delete"].map((name) => ({ name, ok: true, duration_ms: 5 })) };

// The latest state of the step, for assertions on what the wizard reads.
const box: { current?: SetupStorageState } = {};
function Harness() {
  const s = useSetupStorage();
  useEffect(() => {
    box.current = s;
  });
  return <SetupStorageStep s={s} />;
}

describe("setup wizard storage step", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocked.get.mockResolvedValue({
      bundled: { kind: "minio", endpoint_configured: true },
      kinds: [
        { kind: "minio", label: "MinIO", description: "A MinIO server", required: [], optional: [], auth_modes: [], signed_links: true },
        { kind: "s3", label: "Amazon S3", description: "An AWS S3 bucket.", required: [], optional: [], auth_modes: [], signed_links: true },
      ],
    });
  });

  it("preselects the bundled MinIO, which can be used without a test", async () => {
    render(<Harness />);
    expect(await screen.findByRole("radio", { name: /Bundled MinIO/ })).toBeChecked();
    expect(mocked.get).toHaveBeenCalledWith("/setup/storage/kinds");
    expect(box.current!.ready).toBe(true);
    expect(box.current!.payload()).toEqual({ kind: "bundled" });
    expect(screen.getByText(/platform owner/)).toBeInTheDocument();

    mocked.post.mockResolvedValue({ ...OK, kind: "minio" });
    fireEvent.click(screen.getByRole("button", { name: "Test connection" }));
    await screen.findByText("Connection test passed");
    expect(mocked.post).toHaveBeenCalledWith("/setup/test-storage", { kind: "bundled" });
  });

  it("holds another provider until a test of its exact settings passes", async () => {
    render(<Harness />);
    fireEvent.click(await screen.findByRole("radio", { name: /Amazon S3/ }));
    expect(box.current!.ready).toBe(false);
    fireEvent.change(screen.getByLabelText("Bucket"), { target: { value: "mail" } });
    fireEvent.change(screen.getByLabelText("Access key ID"), { target: { value: "AKIA" } });
    fireEvent.change(screen.getByLabelText("Secret access key"), { target: { value: "sekret" } });
    mocked.post.mockResolvedValue(OK);
    fireEvent.click(screen.getByRole("button", { name: "Test connection" }));
    await screen.findByText("Connection test passed");
    expect(mocked.post).toHaveBeenCalledWith("/setup/test-storage", {
      kind: "s3", name: "", config: { auth_mode: "access_key", region: "us-east-1", bucket: "mail", access_key_id: "AKIA" }, secret: { secret_access_key: "sekret" },
    });
    await waitFor(() => expect(box.current!.ready).toBe(true));
    expect(box.current!.summary).toBe("Amazon S3 — mail · us-east-1");

    fireEvent.change(screen.getByLabelText("Bucket"), { target: { value: "mail2" } });
    expect(box.current!.ready).toBe(false);
    expect(screen.getByText(/settings changed since the last test/)).toBeInTheDocument();
  });

  it("explains a refused endpoint and a failed test", async () => {
    render(<Harness />);
    fireEvent.click(await screen.findByRole("radio", { name: /Amazon S3/ }));
    fireEvent.change(screen.getByLabelText("Bucket"), { target: { value: "mail" } });
    fireEvent.change(screen.getByLabelText("Access key ID"), { target: { value: "AKIA" } });
    fireEvent.change(screen.getByLabelText("Secret access key"), { target: { value: "sekret" } });
    mocked.post.mockRejectedValueOnce(new ApiError("private", 400, { code: "private_address" }));
    fireEvent.click(screen.getByRole("button", { name: "Test connection" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/internal address/);

    mocked.post.mockResolvedValueOnce({ success: false, message: "The put step failed: denied", kind: "s3", response_time: "1ms", steps: [{ name: "bucket", ok: true, duration_ms: 1 }, { name: "put", ok: false, duration_ms: 1, error: "denied" }] });
    fireEvent.click(screen.getByRole("button", { name: "Test connection" }));
    expect(await screen.findByText("Connection test failed")).toBeInTheDocument();
    expect(box.current!.ready).toBe(false);
  });
});
