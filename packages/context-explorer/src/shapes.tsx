// What the explorer shows while its answers load for the first time. A host draws
// the same shapes while the code of the explorer loads.

import { LoadingFrame, RowsShape, Skeleton, TextShape } from "@neokapi/ui-primitives";

/** The map of a project, as tall as the drawing that takes its place. */
export function MapShape() {
  return (
    <LoadingFrame>
      <Skeleton className="h-[clamp(220px,34cqw,380px)] w-full rounded-lg" />
    </LoadingFrame>
  );
}

/** One of the columns below the search, with its title. */
function PaneShape() {
  return (
    <div className="rounded-xl border bg-card shadow-sm">
      <div className="border-b px-4 py-3">
        <TextShape className="w-32" />
      </div>
      <div className="p-4">
        <RowsShape rows={3} second />
      </div>
    </div>
  );
}

/** The search, the scope it searches, and the three columns. */
export function ContextExplorerShape() {
  return (
    <LoadingFrame className="flex flex-col gap-4">
      <Skeleton className="h-9 w-full" />
      <div className="space-y-3">
        <div className="space-y-1.5">
          <TextShape className="w-24" />
          <TextShape size="xs" className="w-28" />
        </div>
        <div className="flex gap-2">
          <Skeleton className="h-8 w-40" />
          <Skeleton className="h-8 w-40" />
          <Skeleton className="h-8 w-48" />
        </div>
      </div>
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <PaneShape />
        <PaneShape />
        <PaneShape />
      </div>
    </LoadingFrame>
  );
}
