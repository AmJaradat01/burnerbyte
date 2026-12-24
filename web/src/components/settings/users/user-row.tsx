"use client";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { CheckCircle2, Crown, LogOut, Shield, Trash2, XCircle } from "lucide-react";
import { OWNER_DELETE_REASON, ROLE_COLORS, deactivateDescription, lastActiveLabel, userInitial, userLabel, type MergedUser } from "./user-model";

export interface UserRowActions {
  onChangeRole: (role: string) => void;
  onDeactivate: () => void;
  onForceLogout: () => void;
  onDelete: () => void;
}

/**
 * One row of the users table. Clicking the row opens the user's details (the
 * row is the dialog's trigger); the role select and the action buttons keep
 * their clicks to themselves. A table row cannot be a button, so the trigger's
 * ARIA state goes on the user's name, a real button that keyboards reach;
 * its click bubbles to the row, which opens the dialog.
 */
export function UserRow({ user: u, isYou, isPlatformOwner = false, isAdmin, canManageMembers, canDeactivate, orgRoles, actions, ...triggerProps }: {
  user: MergedUser;
  isYou: boolean;
  /** The platform owner: labelled, and cannot be deleted until the role is handed on. */
  isPlatformOwner?: boolean;
  isAdmin: boolean;
  canManageMembers: boolean;
  canDeactivate: boolean;
  orgRoles: { value: string; label: string }[];
  actions: UserRowActions;
  ref?: React.Ref<HTMLTableRowElement>;
} & React.HTMLAttributes<HTMLTableRowElement>) {
  const {
    "aria-expanded": expanded,
    "aria-haspopup": hasPopup,
    "aria-controls": controls,
    type: _type,
    ...rowProps
  } = triggerProps as React.HTMLAttributes<HTMLTableRowElement> & { type?: string };
  void _type;
  return (
    <tr {...rowProps} tabIndex={-1} className="outline-none border-b last:border-0 hover:bg-primary/[0.03] cursor-pointer transition-all duration-150 group">
      <td className="px-4 py-3.5">
        <div className="flex items-center gap-3">
          <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-muted text-sm font-bold text-muted-foreground">
            {userInitial(u)}
          </div>
          <div className="min-w-0">
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                aria-haspopup={hasPopup}
                aria-expanded={expanded}
                aria-controls={controls}
                aria-label={`${userLabel(u)}, view details`}
                className="font-semibold truncate text-sm text-left rounded-sm outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
              >
                {u.display_name || "—"}
              </button>
              {isYou && <Badge variant="outline" className="text-[10px] px-1.5 py-0 bg-info/5 border-info/20 text-info">you</Badge>}
              {u.is_system_admin && <Badge variant="default" className="text-[10px] px-1.5 py-0"><Shield className="h-2.5 w-2.5 mr-0.5" />Admin</Badge>}
              {isPlatformOwner && <Badge variant="warning" className="text-[10px] px-1.5 py-0" title="Platform owner"><Crown className="h-2.5 w-2.5 mr-0.5" aria-hidden="true" />Owner</Badge>}
            </div>
            <p className="text-xs text-muted-foreground font-mono truncate mt-0.5">{u.email}</p>
          </div>
        </div>
      </td>
      <td className="px-4 py-3" onClick={(e) => e.stopPropagation()}>
        {u.org_role ? (
          canManageMembers ? (
            <Select value={u.org_role} onValueChange={actions.onChangeRole}>
              <SelectTrigger className="h-7 w-24 text-xs" aria-label={`Organization role of ${userLabel(u)}`}><SelectValue /></SelectTrigger>
              <SelectContent>
                {orgRoles.map((r) => <SelectItem key={r.value} value={r.value} className="capitalize">{r.label}</SelectItem>)}
              </SelectContent>
            </Select>
          ) : (
            <Badge variant="outline" className={`capitalize text-xs ${ROLE_COLORS[u.org_role] ?? ""}`}>{u.org_role}</Badge>
          )
        ) : (
          <span className="text-xs text-muted-foreground italic">Not a member</span>
        )}
      </td>
      {isAdmin && (
        <td className="px-4 py-3 hidden md:table-cell">
          <Badge variant={u.sso_provider ? "outline" : "default"} className="text-[10px]">
            {u.sso_provider ?? "Password"}
          </Badge>
        </td>
      )}
      {isAdmin && (
        <td className="px-4 py-3 hidden md:table-cell">
          <Badge variant={u.email_verified ? "default" : "outline"} className="text-[10px]">
            {u.email_verified ? <><CheckCircle2 className="h-3 w-3 mr-0.5" /> Verified</> : <><XCircle className="h-3 w-3 mr-0.5" /> Unverified</>}
          </Badge>
        </td>
      )}
      <td className="px-4 py-3 hidden lg:table-cell">
        <span className="text-xs text-muted-foreground">{u.last_login_at ? lastActiveLabel(u.last_login_at) : "Never"}</span>
      </td>
      <td className="px-4 py-3 hidden lg:table-cell">
        <span className="text-xs text-muted-foreground">{new Date(u.created_at).toLocaleDateString()}</span>
      </td>
      <td className="px-4 py-3 text-right" onClick={(e) => e.stopPropagation()}>
        <div className="flex items-center justify-end gap-1">
          {!isYou && u.org_role && canDeactivate && (
            <ConfirmDialog
              trigger={<Button variant="ghost" size="icon" className="h-7 w-7 text-muted-foreground hover:text-destructive" title="Deactivate user" aria-label="Deactivate user"><XCircle className="h-3.5 w-3.5" /></Button>}
              title="Deactivate user?"
              description={deactivateDescription(userLabel(u))}
              onConfirm={actions.onDeactivate}
            />
          )}
          {!isYou && isAdmin && (
            <ConfirmDialog
              trigger={<Button variant="ghost" size="icon" className="h-7 w-7 text-muted-foreground hover:text-foreground" title="Force logout" aria-label="Force logout"><LogOut className="h-3.5 w-3.5" /></Button>}
              title="Force logout?"
              description={`Revoke all active sessions for ${userLabel(u)}? They will be signed out everywhere.`}
              onConfirm={actions.onForceLogout}
            />
          )}
          {!isYou && isAdmin && isPlatformOwner && (
            <span title={OWNER_DELETE_REASON}>
              <Button variant="ghost" size="icon" className="h-7 w-7 text-muted-foreground" disabled aria-label={`Delete user (unavailable: ${OWNER_DELETE_REASON})`}><Trash2 className="h-3.5 w-3.5" /></Button>
            </span>
          )}
          {!isYou && isAdmin && !isPlatformOwner && (
            <ConfirmDialog
              trigger={<Button variant="ghost" size="icon" className="h-7 w-7 text-muted-foreground hover:text-destructive" title="Delete user" aria-label="Delete user"><Trash2 className="h-3.5 w-3.5" /></Button>}
              title="Delete user?"
              description={`Permanently delete ${u.email}? This removes all their data. This cannot be undone.`}
              onConfirm={actions.onDelete}
            />
          )}
        </div>
      </td>
    </tr>
  );
}
