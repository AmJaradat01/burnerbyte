"use client";

import { copyToClipboard } from "@/lib/clipboard";
import { cn } from "@/lib/utils";
import { toast } from "sonner";
import { Copy } from "lucide-react";

/**
 * A one-time secret (API key, webhook signing secret) shown in full; clicking
 * it copies it. The button's accessible name is the secret itself, so a screen
 * reader user hears what they are copying.
 */
export function CopyableSecret({ value, copiedMessage, bordered = false }: { value: string; copiedMessage: string; bordered?: boolean }) {
  const copy = () => {
    copyToClipboard(value);
    toast.success(copiedMessage);
  };
  return (
    <button
      onClick={copy}
      className={cn(
        "w-full rounded-md bg-muted",
        bordered && "border",
        "p-3 text-left font-mono text-sm break-all hover:bg-muted/80 transition-colors duration-150 group",
      )}
    >
      {value}
      <Copy className="inline-block ml-2 h-3.5 w-3.5 text-muted-foreground opacity-0 group-hover:opacity-100 transition-opacity duration-150" />
    </button>
  );
}
