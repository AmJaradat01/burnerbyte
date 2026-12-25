/**
 * Page placeholders shown while a page loads.
 *
 * Each page's loading.tsx (shown by the router while the page's code and
 * payload arrive) and the page itself (while it waits for the caller's
 * permissions and its first data) render the same component, so the
 * placeholder stays put from the click until the data is on screen instead
 * of being swapped for a different loader halfway. They copy the page's own
 * layout: the real heading, the same grid and the same heights, so nothing
 * moves when the content replaces them.
 *
 * RouteLoading marks a placeholder for assistive technology: the shapes are
 * hidden, the region is aria-busy, and a polite status says what is
 * loading. PageProgress (the bar at the top) stays hidden while one is on
 * screen, so a navigation never shows two loaders.
 */
import type { ReactNode } from "react";
import {
  BuildingComplex, Globe, Key, LinkHorizontal, type LucideIcon, Settings, Shield, Users,
} from "lucide-react";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { EmailListSkeleton } from "@/components/inbox/email-list";
import { cn } from "@/lib/utils";

/** Attribute that marks a page placeholder on screen (see PageProgress). */
export const ROUTE_LOADING_ATTR = "data-route-loading";

export function RouteLoading({ label, children, className }: { label: string; children: ReactNode; className?: string }) {
  return (
    <div {...{ [ROUTE_LOADING_ATTR]: "" }} aria-busy="true">
      <p role="status" aria-live="polite" className="sr-only">{label}</p>
      <div aria-hidden="true" className={className}>
        {children}
      </div>
    </div>
  );
}

/**
 * Classes for a page description that can wrap on a phone (it names a team,
 * or counts things): two lines' room and at most two lines below sm, one line
 * from sm up, so the header is as tall as its placeholder
 * (PageHeaderSkeleton with phoneDescriptionLines={2}) whatever the text.
 */
export const TWO_LINE_PHONE_DESCRIPTION = "min-h-10 line-clamp-2 sm:min-h-0 sm:line-clamp-none";

/**
 * Shows a result that replaces a list placeholder (an empty state) in at
 * least the room the placeholder took: the placeholder is laid out
 * invisibly in the same grid cell, so the result starts where the
 * placeholder started and nothing below it moves up when the list turns out
 * to be empty. A taller result grows the room as usual.
 */
export function PlaceholderRoom({ placeholder, children }: { placeholder: ReactNode; children: ReactNode }) {
  return (
    <div className="grid">
      <div aria-hidden="true" className="invisible col-start-1 row-start-1 space-y-6">{placeholder}</div>
      <div className="col-start-1 row-start-1 flex flex-col justify-center">{children}</div>
    </div>
  );
}

/** One line of text-sm (20px) with a bar of the given width. */
function TextLine({ className }: { className: string }) {
  return (
    <div className="flex h-5 items-center">
      <Skeleton className={cn("h-3.5", className)} />
    </div>
  );
}

/** The header the list pages share: icon tile, title, a description line
 *  and the action buttons on the right (widths in pixels). */
export function PageHeaderSkeleton({ icon: Icon, title, description, actions = [], phoneDescriptionLines = 1 }: {
  icon: LucideIcon;
  title: string;
  /** Static description text; a bar when the page computes it. */
  description?: string;
  actions?: number[];
  /** Lines the computed description takes on a phone, where a long summary wraps. */
  phoneDescriptionLines?: number;
}) {
  // Pages with two header actions stack them under the title on phones.
  const stacked = actions.length > 1;
  return (
    <header className={stacked ? "flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between sm:gap-4" : "flex items-start justify-between gap-4"}>
      <div className="flex items-center gap-3 min-w-0">
        <div className="h-9 w-9 rounded-lg bg-muted flex items-center justify-center shrink-0">
          <Icon className="h-4 w-4 text-muted-foreground" />
        </div>
        <div className="min-w-0">
          <h1 className="text-headline">{title}</h1>
          {description ? <p className="text-sm text-muted-foreground">{description}</p> : (
            <>
              <TextLine className="w-56 max-w-[30vw]" />
              {Array.from({ length: phoneDescriptionLines - 1 }).map((_, i) => (
                <div key={i} className="sm:hidden"><TextLine className="w-32" /></div>
              ))}
            </>
          )}
        </div>
      </div>
      {actions.length > 0 && (
        <div className={cn("flex min-w-0 items-center gap-2 flex-wrap", stacked ? "sm:justify-end" : "justify-end")}>
          {/* Stacked pages carry a team select and a full-size button, 40px tall. */}
          {actions.map((w, i) => <Skeleton key={i} className={cn(stacked ? "h-10" : "h-8", "max-w-full")} style={{ width: w }} />)}
        </div>
      )}
    </header>
  );
}

