import { formatBytes } from "@/lib/analytics-range";

export { formatBytes };

// Stored files and moves between storage providers: the shapes the API
// answers with (internal/handler/storage_migration.go) and the request
// bodies the page builds, checked against the API document in
// openapi-contract.test.ts.

export const TYPE_GROUPS = ["image", "pdf", "document", "spreadsheet", "archive", "text", "calendar", "audio", "video", "email", "other"] as const;
export type TypeGroup = (typeof TYPE_GROUPS)[number];

export const TYPE_LABELS: Record<TypeGroup, string> = {
  image: "Images",
  pdf: "PDFs",
  document: "Documents",
  spreadsheet: "Spreadsheets",
  archive: "Archives",
  text: "Text",
  calendar: "Calendar invites",
  audio: "Audio",
  video: "Video",
  email: "Attached emails",
  other: "Other",
};

export interface StoredFile {
  id: string;
  kind: "attachment";
  org_id: string;
  org_name: string;
  inbox_id: string;
  inbox_address: string;
  email_id: string;
  email_subject: string;
  email_sender: string;
  filename: string;
  content_type: string;
  type_group: TypeGroup;
  size_bytes: number;
  created_at: string;
  provider_id: string;
  move: { job_id: string; state: "pending" | "copying"; target_provider_id: string | null } | null;
}

export interface StoredFilePage {
  entries: StoredFile[];
  next_cursor?: string;
}

export interface StoredFileTotals {
  count: number;
  bytes: number;
  by_provider: { provider_id: string; count: number; bytes: number }[];
}

export type MigrationState =
  | "queued" | "running" | "paused" | "cancelling" | "cancelled" | "completed" | "completed_with_errors" | "failed";

export type SourceDeletionMode = "immediate" | "delayed" | "keep";

export interface StorageMigration {
  id: string;
  mode: "move" | "new_files_only";
  state: MigrationState;
  target_provider_id: string | null;
  target_provider_name: string;
  selection_kind: "ids" | "filter" | "none";
  include_new_files: boolean;
  activated_target: boolean;
  snapshot_at?: string;
  catchup_passes: number;
  source_deletion: SourceDeletionMode;
  source_deletion_days?: number;
  concurrency: number;
  bandwidth_bytes_per_sec: number;
  total_items: number;
  total_bytes: number;
  moved_items: number;
  moved_bytes: number;
  failed_items: number;
  skipped_items: number;
  cancelled_items: number;
  error?: string;
  created_by?: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
  updated_at: string;
  version: number;
}

export interface MigrationProgress {
  job: StorageMigration;
  stats: {
    in_flight: number;
    pending: number;
    remaining_bytes: number;
    bytes_last_minute: number;
    kept_sources: number;
    scheduled_source_deletions: number;
  };
  rate_bytes_per_sec: number;
  eta_seconds: number | null;
  moved_files_stay_moved: boolean;
}

export interface MigrationList {
  migrations: StorageMigration[];
  has_more: boolean;
  active: StorageMigration | null;
  default_concurrency: number;
}

export type ItemState = "pending" | "copying" | "moved" | "skipped" | "failed" | "cancelled";

export interface MigrationItem {
  id: number;
  attachment_id: string;
  filename: string;
  size_bytes: number;
  source_provider_id: string;
  state: ItemState;
  attempts: number;
  error: string;
  checksum_sha256?: string;
  finished_at?: string;
}

/** A storage provider as GET /admin/storage/providers lists it. */
export interface StorageProviderSummary {
  id: string;
  kind: string;
  name: string;
  active: boolean;
  managed_by_config: boolean;
  last_test: { at: string; ok: boolean; message: string } | null;
  usage?: { objects: number; bytes: number; pending_deletion: number };
}

export const KIND_LABELS: Record<string, string> = {
  minio: "MinIO",
  local: "Local disk",
  s3: "Amazon S3",
  r2: "Cloudflare R2",
  azure: "Azure Blob Storage",
  gcs: "Google Cloud Storage",
};

