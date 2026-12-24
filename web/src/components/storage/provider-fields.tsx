"use client";

import { useId, useRef, useState, type ReactNode } from "react";
import { FileBraces, Upload, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  AUTH_MODES,
  parseServiceAccountKey,
  secretFieldsFor,
  visibleFields,
  type FormField,
  type ProviderForm,
  type SecretField,
} from "@/lib/storage-providers";

/** Labels, placeholders and help per setting; some differ by kind. */
function spec(field: FormField, form: ProviderForm): { label: string; placeholder?: string; help?: string; mono?: boolean } {
  const k = form.kind;
  switch (field) {
    case "name":
      return { label: "Name", placeholder: "e.g. Archive bucket", help: "Shown in this list and in the audit log." };
    case "bucket":
      return k === "azure"
        ? { label: "Container", placeholder: "burnerbyte", mono: true, help: "A private container used by BurnerByte alone." }
        : { label: "Bucket", placeholder: "burnerbyte", mono: true, help: "A private bucket used by BurnerByte alone: the orphan sweep deletes unreferenced objects under attachments/." };
    case "endpoint":
      if (k === "minio") return { label: "Endpoint", placeholder: "minio.example.com:9000", mono: true, help: "host:port, or an http(s) URL. It must resolve to a public address unless its network is allowed in security.storage_allowed_cidrs." };
      if (k === "s3") return { label: "Endpoint (optional)", placeholder: "https://s3.example.com", mono: true, help: "Only for an S3-compatible service; leave empty for AWS." };
      if (k === "azure") return { label: "Blob service URL (optional)", placeholder: "https://account.blob.core.windows.net", mono: true, help: "Only for sovereign clouds or a custom domain." };
      return { label: "Endpoint (optional)", placeholder: "https://storage.googleapis.com", mono: true, help: "Only for a GCS-compatible server; leave empty for Google Cloud." };
    case "region":
      return k === "s3"
        ? { label: "Region", placeholder: "us-east-1", mono: true }
        : { label: "Region (optional)", placeholder: "us-east-1", mono: true, help: "Only if your server is configured with one." };
    case "accessKeyId":
      return { label: "Access key ID", placeholder: k === "r2" ? "R2 token access key ID" : "AKIA…", mono: true };
    case "accountId":
      return { label: "Account ID", placeholder: "32 hexadecimal characters", mono: true, help: "In the Cloudflare dashboard, on the R2 overview page." };
    case "accountName":
      return { label: "Storage account", placeholder: "mystorageaccount", mono: true };
    case "projectId":
      return { label: "Project ID (optional)", placeholder: "my-project", mono: true, help: "Only needed to create the bucket; taken from the key when it has one." };
    case "path":
      return { label: "Directory", placeholder: "/var/lib/burnerbyte/attachments", mono: true, help: "An absolute path both the API and smtpd can write. System directories are refused." };
    case "useSSL":
      return { label: "Use HTTPS", help: "For an endpoint given as host:port. A URL's scheme decides on its own." };
    case "createBucket":
      return { label: "Create the bucket if it is missing", help: "Needs the create permission, which a least-privilege credential does not have. Creating the bucket yourself is simpler." };
    case "addressing":
      return { label: "Addressing" };
    case "jurisdiction":
      return { label: "Jurisdiction" };
    case "secret_access_key":
      return { label: k === "r2" ? "Secret access key (R2 token)" : "Secret access key" };
    case "session_token":
      return { label: "Session token (optional)", help: "Only for temporary credentials." };
    case "account_key":
      return { label: "Account key" };
    case "sas_token":
      return { label: "SAS token", help: "A service SAS on the container with the racwdl permissions, HTTPS only." };
    case "connection_string":
      return { label: "Connection string" };
    case "service_account_json":
      return { label: "Service-account JSON key" };
    default:
      return { label: field };
  }
}