/** A search field and a row of filter chips, as on the list pages. */
function SearchAndChipsSkeleton({ chips, chipsFirst = false }: { chips: number[]; chipsFirst?: boolean }) {
  const search = <Skeleton className="h-9 w-full sm:max-w-sm sm:flex-1" />;
  const chipRow = (
    <div className="flex flex-wrap items-center gap-1">
      {chips.map((w, i) => <Skeleton key={i} className="h-6" style={{ width: w }} />)}
    </div>
  );
  return (
    <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
      {chipsFirst ? <>{chipRow}{search}</> : <>{search}{chipRow}</>}
    </div>
  );
}

// ── Lists (also rendered by the pages while their list loads) ─────────────

export function DomainListSkeleton() {
  return (
    <>
      <div className="hidden sm:block rounded-xl border overflow-hidden">
        <div className="divide-y">
          {/* Column headings, with the select-all box. */}
          <div className="flex h-10 items-center gap-4 px-4">
            <Skeleton className="h-4 w-4 rounded-sm shrink-0" />
            <Skeleton className="h-3 w-14" />
            <Skeleton className="h-3 w-12 ml-auto" />
            <Skeleton className="h-3 w-10" />
          </div>
          {Array.from({ length: 4 }).map((_, i) => (
            <div key={i} className="flex items-center gap-4 px-4 py-2.5">
              <Skeleton className="h-4 w-4 rounded-sm shrink-0" />
              <Skeleton className="h-7 w-7 rounded-md shrink-0" />
              <Skeleton className="h-4 w-40" />
              <Skeleton className="h-5 w-16 rounded-full ml-4" />
              <div className="flex gap-1.5 ml-4">
                <Skeleton className="h-5 w-10 rounded-full" />
                <Skeleton className="h-5 w-10 rounded-full" />
              </div>
              <Skeleton className="h-4 w-12 ml-auto" />
              <Skeleton className="h-4 w-16" />
            </div>
          ))}
        </div>
      </div>
      {/* Phones: the stacked rows (name and status, records, actions). */}
      <div className="sm:hidden rounded-xl border divide-y">
        {Array.from({ length: 3 }).map((_, i) => (
          <div key={i} className="space-y-2.5 p-4">
            <div className="flex items-center gap-2">
              <Skeleton className="h-4 w-4 rounded-sm" />
              <Skeleton className="h-7 w-7 rounded-md" />
              <Skeleton className="h-4 w-32" />
              <Skeleton className="h-5 w-16 rounded-full ml-auto" />
            </div>
            <div className="flex items-center gap-1.5">
              <Skeleton className="h-5 w-10 rounded-full" />
              <Skeleton className="h-5 w-10 rounded-full" />
              <Skeleton className="h-3.5 w-14" />
              <Skeleton className="h-3.5 w-14 ml-auto" />
            </div>
            <Skeleton className="h-7 w-full" />
          </div>
        ))}
      </div>
    </>
  );
}

