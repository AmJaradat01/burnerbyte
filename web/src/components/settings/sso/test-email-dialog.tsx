"use client";

import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Mail } from "lucide-react";
import { DomainMappingPreviewInput, DomainMappingPreviewResultView, useDomainMappingPreview } from "./domain-mapping-preview";
import type { SSOProviderData } from "./types";

/** The provider card's "Test Email" dialog. */
export function TestEmailDialog({ provider }: { provider: SSOProviderData }) {
  const preview = useDomainMappingPreview(provider.name);

  return (
    <Dialog>
      <DialogTrigger asChild>
        <Button variant="outline" size="sm" className="gap-1">
          <Mail className="h-3.5 w-3.5" /> Test Email
        </Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Test Email Preview — {provider.name}</DialogTitle>
        </DialogHeader>
        <div className="space-y-3">
          <p className="text-sm text-muted-foreground">Preview what would happen if a user with this email authenticated via this provider.</p>
          <DomainMappingPreviewInput preview={preview} />
          {preview.result && <DomainMappingPreviewResultView result={preview.result} />}
        </div>
      </DialogContent>
    </Dialog>
  );
}
