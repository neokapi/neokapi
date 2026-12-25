// What narrows the feed of Home. A period of the Explore time lens sets it:
// `since` and `until` bound the period, and each `at` is an `axis:value` the
// entries sit at. Explore's own `coordinate` is one point, a different value.

export interface FeedSearch {
  /** RFC 3339 instants: from `since` up to `until`. */
  since?: string;
  until?: string;
  at?: string[];
}

/** Reads what narrows the feed off an address. An absent key stays absent. */
export function feedSearch(search: Record<string, unknown>): FeedSearch {
  const out: FeedSearch = {};
  for (const key of ["since", "until"] as const) {
    const value = search[key];
    if (typeof value === "string" && value) out[key] = value;
  }
  const at = [search.at].flat().filter((x): x is string => typeof x === "string" && /.:./.test(x));
  if (at.length > 0) out.at = at;
  return out;
}

/** The axis values of an address by axis, such as `{ brand: "northsea" }`. */
export function feedCoordinates({ at = [] }: FeedSearch): Record<string, string> {
  return Object.fromEntries(
    at.map((pair) => {
      const colon = pair.indexOf(":");
      return [pair.slice(0, colon), pair.slice(colon + 1)];
    }),
  );
}