export function TeamGridSkeleton() {
  return (
    <>
      <div className="hidden sm:block rounded-xl border overflow-hidden">
        <div className="divide-y">
          {Array.from({ length: 3 }).map((_, i) => (
            <div key={i} className="flex items-center gap-4 px-4 py-3">
              <Skeleton className="h-8 w-8 rounded-md shrink-0" />
              <div className="space-y-1 flex-1">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-3 w-20" />
              </div>
              <Skeleton className="h-4 w-8" />
              <Skeleton className="h-4 w-8" />
              <Skeleton className="h-4 w-8" />
              <Skeleton className="h-4 w-16" />
            </div>
          ))}
        </div>
      </div>
      {/* Phones: name and slug, then the counts. */}
      <div className="sm:hidden rounded-xl border divide-y">
        {Array.from({ length: 3 }).map((_, i) => (
          <div key={i} className="flex items-start gap-3 p-4">
            <Skeleton className="h-8 w-8 rounded-md shrink-0" />
            <div className="flex-1 space-y-1.5">
              <Skeleton className="h-4 w-28" />
              <Skeleton className="h-3 w-16" />
              <div className="flex gap-3 pt-1">
                <Skeleton className="h-3.5 w-16" />
                <Skeleton className="h-3.5 w-16" />
                <Skeleton className="h-3.5 w-14" />
                <Skeleton className="h-3.5 w-12 ml-auto" />
              </div>
            </div>
          </div>
        ))}
      </div>
    </>
  );
}

export function AuditEntriesSkeleton() {
  return (
    <div className="relative">
      {Array.from({ length: 8 }).map((_, i) => (
        <div key={i} className="relative flex gap-4">
          <div className="flex flex-col items-center w-8 shrink-0">
            {i > 0 && <div className="w-px flex-1 bg-border" />}
            {i === 0 && <div className="flex-1" />}
            <div className="w-3 h-3 rounded-full bg-muted shrink-0 ring-4 ring-background" />
            {i < 7 && <div className="w-px flex-1 bg-border" />}
            {i === 7 && <div className="flex-1" />}
          </div>
          <div className="flex-1 mb-2 min-w-0">
            <Card className="gap-0 py-0">
              <CardContent className="py-3 px-4">
                <div className="flex items-center gap-3">
                  <Skeleton className="h-9 w-9 rounded-lg shrink-0" />
                  <Skeleton className="h-5 w-20 rounded-full" />
                  <Skeleton className="h-4 w-32" />
                  <div className="flex-1" />
                  <Skeleton className="hidden sm:block h-6 w-6 rounded-full" />
                  <Skeleton className="hidden sm:block h-4 w-24" />
                </div>
              </CardContent>
            </Card>
          </div>
        </div>
      ))}
    </div>
  );
}

export function WebhookListSkeleton() {
  return (
    <div className="rounded-xl border overflow-hidden">
      <div className="divide-y">
        {Array.from({ length: 3 }).map((_, i) => (
          <div key={i} className="flex items-center gap-4 px-4 py-3">
            <Skeleton className="h-7 w-7 rounded-md shrink-0" />
            <Skeleton className="h-4 w-48 min-w-0 shrink" />
            <Skeleton className="hidden sm:block h-5 w-16 rounded-full ml-4" />
            <div className="hidden sm:flex gap-1 ml-4">
              <Skeleton className="h-4 w-14 rounded-full" />
              <Skeleton className="h-4 w-12 rounded-full" />
            </div>
            <Skeleton className="h-4 w-16 ml-auto" />
          </div>
        ))}
      </div>
    </div>
  );
}

/** The bar above the key list: select-all for a key manager, a view-only
 *  note for anyone else (see ApiKeyListBar). */
function ApiKeyListBarSkeleton() {
  return (
    <div className="flex h-[38px] items-center gap-2 rounded-lg border px-3">
      <Skeleton className="h-4 w-4" />
      <Skeleton className="h-3.5 w-36" />
    </div>
  );
}

