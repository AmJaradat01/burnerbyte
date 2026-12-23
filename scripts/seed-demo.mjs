#!/usr/bin/env node
// Seeds a fresh BurnerByte install with tidy, fictional demo data for the
// product screenshots (see web/scripts/capture-screenshots.mjs and the
// "Product screenshots" section of CONTRIBUTING.md).
//
// Everything a user can do is done through the public API and the SMTP
// listener: the setup wizard, members, custom roles, teams, domains, inboxes,
// received mail (plain text, HTML, an attachment), webhooks, a secret
// rotation, API keys and sign-ins from several devices. A few things a local
// stack cannot produce are written to the database directly with psql:
//
//   * DNS verification of the demo domains (they do not exist in DNS),
//   * 13 months of analytics history and webhook delivery history (they need
//     time, or a reachable webhook receiver, to accumulate),
//   * webhooks whose demo host does not resolve on this machine (the API
//     resolves the hostname on create; the row is then inserted directly),
//   * documentation-range IP addresses on the extra sessions.
//
// Run it once against an empty, migrated database with api and smtpd running.
// No dependencies beyond Node 20+ and psql.
//
//   DATABASE_URL=postgres://... node scripts/seed-demo.mjs
//
// Settings (environment, all optional except DATABASE_URL):
//   API_URL        default http://localhost:8080/api/v1
//   SMTP_ADDR      default 127.0.0.1:2525 (BB_SMTP_LISTEN of smtpd)
//   MAILER_HOST / MAILER_PORT  outbound SMTP for the setup wizard
//                  (default 127.0.0.1 / 1025: a local mail sink)
//   SEED_PASSWORD  password of every demo account (default below; local only)

import { execFileSync } from "node:child_process";
import net from "node:net";

const API = (process.env.API_URL || "http://localhost:8080/api/v1").replace(/\/$/, "");
const [SMTP_HOST, SMTP_PORT] = (process.env.SMTP_ADDR || "127.0.0.1:2525").split(":");
const DB = process.env.DATABASE_URL;
const PASSWORD = process.env.SEED_PASSWORD || "Demo-Passw0rd!";
const MAILER_HOST = process.env.MAILER_HOST || "127.0.0.1";
const MAILER_PORT = Number(process.env.MAILER_PORT || 1025);

if (!DB) {
  console.error("seed-demo: DATABASE_URL is required (the database api is using).");
  process.exit(1);
}

export const OWNER = { email: "morgan@acme.test", name: "Morgan Lee" };
const PEOPLE = [
  { key: "priya", email: "priya@acme.test", name: "Priya Shah", orgRole: "admin" },
  { key: "diego", email: "diego@acme.test", name: "Diego Alvarez", orgRole: "member" },
  { key: "hannah", email: "hannah@acme.test", name: "Hannah Kim", orgRole: "auditor" },
  { key: "sam", email: "sam@acme.test", name: "Sam Okafor", orgRole: "member" },
  { key: "lena", email: "lena@acme.test", name: "Lena Fischer", orgRole: "member" },
];
const DOMAINS = {
  main: "mail.acme.test",
  qa: "qa.acme.test",
  sandbox: "sandbox.acme.test",
};

// ── helpers ──────────────────────────────────────────────────────────────

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const log = (...a) => console.log("seed:", ...a);

