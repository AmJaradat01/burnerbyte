"use client";

import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { ErrorState } from "@/components/error-state";
import { Activity, Info } from "lucide-react";
import type { SystemStats } from "@/types";
import { SectionHeading } from "./section-heading";
import { PlatformSettingsCard } from "./platform-settings-card";
import { HealthSection } from "./health-section";
import { EventDeliverySection } from "./event-delivery-section";
import { MailerConfigSection } from "./mailer-config-section";
import { StorageConfigSection } from "./storage-config-section";

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

/** System: platform overview, settings, health, event delivery, mail and storage. */
export function SystemSection() {
  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["admin-stats"],
    queryFn: () => api.get<SystemStats>("/admin/stats"),
    staleTime: 60_000,
  });

  if (isError) return <ErrorState message="Failed to load stats" onRetry={() => refetch()} />;
  if (isLoading) return (
    <div className="space-y-4">
      <Card>
        <CardContent className="pt-6">
          <div className="grid grid-cols-2 md:grid-cols-3 lg:grid-cols-5 gap-x-6 gap-y-3">
            {Array.from({ length: 10 }).map((_, i) => (
              <div key={i} className="flex items-baseline justify-between gap-2">
                <Skeleton className="h-3 w-16" />
                <Skeleton className="h-4 w-10" />
              </div>
            ))}
          </div>
        </CardContent>
      </Card>
      <Card><CardContent className="pt-6"><Skeleton className="h-40 w-full" /></CardContent></Card>
    </div>
  );
  if (!data) return null;

  const stats: { label: string; value: string; href?: string }[] = [
    { label: "Users", value: data.total_users.toLocaleString() },
    { label: "Teams", value: (data.total_teams ?? 0).toLocaleString(), href: "/teams" },
    { label: "Domains", value: data.total_domains.toLocaleString(), href: "/domains" },
    { label: "Active Inboxes", value: (data.active_inboxes ?? 0).toLocaleString(), href: "/" },
    { label: "Inboxes Created", value: (data.total_inboxes_created ?? 0).toLocaleString() },
    { label: "Emails Received", value: data.total_emails.toLocaleString(), href: "/analytics" },
    { label: "Storage", value: formatBytes(data.storage_used_bytes ?? 0) },
    { label: "Active Sessions", value: (data.total_sessions ?? 0).toLocaleString(), href: "/profile/sessions" },
    { label: "Webhooks", value: (data.total_webhooks ?? 0).toLocaleString() },
    { label: "API Keys", value: (data.total_api_keys ?? 0).toLocaleString() },
  ];

  return (
    <div className="space-y-4">
      <Card>
        <SectionHeading icon={Activity} title="Platform overview" />
        <CardContent>
          <div className="grid grid-cols-2 md:grid-cols-3 lg:grid-cols-5 gap-x-6 gap-y-3">
            {stats.map((s) => (
              <div key={s.label} className="flex items-baseline justify-between gap-2">
                {s.href ? (
                  <Link href={s.href} className="text-xs text-muted-foreground hover:underline">{s.label}</Link>
                ) : (
                  <span className="text-xs text-muted-foreground">{s.label}</span>
                )}
                <span className="text-sm font-medium tabular-nums">{s.value}</span>
              </div>
            ))}
          </div>
        </CardContent>
      </Card>
      <PlatformSettingsCard />
      <HealthSection />
      <EventDeliverySection />
      <MailerConfigSection />
      <StorageConfigSection />
      <AboutSection />
    </div>
  );
}

// AboutSection answers "what is this and who made it" where an operator would
// look for it, rather than putting attribution in the product chrome every user
// of every deployment has to see. Version comes from the API (ldflags at build
// time, "dev" for a local build).
function AboutSection() {
  const { data } = useQuery({
    queryKey: ["admin-version"],
    queryFn: () => api.get<{ version: string }>("/admin/version"),
    staleTime: Infinity,
  });

  return (
    <Card>
      <SectionHeading
        icon={Info}
        title="About"
        description="Version and authorship"
      />
      <CardContent className="space-y-2">
        <div className="flex items-center justify-between gap-4">
          <span className="text-sm text-muted-foreground">Version</span>
          <span className="font-mono text-sm tabular-nums">{data?.version ?? "—"}</span>
        </div>
        <div className="flex items-center justify-between gap-4">
          <span className="text-sm text-muted-foreground">Created by</span>
          <a
            href="https://x.com/AmJaradat01"
            target="_blank"
            rel="noreferrer noopener"
            className="text-sm text-primary underline-offset-4 hover:underline"
          >
            Ali Jaradat
          </a>
        </div>
      </CardContent>
    </Card>
  );
}