export interface ProviderFieldsProps {
  form: ProviderForm;
  onChange: (patch: Partial<ProviderForm>) => void;
  onSecretChange: (field: SecretField, value: string) => void;
  /** Messages for the fields that should show one now. */
  errors: Partial<Record<FormField, string>>;
  onBlurField?: (field: FormField) => void;
  /** Secret fields the saved provider holds: left blank, they are kept. */
  secretSet?: readonly string[];
  showName?: boolean;
  disabled?: boolean;
}

/**
 * The settings of one storage provider kind: the sign-in method, the
 * non-secret settings and the secrets that method uses. Shared by the admin
 * settings and the setup wizard. Secrets are never prefilled: when editing,
 * a blank secret keeps the stored one.
 */
export function ProviderFields({ form, onChange, onSecretChange, errors, onBlurField, secretSet = [], showName = true, disabled }: ProviderFieldsProps) {
  const base = useId();
  const id = (f: string) => `${base}-${f}`;
  const modes = AUTH_MODES[form.kind];
  const mode = modes.find((m) => m.mode === form.authMode) ?? modes[0];
  const fields = visibleFields(form);
  const text = fields.filter((f) => !["useSSL", "createBucket", "addressing", "jurisdiction"].includes(f));
  const secrets = secretFieldsFor(form);
  // Secrets sit right after the key ID they belong with, or after the
  // other settings when there is no key ID.
  const keyAt = text.indexOf("accessKeyId");
  const textBefore = (keyAt >= 0 ? text.slice(0, keyAt + 1) : text).filter((f) => f !== "name");
  const textAfter = keyAt >= 0 ? text.slice(keyAt + 1) : [];

  const describedBy = (f: FormField, hasHelp: boolean) =>
    [hasHelp ? `${id(f)}-help` : "", errors[f] ? `${id(f)}-error` : ""].filter(Boolean).join(" ") || undefined;

  const fieldShell = (f: FormField, control: ReactNode, s: { label: string; help?: string }, wide = false) => (
    <div key={f} className={`space-y-1.5 ${wide ? "sm:col-span-2" : ""}`}>
      <Label htmlFor={id(f)}>{s.label}</Label>
      {control}
      {s.help && <p id={`${id(f)}-help`} className="text-xs text-muted-foreground">{s.help}</p>}
      {errors[f] && <p id={`${id(f)}-error`} className="text-xs text-destructive">{errors[f]}</p>}
    </div>
  );

  const textInput = (f: Exclude<FormField, SecretField>) => {
    const s = spec(f, form);
    const value = form[f as keyof ProviderForm] as string;
    return fieldShell(
      f,
      <Input
        id={id(f)}
        value={value}
        onChange={(e) => onChange({ [f]: e.target.value } as Partial<ProviderForm>)}
        onBlur={() => onBlurField?.(f)}
        placeholder={s.placeholder}
        className={s.mono ? "font-mono text-sm" : undefined}
        aria-invalid={!!errors[f]}
        aria-describedby={describedBy(f, !!s.help)}
        autoComplete="off"
        spellCheck={false}
        disabled={disabled}
      />,
      s,
      f === "path" || f === "endpoint",
    );
  };

  return (
    <div className="grid gap-4 sm:grid-cols-2">
      {showName && textInput("name")}

      {modes.length > 1 && (
        <div className="space-y-1.5 sm:col-span-2">
          <Label htmlFor={id("authMode")}>Sign-in method</Label>
          <Select value={mode.mode} onValueChange={(v) => onChange({ authMode: v })} disabled={disabled}>
            <SelectTrigger id={id("authMode")} className="w-full" aria-describedby={mode.description ? `${id("authMode")}-help` : undefined}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {modes.map((m) => <SelectItem key={m.mode} value={m.mode}>{m.label}</SelectItem>)}
            </SelectContent>
          </Select>
          {mode.description && <p id={`${id("authMode")}-help`} className="text-xs text-muted-foreground">{mode.description}</p>}
        </div>
      )}

      {textBefore.map((f) => textInput(f as Exclude<FormField, SecretField>))}

      {secrets.map((f) =>
        f === "service_account_json" ? (
          <ServiceAccountKeyField
            key={f}
            id={id(f)}
            value={form.secrets[f]}
            stored={secretSet.includes(f)}
            error={errors[f]}
            onChange={(v) => onSecretChange(f, v)}
            onBlur={() => onBlurField?.(f)}
            disabled={disabled}
          />
        ) : (
          fieldShell(
            f,
            <Input
              id={id(f)}
              type="password"
              value={form.secrets[f]}
              onChange={(e) => onSecretChange(f, e.target.value)}
              onBlur={() => onBlurField?.(f)}
              placeholder={secretSet.includes(f) ? "Secret set — leave blank to keep it" : undefined}
              className="font-mono text-sm"
              aria-invalid={!!errors[f]}
              aria-describedby={describedBy(f, !!spec(f, form).help || secretSet.includes(f))}
              autoComplete="new-password"
              spellCheck={false}
              disabled={disabled}
            />,
            { ...spec(f, form), help: [spec(f, form).help, secretSet.includes(f) ? "A value is stored. It is never shown; type a new one to replace it." : ""].filter(Boolean).join(" ") || undefined },
            f === "connection_string" || f === "sas_token",
          )
        ),
      )}

      {textAfter.map((f) => textInput(f as Exclude<FormField, SecretField>))}

      {fields.includes("addressing") && fieldShell(
        "addressing",
        <Select value={form.addressing} onValueChange={(v) => onChange({ addressing: v })} disabled={disabled}>
          <SelectTrigger id={id("addressing")} className="w-full" aria-describedby={`${id("addressing")}-help`}><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value="auto">Automatic</SelectItem>
            <SelectItem value="path">Path-style</SelectItem>
            <SelectItem value="virtual">Virtual-hosted</SelectItem>
          </SelectContent>
        </Select>,
        { label: "Addressing", help: "Automatic uses virtual-hosted style, and path style for bucket names with dots." },
      )}

      {fields.includes("jurisdiction") && fieldShell(
        "jurisdiction",
        <Select value={form.jurisdiction || "default"} onValueChange={(v) => onChange({ jurisdiction: v === "default" ? "" : v })} disabled={disabled}>
          <SelectTrigger id={id("jurisdiction")} className="w-full" aria-describedby={`${id("jurisdiction")}-help`}><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value="default">Default</SelectItem>
            <SelectItem value="eu">EU</SelectItem>
            <SelectItem value="fedramp">FedRAMP</SelectItem>
          </SelectContent>
        </Select>,
        { label: "Jurisdiction", help: "Only for a bucket created in a jurisdiction." },
      )}

      {fields.includes("useSSL") && (
        <SwitchRow id={id("useSSL")} checked={form.useSSL} onChange={(v) => onChange({ useSSL: v })} {...spec("useSSL", form)} disabled={disabled} />
      )}
      {fields.includes("createBucket") && (
        <SwitchRow id={id("createBucket")} checked={form.createBucket} onChange={(v) => onChange({ createBucket: v })} {...spec("createBucket", form)} disabled={disabled} />
      )}
      {errors.projectId && !fields.includes("projectId") && <p className="text-xs text-destructive sm:col-span-2">{errors.projectId}</p>}
    </div>
  );
}