// ── Filters ─────────────────────────────────────────────────────────────────

/** Age presets: files older than N days, or received within the last N days. */
export const AGE_OPTIONS = [
  { value: "", label: "Any age" },
  { value: "newer:1", label: "Last 24 hours" },
  { value: "newer:7", label: "Last 7 days" },
  { value: "newer:30", label: "Last 30 days" },
  { value: "older:30", label: "Older than 30 days" },
  { value: "older:90", label: "Older than 90 days" },
  { value: "older:180", label: "Older than 180 days" },
  { value: "older:365", label: "Older than a year" },
] as const;

export interface FileFilter {
  orgId: string;
  type: TypeGroup | "";
  providerId: string;
  age: string;
  search: string;
}

export const EMPTY_FILTER: FileFilter = { orgId: "", type: "", providerId: "", age: "", search: "" };

export type FileSort = "created_desc" | "created_asc" | "size_desc" | "size_asc";

function parseAge(age: string): { older?: number; newer?: number } {
  const [kind, raw] = age.split(":");
  const n = Number(raw);
  if (!Number.isInteger(n) || n <= 0) return {};
  if (kind === "older") return { older: n };
  if (kind === "newer") return { newer: n };
  return {};
}

/** Whether any filter narrows the list. */
export function isFiltered(f: FileFilter): boolean {
  return !!(f.orgId || f.type || f.providerId || f.age || f.search.trim());
}

/** The query parameters of the file list and totals endpoints. */
export function filterParams(f: FileFilter): Record<string, string> {
  const p: Record<string, string> = {};
  if (f.orgId) p.org_id = f.orgId;
  if (f.type) p.type = f.type;
  if (f.providerId) p.provider_id = f.providerId;
  const age = parseAge(f.age);
  if (age.older) p.older_than_days = String(age.older);
  if (age.newer) p.newer_than_days = String(age.newer);
  if (f.search.trim()) p.q = f.search.trim();
  return p;
}

/** The same filter as a move's selection (StoredFileFilter). */
export function filterBody(f: FileFilter): Record<string, unknown> {
  const body: Record<string, unknown> = {};
  if (f.orgId) body.org_ids = [f.orgId];
  if (f.type) body.type_groups = [f.type];
  if (f.providerId) body.provider_ids = [f.providerId];
  const age = parseAge(f.age);
  if (age.older) body.older_than_days = age.older;
  if (age.newer) body.newer_than_days = age.newer;
  if (f.search.trim()) body.search = f.search.trim();
  return body;
}

/** A stable key for a filter and sort, for query keys and resetting pages. */
export function filterKey(f: FileFilter, sort: FileSort = "created_desc"): string {
  return JSON.stringify([f.orgId, f.type, f.providerId, f.age, f.search.trim(), sort]);
}

// ── Selection ───────────────────────────────────────────────────────────────

/**
 * What the owner picked to move: rows by ID (with their sizes, for the
 * totals), or every file matching the filter, however many pages that is.
 */
export type FileSelection =
  | { kind: "ids"; sizes: ReadonlyMap<string, number> }
  | { kind: "all"; filter: FileFilter };

export const EMPTY_SELECTION: FileSelection = { kind: "ids", sizes: new Map() };

export function toggleRow(sel: FileSelection, file: Pick<StoredFile, "id" | "size_bytes">): FileSelection {
  const sizes = new Map(sel.kind === "ids" ? sel.sizes : []);
  if (sizes.has(file.id)) sizes.delete(file.id);
  else sizes.set(file.id, file.size_bytes);
  return { kind: "ids", sizes };
}

/** Selects the page, or clears it when every row on it is already selected. */
export function togglePage(sel: FileSelection, rows: readonly Pick<StoredFile, "id" | "size_bytes">[]): FileSelection {
  const sizes = new Map(sel.kind === "ids" ? sel.sizes : []);
  const all = rows.length > 0 && rows.every((r) => sizes.has(r.id));
  for (const r of rows) {
    if (all) sizes.delete(r.id);
    else sizes.set(r.id, r.size_bytes);
  }
  return { kind: "ids", sizes };
}

