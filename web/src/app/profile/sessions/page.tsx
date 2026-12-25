"use client";

import { useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { useAuthStore } from "@/stores/auth-store";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Skeleton } from "@/components/ui/skeleton";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogDescription, DialogFooter } from "@/components/ui/dialog";
import { Monitor, Smartphone, Tablet, TriangleExclamationPoint, ArrowLeft } from "lucide-react";
import { toast } from "sonner";
import Link from "next/link";
import { ErrorState } from "@/components/error-state";
import { EmptyState } from "@/components/empty-state";
import { UAParser } from "ua-parser-js";
import type { Session } from "@/types";

function parseUserAgent(ua?: string): { browser: string; os: string; device: string } {
  if (!ua) return { browser: "Unknown browser", os: "Unknown OS", device: "desktop" };
  const parser = new UAParser(ua);
  const browser = parser.getBrowser();
  const os = parser.getOS();
  const device = parser.getDevice();

  return {
    browser: browser.name || "Unknown browser",
    os: os.name ? `${os.name}${os.version ? " " + os.version : ""}` : "Unknown OS",
    device: device.type || "desktop",
  };
}

function getDeviceIcon(deviceType: string) {
  switch (deviceType) {
    case "mobile": return <Smartphone className="h-4 w-4 text-muted-foreground shrink-0" />;
    case "tablet": return <Tablet className="h-4 w-4 text-muted-foreground shrink-0" />;
    default: return <Monitor className="h-4 w-4 text-muted-foreground shrink-0" />;
  }
}

