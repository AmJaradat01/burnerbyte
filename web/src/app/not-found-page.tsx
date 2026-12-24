"use client";

import { usePathname } from "next/navigation";
import { MapPinOff } from "lucide-react";
import { NotFoundState } from "@/components/not-found-state";

export function NotFoundPage() {
  const pathname = usePathname();
  return (
    <NotFoundState
      code="404"
      icon={MapPinOff}
      headingLevel={1}
      title="Page not found"
      description={
        <>
          <p>
            There is no page at{" "}
            <code className="break-all rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">{pathname}</code>.
          </p>
          <p className="mt-1">The link may be mistyped, or the page may have moved.</p>
        </>
      }
    />
  );
}
