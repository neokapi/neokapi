/**
 * Grouping a project's collections by where they sit in context space.
 *
 * A collection rollup carries the coordinates its collection row persists —
 * `{product: "bowrain", channel: "app"}` and the like. The axis names are the
 * workspace's own: the framework declares `product` and `channel`, and a
 * workspace is free to persist others. Nothing here knows any axis name, so a
 * workspace that governs by `market` or `tenant` groups just as well.
 */

/** What grouping needs of a collection: the point it sits at. */
export interface GroupableCollection {
  coordinates?: Record<string, string>;
}

/** Every axis any of these collections carries a coordinate on, alphabetically. */
export function coordinateAxes(collections: GroupableCollection[]): string[] {
  const axes = new Set<string>();
  for (const c of collections) {
    for (const axis of Object.keys(c.coordinates ?? {})) axes.add(axis);
  }
  return [...axes].sort();
}

/**
 * The axis to group by when the reader has not chosen one.
 *
 * The best grouping axis is the one that places the most collections and cuts
 * them into the fewest pieces: a coarse axis (two products) makes groups worth
 * reading, while a fine one (ten channels) reproduces the flat list it was
 * meant to replace. So: widest coverage first, then fewest distinct values,
 * then alphabetically so the choice is stable across reloads.
 *
 * Undefined when no collection carries any coordinate — there is nothing to
 * group by, and the overview says so by rendering one flat list.
 */
export function defaultGroupingAxis(collections: GroupableCollection[]): string | undefined {
  let best: { axis: string; coverage: number; distinct: number } | undefined;
  for (const axis of coordinateAxes(collections)) {
    const values = new Set<string>();
    let coverage = 0;
    for (const c of collections) {
      const value = c.coordinates?.[axis];
      if (value) {
        coverage++;
        values.add(value);
      }
    }
    if (coverage === 0) continue;
    const candidate = { axis, coverage, distinct: values.size };
    if (
      !best ||
      candidate.coverage > best.coverage ||
      (candidate.coverage === best.coverage && candidate.distinct < best.distinct)
    ) {
      best = candidate;
    }
  }
  return best?.axis;
}

/** Collections sharing one value on the grouping axis. */
export interface CollectionGroup<T extends GroupableCollection> {
  /** The coordinate value the group is named by; empty when the axis is unset. */
  value: string;
  collections: T[];
}

/**
 * Groups collections by their value on one axis: named values alphabetically,
 * then the collections carrying no value on that axis. Within a group the
 * server's order is kept. With no axis every collection is in one group.
 */
export function groupCollectionsByAxis<T extends GroupableCollection>(
  collections: T[],
  axis?: string,
): CollectionGroup<T>[] {
  const byValue = new Map<string, T[]>();
  for (const c of collections) {
    const value = axis ? (c.coordinates?.[axis] ?? "") : "";
    const bucket = byValue.get(value);
    if (bucket) bucket.push(c);
    else byValue.set(value, [c]);
  }
  return [...byValue.entries()]
    .sort(([a], [b]) => {
      // The unset value trails the named ones: it is the remainder, not a peer.
      if (!a) return 1;
      if (!b) return -1;
      return a.localeCompare(b);
    })
    .map(([value, group]) => ({ value, collections: group }));
}
