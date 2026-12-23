import { CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import type { LucideIcon } from "lucide-react";

// SectionHeading is the one section-header vocabulary for the System tab: an
// icon chip, a title, and an optional description, rendered as the card's
// CardHeader. Every section uses it so the tab reads as one governance surface
// rather than a stack of differently-headed cards.
export function SectionHeading({ icon: Icon, title, description }: { icon: LucideIcon; title: string; description?: string }) {
  return (
    <CardHeader>
      <CardTitle className="flex items-center gap-2 text-base">
        <span className="flex h-7 w-7 items-center justify-center rounded-md bg-muted">
          <Icon className="h-4 w-4 text-muted-foreground" />
        </span>
        {title}
      </CardTitle>
      {description ? <CardDescription>{description}</CardDescription> : null}
    </CardHeader>
  );
}
