/** Shown on a team-scoped page when the viewer may not use it in any team. */
export function TeamAccessDenied() {
  return (
    <div className="flex items-center justify-center min-h-[50vh]">
      <p className="text-muted-foreground">You don&apos;t have permission to access this page.</p>
    </div>
  );
}
