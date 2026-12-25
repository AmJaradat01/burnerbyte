import type { ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { CopyableSecret } from "@/components/copyable-secret";
import { TriangleExclamationPoint } from "lucide-react";

/**
 * A signing secret shown once, after create or rotate: the warning, the
 * click-to-copy secret, what to do with it (children) and Done.
 */
export function WebhookSecretReveal({ secret, onDone, children }: { secret: string; onDone: () => void; children: ReactNode }) {
  return (
    <div className="space-y-4">
      <div className="rounded-lg border border-warning/20 bg-warning/5 p-3 text-sm text-warning flex items-start gap-2">
        <TriangleExclamationPoint className="h-4 w-4 mt-0.5 shrink-0" />
        <span>Copy this signing secret now. It won&apos;t be shown again.</span>
      </div>
      <CopyableSecret value={secret} copiedMessage="Secret copied" bordered />
      {children}
      <Button onClick={onDone} className="w-full">Done</Button>
    </div>
  );
}
