import { Button } from "@/components/ui/button";
import { CopyableSecret } from "@/components/copyable-secret";

/** A newly created or rotated key, shown once (create and rotate flows). */
export function RawKeyDisplay({ rawKey, onDone }: { rawKey: string; onDone: () => void }) {
  return (
    <div className="space-y-4">
      <p className="text-sm text-muted-foreground">
        Copy this key now — it won&apos;t be shown again.
      </p>
      <CopyableSecret value={rawKey} copiedMessage="API key copied" />
      <Button onClick={onDone} className="w-full">
        Done
      </Button>
    </div>
  );
}
