import { Cloud, CloudCog, CloudLightning, CloudUpload, Database, HardDrive, type LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";
import type { StorageKind } from "@/lib/storage-providers";

const ICONS: Record<StorageKind, LucideIcon> = {
  minio: Database,
  local: HardDrive,
  s3: Cloud,
  r2: CloudLightning,
  azure: CloudCog,
  gcs: CloudUpload,
};

/** The icon of a storage provider kind, in a square chip. Decorative: the kind's name is always shown beside it. */
export function KindIcon({ kind, className }: { kind: string; className?: string }) {
  const Icon = ICONS[kind as StorageKind] ?? HardDrive;
  return (
    <span aria-hidden="true" className={cn("flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border bg-muted/60 text-muted-foreground", className)}>
      <Icon className="h-4 w-4" />
    </span>
  );
}
