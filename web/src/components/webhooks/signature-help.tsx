"use client";

import { useState } from "react";
import { ChevronDown, ChevronRight, ShieldCheck } from "lucide-react";

const VERIFY_SNIPPET = `import hmac, hashlib, time

def verify(secret: bytes, ts: str, body: bytes, header: str, tolerance=300) -> bool:
    if abs(time.time() - int(ts)) > tolerance:
        return False
    want = hmac.new(secret, ts.encode() + b"." + body, hashlib.sha256).hexdigest()
    # During a secret rotation the header lists one v1= entry per secret:
    # "v1=<new>,v1=<old>". Accept the request if any entry matches.
    sigs = [e.strip()[3:] for e in header.split(",") if e.strip().startswith("v1=")]
    return any(hmac.compare_digest(want, s) for s in sigs)`;

/** "Verifying deliveries": the headers, the V1 scheme, a verifier and rotation advice. */
export function SignatureHelp() {
  const [open, setOpen] = useState(false);
  return (
    <div className="rounded-xl border">
      <button
        type="button"
        onClick={() => setOpen(!open)}
        aria-expanded={open}
        className="w-full flex items-center gap-2 px-4 py-3 text-sm font-medium text-left hover:bg-muted/40 transition-colors duration-150 rounded-xl"
      >
        <ShieldCheck className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
        Verifying deliveries
        <span className="text-xs font-normal text-muted-foreground hidden sm:inline">· X-BurnerByte-Signature-V1 with X-BurnerByte-Timestamp</span>
        {open ? <ChevronDown className="h-4 w-4 ml-auto" /> : <ChevronRight className="h-4 w-4 ml-auto" />}
      </button>
      {open && (
        <div className="px-4 pb-4 space-y-3 text-sm animate-in fade-in duration-150">
          <p className="text-muted-foreground">Each delivery is a JSON <span className="font-mono">POST</span> with these headers:</p>
          <dl className="grid gap-1.5 text-xs">
            {[
              ["X-BurnerByte-Event", "Event name, e.g. email.received"],
              ["X-BurnerByte-Event-ID", "The event's id, also the body's \"id\". The same on every retry and redelivery of the event; de-duplicate on it"],
              ["X-BurnerByte-Delivery-ID", "<event id>:<webhook id>, the same on every attempt and redelivery of the event to this webhook"],
              ["X-BurnerByte-Timestamp", "Unix seconds at which this attempt was signed"],
              ["X-BurnerByte-Signature-V1", "v1= followed by hex HMAC-SHA256 of timestamp + \".\" + raw body, keyed with the webhook secret. During a rotation overlap: a comma-separated list, v1=<new>,v1=<old>"],
              ["X-BurnerByte-Signature", "Legacy: HMAC of the body only, with the current secret. It does not cover the timestamp, so it cannot stop replays; migrate to V1"],
            ].map(([h, d]) => (
              <div key={h} className="flex flex-col sm:flex-row sm:gap-3">
                <dt className="font-mono shrink-0 sm:w-56">{h}</dt>
                <dd className="text-muted-foreground">{d}</dd>
              </div>
            ))}
          </dl>
          <p className="text-muted-foreground">
            To verify, recompute <span className="font-mono">HMAC-SHA256(secret, timestamp + &quot;.&quot; + raw_body)</span>, compare it in constant time with the hex after <span className="font-mono">v1=</span>, and reject requests whose timestamp is more than a few minutes from your clock. Use the raw request bytes, not re-serialised JSON.
          </p>
          <pre className="rounded-md bg-muted p-3 text-[11px] font-mono overflow-x-auto">{VERIFY_SNIPPET}</pre>
          <p className="text-muted-foreground">
            <span className="font-medium text-foreground">Rotating the secret without dropping events.</span>{" "}
            Rotate with an overlap window: until it ends, the V1 header carries one <span className="font-mono">v1=</span> entry signed with the new secret and one with the old, so a receiver that accepts any matching entry verifies with either. Deploy the new secret to your receiver during the window; the old one stops signing when it ends. A receiver that compares the whole header with a single signature rejects deliveries during the overlap; for such a receiver, rotate without an overlap and update it straight away.
          </p>
          <p className="text-muted-foreground">
            <span className="font-medium text-foreground">Delivery is at least once.</span>{" "}
            An event can arrive more than once, for example when the mail server restarts mid-delivery and sends it again. Every copy carries the same event id and the same body, so record the ids you have handled and ignore repeats.
          </p>
          <p className="text-xs text-muted-foreground">Any 2xx counts as success; redirects are not followed. Each webhook shows its consecutive failed deliveries against the auto-disable limit and warns before it is reached; when a webhook is disabled automatically the reason is shown here.</p>
        </div>
      )}
    </div>
  );
}
