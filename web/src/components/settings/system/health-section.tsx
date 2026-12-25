"use client";

import { useQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { ErrorState } from "@/components/error-state";
import { TriangleExclamationPoint, CircleCheck, Database, HardDrive, Monitor, CircleX } from "lucide-react";
import { SectionHeading } from "./section-heading";

const SERVICE_ICONS: Record<string, typeof Database> = {
  postgres: Database,
  redis: Database,
  storage: HardDrive,
  minio: HardDrive,
};

interface HealthResponse {
  services: Record<string, { status: string; latency: string }>;
  uptime: string;
}

export function HealthSection() {
  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["admin-health"],
    queryFn: () => api.get<HealthResponse>("/admin/health"),
    refetchInterval: 15000,
  });

  if (isError) return <ErrorState message="Failed to check health" onRetry={() => refetch()} />;

  // Support both new { services, uptime } and legacy flat { postgres: "ok" } formats
  let services: [string, { status: string; latency: string }][] = [];
  let uptime = "";
  if (data) {
    if (data.services && typeof data.services === "object") {
      services = Object.entries(data.services);
      uptime = data.uptime ?? "";
    } else {
      // Legacy flat format
      services = Object.entries(data)
        .filter(([k]) => k !== "services" && k !== "uptime")
        .map(([k, v]) => [k, { status: String(v), latency: "—" }]);
    }
  }

  const allHealthy = services.every(([, s]) => s.status === "ok");

  return (
    <Card>
      <SectionHeading icon={Monitor} title="Service health" description="Auto-refreshing every 15 seconds" />
      <CardContent>
        {services.length > 0 && (
          <div className="flex items-center justify-between gap-3 border-b border-border pb-3">
            <div className="flex items-center gap-2 text-sm">
              {allHealthy
                ? <CircleCheck className="h-4 w-4 shrink-0 text-success" />
                : <TriangleExclamationPoint className="h-4 w-4 shrink-0 text-destructive" />}
              <span className="font-medium">{allHealthy ? "All systems operational" : "Service degradation detected"}</span>
              {uptime && <span className="text-xs text-muted-foreground">· up {uptime}</span>}
            </div>
            <Badge variant={allHealthy ? "success" : "destructive"} className="gap-1">
              {allHealthy ? <CircleCheck className="h-3 w-3" /> : <TriangleExclamationPoint className="h-3 w-3" />}
              {services.filter(([, s]) => s.status === "ok").length}/{services.length} healthy
            </Badge>
          </div>
        )}
        <div className="divide-y divide-border">
          {isLoading && services.length === 0 ? (
            Array.from({ length: 3 }).map((_, i) => (
              <div key={i} className="flex items-center gap-3 py-3">
                <Skeleton className="h-8 w-8 rounded-md" />
                <div className="flex-1 space-y-1.5">
                  <Skeleton className="h-3.5 w-24" />
                  <Skeleton className="h-3 w-16" />
                </div>
              </div>
            ))
          ) : services.length === 0 ? (
            <p className="py-6 text-center text-sm text-muted-foreground">No services detected</p>
          ) : (
            services.map(([name, svc]) => {
              const ok = svc.status === "ok";
              const Icon = SERVICE_ICONS[name] ?? Database;
              return (
                <div key={name} className="flex items-center justify-between gap-3 py-3">
                  <div className="flex min-w-0 items-center gap-3">
                    <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-muted">
                      <Icon className="h-4 w-4 text-muted-foreground" />
                    </span>
                    <div className="min-w-0">
                      <p className="font-medium capitalize">{name}</p>
                      <p className={`truncate text-xs ${ok ? "text-muted-foreground" : "text-destructive"}`}>{ok ? "Connected" : svc.status}</p>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-3">
                    <span className="font-mono text-xs tabular-nums text-muted-foreground">{svc.latency}</span>
                    {ok
                      ? <CircleCheck className="h-4 w-4 text-success" />
                      : <CircleX className="h-4 w-4 text-destructive" />}
                  </div>
                </div>
              );
            })
          )}
        </div>
      </CardContent>
    </Card>
  );
}
