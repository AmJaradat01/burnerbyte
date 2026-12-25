"use client";

import { useId, useState } from "react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { CircleExclamationPoint, ChevronDown, ChevronRight, CodeXml } from "lucide-react";
import { EVENT_INFO, isValidWebhookUrl } from "./event-info";

/** One subscribable event: what it is, a switch, and its example payload. */
export function EventCard({ info, selected, onToggle }: { info: typeof EVENT_INFO[number]; selected: boolean; onToggle: () => void }) {
  const [showExample, setShowExample] = useState(false);
  const Icon = info.icon;

  return (
    <div className={cn(
      "rounded-lg border p-3 transition-colors duration-150",
      selected ? "border-primary/40 bg-primary/5" : "border-border hover:bg-muted/40",
    )}>
      <label className="flex items-start gap-3 cursor-pointer">
        <div className="flex items-center justify-center h-8 w-8 rounded-md bg-muted shrink-0 mt-0.5" aria-hidden="true">
          <Icon className="h-4 w-4 text-muted-foreground" />
        </div>
        <div className="flex-1 min-w-0">
          <div className="flex items-center gap-2">
            <span className="text-sm font-medium">{info.label}</span>
            <Badge variant="outline" className="text-[10px] font-mono ml-auto shrink-0">{info.key}</Badge>
          </div>
          <p className="text-xs text-muted-foreground mt-1">{info.description}</p>
        </div>
        <Switch checked={selected} onCheckedChange={onToggle} className="mt-1 shrink-0" aria-label={`Subscribe to ${info.label}`} />
      </label>
      <button
        type="button"
        onClick={() => setShowExample(!showExample)}
        className="ml-11 mt-2 inline-flex items-center gap-1 text-[11px] text-muted-foreground hover:text-foreground transition-colors duration-150 rounded focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
        aria-expanded={showExample}
      >
        <CodeXml className="h-3 w-3" aria-hidden="true" />
        {showExample ? "Hide" : "Show"} example payload
        {showExample ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
      </button>
      {showExample && (
        <pre className="ml-11 mt-1.5 rounded-md bg-muted p-2 text-[11px] font-mono text-muted-foreground overflow-x-auto whitespace-pre-wrap break-all">
          {info.example}
        </pre>
      )}
    </div>
  );
}

/** The endpoint URL, with the https requirement shown as you type. */
export function UrlInput({ url, onChange }: { url: string; onChange: (v: string) => void }) {
  const showError = url.length > 0 && !isValidWebhookUrl(url);
  const id = useId();

  return (
    <div className="space-y-2">
      <Label htmlFor={id}>Endpoint URL</Label>
      <Input
        id={id}
        value={url}
        onChange={(e) => onChange(e.target.value)}
        placeholder="https://your-server.com/webhooks/burnerbyte"
        type="url"
        className={showError ? "border-destructive focus-visible:ring-destructive" : ""}
        aria-invalid={showError}
        aria-describedby={showError ? `${id}-error` : undefined}
      />
      {showError && (
        <p id={`${id}-error`} className="text-xs text-destructive flex items-center gap-1">
          <CircleExclamationPoint className="h-3 w-3" />
          URL must use https:// (required for signature verification)
        </p>
      )}
      <p className="text-[11px] text-muted-foreground">Payloads are signed with HMAC-SHA256 over the timestamp and body (X-BurnerByte-Signature-V1). Localhost and private IPs are blocked.</p>
    </div>
  );
}

/** The event cards; at least one must be on. */
export function EventSelector({ events, onToggle }: { events: string[]; onToggle: (event: string) => void }) {
  return (
    <div className="space-y-3">
      <div>
        <Label className="text-sm font-medium">Events</Label>
        <p className="text-xs text-muted-foreground mt-0.5">Which events should trigger a delivery.</p>
      </div>
      <div className="space-y-2">
        {EVENT_INFO.map((info) => (
          <EventCard key={info.key} info={info} selected={events.includes(info.key)} onToggle={() => onToggle(info.key)} />
        ))}
      </div>
      {events.length === 0 && (
        <p className="text-xs text-destructive flex items-center gap-1">
          <CircleExclamationPoint className="h-3 w-3" /> Select at least one event
        </p>
      )}
    </div>
  );
}
