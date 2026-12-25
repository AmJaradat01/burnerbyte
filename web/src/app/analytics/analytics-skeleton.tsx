import { ChartColumn } from "lucide-react";
import { Skeleton } from "@/components/ui/skeleton";
import { RouteLoading } from "@/components/skeletons/page-skeletons";
import { RangeSectionSkeleton } from "./range-view";

export function AnalyticsHeader() {
  return (
    <header className="flex items-center gap-3">
      <div className="h-9 w-9 rounded-lg bg-muted flex items-center justify-center shrink-0" aria-hidden="true">
        <ChartColumn className="h-4 w-4 text-muted-foreground" />
      </div>
      <div className="min-w-0">
        <h1 className="text-headline">Analytics</h1>
        <p className="text-sm text-muted-foreground">Usage over time, compared with the period before.</p>
      </div>
    </header>
  );
}

export function AllTimeSkeleton({ count }: { count: 4 | 8 }) {
  return (
    <div className={count === 8 ? "grid grid-cols-2 gap-4 md:grid-cols-4 xl:grid-cols-8" : "grid grid-cols-2 gap-4 md:grid-cols-4"} aria-hidden="true">
      {Array.from({ length: count }).map((_, i) => (
        <div key={i} className="border-t pt-4 space-y-2">
          <Skeleton className="h-3 w-20" />
          <Skeleton className="h-6 w-16" />
        </div>
      ))}
    </div>
  );
}

/** The analytics page before its data arrives: the real header, the
 *  toolbar's controls, the range section and the all-time figures. */
export function AnalyticsPageSkeleton() {
  return (
    <RouteLoading label="Loading analytics" className="space-y-6">
      <AnalyticsHeader />
      <div className="space-y-4">
        <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between" aria-hidden="true">
          <Skeleton className="h-9 w-full sm:w-56" />
          <div className="flex flex-wrap items-center gap-2">
            <Skeleton className="h-[34px] w-[188px] sm:w-[220px]" />
            <Skeleton className="h-8 w-[86px]" />
            <Skeleton className="h-8 w-8 sm:w-[100px]" />
          </div>
        </div>
        <RangeSectionSkeleton />
      </div>
      <div className="space-y-4" aria-hidden="true">
        <Skeleton className="h-5 w-20" />
        <AllTimeSkeleton count={8} />
      </div>
    </RouteLoading>
  );
}
