// An HTTPS endpoint for webhook deliveries, started by the test that needs
// it. The API refuses plain-http webhook URLs and, unless an internal range is
// allowed, internal addresses: scripts/e2e.sh issues the certificate for
// WEBHOOK_HOST from a CA that the API and smtpd trust, and allows exactly that
// address in security.webhook_allowed_cidrs.

import { createHmac, timingSafeEqual } from "node:crypto";
import fs from "node:fs";
import https from "node:https";
import type { AddressInfo } from "node:net";
import { expect } from "@playwright/test";
import { WEBHOOK_HOST, WEBHOOK_TLS_CERT, WEBHOOK_TLS_KEY } from "./env";

export interface Delivery {
  headers: Record<string, string>;
  /** The raw request body, as signed. */
  body: string;
  json: { id: string; event: string; timestamp: string; data: Record<string, unknown> };
}

export interface Receiver {
  /** The https URL to register as the webhook. */
  url: string;
  deliveries: Delivery[];
  /** Waits for a delivery matching `pred` and returns it. */
  waitFor(pred: (d: Delivery) => boolean, what: string): Promise<Delivery>;
  close(): Promise<void>;
}

export function webhookReceiverConfigured(): boolean {
  return WEBHOOK_HOST !== "" && WEBHOOK_TLS_CERT !== "" && WEBHOOK_TLS_KEY !== "";
}

export async function startReceiver(path: string): Promise<Receiver> {
  const deliveries: Delivery[] = [];
  const server = https.createServer(
    { cert: fs.readFileSync(WEBHOOK_TLS_CERT), key: fs.readFileSync(WEBHOOK_TLS_KEY) },
    (req, res) => {
      const chunks: Buffer[] = [];
      req.on("data", (c: Buffer) => chunks.push(c));
      req.on("end", () => {
        if (req.method === "POST" && req.url === path) {
          const body = Buffer.concat(chunks).toString("utf8");
          const headers: Record<string, string> = {};
          for (const [k, v] of Object.entries(req.headers)) headers[k] = Array.isArray(v) ? v.join(",") : (v ?? "");
          deliveries.push({ headers, body, json: JSON.parse(body) });
          res.writeHead(204).end();
        } else {
          res.writeHead(404).end();
        }
      });
    },
  );
  await new Promise<void>((resolve) => server.listen(0, "0.0.0.0", resolve));
  const { port } = server.address() as AddressInfo;
  return {
    url: `https://${WEBHOOK_HOST}:${port}${path}`,
    deliveries,
    async waitFor(pred, what) {
      let found: Delivery | undefined;
      await expect
        .poll(() => (found = deliveries.find(pred)) !== undefined, { message: `webhook delivery: ${what}`, timeout: 30_000 })
        .toBe(true);
      return found!;
    },
    close: () => new Promise<void>((resolve) => server.close(() => resolve())),
  };
}

/** The hex HMAC-SHA256 of `timestamp + "." + body`, keyed with `secret`. */
export function sign(secret: string, timestamp: string, body: string): string {
  return createHmac("sha256", secret).update(`${timestamp}.${body}`).digest("hex");
}

/** The v1= entries of X-BurnerByte-Signature-V1. */
export function v1Signatures(d: Delivery): string[] {
  return (d.headers["x-burnerbyte-signature-v1"] ?? "")
    .split(",")
    .map((e) => e.trim())
    .filter((e) => e.startsWith("v1="))
    .map((e) => e.slice(3));
}

/** Whether `secret` signed this delivery (any v1= entry, constant time). */
export function signedWith(d: Delivery, secret: string): boolean {
  const want = Buffer.from(sign(secret, d.headers["x-burnerbyte-timestamp"], d.body), "hex");
  return v1Signatures(d).some((s) => {
    const got = Buffer.from(s, "hex");
    return got.length === want.length && timingSafeEqual(got, want);
  });
}
