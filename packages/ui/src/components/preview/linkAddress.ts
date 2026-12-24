// linkAddress: which of a document's links a preview makes live.
//
// A document names what it links to by address. A full web or mail address
// leads somewhere from any page. A relative one is counted from the document's
// own place, which the page that shows it does not know, and any other scheme
// acts on the page itself. Those keep their words and lead nowhere.

const LIVE = new Set(["http:", "https:", "mailto:"]);

/** The address where a reader may follow it, and undefined for every other. */
export function linkAddress(address: string | undefined): string | undefined {
  if (address === undefined) return undefined;
  try {
    return LIVE.has(new URL(address).protocol) ? address : undefined;
  } catch {
    return undefined;
  }
}
