// Storage providers and the platform owner, through the real API: only the
// owner changes storage, every change re-verifies the password, the
// destructive ones need the name typed back, credentials never come back,
// internal endpoints are refused, and the owner role moves to another system
// admin with both of them emailed.
//
// The tests never make another provider active: the api and smtpd processes
// of the compose stack do not share a disk, and other tests store
// attachments meanwhile. Switching the active provider is covered by the Go
// handler tests against MinIO (internal/handler/storage_admin_integration_test.go).

import { test, expect, signIn, uid } from "../fixtures/test";
import { adminClient, adminCredentials } from "../fixtures/admin";
import { ApiError, call, login, register, type Client } from "../fixtures/api";
import { PASSWORD } from "../fixtures/env";
import { waitForMail } from "../fixtures/mailpit";

const BOOTSTRAP = "b0075742-0000-4000-8000-000000000001";

// One after another: the last test hands the owner role away for a while.
test.describe.configure({ mode: "serial" });

interface Provider {
  id: string;
  kind: string;
  name: string;
  active: boolean;
  managed_by_config: boolean;
  secret_set: string[];
  config: Record<string, unknown>;
}

async function status(p: Promise<unknown>): Promise<{ status: number; code?: string; body: Record<string, unknown> }> {
  try {
    await p;
    return { status: 200, body: {} };
  } catch (e) {
    if (!(e instanceof ApiError)) throw e;
    const body = (e.body ?? {}) as Record<string, unknown>;
    return { status: e.status, code: body.code as string | undefined, body };
  }
}

/** A registered account made a system admin by the owner. */
async function newSystemAdmin(owner: Client, label: string): Promise<{ id: string; email: string; client: Client }> {
  const email = `${label}-${uid()}@people.e2e.test`;
  const u = await register(email, `${label} ${uid()}`);
  await owner.patch(`/admin/users/${u.id}`, { is_system_admin: true });
  return { id: u.id, email, client: await login(email) };
}

test("storage: the owner manages providers; other admins only read", async () => {
  const owner = await adminClient();
  const { email: ownerEmail } = adminCredentials();

  // The account that completed the wizard is the owner.
  const me = await owner.get<{ owner: { email: string; assigned_via: string }; you_are_owner: boolean }>("/admin/storage/owner");
  expect(me.you_are_owner).toBe(true);
  expect(me.owner.email).toBe(ownerEmail);

  const { providers } = await owner.get<{ providers: Provider[] }>("/admin/storage/providers");
  const boot = providers.find((p) => p.id === BOOTSTRAP)!;
  expect(boot.managed_by_config).toBe(true);
  expect(providers.filter((p) => p.active)).toHaveLength(1);
  const kinds = await owner.get<{ kinds: { kind: string }[] }>("/admin/storage/kinds");
  expect(kinds.kinds.map((k) => k.kind)).toEqual(["minio", "local", "s3", "r2", "azure", "gcs"]);

  // Another system admin reads, and changes nothing.
  const other = await newSystemAdmin(owner, "storage-admin");
  const seen = await other.client.get<{ providers: Provider[] }>("/admin/storage/providers");
  expect(seen.providers.map((p) => p.id)).toContain(BOOTSTRAP);
  for (const attempt of [
    () => other.client.post("/admin/storage/providers", { kind: "local", name: "x", config: { path: "/tmp/x" }, password: PASSWORD }),
    () => other.client.post(`/admin/storage/providers/${BOOTSTRAP}/test`),
    () => other.client.post(`/admin/storage/providers/${BOOTSTRAP}/activate`, { confirm: boot.name, password: PASSWORD }),
    () => other.client.post("/admin/storage/owner/transfer", { user_id: other.id, confirm: other.email, password: PASSWORD }),
  ]) {
    expect(await status(attempt())).toMatchObject({ status: 403, code: "not_platform_owner" });
  }
  // A member is not even shown the list.
  const member = await login((await register(`storage-member-${uid()}@people.e2e.test`, "Member")).email);
  expect((await status(member.get("/admin/storage/providers"))).status).toBe(403);

  // The bundled storage passes the real write test.
  const test1 = await owner.post<{ ok: boolean; steps: { name: string; ok: boolean }[] }>(`/admin/storage/providers/${BOOTSTRAP}/test`);
  expect(test1.ok).toBe(true);
  expect(test1.steps.map((s) => s.name)).toEqual(["bucket", "put", "get", "list", "delete"]);
});