/**
 * The key list while it loads: the bar above the list and three keys. Two
 * blocks, laid out by the page's own spacing like the loaded bar and list,
 * whether the route, the permission check or the list itself is loading.
 */
export function ApiKeyListSkeleton() {
  return (
    <>
      <ApiKeyListBarSkeleton />
      <div className="space-y-4">
        {Array.from({ length: 3 }).map((_, i) => (
          <Card key={i}>
            <CardHeader className="pb-3">
              <div className="flex items-start gap-3">
                <Skeleton className="h-10 w-10 rounded-lg shrink-0" />
                <div className="flex-1 space-y-1.5">
                  <Skeleton className="h-4 w-1/3" />
                  <Skeleton className="h-3 w-1/4" />
                </div>
                <Skeleton className="h-8 w-8 rounded-md shrink-0" />
              </div>
            </CardHeader>
            <CardContent className="pt-0 space-y-2">
              <div className="flex gap-1.5">
                <Skeleton className="h-5 w-16 rounded-full" />
                <Skeleton className="h-5 w-20 rounded-full" />
                <Skeleton className="h-5 w-14 rounded-full" />
              </div>
              <Skeleton className="h-3 w-1/2" />
            </CardContent>
          </Card>
        ))}
      </div>
    </>
  );
}

export function OrgTableSkeleton() {
  return <div className="space-y-2">{Array.from({ length: 5 }).map((_, i) => <Skeleton key={i} className="h-12 w-full" />)}</div>;
}

// ── Whole pages ───────────────────────────────────────────────────────────

export function DomainsPageSkeleton() {
  return (
    <RouteLoading label="Loading domains" className="space-y-6">
      <PageHeaderSkeleton icon={Globe} title="Domains" actions={[118]} />
      <SearchAndChipsSkeleton chips={[36, 66, 58, 66, 56]} />
      <DomainListSkeleton />
    </RouteLoading>
  );
}

export function TeamsPageSkeleton() {
  return (
    <RouteLoading label="Loading teams" className="space-y-6">
      <PageHeaderSkeleton icon={Users} title="Teams" actions={[112]} />
      <SearchAndChipsSkeleton chips={[68, 84]} chipsFirst />
      <TeamGridSkeleton />
    </RouteLoading>
  );
}

const AUDIT_FILTER_WIDTHS = [192, 192, 192, 208, 160, 160, 118];

