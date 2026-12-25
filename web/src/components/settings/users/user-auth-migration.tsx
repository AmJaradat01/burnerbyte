"use client";

import { useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { KeyRound, RefreshCw, Shield, CircleX } from "lucide-react";
import { useUnsavedChanges } from "@/components/settings/unsaved-changes";
import { useMigrateUserAuth } from "@/hooks/use-org-users";
import { userLabel, type MergedUser } from "./user-model";
import { failureText } from "./user-toasts";

/**
 * Moves a user to SSO-only sign-in, or to password-only with a new password.
 * A typed but unconfirmed password counts as an unsaved change.
 */
export function UserAuthMigration({ user: u, onDone }: { user: MergedUser; onDone: () => void }) {
  const migrate = useMigrateUserAuth();
  const migrating = migrate.isPending;
  const [passwordOpen, setPasswordOpen] = useState(false);
  const [password, setPassword] = useState("");
  useUnsavedChanges(password !== "");

  const toSSO = async () => {
    try {
      await migrate.mutateAsync({ userId: u.id, target: "sso" });
      toast.success(`${userLabel(u)} migrated to SSO`);
      onDone();
    } catch (err) {
      toast.error(failureText(err, "Migration failed"));
    }
  };

  const toPassword = async () => {
    if (!password) return;
    try {
      await migrate.mutateAsync({ userId: u.id, target: "password", new_password: password });
      toast.success(`${userLabel(u)} migrated to password auth`);
      setPasswordOpen(false);
      setPassword("");
      onDone();
    } catch (err) {
      toast.error(failureText(err, "Migration failed"));
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex items-center gap-3">
        <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-muted">
          <RefreshCw className="h-4 w-4 text-muted-foreground" />
        </div>
        <div>
          <Label className="text-sm">Auth Migration</Label>
          <p className="text-xs text-muted-foreground">Migrate between authentication methods. All sessions will be revoked.</p>
        </div>
      </div>
      <div className="ml-11 space-y-3">
        {/* Migrate to SSO */}
        <div className="rounded-lg border p-3 space-y-2">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2">
              <Shield className="h-4 w-4 text-info" />
              <div>
                <p className="text-sm font-medium">Migrate to SSO</p>
                <p className="text-[11px] text-muted-foreground">Clear password, lock to SSO-only. Requires linked SSO identity.</p>
              </div>
            </div>
            <ConfirmDialog
              trigger={
                <Button variant="outline" size="sm" className="text-xs gap-1.5 shrink-0" disabled={migrating}>
                  {migrating ? <RefreshCw className="h-3.5 w-3.5 animate-spin" /> : <Shield className="h-3.5 w-3.5" />}
                  Migrate
                </Button>
              }
              title="Migrate to SSO?"
              description={`This will clear ${userLabel(u)}'s password, lock them to SSO-only login, and revoke all active sessions. They must have a linked SSO identity.`}
              onConfirm={toSSO}
            />
          </div>
        </div>

        {/* Migrate to Password */}
        <div className="rounded-lg border p-3 space-y-2">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2">
              <KeyRound className="h-4 w-4 text-warning" />
              <div>
                <p className="text-sm font-medium">Migrate to Password</p>
                <p className="text-[11px] text-muted-foreground">Set a new password, lock to password-only.</p>
              </div>
            </div>
            {!passwordOpen && (
              <Button variant="outline" size="sm" className="text-xs gap-1.5 shrink-0" disabled={migrating} onClick={() => setPasswordOpen(true)}>
                <KeyRound className="h-3.5 w-3.5" /> Migrate
              </Button>
            )}
          </div>
          {passwordOpen && (
            <div className="flex items-center gap-2 pt-1">
              <Input
                type="password"
                placeholder="Enter new password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className="h-9 flex-1 text-sm"
                autoFocus
              />
              <ConfirmDialog
                trigger={
                  <Button size="sm" className="text-xs shrink-0" disabled={!password || migrating}>
                    {migrating ? <RefreshCw className="h-3.5 w-3.5 animate-spin" /> : "Confirm"}
                  </Button>
                }
                title="Migrate to Password?"
                description={`This will set a new password for ${userLabel(u)}, lock them to password-only login, and revoke all active sessions.`}
                onConfirm={toPassword}
              />
              <Button variant="ghost" size="sm" aria-label="Cancel" className="h-9 w-9 p-0 shrink-0" onClick={() => { setPasswordOpen(false); setPassword(""); }}>
                <CircleX className="h-4 w-4" />
              </Button>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
