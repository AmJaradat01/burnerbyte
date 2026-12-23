// Sends mail into BurnerByte the way the internet does: over SMTP to smtpd.

import nodemailer from "nodemailer";
import type Mail from "nodemailer/lib/mailer";
import { SMTP_HOST, SMTP_PORT } from "./env";

const transport = nodemailer.createTransport({
  host: SMTP_HOST,
  port: SMTP_PORT,
  secure: false,
  // smtpd offers STARTTLS only when it has a certificate; the e2e stack has none.
  ignoreTLS: true,
  // One connection per message: parallel workers never share a session.
  pool: false,
});

export async function sendMail(message: Mail.Options): Promise<void> {
  const info = await transport.sendMail({
    from: '"E2E Sender" <sender@mailer.example>',
    ...message,
  });
  if (info.rejected.length > 0) throw new Error(`smtpd rejected ${info.rejected.join(", ")}`);
}