export default function SessionsPage() {
  const qc = useQueryClient();
  const logout = useAuthStore((s) => s.logout);
  const [revokeAllOpen, setRevokeAllOpen] = useState(false);
  const [revokeConfirmText, setRevokeConfirmText] = useState("");
  const [signOutOpen, setSignOutOpen] = useState(false);

  const { data: sessions, isLoading, isError, refetch } = useQuery({
    queryKey: ["sessions"],
    queryFn: () => api.get<Session[]>("/auth/sessions"),
  });

  const revoke = useMutation({
    mutationFn: (id: string) => api.del(`/auth/sessions/${id}`),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["sessions"] }); toast.success("Session revoked"); },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed"),
  });

  const revokeAll = useMutation({
    mutationFn: () => api.del("/auth/sessions"),
    onSuccess: () => {
      toast.success("All sessions revoked — signing out…");
      setTimeout(() => logout(), 1000);
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed"),
  });

  if (isError) return <ErrorState message="Failed to load sessions" onRetry={() => refetch()} />;

  return (
    <div className="max-w-4xl space-y-6">
      <div className="flex items-center gap-2">
        <Link href="/profile">
          <Button variant="ghost" size="sm" className="gap-1.5"><ArrowLeft className="h-4 w-4" /> Back to Profile</Button>
        </Link>
      </div>
      <header className="flex items-start justify-between gap-4">
        <div className="flex items-center gap-3 min-w-0">
          <div className="h-9 w-9 rounded-lg bg-muted flex items-center justify-center shrink-0" aria-hidden="true">
            <Monitor className="h-4 w-4 text-muted-foreground" />
          </div>
          <div className="min-w-0">
            <h1 className="text-headline">Active Sessions</h1>
            <p className="text-sm text-muted-foreground tabular-nums">
              Manage your active sessions across devices.{" "}
              {sessions !== undefined && <span>{sessions.length} session{sessions.length !== 1 ? "s" : ""} active.</span>}
            </p>
          </div>
        </div>
        <Button
          variant="destructive"
          size="sm"
          aria-label="Revoke all sessions"
          onClick={() => { setRevokeConfirmText(""); setRevokeAllOpen(true); }}
        >
          Revoke All
        </Button>
      </header>

      {/* Typed-confirm dialog for Revoke All — signs user out everywhere */}
      <Dialog open={revokeAllOpen} onOpenChange={(v) => { setRevokeAllOpen(v); if (!v) setRevokeConfirmText(""); }}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <TriangleExclamationPoint className="h-5 w-5 text-destructive" />
              Revoke all sessions?
            </DialogTitle>
            <DialogDescription>
              You will be immediately signed out of all devices, including this one. This cannot be undone.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3">
            <div className="rounded-lg bg-destructive/10 border border-destructive/20 p-3 text-sm text-destructive">
              All active sessions will be terminated and you will be redirected to the login page.
            </div>
            <div className="space-y-2">
              <Label htmlFor="revoke-confirm">Type <span className="font-mono font-semibold">REVOKE</span> to confirm</Label>
              <Input
                id="revoke-confirm"
                value={revokeConfirmText}
                onChange={(e) => setRevokeConfirmText(e.target.value)}
                placeholder="REVOKE"
              />
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => { setRevokeAllOpen(false); setRevokeConfirmText(""); }}>Cancel</Button>
            <Button
              variant="destructive"
              disabled={revokeConfirmText !== "REVOKE" || revokeAll.isPending}
              onClick={() => { revokeAll.mutate(); setRevokeAllOpen(false); }}
            >
              {revokeAll.isPending ? "Revoking…" : "Revoke All Sessions"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Ending this device's own session is signing out, so say so. */}
      <Dialog open={signOutOpen} onOpenChange={setSignOutOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>Sign out of this device?</DialogTitle>
            <DialogDescription>
              This is the session you are using now. Ending it signs you out here; your other sessions stay signed in.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setSignOutOpen(false)}>Cancel</Button>
            <Button variant="destructive" onClick={() => { setSignOutOpen(false); void logout(); }}>Sign out</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Card>
        <CardContent className="@container overflow-x-auto pt-6">
          {isLoading ? (
            <div className="space-y-2">{[1,2,3].map(i => <Skeleton key={i} className="h-10 w-full" />)}</div>
          ) : (!sessions || sessions.length === 0) ? (
            <EmptyState icon={Monitor} title="No active sessions" description="You don't have any active sessions on other devices." />
          ) : (
            <Table className="table-striped" aria-label="Active sessions">
              <TableHeader>
                <TableRow>
                  <TableHead>Device</TableHead>
                  <TableHead className="hidden @xl:table-cell">IP</TableHead>
                  <TableHead className="hidden @3xl:table-cell">Last Active</TableHead>
                  <TableHead className="hidden @lg:table-cell">Expires</TableHead>
                  <TableHead className="w-0"><span className="sr-only">Actions</span></TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {sessions?.map((s) => {
                  // The server marks the session this request came from.
                  const isCurrent = s.current === true;
                  const parsed = parseUserAgent(s.user_agent);
                  const lastActive = s.last_used_at
                    ? new Date(s.last_used_at).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })
                    : "—";
                  return (
                  <TableRow key={s.id} className={isCurrent ? "bg-success/5" : ""}>
                    <TableCell>
                      <div className="flex items-center gap-2">
                        {getDeviceIcon(parsed.device)}
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-x-1.5">
                            <span className="text-sm font-medium truncate">{parsed.browser} · {parsed.os}</span>
                            {isCurrent && <Badge className="bg-success/10 text-success border-success/20 text-[10px] px-1">Current</Badge>}
                          </div>
                          {s.sso_provider_name && <p className="text-xs text-muted-foreground">via {s.sso_provider_name}</p>}
                          {/* Columns hidden in a narrow card fold into this line. */}
                          <p className="text-xs text-muted-foreground @3xl:hidden">
                            <span className="font-mono @xl:hidden">{s.ip_address ?? "—"} · </span>
                            Active {lastActive}
                          </p>
                        </div>
                      </div>
                    </TableCell>
                    <TableCell className="font-mono text-xs whitespace-nowrap hidden @xl:table-cell">{s.ip_address ?? "—"}</TableCell>
                    <TableCell className="text-xs text-muted-foreground whitespace-nowrap hidden @3xl:table-cell">{lastActive}</TableCell>
                    <TableCell className="text-xs text-muted-foreground whitespace-nowrap hidden @lg:table-cell">{new Date(s.expires_at).toLocaleDateString()}</TableCell>
                    <TableCell className="text-right whitespace-nowrap">
                      {!isCurrent && <Button variant="ghost" size="sm" onClick={() => revoke.mutate(s.id)} aria-label={`Revoke session from ${parsed.browser} on ${parsed.os}`}>Revoke</Button>}
                      {isCurrent && (
                        <Button variant="ghost" size="sm" onClick={() => setSignOutOpen(true)} aria-label="Sign out of this device">Sign out</Button>
                      )}
                    </TableCell>
                  </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
