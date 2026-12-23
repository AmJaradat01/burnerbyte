// A thin client for the real BurnerByte API. Fixtures use it to create each
// test's users, teams, domains and inboxes; tests use it to read back state
// the UI changed and to call the API the way an integration would.

import { API_URL, PASSWORD, WEB_URL } from "./env";

export class ApiError extends Error {
  constructor(
    readonly method: string,
    readonly path: string,
    readonly status: number,
    readonly body: unknown,
  ) {
    super(`${method} ${path} -> ${status}: ${JSON.stringify(body).slice(0, 400)}`);
  }
}

export interface Tokens {
  access_token: string;
  refresh_token?: string;
}

export interface Paged<T> {
  data: T[];
  total: number;
}

/** A JWT access token or a bb_ API key: both go in Authorization. */
type Auth = { token?: string };

export async function call<T = unknown>(
  method: string,
  path: string,
  body?: unknown,
  auth: Auth = {},
  expect: number[] = [],
): Promise<{ status: number; data: T; headers: Headers }> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (auth.token) headers.Authorization = `Bearer ${auth.token}`;
  // The cookie-setting auth endpoints check Origin; send the web app's, as a
  // browser on it would.
  headers.Origin = WEB_URL;
  const res = await fetch(API_URL + path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  let data: unknown = text;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    // Not JSON (a CSV export, an attachment): keep the text.
  }
  const ok = expect.length ? expect.includes(res.status) : res.ok;
  if (!ok) throw new ApiError(method, path, res.status, data);
  return { status: res.status, data: data as T, headers: res.headers };
}

/** An API session for one user. */
export class Client {
  constructor(readonly token: string) {}

  get<T = unknown>(path: string) {
    return call<T>("GET", path, undefined, { token: this.token }).then((r) => r.data);
  }
  post<T = unknown>(path: string, body: unknown = {}) {
    return call<T>("POST", path, body, { token: this.token }).then((r) => r.data);
  }
  patch<T = unknown>(path: string, body: unknown) {
    return call<T>("PATCH", path, body, { token: this.token }).then((r) => r.data);
  }
  put<T = unknown>(path: string, body: unknown) {
    return call<T>("PUT", path, body, { token: this.token }).then((r) => r.data);
  }
  delete<T = unknown>(path: string) {
    return call<T>("DELETE", path, undefined, { token: this.token }).then((r) => r.data);
  }
}

export interface User {
  id: string;
  email: string;
  display_name: string;
}

export async function login(email: string, password = PASSWORD): Promise<Client> {
  const { data } = await call<{ tokens: Tokens }>("POST", "/auth/login", { email, password });
  return new Client(data.tokens.access_token);
}

/** Registers an account through the public endpoint, as the sign-up page does. */
export async function register(email: string, displayName: string, password = PASSWORD): Promise<User> {
  const { data } = await call<{ user: User | null }>("POST", "/auth/register", {
    email,
    password,
    display_name: displayName,
  });
  if (!data.user) throw new Error(`register ${email}: no user returned (email verification required?)`);
  return data.user;
}