async function api(method, path, body, { token, ua, expect } = {}) {
  const headers = { "Content-Type": "application/json" };
  if (token) headers.Authorization = `Bearer ${token}`;
  if (ua) headers["User-Agent"] = ua;
  const res = await fetch(API + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await res.text();
  let data;
  try { data = text ? JSON.parse(text) : null; } catch { data = text; }
  const ok = expect ? expect.includes(res.status) : res.ok;
  if (!ok) throw new Error(`${method} ${path} -> ${res.status}: ${text.slice(0, 300)}`);
  return { status: res.status, data };
}

const unwrap = (d) => (d && typeof d === "object" && "data" in d && !Array.isArray(d) ? d.data : d);
const list = (d) => { const u = unwrap(d); return Array.isArray(u) ? u : (u?.items ?? u?.results ?? []); };

function sql(query) {
  return execFileSync("psql", [DB, "-v", "ON_ERROR_STOP=1", "-qAt", "-c", query], { encoding: "utf8" }).trim();
}
const q = (s) => `'${String(s).replace(/'/g, "''")}'`;

async function login(email, ua) {
  const { data } = await api("POST", "/auth/login", { email, password: PASSWORD }, { ua });
  const d = unwrap(data);
  const tok = d?.tokens?.access_token ?? d?.access_token;
  if (!tok) throw new Error("login: no access token in " + JSON.stringify(data).slice(0, 200));
  return tok;
}

// Minimal SMTP client: enough for the local smtpd (no TLS, no auth).
function smtpSend(from, to, raw) {
  return new Promise((resolve, reject) => {
    const sock = net.createConnection({ host: SMTP_HOST, port: Number(SMTP_PORT) });
    const steps = [`EHLO sender.example`, `MAIL FROM:<${from}>`, `RCPT TO:<${to}>`, `DATA`, raw.replace(/\r?\n/g, "\r\n").replace(/^\./gm, "..") + "\r\n.", "QUIT"];
    let buf = "";
    let i = -1;
    sock.setEncoding("utf8");
    sock.on("data", (chunk) => {
      buf += chunk;
      // Wait for a complete final reply line ("250 ...", not "250-...").
      const lines = buf.split("\r\n").filter(Boolean);
      const last = lines[lines.length - 1];
      if (!last || !/^\d{3} /.test(last) || !buf.endsWith("\r\n")) return;
      const code = Number(last.slice(0, 3));
      buf = "";
      if (code >= 400) { sock.destroy(); reject(new Error(`smtp ${steps[i] ?? "greeting"}: ${last}`)); return; }
      i++;
      if (i < steps.length) sock.write(steps[i] + "\r\n");
      else { sock.end(); resolve(); }
    });
    sock.on("error", reject);
    sock.on("close", () => { if (i < steps.length) reject(new Error("smtp connection closed early")); });
  });
}

let msgSeq = 0;
function mime({ fromName, from, to, subject, text, html, attachment }) {
  const b = `=_bb_${++msgSeq}_alt`;
  const m = `=_bb_${msgSeq}_mixed`;
  const head = [
    `From: ${fromName} <${from}>`,
    `To: ${to}`,
    `Subject: ${subject}`,
    `Date: ${new Date().toUTCString()}`,
    `Message-ID: <demo-${Date.now()}-${msgSeq}@${from.split("@")[1]}>`,
    "MIME-Version: 1.0",
  ];
  const alt = html
    ? [`Content-Type: multipart/alternative; boundary="${b}"`, "", `--${b}`, "Content-Type: text/plain; charset=utf-8", "", text, `--${b}`, "Content-Type: text/html; charset=utf-8", "", html, `--${b}--`]
    : ["Content-Type: text/plain; charset=utf-8", "", text];
  if (!attachment) return [...head, ...alt].join("\n");
  const b64 = Buffer.from(attachment.content).toString("base64").replace(/.{76}/g, "$&\n");
  return [
    ...head,
    `Content-Type: multipart/mixed; boundary="${m}"`, "",
    `--${m}`, ...alt, `--${m}`,
    `Content-Type: ${attachment.type}; name="${attachment.name}"`,
    "Content-Transfer-Encoding: base64",
    `Content-Disposition: attachment; filename="${attachment.name}"`, "",
    b64, `--${m}--`,
  ].join("\n");
}

// A small but valid one-page PDF receipt.
function receiptPdf() {
  const content = "BT /F1 18 Tf 72 720 Td (Acme Shop - Receipt #10428) Tj 0 -28 Td /F1 12 Tf (1 x Starter plan, monthly        $42.00) Tj 0 -18 Td (Total paid                        $42.00) Tj ET";
  const objs = [
    "<< /Type /Catalog /Pages 2 0 R >>",
    "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
    `<< /Length ${content.length} >>\nstream\n${content}\nendstream`,
    "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
  ];
  let out = "%PDF-1.4\n";
  const offs = [];
  objs.forEach((o, i) => { offs.push(out.length); out += `${i + 1} 0 obj\n${o}\nendobj\n`; });
  const xref = out.length;
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n` + offs.map((o) => String(o).padStart(10, "0") + " 00000 n \n").join("");
  out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
  return out;
}

// A typical transactional layout with inline styles only: inbound HTML is
// sanitized on arrival, which keeps a safe subset of inline CSS (colours,
// fonts, spacing, borders, table layout) and drops <style> blocks.
const htmlMail = (title, body, cta) => `<!doctype html><html><body style="margin: 0; padding: 0; background-color: #f4f5f7">
<table width="100%" cellpadding="0" cellspacing="0" style="background-color: #f4f5f7; padding: 24px 0"><tr><td align="center">
<table width="560" cellpadding="0" cellspacing="0" style="max-width: 560px; width: 100%; background-color: #ffffff; border: 1px solid #e5e7eb; border-radius: 8px">
<tr><td style="padding: 20px 32px; border-bottom: 1px solid #e5e7eb; font-family: Helvetica, Arial, sans-serif; font-size: 18px; font-weight: 700; color: #111827">Acme <span style="color: #ea580c">Shop</span></td></tr>
<tr><td style="padding: 28px 32px; font-family: Helvetica, Arial, sans-serif; font-size: 15px; line-height: 1.6; color: #374151">
<h1 style="margin: 0 0 16px; font-size: 22px; color: #111827">${title}</h1>
${body}
${cta ? `<p style="margin: 24px 0 8px"><a href="https://shop.example/${cta.path}" style="display: inline-block; padding: 12px 22px; background-color: #ea580c; color: #ffffff; text-decoration: none; border-radius: 6px; font-weight: 600">${cta.label}</a></p>` : ""}
</td></tr>
<tr><td style="padding: 16px 32px; border-top: 1px solid #e5e7eb; font-family: Helvetica, Arial, sans-serif; font-size: 12px; color: #6b7280">Acme Shop &middot; You are receiving this because an account was created with this address at shop.example.</td></tr>
</table></td></tr></table>
</body></html>`;

// ── seeding ──────────────────────────────────────────────────────────────

async function main() {
  const status = unwrap((await api("GET", "/setup/status")).data);
  if (status?.completed) throw new Error("setup is already complete: seed an empty, freshly migrated database");

  log("setup wizard");
  await api("POST", "/setup/complete", {
    admin: { email: OWNER.email, password: PASSWORD, display_name: OWNER.name },
    org: { name: "Acme", slug: "acme" },
    smtp: { host: MAILER_HOST, port: MAILER_PORT, from_address: "noreply@acme.test", from_name: "BurnerByte" },
    domain: { domain_name: DOMAINS.main },
    team: { name: "Platform" },
  });

  const owner = await login(OWNER.email, "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36");
  const orgs = list((await api("GET", "/orgs", undefined, { token: owner })).data);
  const org = orgs.find((o) => o.slug === "acme") || orgs[0];
  const O = `/orgs/${org.id}`;

  log("custom roles");
  await api("POST", "/admin/roles", {
    scope: "org", value: "auditor", label: "Auditor", rank: 1,
    description: "Read-only access to the audit trail, analytics and settings",
    permissions: ["org.view", "org.audit.view", "org.audit.export", "org.analytics.view", "org.members.view", "org.domains.view", "org.settings.view"],
  }, { token: owner });
  await api("POST", "/admin/roles", {
    scope: "team", value: "qa-engineer", label: "QA Engineer", rank: 1,
    description: "Creates inboxes and reads mail; cannot change team settings",
    permissions: ["team.view", "team.members.view", "team.domains.view", "team.inboxes.create", "team.inboxes.view", "team.inboxes.manage", "team.emails.view", "team.emails.manage", "team.analytics.view", "team.webhooks.view", "team.apikeys.view"],
  }, { token: owner });

  log("members");
  const ids = {};
  for (const p of PEOPLE) {
    const { data } = await api("POST", "/auth/register", { email: p.email, password: PASSWORD, display_name: p.name });
    ids[p.key] = unwrap(data).user.id;
    await api("POST", `${O}/members/add`, { user_id: ids[p.key], role: p.orgRole }, { token: owner });
  }

  log("domains");
  const domainId = {};
  for (const [k, name] of Object.entries(DOMAINS)) {
    if (k !== "main") {
      await api("POST", `${O}/domains`, { domain_name: name, description: k === "qa" ? "End-to-end test runs" : "Experiments; DNS not finished yet" }, { token: owner });
    }
  }
  for (const d of list((await api("GET", `${O}/domains?limit=50`, undefined, { token: owner })).data)) domainId[d.domain_name] = d.id;
  // Adding a domain starts a DNS check in the background; let it finish
  // before standing in for DNS, or it would overwrite the result.
  for (let i = 0; i < 40; i++) {
    const n = Number(sql(`SELECT count(DISTINCT domain_id) FROM domain_verification_history`));
    if (n >= 2) break;
    await sleep(500);
  }
  await sleep(500);
  sql(`UPDATE domains SET mx_verified = TRUE, txt_verified = TRUE, spf_verified = TRUE, dns_last_checked_at = now(),
         mx_negative_checks = 0, txt_negative_checks = 0, spf_negative_checks = 0
       WHERE domain_name IN (${q(DOMAINS.main)}, ${q(DOMAINS.qa)})`);
  sql(`UPDATE domains SET mx_verified = TRUE, txt_verified = FALSE, spf_verified = FALSE, dns_last_checked_at = now()
       WHERE domain_name = ${q(DOMAINS.sandbox)}`);
  sql(`UPDATE domains SET description = 'Primary inbound domain' WHERE domain_name = ${q(DOMAINS.main)}`);

  log("teams");
  const teams = {};
  for (const t of list((await api("GET", `${O}/teams`, undefined, { token: owner })).data)) teams[t.name] = t.id;
  const mk = async (name, description, domains, members) => {
    const { data } = await api("POST", `${O}/teams`, {
      name, description,
      domains: domains.map((d) => ({ domain_id: domainId[d], access_level: "full" })),
      members,
    }, { token: owner });
    const t = unwrap(data);
    teams[name] = t?.team?.id ?? t?.id;
  };
  await api("PATCH", `${O}/teams/${teams.Platform}`, { description: "Core services, CI and release tooling" }, { token: owner });
  for (const [who, role] of [["priya", "lead"], ["diego", "member"]]) {
    await api("POST", `${O}/teams/${teams.Platform}/members`, { user_id: ids[who], role }, { token: owner });
  }
  await mk("QA", "End-to-end and regression testing", [DOMAINS.qa, DOMAINS.main], [
    { user_id: ids.diego, role: "lead" }, { user_id: ids.sam, role: "qa-engineer" }, { user_id: ids.lena, role: "qa-engineer" },
  ]);
  await mk("Growth", "Signup, onboarding and lifecycle email", [DOMAINS.main], [
    { user_id: ids.lena, role: "lead" }, { user_id: ids.priya, role: "member" },
  ]);
  await mk("Support", "Reproducing customer reports", [DOMAINS.main], [
    { user_id: ids.sam, role: "lead" },
  ]);
  for (const t of list((await api("GET", `${O}/teams`, undefined, { token: owner })).data)) teams[t.name] = t.id;

  log("inboxes");
  const myDomains = list((await api("GET", "/my/domains", undefined, { token: owner })).data);
  const assignment = (teamName, domainName) => {
    const a = myDomains.find((d) => (d.team_name === teamName || d.team_id === teams[teamName]) && (d.domain_name === domainName));
    if (!a) throw new Error(`no assignment for ${teamName}/${domainName} in ${JSON.stringify(myDomains).slice(0, 400)}`);
    return a.id;
  };
  const inboxes = {};
  const plan = [
    ["newsletter-optout", "Platform", DOMAINS.main],
    ["invite-flow", "Platform", DOMAINS.main],
    ["password-reset", "Platform", DOMAINS.main],
    ["checkout-e2e", "QA", DOMAINS.qa],
    ["signup-flow", "Platform", DOMAINS.main],
  ];
  for (const [alias, team, dom] of plan) {
    const { data } = await api("POST", "/inboxes", { domain_assignment_id: assignment(team, dom), alias, ttl: "24h" }, { token: owner });
    const ib = unwrap(data);
    inboxes[alias] = ib.full_address ?? `${alias}@${dom}`;
    await sleep(300);
  }

  log("mail");
  const send = async (to, m) => { await smtpSend(m.from, to, mime({ ...m, to })); await sleep(700); };
  await send(inboxes["password-reset"], {
    fromName: "Acme Shop", from: "no-reply@shop.example", subject: "Reset your password",
    text: "Someone asked to reset the password for this account.\n\nReset it here: https://shop.example/reset/7f3c9a\n\nThe link expires in 30 minutes. If this wasn't you, ignore this email.",
    html: htmlMail("Reset your password", "<p>Someone asked to reset the password for this account. The link expires in 30 minutes.</p><p>If this wasn't you, you can ignore this email.</p>", { path: "reset/7f3c9a", label: "Choose a new password" }),
  });
  await send(inboxes["invite-flow"], {
    fromName: "Acme Workspace", from: "invites@workspace.example", subject: "Lena invited you to the Growth workspace",
    text: "Lena Fischer invited you to join the Growth workspace.\n\nAccept the invite: https://workspace.example/invite/a81d\n\nThis invite expires in 48 hours.",
    html: htmlMail("You're invited", "<p><b>Lena Fischer</b> invited you to join the <b>Growth</b> workspace.</p><p>This invite expires in 48 hours.</p>", { path: "invite/a81d", label: "Accept invite" }),
  });
  await send(inboxes["checkout-e2e"], {
    fromName: "Acme Shop Orders", from: "orders@shop.example", subject: "Order A-2291 confirmed",
    text: "Thanks for your order!\n\nOrder A-2291\n2 x Field notebook   $18.00\n1 x Gel pen set      $9.50\nTotal               $27.50\n\nWe'll email you again when it ships.",
    html: htmlMail("Order A-2291 confirmed", "<p>Thanks for your order! We'll email you again when it ships.</p><table cellpadding='6'><tr><td>2 × Field notebook</td><td align='right'>$18.00</td></tr><tr><td>1 × Gel pen set</td><td align='right'>$9.50</td></tr><tr><td><b>Total</b></td><td align='right'><b>$27.50</b></td></tr></table>"),
  });
  await send(inboxes["checkout-e2e"], {
    fromName: "Acme Shop Orders", from: "orders@shop.example", subject: "Your order A-2291 has shipped",
    text: "Good news: order A-2291 is on its way.\n\nTracking number: 1Z 999 AA1 01 2345 6784\nEstimated delivery: 2-3 business days.",
  });
  await send(inboxes["signup-flow"], {
    fromName: "Acme Shop Billing", from: "billing@shop.example", subject: "Your receipt #10428",
    text: "Thanks for your payment.\n\nReceipt #10428\nStarter plan, monthly: $42.00\nPaid with card ending 4242.\n\nThe PDF receipt is attached.",
    html: htmlMail("Receipt #10428", "<p>Thanks for your payment. Your PDF receipt is attached.</p><table cellpadding='6'><tr><td>Starter plan, monthly</td><td align='right'>$42.00</td></tr><tr><td><b>Total paid</b></td><td align='right'><b>$42.00</b></td></tr></table><p>Paid with card ending 4242.</p>"),
    attachment: { name: "receipt-10428.pdf", type: "application/pdf", content: receiptPdf() },
  });
  await send(inboxes["signup-flow"], {
    fromName: "Acme Shop Security", from: "security@shop.example", subject: "New sign-in from Firefox on Windows",
    text: "We noticed a new sign-in to your account.\n\nDevice: Firefox on Windows\nLocation: Berlin, Germany (approximate)\n\nIf this was you, there's nothing to do. Otherwise, reset your password right away.",
  });
  await send(inboxes["signup-flow"], {
    fromName: "Acme Shop", from: "no-reply@shop.example", subject: "Confirm your email address",
    text: "Welcome to Acme Shop!\n\nYour confirmation code is 481-902.\n\nOr confirm with this link: https://shop.example/confirm/481902\n\nThe code expires in 30 minutes.",
    html: htmlMail("Welcome to Acme Shop", "<p>Please confirm your address to activate your account. Your confirmation code is:</p><p style='margin: 16px 0; padding: 14px 0; background-color: #fff7ed; border: 1px dashed #fdba74; border-radius: 6px; text-align: center; font-family: Menlo, Consolas, monospace; font-size: 28px; font-weight: 700; letter-spacing: 6px; color: #9a3412'>481-902</p><p>The code expires in 30 minutes.</p>", { path: "confirm/481902", label: "Confirm email address" }),
  });
  // Let smtpd store everything before the webhooks exist.
  for (let i = 0; i < 40; i++) {
    if (Number(sql(`SELECT count(*) FROM emails`)) >= 7) break;
    await sleep(500);
  }

  log("webhooks");
  const hooks = [
    { key: "healthy", url: "https://hooks.acme.test/burnerbyte/inbox-events", events: ["email.received", "inbox.created", "inbox.expired"] },
    { key: "failing", url: "https://ci.acme.test/api/v2/webhooks/mail", events: ["email.received"] },
  ];
  const hookId = {};
  const ownerId = sql(`SELECT id FROM users WHERE email = ${q(OWNER.email)}`);
  for (const h of hooks) {
    try {
      const { data } = await api("POST", `${O}/teams/${teams.Platform}/webhooks`, { url: h.url, events: h.events }, { token: owner });
      hookId[h.key] = unwrap(data).id;
    } catch (e) {
      if (!/resolve/i.test(e.message)) throw e;
      // The demo host is not in DNS. Store the row the way the API would:
      // a 32-byte hex secret, in plaintext (the API encrypts it at its next
      // start).
      const secret = Buffer.from(crypto.getRandomValues(new Uint8Array(32))).toString("hex");
      hookId[h.key] = sql(`INSERT INTO webhooks (team_id, created_by, url, secret, secret_encrypted, events, active)
        VALUES (${q(teams.Platform)}, ${q(ownerId)}, ${q(h.url)}, ${q(secret)}, FALSE, ${q(JSON.stringify(h.events))}::jsonb, TRUE) RETURNING id`).split("\n")[0];
    }
  }
  // Delivery history: the healthy hook has been delivering for three days;
  // the failing one started returning 503 and is 17 failures into a streak.
  sql(`INSERT INTO webhook_delivery_logs (webhook_id, event, payload, response_status, response_body, response_time_ms, success, attempt, idempotency_key, created_at)
       SELECT ${q(hookId.healthy)}, (ARRAY['email.received','inbox.created','email.received','inbox.expired'])[1 + g % 4], '{}'::jsonb, 200, 'ok', 80 + (g * 37) % 140, TRUE, 1, md5('h' || g), now() - (g * interval '2 hours 50 minutes')
       FROM generate_series(1, 26) g`);
  sql(`INSERT INTO webhook_delivery_logs (webhook_id, event, payload, response_status, response_body, response_time_ms, success, attempt, idempotency_key, created_at)
       SELECT ${q(hookId.healthy)}, 'email.received', '{}'::jsonb, 502, 'Bad Gateway', 3010, FALSE, 1, md5('hx'), now() - interval '41 hours'`);
  sql(`INSERT INTO webhook_delivery_logs (webhook_id, event, payload, response_status, response_body, response_time_ms, success, attempt, idempotency_key, created_at)
       SELECT ${q(hookId.failing)}, 'email.received', '{}'::jsonb,
              CASE WHEN g <= 17 THEN 503 ELSE 200 END,
              CASE WHEN g <= 17 THEN 'Service Unavailable' ELSE 'accepted' END,
              CASE WHEN g <= 17 THEN 10000 ELSE 120 + g * 3 END,
              g > 17, 1, md5('f' || g), now() - (g * interval '47 minutes')
       FROM generate_series(1, 30) g`);
  sql(`UPDATE webhooks SET last_status = 200, last_attempt_at = now() - interval '2 hours 50 minutes', failure_count = 1, consecutive_failures = 0 WHERE id = ${q(hookId.healthy)}`);
  sql(`UPDATE webhooks SET last_status = 503, last_attempt_at = now() - interval '47 minutes', failure_count = 17, consecutive_failures = 17 WHERE id = ${q(hookId.failing)}`);
  // A rotation with a 24-hour overlap, through the API.
  await api("POST", `${O}/teams/${teams.Platform}/webhooks/${hookId.healthy}/rotate-secret`, { overlap: "24h" }, { token: owner });

  log("api keys");
  const keys = [
    ["Platform", "CI pipeline", "Creates inboxes for the nightly integration run", ["team.inboxes.create", "team.inboxes.view", "team.emails.view"]],
    ["Platform", "Release smoke tests", "Post-deploy checks against production", ["team.inboxes.create", "team.emails.view"]],
    ["QA", "Playwright suite", "Signup and checkout end-to-end tests", ["team.inboxes.create", "team.inboxes.view", "team.inboxes.manage", "team.emails.view"]],
  ];
  for (const [team, name, description, scopes] of keys) {
    await api("POST", `${O}/teams/${teams[team]}/api-keys`, { name, description: description ?? undefined, scopes, expires_in: "2160h" }, { token: owner, expect: [200, 201] });
  }

  log("sessions");
  // Sign-ins from other devices, so Profile → Sessions has something to show.
  await login(OWNER.email, "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0");
  await login(OWNER.email, "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1");
  // The setup wizard's own session (no user agent) is never used again.
  sql(`UPDATE sessions SET revoked = TRUE WHERE user_id = ${q(ownerId)} AND coalesce(user_agent, '') = ''`);
  sql(`WITH s AS (SELECT id, row_number() OVER (ORDER BY created_at) n FROM sessions
                  WHERE user_id = ${q(ownerId)} AND NOT revoked)
       UPDATE sessions SET ip_address = (ARRAY['198.51.100.24','203.0.113.71','192.0.2.143'])[s.n]::inet,
              created_at = sessions.created_at - (s.n * interval '19 hours'),
              last_used_at = now() - ((3 - s.n) * interval '37 minutes')
       FROM s WHERE sessions.id = s.id AND s.n <= 3`);

  log("colleague activity");
  // A few actions by other people, so the audit trail is not all one actor.
  const priya = await login("priya@acme.test", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15");
  await api("PATCH", `${O}/teams/${teams.Support}`, { description: "Reproducing customer reports and escalations" }, { token: priya });
  const lena = await login("lena@acme.test", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0");
  await api("POST", `${O}/teams/${teams.Growth}/api-keys`, { name: "Lifecycle email preview", scopes: ["team.inboxes.create", "team.emails.view"] }, { token: lena, expect: [200, 201] });
  const diego = await login("diego@acme.test", "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0");
  const diegoDomains = list((await api("GET", "/my/domains", undefined, { token: diego })).data);
  const qaAssignment = diegoDomains.find((d) => d.team_name === "QA" && d.domain_name === DOMAINS.qa);
  await api("POST", "/inboxes", { domain_assignment_id: qaAssignment.id, alias: "regression-1842", ttl: "1h" }, { token: diego });

  log("analytics history");
  // Thirteen months of history on top of what the mail above added, so every
  // range of the analytics page (up to 12 months, compared with the period
  // before) has data: weekday-heavy volume growing over the year, quieter in
  // August and over the year-end holidays, around 200,000 emails and 5,000
  // inboxes in all. Each day is spread over 15-minute buckets with a working
  // hours profile (UTC) and split across the teams; the daily, hourly and
  // per-domain tables and the all-time counters are derived from the same
  // buckets, so every chart agrees. Nothing is written after "now".
  const DAY = 86400000;
  const today = new Date(new Date().toISOString().slice(0, 10) + "T00:00:00Z");
  const first = new Date(Date.UTC(today.getUTCFullYear() - 1, today.getUTCMonth() - 1, today.getUTCDate()));
  const span = Math.round((today - first) / DAY);
  const days = [];
  for (let g = span; g >= 0; g--) {
    const d = new Date(today.getTime() - g * DAY);
    const progress = (span - g) / span;
    const weekend = d.getUTCDay() === 0 || d.getUTCDay() === 6;
    const month = d.getUTCMonth();
    const season = month === 7 ? 0.8 : month === 11 && d.getUTCDate() >= 22 ? 0.6 : month === 0 && d.getUTCDate() <= 2 ? 0.65 : 1;
    const noise = 1 + (((g * 17) % 23) - 11) / 100;
    const emails = Math.round((weekend ? 320 : 560) * (0.55 + 0.85 * progress) * season * noise);
    const inboxes = Math.round(emails / 38) + ((g * 7) % 5);
    const size = 15800 + ((month * 733) % 4000);
    days.push(`(${q(d.toISOString().slice(0, 10))}::date, ${emails}, ${inboxes}, ${size})`);
  }
  const teamShare = [[teams.Platform, 0.38], [teams.QA, 0.31], [teams.Growth, 0.19], [teams.Support, 0.12]];
  let cum = 0;
  const teamCuts = teamShare.map(([id, f]) => { const lo = cum; cum += f; return `(${q(id)}::uuid, ${lo}, ${Math.min(cum, 1)})`; }).join(", ");
  const domainShare = [[DOMAINS.main, 0.68], [DOMAINS.qa, 0.32]];
  const senders = [["shop.example", 0.34], ["accounts.example", 0.22], ["workspace.example", 0.15], ["billing.example", 0.12], ["notifications.example", 0.1], ["newsletter.example", 0.07]];
  const shares = (list) => list.map(([n, f]) => `(${q(n)}, ${f})`).join(", ");
  sql(`
    CREATE TEMP TABLE seed_q AS
    WITH days(date, emails, inboxes, size) AS (VALUES ${days.join(",\n")}),
    w AS (
      SELECT qi, CASE WHEN qi / 4 BETWEEN 7 AND 16 THEN 10 WHEN qi / 4 BETWEEN 5 AND 20 THEN 4 ELSE 1 END
                 + CASE WHEN qi / 4 IN (9, 10, 13) THEN 4 ELSE 0 END AS w
      FROM generate_series(0, 95) qi
    ),
    wc AS (SELECT qi, SUM(w) OVER (ORDER BY qi) AS hi, SUM(w) OVER (ORDER BY qi) - w AS lo, SUM(w) OVER () AS tot FROM w)
    SELECT (d.date + wc.qi * INTERVAL '15 minutes') AT TIME ZONE 'UTC' AS bucket,
           (floor(d.emails * wc.hi::numeric / wc.tot) - floor(d.emails * wc.lo::numeric / wc.tot))::int AS e,
           (floor(d.inboxes * wc.hi::numeric / wc.tot) - floor(d.inboxes * wc.lo::numeric / wc.tot))::int AS i,
           d.size
    FROM days d CROSS JOIN wc;
    DELETE FROM seed_q WHERE (e = 0 AND i = 0) OR bucket > now();

    -- Each bucket's emails and inboxes are dealt to the teams by their
    -- share, starting from a different point per bucket so small counts do
    -- not all land on one team; the parts always add up to the bucket.
    CREATE TEMP TABLE seed_team AS
    SELECT t.id AS team_id, b.bucket,
           (floor(b.e * t.hi + b.r) - floor(b.e * t.lo + b.r))::int AS e,
           (floor(b.i * t.hi + b.r) - floor(b.i * t.lo + b.r))::int AS i,
           b.size
    FROM (SELECT *, (EXTRACT(EPOCH FROM bucket)::bigint / 900 * 0.6180339887) % 1 AS r FROM seed_q) b
    CROSS JOIN (VALUES ${teamCuts}) AS t(id, lo, hi);
    DELETE FROM seed_team WHERE e = 0 AND i = 0;

    INSERT INTO org_activity_buckets AS t (org_id, bucket_start, emails_received, inboxes_created, storage_bytes)
    SELECT ${q(org.id)}, bucket, e, i, e::bigint * size FROM seed_q
    ON CONFLICT (org_id, bucket_start) DO UPDATE SET emails_received = t.emails_received + excluded.emails_received,
      inboxes_created = t.inboxes_created + excluded.inboxes_created, storage_bytes = t.storage_bytes + excluded.storage_bytes;
    INSERT INTO team_activity_buckets AS t (team_id, bucket_start, emails_received, inboxes_created, storage_bytes)
    SELECT team_id, bucket, e, i, e::bigint * size FROM seed_team
    ON CONFLICT (team_id, bucket_start) DO UPDATE SET emails_received = t.emails_received + excluded.emails_received,
      inboxes_created = t.inboxes_created + excluded.inboxes_created, storage_bytes = t.storage_bytes + excluded.storage_bytes;

    INSERT INTO daily_email_stats AS t (org_id, date, emails_received, inboxes_created, storage_bytes)
    SELECT ${q(org.id)}, (bucket AT TIME ZONE 'UTC')::date, SUM(e), SUM(i), SUM(e::bigint * size) FROM seed_q GROUP BY 2
    ON CONFLICT (org_id, date) DO UPDATE SET emails_received = t.emails_received + excluded.emails_received,
      inboxes_created = t.inboxes_created + excluded.inboxes_created, storage_bytes = t.storage_bytes + excluded.storage_bytes;
    INSERT INTO hourly_email_stats AS t (org_id, date, hour, emails_received)
    SELECT ${q(org.id)}, (bucket AT TIME ZONE 'UTC')::date, EXTRACT(HOUR FROM bucket AT TIME ZONE 'UTC')::int, SUM(e)
    FROM seed_q GROUP BY 2, 3 HAVING SUM(e) > 0
    ON CONFLICT (org_id, date, hour) DO UPDATE SET emails_received = t.emails_received + excluded.emails_received;
    INSERT INTO daily_team_email_stats AS t (team_id, date, emails_received, inboxes_created, storage_bytes)
    SELECT team_id, (bucket AT TIME ZONE 'UTC')::date, SUM(e), SUM(i), SUM(e::bigint * size) FROM seed_team GROUP BY 1, 2
    ON CONFLICT (team_id, date) DO UPDATE SET emails_received = t.emails_received + excluded.emails_received,
      inboxes_created = t.inboxes_created + excluded.inboxes_created, storage_bytes = t.storage_bytes + excluded.storage_bytes;
    INSERT INTO daily_domain_email_stats AS t (org_id, date, domain_name, emails_received)
    SELECT ${q(org.id)}, d.date, s.name, round(d.e * s.f)::int
    FROM (SELECT (bucket AT TIME ZONE 'UTC')::date AS date, SUM(e) AS e FROM seed_q GROUP BY 1) d
    CROSS JOIN (VALUES ${shares(domainShare)}) AS s(name, f)
    ON CONFLICT (org_id, date, domain_name) DO UPDATE SET emails_received = t.emails_received + excluded.emails_received;
    INSERT INTO daily_sender_domain_stats AS t (org_id, date, sender_domain, emails_received)
    SELECT ${q(org.id)}, d.date, s.name, greatest(1, round(d.e * s.f))::int
    FROM (SELECT (bucket AT TIME ZONE 'UTC')::date AS date, SUM(e) AS e FROM seed_q GROUP BY 1) d
    CROSS JOIN (VALUES ${shares(senders)}) AS s(name, f)
    ON CONFLICT (org_id, date, sender_domain) DO UPDATE SET emails_received = t.emails_received + excluded.emails_received;

    INSERT INTO org_analytics_counters AS t (org_id, total_emails_received, total_inboxes_created, total_storage_bytes)
    SELECT ${q(org.id)}, SUM(e), SUM(i), SUM(e::bigint * size) FROM seed_q
    ON CONFLICT (org_id) DO UPDATE SET total_emails_received = t.total_emails_received + excluded.total_emails_received,
      total_inboxes_created = t.total_inboxes_created + excluded.total_inboxes_created, total_storage_bytes = t.total_storage_bytes + excluded.total_storage_bytes;
    INSERT INTO team_analytics_counters AS t (team_id, total_emails_received, total_inboxes_created, total_storage_bytes)
    SELECT team_id, SUM(e), SUM(i), SUM(e::bigint * size) FROM seed_team GROUP BY 1
    ON CONFLICT (team_id) DO UPDATE SET total_emails_received = t.total_emails_received + excluded.total_emails_received,
      total_inboxes_created = t.total_inboxes_created + excluded.total_inboxes_created, total_storage_bytes = t.total_storage_bytes + excluded.total_storage_bytes;`);

  log(`done. Sign in as ${OWNER.email} with the seed password.`);
}

main().catch((e) => { console.error("seed-demo failed:", e.message); process.exit(1); });