function SwitchRow({ id, checked, onChange, label, help, disabled }: { id: string; checked: boolean; onChange: (v: boolean) => void; label: string; help?: string; disabled?: boolean }) {
  return (
    <div className="flex items-start justify-between gap-3 rounded-lg border p-3 sm:col-span-2">
      <div className="space-y-0.5">
        <Label htmlFor={id} className="cursor-pointer">{label}</Label>
        {help && <p id={`${id}-help`} className="text-xs text-muted-foreground">{help}</p>}
      </div>
      <Switch id={id} checked={checked} onCheckedChange={onChange} aria-describedby={help ? `${id}-help` : undefined} disabled={disabled} />
    </div>
  );
}

/**
 * A Google service-account key, pasted or read from a .json file in the
 * browser. Once a valid key is in, only who it belongs to is shown, never
 * the key itself; the server never returns it either.
 */
function ServiceAccountKeyField({ id, value, stored, error, onChange, onBlur, disabled }: {
  id: string;
  value: string;
  stored: boolean;
  error?: string;
  onChange: (v: string) => void;
  onBlur: () => void;
  disabled?: boolean;
}) {
  const fileRef = useRef<HTMLInputElement>(null);
  const [readError, setReadError] = useState<string | null>(null);
  const parsed = value.trim() ? parseServiceAccountKey(value.trim()) : null;
  const loaded = parsed?.ok ? parsed : null;

  const readFile = async (file: File | undefined) => {
    setReadError(null);
    if (!file) return;
    if (file.size > 64 * 1024) {
      setReadError("This file is too large to be a service-account key.");
      return;
    }
    try {
      onChange(await file.text());
    } catch {
      setReadError("The file could not be read.");
    } finally {
      if (fileRef.current) fileRef.current.value = "";
    }
  };

  const msg = readError ?? error;
  const helpId = `${id}-help`;
  return (
    <div className="space-y-1.5 sm:col-span-2">
      {loaded ? <p className="text-sm font-medium leading-none">Service-account JSON key</p> : <Label htmlFor={id}>Service-account JSON key</Label>}
      {loaded ? (
        <div className="flex items-center gap-3 rounded-lg border bg-muted/40 p-3" role="status">
          <FileBraces className="h-4 w-4 shrink-0 text-success" aria-hidden="true" />
          <p className="min-w-0 flex-1 text-sm">
            Key for <span className="font-mono break-all">{loaded.clientEmail}</span> loaded. It is not shown again.
          </p>
          <Button type="button" variant="ghost" size="sm" className="gap-1" onClick={() => onChange("")} disabled={disabled} aria-label="Remove the service-account key">
            <X className="h-3.5 w-3.5" aria-hidden="true" /> Remove
          </Button>
        </div>
      ) : (
        <>
          <Textarea
            id={id}
            value={value}
            onChange={(e) => onChange(e.target.value)}
            onBlur={onBlur}
            rows={4}
            placeholder={stored ? "A key is stored — leave blank to keep it, or paste a new one" : "Paste the contents of the key's JSON file"}
            className="max-h-40 font-mono text-xs"
            aria-invalid={!!msg}
            aria-describedby={[helpId, msg ? `${id}-error` : ""].filter(Boolean).join(" ")}
            autoComplete="off"
            spellCheck={false}
            disabled={disabled}
          />
          <div className="flex flex-wrap items-center gap-2">
            <input
              ref={fileRef}
              type="file"
              accept="application/json,.json"
              className="sr-only"
              tabIndex={-1}
              aria-hidden="true"
              onChange={(e) => void readFile(e.target.files?.[0])}
            />
            <Button type="button" variant="outline" size="sm" className="gap-1.5" onClick={() => fileRef.current?.click()} disabled={disabled}>
              <Upload className="h-3.5 w-3.5" aria-hidden="true" /> Upload key file
            </Button>
            <span className="text-xs text-muted-foreground">The file is read in your browser and sent only when you test or save.</span>
          </div>
        </>
      )}
      <p id={helpId} className="text-xs text-muted-foreground">
        Create a key for a service account under IAM → Service accounts → Keys.{stored && !loaded ? " A key is stored; it is never shown." : ""}
      </p>
      {msg && <p id={`${id}-error`} className="text-xs text-destructive">{msg}</p>}
    </div>
  );
}
