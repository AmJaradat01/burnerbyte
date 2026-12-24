import { Lock } from "lucide-react";

/**
 * What a system admin who is not the platform owner sees on the storage
 * pages: the page is read-only, who the owner is, and what to ask them.
 */
export function OwnerOnlyNote({ owner, can }: {
  owner: { email?: string; display_name?: string } | null | undefined;
  /** What only the owner can do, e.g. "move stored files". */
  can: string;
}) {
  const name = owner?.display_name || owner?.email;
  return (
    <div className="flex gap-2 rounded-lg border bg-muted/40 p-3 text-sm" role="note">
      <Lock className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      <p>
        <span className="font-medium">Read-only.</span> Only the platform owner
        {name ? (
          <>
            , <span className="font-medium">{name}</span>
            {owner?.email && owner.email !== name ? <> (<span className="font-mono">{owner.email}</span>)</> : null},
          </>
        ) : null}{" "}
        can {can}. Ask them to make a change, or to transfer the owner role to you.
      </p>
    </div>
  );
}