export function pageState(sel: FileSelection, rows: readonly Pick<StoredFile, "id">[]): "none" | "some" | "all" {
  if (rows.length === 0) return "none";
  if (sel.kind === "all") return "all";
  const n = rows.filter((r) => sel.sizes.has(r.id)).length;
  return n === 0 ? "none" : n === rows.length ? "all" : "some";
}

export function isSelected(sel: FileSelection, id: string): boolean {
  return sel.kind === "all" || sel.sizes.has(id);
}

/** How many files and bytes the selection covers. */
export function selectionTotals(sel: FileSelection, matching: StoredFileTotals | undefined): { count: number; bytes: number } | null {
  if (sel.kind === "all") return matching ? { count: matching.count, bytes: matching.bytes } : null;
  let bytes = 0;
  for (const b of sel.sizes.values()) bytes += b;
  return { count: sel.sizes.size, bytes };
}

export function selectionCount(sel: FileSelection, matching: StoredFileTotals | undefined): number {
  return selectionTotals(sel, matching)?.count ?? 0;
}

/** At most this many files can be moved by ID; more need "all matching". */
export const MAX_SELECTED_IDS = 10000;

// ── Requests ────────────────────────────────────────────────────────────────

export interface MoveForm {
  targetId: string;
  sourceDeletion: SourceDeletionMode;
  deletionDays: number;
  includeNewFiles: boolean;
  activateTarget: boolean;
  concurrency: number | null;
  /** Total bandwidth in MB/s; 0 is unlimited. */
  bandwidthMBps: number;
}

/** The body of POST /admin/storage/migrations for a move. */
export function moveBody(sel: FileSelection, form: MoveForm, password: string, confirm: string): Record<string, unknown> {
  const body: Record<string, unknown> = {
    mode: "move",
    target_provider_id: form.targetId,
    selection: sel.kind === "all" ? { filter: filterBody(sel.filter) } : { ids: [...sel.sizes.keys()] },
    // Files stored while the move runs can only be picked up by a filter.
    include_new_files: sel.kind === "all" && form.includeNewFiles,
    activate_target: form.activateTarget,
    source_deletion: form.sourceDeletion === "delayed"
      ? { mode: "delayed", days: form.deletionDays }
      : { mode: form.sourceDeletion },
    password,
    confirm,
  };
  if (form.concurrency) body.concurrency = form.concurrency;
  if (form.bandwidthMBps > 0) body.bandwidth_bytes_per_sec = Math.round(form.bandwidthMBps * 1024 * 1024);
  return body;
}

/** The body for "new files only": make the target active, move nothing. */
export function newFilesOnlyBody(targetId: string, password: string, confirm: string): Record<string, unknown> {
  return { mode: "new_files_only", target_provider_id: targetId, include_new_files: false, activate_target: true, password, confirm };
}

export type MoveAction = "pause" | "resume" | "cancel" | "retry" | "release-sources";

/** The word a control action's confirmation must repeat. */
export function confirmWord(action: MoveAction): string {
  return action === "release-sources" ? "delete" : action;
}

export function controlBody(password: string, confirm: string): Record<string, unknown> {
  return { password, confirm };
}

/** Which controls apply in a state. */
export function availableActions(job: Pick<StorageMigration, "state" | "failed_items" | "mode">, keptSources: number): MoveAction[] {
  if (job.mode !== "move") return [];
  const out: MoveAction[] = [];
  switch (job.state) {
    case "queued":
    case "running":
      out.push("pause", "cancel");
      break;
    case "paused":
      out.push("resume", "cancel");
      break;
  }
  if (job.failed_items > 0 && ["running", "paused", "completed_with_errors", "failed"].includes(job.state)) out.push("retry");
  if (keptSources > 0 && isFinal(job.state)) out.push("release-sources");
  return out;
}

