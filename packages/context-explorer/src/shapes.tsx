// What the explorer shows while its answers load for the first time. A host draws
// the same shapes while the code of the explorer loads.

import { LoadingFrame, RowsShape, Skeleton, TextShape } from "@neokapi/ui-primitives";

/**
 * The map of a project, as tall as the drawing that takes its place, with the
 * legend below it. A map of slices has the line with its counts above it.
 */
export function MapShape({ counts = false }: { counts?: boolean }) {
  return (
    <LoadingFrame className="flex flex-col gap-3">
      {counts && <TextShape size="xs" className="w-36" />}
      <Skeleton className="h-[clamp(220px,34cqw,380px)] w-full rounded-lg" />
      <div className="flex h-[1.5em] items-center text-[11px]">
        <Skeleton className="h-2.5 w-80" />
      </div>
    </LoadingFrame>
  );
}

/** The row of axes to group the map by. */
export function AxisRowShape() {
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <TextShape size="xs" className="me-1 w-12" />
      {Array.from({ length: 8 }, (_, i) => (
        <Skeleton key={i} className="h-7 w-20 rounded-full" />
      ))}
    </div>
  );
}

/** The map with its trail, its lenses and its axes, while the project itself is not known yet. */
export function ProjectMapShape() {
  return (
    <LoadingFrame className="@container flex flex-col gap-3">
      <Skeleton className="h-7 w-24 rounded-full" />
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          {Array.from({ length: 5 }, (_, i) => (
            <Skeleton key={i} className="h-7 w-20 rounded-full" />
          ))}
        </div>
        <AxisRowShape />
      </div>
      <MapShape counts />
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
