// ownBytes: which addresses a preview may load on a document's word alone.
//
// A document names its pictures, sound and video by address. Loading one from
// the web tells whoever wrote the document that somebody opened it, and when,
// and from where. So a preview loads only what the page already holds, and any
// other address goes to the host, which knows whether it may be loaded.

/** Gives the address to load a picture from, for one the document only names. */
export type ResolveImage = (address: string) => string | undefined;

const OWN_BYTES = /^(?:data|blob):/i;

/**
 * The address where it holds its own bytes (`data:`) or bytes this page made
 * (`blob:`), and undefined for every other, which would be a request.
 */
export function ownBytes(address: string | undefined): string | undefined {
  return address !== undefined && OWN_BYTES.test(address) ? address : undefined;
}
