// Reads the mail BurnerByte sends (verification links, invites) from
// Mailpit, the SMTP sink the setup wizard points the outbound mailer at.

import { expect } from "@playwright/test";
import { MAILPIT_URL } from "./env";

interface Summary {
  ID: string;
  Subject: string;
  To: { Address: string }[];
}

export interface Message {
  ID: string;
  Subject: string;
  Text: string;
  HTML: string;
}

async function search(to: string): Promise<Summary[]> {
  const q = encodeURIComponent(`to:"${to}"`);
  const res = await fetch(`${MAILPIT_URL}/api/v1/search?query=${q}`);
  if (!res.ok) throw new Error(`mailpit search: ${res.status}`);
  const body = (await res.json()) as { messages: Summary[] };
  return body.messages ?? [];
}

/** Waits for a message to `to` whose subject matches, and returns it whole. */
export async function waitForMail(to: string, subject: RegExp): Promise<Message> {
  let found: Summary | undefined;
  await expect
    .poll(
      async () => {
        found = (await search(to)).find((m) => subject.test(m.Subject));
        return found !== undefined;
      },
      { message: `mail to ${to} matching ${subject}`, timeout: 30_000 },
    )
    .toBe(true);
  const res = await fetch(`${MAILPIT_URL}/api/v1/message/${found!.ID}`);
  if (!res.ok) throw new Error(`mailpit message: ${res.status}`);
  return (await res.json()) as Message;
}

/** The first link in a message's text part that starts with `prefix`. */
export function linkIn(message: Message, prefix: string): string {
  const escaped = prefix.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = (message.Text + "\n" + message.HTML).match(new RegExp(`${escaped}[^\\s"'<>]*`));
  if (!m) throw new Error(`no link starting with ${prefix} in "${message.Subject}"`);
  return m[0].replace(/&amp;/g, "&");
}
