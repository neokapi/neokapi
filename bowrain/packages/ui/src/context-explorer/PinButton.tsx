// The Pin button for one node of a project, over the project's pinned
// collections. Pinning into a new collection creates it with the node in it.
import { PinMenu, refString } from "@neokapi/context-explorer";
import type { RelationSubject } from "@neokapi/context-explorer";
import { usePinned } from "./usePinned";

export interface PinButtonProps {
  projectId: string | undefined;
  target: Pick<RelationSubject, "kind" | "id">;
  /** Draw it as an icon, for a row. */
  compact?: boolean;
}

export function PinButton({ projectId, target, compact }: PinButtonProps) {
  const pinned = usePinned(projectId);
  if (!projectId || !pinned.available) return null;
  const ref = refString(target);
  return (
    <PinMenu
      target={target}
      collections={pinned.collections}
      compact={compact}
      onPin={(id) => pinned.pin(id, [{ ref }])}
      onUnpin={(id) => pinned.unpin(id, [ref])}
      onCreate={(name) => pinned.create(name, [{ ref }])}
    />
  );
}
