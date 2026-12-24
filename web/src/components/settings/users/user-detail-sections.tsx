"use client";

import { useState } from "react";
import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { CheckCircle2, Clock, Copy, Crown, KeyRound, Lock, LogOut, Mail, Shield, Trash2, UserPlus, Users, XCircle } from "lucide-react";
import type { UserEditForm, userEditMode } from "@/lib/user-edit";
import { DEFAULT_PREF, OWNER_DELETE_REASON, OWNER_DEMOTE_REASON, ROLE_COLORS, deactivateDescription, lastActiveLabel, userInitial, userLabel, type MergedUser } from "./user-model";

type EditMode = ReturnType<typeof userEditMode>;
type SetField = <K extends keyof UserEditForm>(key: K, value: UserEditForm[K]) => void;

/** Avatar, name, address and the badges summing the account up. */
export function UserProfileHeader({ user: u, isYou, isPlatformOwner = false }: { user: MergedUser; isYou: boolean; isPlatformOwner?: boolean }) {
  return (
    <div className="flex items-start gap-5 p-5 rounded-xl bg-muted/40 border">
      <div className="flex h-20 w-20 shrink-0 items-center justify-center rounded-2xl bg-muted text-3xl font-bold text-muted-foreground">
        {userInitial(u)}
      </div>
      <div className="min-w-0 flex-1 space-y-2.5">
        <div>
          <p className="font-semibold text-xl truncate">{u.display_name || "—"}</p>
          <p className="text-sm text-muted-foreground font-mono truncate">{u.email}</p>
        </div>
        <div className="flex flex-wrap gap-1.5">
          {u.org_role && <Badge variant="outline" className={`capitalize text-[10px] ${ROLE_COLORS[u.org_role] ?? ""}`}>{u.org_role}</Badge>}
          {!u.org_role && <Badge variant="secondary" className="text-[10px]">Not a member</Badge>}
          {u.is_system_admin && <Badge variant="default" className="text-[10px]"><Shield className="h-3 w-3 mr-0.5" />System Admin</Badge>}
          {isPlatformOwner && <Badge variant="warning" className="text-[10px]"><Crown className="h-3 w-3 mr-0.5" aria-hidden="true" />Platform Owner</Badge>}
          <Badge variant={u.email_verified ? "default" : "outline"} className="text-[10px]">
            {u.email_verified ? <><CheckCircle2 className="h-3 w-3 mr-0.5" />Verified</> : <><XCircle className="h-3 w-3 mr-0.5" />Unverified</>}
          </Badge>
          <Badge variant="outline" className="text-[10px]">
            <KeyRound className="h-3 w-3 mr-0.5" />{u.sso_provider ?? "Password"}
          </Badge>
          {u.auth_method_lock && u.auth_method_lock !== "any" && (
            <Badge variant="outline" className="text-[10px] text-primary border-primary/20">
              <Lock className="h-3 w-3 mr-0.5" />{u.auth_method_lock === "sso" ? "SSO Locked" : "Password Locked"}
            </Badge>
          )}
          {isYou && <Badge variant="outline" className="text-[10px] bg-info/5 border-info/20 text-info">You</Badge>}
        </div>
      </div>
    </div>
  );
}

function InfoTile({ icon: Icon, label, children }: { icon: typeof Copy; label: string; children: React.ReactNode }) {
  return (
    <div className="rounded-lg border p-3 space-y-1">
      <p className="text-[10px] text-muted-foreground uppercase tracking-wider flex items-center gap-1"><Icon className="h-3 w-3" />{label}</p>
      {children}
    </div>
  );
}

/** Read-only facts about the account; the user id copies on click. */
export function UserAccountInfo({ user: u }: { user: MergedUser }) {
  const [copied, setCopied] = useState(false);
  const copyId = () => {
    navigator.clipboard.writeText(u.id);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };
  return (
    <div>
      <h3 className="text-sm font-semibold mb-3">Account Information</h3>
      <div className="grid grid-cols-2 gap-3">
        <InfoTile icon={Copy} label="User ID">
          <button onClick={copyId} className="font-mono text-xs truncate block w-full text-left hover:text-primary transition-colors duration-150" title="Click to copy">
            {copied ? "Copied!" : u.id.slice(0, 8) + "…"}
          </button>
        </InfoTile>
        <InfoTile icon={KeyRound} label="Auth Method">
          <p className="text-xs font-medium">{u.sso_provider ?? "Password"}</p>
        </InfoTile>
        <InfoTile icon={Clock} label="Registered">
          <p className="text-xs">{new Date(u.created_at).toLocaleDateString()}</p>
          <p className="text-[10px] text-muted-foreground">{new Date(u.created_at).toLocaleTimeString()}</p>
        </InfoTile>
        <InfoTile icon={Clock} label="Last Active">
          <p className="text-xs font-medium">{u.last_login_at ? lastActiveLabel(u.last_login_at) : "Never"}</p>
          {u.last_login_at && <p className="text-[10px] text-muted-foreground">{new Date(u.last_login_at).toLocaleDateString()}</p>}
        </InfoTile>
        <InfoTile icon={Lock} label="Auth Lock">
          <p className="text-xs font-medium">{u.auth_method_lock === "sso" ? "SSO Only" : u.auth_method_lock === "password" ? "Password Only" : "Any Method"}</p>
        </InfoTile>
        <InfoTile icon={Mail} label="Email Status">
          <p className="text-xs font-medium">{u.email_verified ? "Verified" : "Unverified"}</p>
        </InfoTile>
      </div>
    </div>
  );
}