export function AuditPageSkeleton() {
  return (
    <RouteLoading label="Loading the audit log" className="space-y-6">
      <PageHeaderSkeleton icon={Shield} title="Audit Log" actions={[112]} phoneDescriptionLines={2} />
      <div className="space-y-3">
        <div className="flex flex-wrap gap-3 items-end">
          {AUDIT_FILTER_WIDTHS.map((w, i) => (
            <div key={i} className="space-y-1">
              <div className="flex h-3.5 items-center"><Skeleton className="h-3 w-12" /></div>
              <Skeleton className="h-8" style={{ width: w }} />
            </div>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-1">
          <Skeleton className="h-4 w-10 mr-1" />
          {[64, 72, 56, 72, 64, 56].map((w, i) => <Skeleton key={i} className="h-6" style={{ width: w }} />)}
        </div>
      </div>
      <AuditEntriesSkeleton />
    </RouteLoading>
  );
}

export function WebhooksPageSkeleton() {
  return (
    <RouteLoading label="Loading webhooks" className="space-y-6">
      <PageHeaderSkeleton icon={LinkHorizontal} title="Webhooks" actions={[200, 150]} phoneDescriptionLines={2} />
      <div className="flex h-[46px] items-center gap-2 rounded-xl border px-4">
        <Skeleton className="h-4 w-4" />
        <Skeleton className="h-4 w-40" />
      </div>
      <WebhookListSkeleton />
    </RouteLoading>
  );
}

export function ApiKeysPageSkeleton() {
  return (
    <RouteLoading label="Loading API keys" className="space-y-6">
      <PageHeaderSkeleton icon={Key} title="API Keys" actions={[200, 148]} phoneDescriptionLines={2} />
      <ApiKeyListSkeleton />
    </RouteLoading>
  );
}

export function AdminOrgsPageSkeleton() {
  return (
    <RouteLoading label="Loading organizations" className="space-y-6">
      <PageHeaderSkeleton icon={BuildingComplex} title="Organizations" />
      <OrgTableSkeleton />
    </RouteLoading>
  );
}

function SettingsCardHeaderSkeleton() {
  return (
    <CardHeader>
      <div className="flex items-center gap-2">
        <Skeleton className="h-7 w-7 rounded-md" />
        <Skeleton className="h-4 w-40" />
      </div>
      <div className="flex h-5 items-center"><Skeleton className="h-3.5 w-64 max-w-full" /></div>
    </CardHeader>
  );
}

/**
 * The settings section list (see SettingsNav): a "Section" label and select
 * below lg; from lg up, per group a label line (only when there are two
 * groups) and one row per section, icon plus label and description lines.
 */
function SettingsNavSkeleton({ groups }: { groups: number[] }) {
  const showGroupLabels = groups.length > 1;
  return (
    <>
      <div className="lg:hidden space-y-1.5">
        <div className="flex h-4 items-center"><Skeleton className="h-3 w-12" /></div>
        <Skeleton className="h-9 w-full rounded-md" />
      </div>
      <div className="hidden lg:block space-y-5">
        {groups.map((count, g) => (
          <div key={g} className="space-y-1">
            {showGroupLabels && (
              <p className="px-3 pb-1 text-[11px] font-semibold uppercase tracking-wider">
                <Skeleton className="inline-block h-2.5 w-20 align-middle" />
              </p>
            )}
            <div className="space-y-0.5">
              {Array.from({ length: count }).map((_, i) => (
                <div key={i} className="flex items-start gap-2.5 px-3 py-2">
                  <Skeleton className="mt-0.5 h-4 w-4 shrink-0 rounded" />
                  <div className="min-w-0 flex-1">
                    <TextLine className="w-16" />
                    <div className="flex h-4 items-center"><Skeleton className="h-3 w-32 max-w-full" /></div>
                  </div>
                </div>
              ))}
            </div>
          </div>
        ))}
      </div>
    </>
  );
}

/**
 * Settings: the section list beside (from lg) or above the General section's
 * cards. navGroups is the number of sections per group the viewer will see
 * (organization, then platform); the default is a system admin with an
 * organization.
 */
export function SettingsPageSkeleton({ navGroups = [2, 3] }: { navGroups?: number[] }) {
  return (
    <RouteLoading label="Loading settings" className="space-y-6">
      <PageHeaderSkeleton icon={Settings} title="Settings" description="Manage your organization, members, and system configuration." />
      <SettingsBodySkeleton navGroups={navGroups} />
    </RouteLoading>
  );
}

/** Everything below the settings header; the page shows it while the section is resolved. */
export function SettingsBodySkeleton({ navGroups = [2, 3] }: { navGroups?: number[] }) {
  return (
    <div className="grid gap-6 lg:grid-cols-[220px_minmax(0,1fr)] lg:items-start">
      <div>
        <SettingsNavSkeleton groups={navGroups.filter((n) => n > 0)} />
      </div>
      <div className="min-w-0 grid gap-6 md:grid-cols-2">
        {/* Organization: logo and name, then three fields. */}
        <Card>
          <SettingsCardHeaderSkeleton />
          <CardContent className="space-y-4">
            <div className="flex items-center gap-4 pb-2">
              <Skeleton className="h-14 w-14 rounded-lg" />
              <div className="space-y-1.5">
                <Skeleton className="h-4 w-24" />
                <Skeleton className="h-3 w-16" />
                <Skeleton className="h-3 w-28" />
              </div>
            </div>
            {Array.from({ length: 3 }).map((_, i) => (
              <div key={i} className="space-y-2">
                <div className="flex h-3.5 items-center"><Skeleton className="h-3 w-16" /></div>
                <Skeleton className="h-9 w-full" />
              </div>
            ))}
          </CardContent>
        </Card>
        {/* Policies: one row per policy. */}
        <Card>
          <SettingsCardHeaderSkeleton />
          <CardContent className="space-y-3">
            {Array.from({ length: 5 }).map((_, i) => <Skeleton key={i} className="h-[58px] w-full rounded-lg" />)}
          </CardContent>
        </Card>
      </div>
    </div>
  );
}

function StatTileSkeleton() {
  return (
    <div className="rounded-xl border bg-card p-4 flex flex-col">
      <div className="flex items-center justify-between mb-2">
        <Skeleton className="h-3 w-24" />
        <Skeleton className="h-8 w-8 rounded-lg" />
      </div>
      <div className="flex h-8 items-center"><Skeleton className="h-7 w-28" /></div>
      <div className="mt-1.5 h-4 flex items-center"><Skeleton className="h-3 w-24" /></div>
    </div>
  );
}

function ChartCardSkeleton({ height, titleWidth = "w-32" }: { height: number; titleWidth?: string }) {
  return (
    <Card className="overflow-hidden">
      <CardHeader className="pb-2">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2">
            <Skeleton className="h-6 w-6 rounded-md" />
            <Skeleton className={cn("h-4", titleWidth)} />
          </div>
          <Skeleton className="h-3 w-20" />
        </div>
      </CardHeader>
      <CardContent>
        <Skeleton className="w-full" style={{ height }} />
      </CardContent>
    </Card>
  );
}

function ListCardSkeleton({ rows }: { rows: number }) {
  return (
    <Card className="overflow-hidden">
      <CardHeader className="pb-2">
        <div className="flex items-center gap-2">
          <Skeleton className="h-6 w-6 rounded-md" />
          <Skeleton className="h-4 w-28" />
        </div>
      </CardHeader>
      <CardContent className="space-y-3">
        {Array.from({ length: rows }).map((_, i) => (
          <div key={i} className="flex items-center gap-3">
            <Skeleton className="h-3 flex-1" />
            <Skeleton className="h-3 w-8" />
          </div>
        ))}
      </CardContent>
    </Card>
  );
}

export function DashboardPageSkeleton() {
  return (
    <RouteLoading label="Loading the dashboard" className="space-y-6">
      <div className="flex flex-col sm:flex-row sm:items-end justify-between gap-3">
        <div>
          <div className="flex h-[35px] items-center"><Skeleton className="h-7 w-[400px] max-w-full" /></div>
          <div className="mt-1 flex h-5 items-center"><Skeleton className="h-3.5 w-40" /></div>
        </div>
        <div className="flex items-center gap-2">
          <Skeleton className="h-5 w-28" />
          <Skeleton className="h-8 w-24" />
          <Skeleton className="h-8 w-28" />
        </div>
      </div>
      <div className="grid gap-3 grid-cols-1 sm:grid-cols-2 lg:grid-cols-3">
        {Array.from({ length: 6 }).map((_, i) => <StatTileSkeleton key={i} />)}
      </div>
      <div className="grid gap-4 lg:grid-cols-3">
        <div className="lg:col-span-2 space-y-4">
          <ChartCardSkeleton height={280} />
          <ChartCardSkeleton height={180} />
          <div className="grid gap-4 sm:grid-cols-2">
            <ListCardSkeleton rows={5} />
            <ListCardSkeleton rows={3} />
          </div>
        </div>
        <div className="space-y-4">
          <Card className="overflow-hidden">
            <CardHeader className="pb-2">
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-2">
                  <Skeleton className="h-6 w-6 rounded-md" />
                  <Skeleton className="h-4 w-28" />
                </div>
                <Skeleton className="h-5 w-12 rounded-full" />
              </div>
            </CardHeader>
            <CardContent className="space-y-4">
              <Skeleton className="h-7 w-48" />
              <Skeleton className="h-[120px] w-full" />
            </CardContent>
          </Card>
          <Card className="overflow-hidden">
            <CardHeader className="pb-2">
              <div className="flex items-center gap-2">
                <Skeleton className="h-6 w-6 rounded-md" />
                <Skeleton className="h-4 w-32" />
              </div>
            </CardHeader>
            <CardContent className="space-y-3">
              {Array.from({ length: 6 }).map((_, i) => (
                <div key={i} className="flex items-center gap-3">
                  <Skeleton className="h-2 w-2 rounded-full" />
                  <div className="flex-1 space-y-1">
                    <Skeleton className="h-3 w-3/4" />
                    <Skeleton className="h-2.5 w-1/2" />
                  </div>
                </div>
              ))}
            </CardContent>
          </Card>
        </div>
      </div>
    </RouteLoading>
  );
}

/** The rows of the inbox list (/inboxes): the count bar, then a table on
 *  wide screens and stacked cards on phones. The page shows it on its own
 *  while the first page of results loads, under the real filters. */
export function InboxListRowsSkeleton() {
  return (
    <div className="overflow-hidden rounded-xl border bg-card">
      <div className="flex items-center gap-3 border-b bg-muted/30 px-4 py-2">
        <Skeleton className="h-4 w-4 rounded-sm" />
        <div className="flex h-4 items-center"><Skeleton className="h-3 w-16" /></div>
      </div>
      <div className="hidden md:block">
        <div className="flex h-[33px] items-center gap-4 border-b px-4">
          <div className="w-4" />
          <Skeleton className="h-3 w-14" />
          <Skeleton className="ml-auto h-3 w-10" />
          <Skeleton className="h-3 w-12" />
          <Skeleton className="h-3 w-14" />
          <Skeleton className="h-3 w-12" />
          <Skeleton className="h-3 w-12" />
        </div>
        {Array.from({ length: 6 }).map((_, i) => (
          <div key={i} className="flex h-[45px] items-center border-b px-4 last:border-0">
            <Skeleton className="h-4 w-4 shrink-0 rounded-sm" />
            <div className="ml-6 min-w-0 flex-1"><Skeleton className="h-3.5 w-64 max-w-full" /></div>
            <div className="w-[13%] px-2"><Skeleton className="h-3 w-16 max-w-full" /></div>
            <div className="w-[13%] px-2"><Skeleton className="h-3 w-6" /></div>
            <div className="w-[11%] px-2"><Skeleton className="h-3 w-14 max-w-full" /></div>
            <div className="w-[11%] px-2"><Skeleton className="h-4 w-12 rounded-full" /></div>
            <div className="flex w-[14%] justify-end"><Skeleton className="h-3 w-20 max-w-full" /></div>
          </div>
        ))}
      </div>
      <div className="divide-y md:hidden">
        {Array.from({ length: 5 }).map((_, i) => (
          <div key={i} className="flex items-start gap-3 px-4 py-3">
            <Skeleton className="mt-0.5 h-4 w-4 shrink-0 rounded-sm" />
            <div className="min-w-0 flex-1 space-y-1.5">
              <Skeleton className="h-4 w-56 max-w-full" />
              <div className="flex items-center gap-2">
                <Skeleton className="h-4 w-12 rounded-full" />
                <Skeleton className="h-3 w-14" />
                <Skeleton className="h-3 w-16" />
              </div>
              <Skeleton className="h-3 w-40" />
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

/** The inbox list (/inboxes): title, the filter card and the rows. */
export function InboxListPageSkeleton() {
  return (
    <RouteLoading label="Loading inboxes" className="space-y-4">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="text-headline">Inboxes</p>
          <p className="mt-1 text-sm text-muted-foreground">Search, filter and manage every inbox you can reach.</p>
        </div>
        <Skeleton className="h-9 w-[104px]" />
      </div>
      <div className="space-y-3 rounded-xl border bg-card p-3">
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <Skeleton className="h-9 w-full sm:flex-1" />
          <Skeleton className="h-9 w-full sm:w-48" />
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {/* The status buttons in their bordered group: 32px and the border. */}
          <Skeleton className="h-[34px] w-[262px] max-w-full rounded-lg" />
          {/* The domain and team selects keep the select's own 36px height. */}
          <Skeleton className="h-9 w-[calc(50%-0.25rem)] sm:w-48" />
          <Skeleton className="h-9 w-[calc(50%-0.25rem)] sm:w-44" />
          <Skeleton className="h-8 w-[108px] rounded-lg" />
        </div>
      </div>
      <InboxListRowsSkeleton />
    </RouteLoading>
  );
}

/** An inbox: the address bar over the email list and the reading pane. */
export function InboxDetailSkeleton() {
  return (
    <RouteLoading label="Loading the inbox" className="flex flex-col h-[calc(100vh-4rem)]">
      <div className="shrink-0 bg-background px-4 py-3 border-b">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3 min-w-0">
            <Skeleton className="h-8 w-8 shrink-0" />
            <div className="flex items-center gap-2">
              <Skeleton className="h-9 w-9 rounded-lg" />
              <div className="space-y-1.5">
                <Skeleton className="h-5 w-48" />
                <Skeleton className="h-4 w-32" />
              </div>
            </div>
          </div>
          {/* Read all, Renew and Delete. */}
          <div className="flex flex-wrap items-center gap-1.5">
            <Skeleton className="h-8 w-[76px]" />
            <Skeleton className="h-8 w-[112px]" />
            <Skeleton className="h-8 w-[72px]" />
          </div>
        </div>
      </div>
      <div className="flex flex-1 min-h-0">
        <div className="w-full md:w-[340px] lg:w-[400px] shrink-0 border-r border-border/80 flex flex-col bg-muted/20">
          {/* Search, then the read filter, Attachments, Date and sort chips. */}
          <div className="space-y-2 border-b bg-background p-2.5">
            <Skeleton className="h-8 w-full" />
            <div className="flex flex-wrap items-center gap-1.5">
              <Skeleton className="h-7 w-[126px] rounded-full" />
              <Skeleton className="h-7 w-[104px] rounded-full" />
              <Skeleton className="h-7 w-[62px] rounded-full" />
              <Skeleton className="h-7 w-[72px] rounded-full" />
            </div>
          </div>
          <div className="flex-1 overflow-hidden"><EmailListSkeleton /></div>
        </div>
        <div className="hidden md:flex flex-1 items-start justify-center pt-[20vh]">
          <div className="flex flex-col items-center gap-2">
            <Skeleton className="h-12 w-12 rounded-xl" />
            <Skeleton className="h-4 w-40" />
            <Skeleton className="h-3.5 w-48" />
          </div>
        </div>
      </div>
    </RouteLoading>
  );
}

/** A single email on its own page. */
export function EmailPageSkeleton() {
  return (
    <RouteLoading label="Loading the email" className="flex flex-col h-[calc(100vh-4rem)]">
      <div className="hidden md:block shrink-0 border-b bg-background px-4 py-2.5">
        <Skeleton className="h-8 w-32" />
      </div>
      <div className="shrink-0 border-b bg-background px-5 py-4 space-y-3">
        <Skeleton className="h-6 w-2/3" />
        <div className="flex items-center gap-3">
          <Skeleton className="h-10 w-10 rounded-full shrink-0" />
          <div className="space-y-1.5">
            <Skeleton className="h-4 w-40" />
            <Skeleton className="h-3 w-56" />
          </div>
        </div>
      </div>
      <div className="flex-1 p-5">
        <Skeleton className="h-full w-full rounded-lg" />
      </div>
    </RouteLoading>
  );
}