test("storage: changes re-verify the owner, need the name typed back, and refuse internal endpoints", async () => {
  const owner = await adminClient();
  const name = `Spare disk ${uid()}`;
  const input = { kind: "local", name, config: { path: `/tmp/bb-e2e-${uid()}` } };

  expect(await status(owner.post("/admin/storage/providers", input))).toMatchObject({ status: 400, code: "password_required" });
  expect((await status(owner.post("/admin/storage/providers", { ...input, password: "not-the-password" }))).status).toBe(403);
  const created = await owner.post<{ provider: Provider; test: { ok: boolean } }>("/admin/storage/providers", { ...input, password: PASSWORD });
  expect(created.test.ok).toBe(true);
  expect(created.provider.active).toBe(false);
  const id = created.provider.id;

  // Activation and removal need the provider's name typed back exactly.
  expect(
    await status(owner.post(`/admin/storage/providers/${id}/activate`, { confirm: name.toUpperCase(), password: PASSWORD })),
  ).toMatchObject({ status: 400, code: "confirmation_mismatch" });
  const active = await owner.get<{ providers: Provider[] }>("/admin/storage/providers");
  expect(active.providers.find((p) => p.active)!.id).not.toBe(id);

  // The active provider cannot be removed.
  const boot = active.providers.find((p) => p.id === BOOTSTRAP)!;
  if (boot.active) {
    const res = await call("DELETE", `/admin/storage/providers/${BOOTSTRAP}`, { confirm: boot.name, password: PASSWORD }, { token: owner.token }, [409]);
    expect((res.data as { code: string }).code).toBe("provider_active");
  }

  // Renaming re-verifies too, and keeps the settings.
  const renamed = await owner.patch<{ provider: Provider }>(`/admin/storage/providers/${id}`, { name: `${name} (old)`, password: PASSWORD });
  expect(renamed.provider.config.path).toBe(input.config.path);

  // An empty, inactive provider is removed.
  const wrong = await call("DELETE", `/admin/storage/providers/${id}`, { confirm: name, password: PASSWORD }, { token: owner.token }, [400]);
  expect((wrong.data as { code: string }).code).toBe("confirmation_mismatch");
  await call("DELETE", `/admin/storage/providers/${id}`, { confirm: `${name} (old)`, password: PASSWORD }, { token: owner.token }, [204]);
  expect((await status(owner.get(`/admin/storage/providers/${id}`))).status).toBe(404);

  // Internal addresses are refused before anything connects: loopback, the
  // cloud metadata service, and a private address not listed in
  // security.storage_allowed_cidrs.
  const secret = `e2e-secret-${uid()}`;
  for (const [kind, config] of [
    ["s3", { endpoint: "http://169.254.169.254", region: "us-east-1", bucket: "bbx", access_key_id: "AKIAE2E" }],
    ["minio", { endpoint: "127.0.0.1:9000", bucket: "bbx", access_key_id: "AKIAE2E" }],
    ["minio", { endpoint: "10.20.30.40:9000", bucket: "bbx", access_key_id: "AKIAE2E" }],
    ["gcs", { auth_mode: "none", endpoint: "http://localhost:4443", bucket: "bbx" }],
  ] as const) {
    const body = { kind, name: `Blocked ${uid()}`, config, secret: { secret_access_key: secret } };
    const tested = await status(owner.post("/admin/storage/providers/test", body));
    expect(tested.code, JSON.stringify(tested.body)).toBe("endpoint_blocked");
    expect(JSON.stringify(tested.body)).not.toContain(secret);
    expect((await status(owner.post("/admin/storage/providers", { ...body, password: PASSWORD }))).code).toBe("endpoint_blocked");
  }
  const after = JSON.stringify(await owner.get("/admin/storage/providers"));
  expect(after).not.toContain(secret);
  expect(after).not.toContain("Blocked");
});

test("storage: the owner role moves to another system admin and back, with both emailed", async ({ page }) => {
  const owner = await adminClient();
  const { email: ownerEmail } = adminCredentials();
  const next = await newSystemAdmin(owner, "next-owner");
  const before = await owner.get<{ owner: { user_id: string } }>("/admin/storage/owner");

  expect(
    await status(owner.post("/admin/storage/owner/transfer", { user_id: next.id, confirm: "someone@else.test", password: PASSWORD })),
  ).toMatchObject({ status: 400, code: "confirmation_mismatch" });
  expect(
    (await status(owner.post("/admin/storage/owner/transfer", { user_id: next.id, confirm: next.email, password: "wrong" }))).status,
  ).toBe(403);
  const moved = await owner.post<{ owner: { email: string; assigned_via: string } }>("/admin/storage/owner/transfer", {
    user_id: next.id,
    confirm: next.email.toUpperCase(),
    password: PASSWORD,
  });
  expect(moved.owner).toMatchObject({ email: next.email, assigned_via: "transfer" });

  try {
    await waitForMail(next.email, /platform owner/i);
    await waitForMail(ownerEmail, /platform owner/i);
    // The previous owner is now an ordinary system admin.
    expect(
      await status(owner.post(`/admin/storage/providers/${BOOTSTRAP}/test`)),
    ).toMatchObject({ status: 403, code: "not_platform_owner" });
    // The owner cannot be demoted or deleted while they hold the role.
    expect(await status(owner.patch(`/admin/users/${next.id}`, { is_system_admin: false }))).toMatchObject({
      status: 409,
      code: "platform_owner",
    });

    // Settings shows the storage summary to every system admin.
    await signIn(page.context(), next.email);
    await page.goto("/settings?section=system");
    await expect(page.getByText("Only the platform owner can change storage providers.")).toBeVisible();
    await page.getByRole("button", { name: "Test Connection", exact: true }).click();
    await expect(page.getByText(/^Connected to the active (minio|local) storage$/)).toBeVisible();
  } finally {
    // Hand it back so the rest of the suite runs as before.
    await next.client.post("/admin/storage/owner/transfer", {
      user_id: before.owner.user_id,
      confirm: ownerEmail,
      password: PASSWORD,
    });
  }
  const finalOwner = await owner.get<{ you_are_owner: boolean }>("/admin/storage/owner");
  expect(finalOwner.you_are_owner).toBe(true);
});