/**
 * Membership actions: add a platform user who is not a member (also how a
 * deactivated member is brought back), or deactivate a member.
 */
export function UserOrgActions({ user: u, isYou, canDeactivate, onAddToOrg, onDeactivate }: {
  user: MergedUser;
  isYou: boolean;
  canDeactivate: boolean;
  onAddToOrg: () => void;
  onDeactivate: () => void;
}) {
  if (u.org_role && isYou) return null;
  return (
    <div>
      <h3 className="text-sm font-semibold mb-3">Organization</h3>
      <div className="flex gap-2">
        {!u.org_role && (
          <Button variant="outline" className="gap-2" onClick={onAddToOrg}>
            <UserPlus className="h-4 w-4" /> Add to Organization
          </Button>
        )}
        {u.org_role && !isYou && canDeactivate && (
          <ConfirmDialog
            trigger={
              <Button variant="outline" className="gap-2 text-warning hover:text-warning border-warning/20 hover:border-warning/30">
                <XCircle className="h-4 w-4" /> Deactivate
              </Button>
            }
            title="Deactivate user?"
            description={deactivateDescription(userLabel(u))}
            onConfirm={onDeactivate}
          />
        )}
      </div>
    </div>
  );
}

/** Name, address, organization role and display preferences. */
export function UserProfileForm({ user: u, mode, form, setField, canEditRole, orgRole, onOrgRoleChange, orgRoles }: {
  user: MergedUser;
  mode: EditMode;
  form: UserEditForm;
  setField: SetField;
  canEditRole: boolean;
  orgRole: string;
  onOrgRoleChange: (role: string) => void;
  orgRoles: { value: string; label: string }[];
}) {
  return (
    <div>
      <h3 className="text-sm font-semibold mb-3">{mode === "org-member" ? "Profile" : "Edit Profile"}</h3>
      <div className="space-y-4 bg-muted/40 rounded-lg p-4">
        <div className="space-y-2">
          <Label htmlFor={`user-${u.id}-name`}>Display Name</Label>
          <Input id={`user-${u.id}-name`} value={form.displayName} onChange={(e) => setField("displayName", e.target.value)} disabled={mode === "org-member"} className={mode === "org-member" ? "bg-muted" : undefined} />
          {mode === "org-member" && (
            <p className="text-xs text-muted-foreground">Only the member can change their own name and preferences.</p>
          )}
        </div>
        <div className="space-y-2">
          <Label>Email</Label>
          <Input value={u.email} disabled className="bg-muted font-mono text-sm" />
        </div>
        {canEditRole && (
          <div className="space-y-2">
            <Label htmlFor={`user-${u.id}-role`}>Organization Role</Label>
            <Select value={orgRole} onValueChange={onOrgRoleChange}>
              <SelectTrigger id={`user-${u.id}-role`} className="h-9 text-sm"><SelectValue /></SelectTrigger>
              <SelectContent>
                {orgRoles.map((r) => <SelectItem key={r.value} value={r.value} className="capitalize">{r.label}</SelectItem>)}
              </SelectContent>
            </Select>
            <p className="text-xs text-muted-foreground">Team memberships are managed on the <Link href="/teams" className="underline underline-offset-2">Teams</Link> page.</p>
          </div>
        )}
        {mode !== "org-member" && (
          <div className="grid grid-cols-3 gap-3">
            <div className="space-y-2">
              <Label className="text-xs">Timezone</Label>
              <Input aria-label="Timezone" value={form.timezone} onChange={(e) => setField("timezone", e.target.value)} placeholder="Platform default" className="h-8 text-xs" />
            </div>
            <div className="space-y-2">
              <Label className="text-xs">Date Format</Label>
              <Select value={form.dateFormat || DEFAULT_PREF} onValueChange={(v) => setField("dateFormat", v === DEFAULT_PREF ? "" : v)}>
                <SelectTrigger aria-label="Date Format" className="h-8 text-xs"><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value={DEFAULT_PREF}>Platform default</SelectItem>
                  <SelectItem value="YYYY-MM-DD">YYYY-MM-DD</SelectItem>
                  <SelectItem value="MM/DD/YYYY">MM/DD/YYYY</SelectItem>
                  <SelectItem value="DD/MM/YYYY">DD/MM/YYYY</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-2">
              <Label className="text-xs">Time Format</Label>
              <Select value={form.timeFormat || DEFAULT_PREF} onValueChange={(v) => setField("timeFormat", v === DEFAULT_PREF ? "" : v)}>
                <SelectTrigger aria-label="Time Format" className="h-8 text-xs"><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value={DEFAULT_PREF}>Platform default</SelectItem>
                  <SelectItem value="24h">24-hour</SelectItem>
                  <SelectItem value="12h">12-hour</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

function ControlRow({ icon: Icon, label, hint, children }: { icon: typeof Mail; label: string; hint: string; children: React.ReactNode }) {
  return (
    <div className="flex items-center justify-between">
      <div className="flex items-center gap-3">
        <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-muted">
          <Icon className="h-4 w-4 text-muted-foreground" />
        </div>
        <div>
          <Label className="text-sm">{label}</Label>
          <p className="text-xs text-muted-foreground">{hint}</p>
        </div>
      </div>
      {children}
    </div>
  );
}

/** System-admin switches: verified address, admin role, sign-in lock and session limit. */
export function UserAdminControls({ form, setField, isYou, isPlatformOwner = false, sessionsError }: {
  form: UserEditForm;
  setField: SetField;
  isYou: boolean;
  isPlatformOwner?: boolean;
  sessionsError: string | null;
}) {
  return (
    <>
      <ControlRow icon={Mail} label="Email Verified" hint="Manually verify or unverify this user's email address.">
        <Switch aria-label="Email Verified" checked={form.emailVerified} onCheckedChange={(v) => setField("emailVerified", v)} />
      </ControlRow>
      <div className="border-t" />
      <ControlRow icon={Shield} label="System Admin" hint={isPlatformOwner ? OWNER_DEMOTE_REASON : "Grant full platform administration privileges."}>
        <Switch aria-label="System admin" checked={form.isSystemAdmin} onCheckedChange={(v) => setField("isSystemAdmin", v)} disabled={isYou || isPlatformOwner} />
      </ControlRow>
      <div className="border-t" />
      <ControlRow icon={Lock} label="Auth Method Lock" hint="Restrict this user to a specific authentication method.">
        <Select value={form.authMethodLock} onValueChange={(v) => setField("authMethodLock", v)}>
          <SelectTrigger aria-label="Auth Method Lock" className="w-36 h-8 text-xs"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value="any">Any Method</SelectItem>
            <SelectItem value="sso">SSO Only</SelectItem>
            <SelectItem value="password">Password Only</SelectItem>
          </SelectContent>
        </Select>
      </ControlRow>
      <div className="border-t" />
      <ControlRow icon={Users} label="Session Limit" hint="Override the platform default max concurrent sessions for this user.">
        <Input
          type="number"
          min={1}
          max={100}
          value={form.maxSessions}
          onChange={(e) => setField("maxSessions", e.target.value)}
          placeholder="Platform default"
          aria-invalid={!!sessionsError}
          title={sessionsError ?? "Leave empty to use the platform default"}
          className={`w-36 h-8 text-xs ${sessionsError ? "border-destructive" : ""}`}
        />
      </ControlRow>
    </>
  );
}

/** Force logout and permanent deletion, for a system admin looking at someone else. */
export function UserDangerActions({ user: u, isPlatformOwner = false, onForceLogout, onDelete }: { user: MergedUser; isPlatformOwner?: boolean; onForceLogout: () => void; onDelete: () => void }) {
  return (
    <>
      <ConfirmDialog
        trigger={
          <Button variant="outline" size="sm" className="gap-1.5 text-warning hover:text-warning border-warning/20 hover:border-warning/30">
            <LogOut className="h-3.5 w-3.5" /> Force Logout
          </Button>
        }
        title="Force logout?"
        description={`Revoke all active sessions for ${userLabel(u)}? They will be signed out everywhere.`}
        onConfirm={onForceLogout}
      />
      {isPlatformOwner ? (
        <div className="flex items-center gap-2">
          <Button variant="outline" size="sm" className="gap-1.5" disabled aria-describedby="owner-delete-reason">
            <Trash2 className="h-3.5 w-3.5" /> Delete User
          </Button>
          <p id="owner-delete-reason" className="max-w-xs text-xs text-muted-foreground">{OWNER_DELETE_REASON}</p>
        </div>
      ) : (
        <ConfirmDialog
          trigger={
            <Button variant="outline" size="sm" className="gap-1.5 text-destructive hover:text-destructive border-destructive/30 hover:border-destructive/50">
              <Trash2 className="h-3.5 w-3.5" /> Delete User
            </Button>
          }
          title="Delete user permanently?"
          description={`This will permanently delete ${u.email} and all their data. This action cannot be undone.`}
          onConfirm={onDelete}
        />
      )}
    </>
  );
}
