import {
  ChartColumn,
  BuildingComplex,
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

/** Label and icon per page. */
export const MANAGE_NAV: Record<NavHref, { label: string; icon: LucideIcon }> = {
  "/dashboard": { label: "Dashboard", icon: LayoutDashboard },
  "/domains": { label: "Domains", icon: Globe },
  "/teams": { label: "Teams", icon: Users },
  "/webhooks": { label: "Webhooks", icon: Webhook },
  "/api-keys": { label: "API Keys", icon: KeyRound },
  "/audit": { label: "Audit Log", icon: ClipboardList },
  "/analytics": { label: "Analytics", icon: ChartColumn },
  "/settings": { label: "Settings", icon: Settings },
  "/admin/orgs": { label: "Organizations", icon: BuildingComplex },
};
