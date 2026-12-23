import fs from "node:fs";
import path from "node:path";
import { Client, login } from "./api";

/** Written by the setup project once the wizard has created the platform owner. */
export const ADMIN_FILE = path.join(__dirname, "..", ".auth", "admin.json");

export interface AdminCredentials {
  email: string;
  password: string;
  displayName: string;
  orgName: string;
  domain: string;
}

export function adminCredentials(): AdminCredentials {
  if (!fs.existsSync(ADMIN_FILE)) {
    throw new Error(`${ADMIN_FILE} is missing: the setup project must run first (it is a dependency of every project)`);
  }
  return JSON.parse(fs.readFileSync(ADMIN_FILE, "utf8")) as AdminCredentials;
}

let cached: { client: Client; at: number } | undefined;

/** An API session as the platform owner, reused within a worker while its
 *  access token is fresh (the default access TTL is 15 minutes). */
export async function adminClient(): Promise<Client> {
  if (!cached || Date.now() - cached.at > 5 * 60_000) {
    const { email, password } = adminCredentials();
    cached = { client: await login(email, password), at: Date.now() };
  }
  return cached.client;
}

/** The single organization the wizard created. */
export async function orgId(): Promise<string> {
  const admin = await adminClient();
  const orgs = await admin.get<{ data: { id: string }[] }>("/orgs");
  if (orgs.data.length !== 1) throw new Error(`expected exactly one organization, found ${orgs.data.length}`);
  return orgs.data[0].id;
}
