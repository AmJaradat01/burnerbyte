import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";
import { apiKeyStatus } from "@/lib/api-key-form";
import { TriangleExclamationPoint, Ban, CircleCheck } from "lucide-react";
import type { APIKey } from "@/types";

/** Revoked, Expired, Inactive or Active, for a list card or the detail dialog. */
export function ApiKeyStatusBadge({ apiKey, className }: { apiKey: APIKey; className?: string }) {
  switch (apiKeyStatus(apiKey)) {
    case "revoked":
      return (
        <Badge variant="destructive" className={cn("gap-1", className)}>
          <Ban className="h-3 w-3" /> Revoked
        </Badge>
      );
    case "expired":
      return (
        <Badge variant="destructive" className={cn("gap-1", className)}>
          <TriangleExclamationPoint className="h-3 w-3" /> Expired
        </Badge>
      );
    case "inactive":
      return <Badge variant="secondary" className={cn("gap-1", className)}>Inactive</Badge>;
    case "active":
      return (
        <Badge variant="success" className={cn("gap-1", className)}>
          <CircleCheck className="h-3 w-3" aria-hidden="true" /> Active
        </Badge>
      );
  }
}
