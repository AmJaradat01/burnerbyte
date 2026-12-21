import {
  BarChart3,
  Building2,
  ClipboardList,
  Globe,
  KeyRound,
  LayoutDashboard,
  Settings,
  Users,
  Webhook,
  type LucideIcon,
} from "lucide-react";
import type { NavHref } from "@/lib/permissions";

/** Label key (in the "nav" message namespace), English label and icon per page. */
export const MANAGE_NAV: Record<NavHref, { key: string; label: string; icon: LucideIcon }> = {
  "/dashboard": { key: "dashboard", label: "Dashboard", icon: LayoutDashboard },
  "/domains": { key: "domains", label: "Domains", icon: Globe },
  "/teams": { key: "teams", label: "Teams", icon: Users },
  "/webhooks": { key: "webhooks", label: "Webhooks", icon: Webhook },
  "/api-keys": { key: "apiKeys", label: "API Keys", icon: KeyRound },
  "/audit": { key: "auditLog", label: "Audit Log", icon: ClipboardList },
  "/analytics": { key: "analytics", label: "Analytics", icon: BarChart3 },
  "/settings": { key: "settings", label: "Settings", icon: Settings },
  "/admin/orgs": { key: "organizations", label: "Organizations", icon: Building2 },
};