export const ACTION_LABELS: Record<MoveAction, string> = {
  pause: "Pause",
  resume: "Resume",
  cancel: "Cancel move",
  retry: "Retry failed",
  "release-sources": "Delete kept sources",
};

// ── Display ─────────────────────────────────────────────────────────────────

export function isFinal(state: MigrationState): boolean {
  return state === "cancelled" || state === "completed" || state === "completed_with_errors" || state === "failed";
}

export const STATE_LABELS: Record<MigrationState, string> = {
  queued: "Queued",
  running: "Moving",
  paused: "Paused",
  cancelling: "Cancelling",
  cancelled: "Cancelled",
  completed: "Completed",
  completed_with_errors: "Completed with errors",
  failed: "Failed",
};

export type BadgeTone = "default" | "secondary" | "success" | "warning" | "destructive" | "info" | "outline";

export function stateTone(state: MigrationState): BadgeTone {
  switch (state) {
    case "running":
    case "queued":
      return "info";
    case "paused":
    case "cancelling":
    case "completed_with_errors":
      return "warning";
    case "completed":
      return "success";
    case "failed":
      return "destructive";
    default:
      return "secondary";
  }
}

export const DELETION_LABELS: Record<SourceDeletionMode, string> = {
  immediate: "Delete the old copy once each file is moved",
  delayed: "Delete the old copy after a number of days",
  keep: "Keep the old copy",
};

export function deletionSummary(job: Pick<StorageMigration, "source_deletion" | "source_deletion_days">): string {
  switch (job.source_deletion) {
    case "immediate":
      return "Old copies deleted after each file moves";
    case "delayed":
      return `Old copies deleted after ${job.source_deletion_days ?? 0} day${job.source_deletion_days === 1 ? "" : "s"}`;
    default:
      return "Old copies kept";
  }
}

export function formatRate(bytesPerSec: number): string {
  return bytesPerSec > 0 ? `${formatBytes(bytesPerSec)}/s` : "—";
}

/** A duration in seconds as "45s", "12 min", "3 h 5 min" or "2 d 4 h". */
export function formatDuration(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds) || seconds < 0) return "—";
  const s = Math.round(seconds);
  if (s < 60) return `${s}s`;
  const m = Math.round(s / 60);
  if (m < 60) return `${m} min`;
  const h = Math.floor(s / 3600);
  if (h < 24) {
    const rm = Math.round((s - h * 3600) / 60);
    return rm > 0 ? `${h} h ${rm} min` : `${h} h`;
  }
  const d = Math.floor(h / 24);
  const rh = h - d * 24;
  return rh > 0 ? `${d} d ${rh} h` : `${d} d`;
}

/** Share of the move done, by bytes (by files when there are no bytes). */
export function progressPercent(job: Pick<StorageMigration, "total_items" | "total_bytes" | "moved_items" | "moved_bytes" | "failed_items" | "skipped_items" | "cancelled_items">): number {
  if (job.total_bytes > 0) return Math.min(100, Math.floor((job.moved_bytes / job.total_bytes) * 100));
  if (job.total_items === 0) return 0;
  const done = job.moved_items + job.failed_items + job.skipped_items + job.cancelled_items;
  return Math.min(100, Math.floor((done / job.total_items) * 100));
}

export function plural(n: number, one: string, many = `${one}s`): string {
  return `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
}

/**
 * Providers a move can target: their last connection test passed. The
 * reason says why the others are not offered.
 */
export function targetChoices(providers: readonly StorageProviderSummary[]): { provider: StorageProviderSummary; eligible: boolean; reason: string }[] {
  return providers.map((p) => {
    if (!p.last_test) return { provider: p, eligible: false, reason: "Not tested yet" };
    if (!p.last_test.ok) return { provider: p, eligible: false, reason: "Last connection test failed" };
    return { provider: p, eligible: true, reason: "" };
  });
}
