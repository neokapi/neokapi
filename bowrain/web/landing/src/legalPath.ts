/**
 * The file of a legal page for an address without a file name, such as /terms or
 * /terms/. A host that serves the front page for every such address opens
 * the right page with it. Nothing for every other address.
 */
export function legalFile(pathname: string, base: string): string | undefined {
  if (!pathname.startsWith(base)) return undefined;
  const match = /^(terms|privacy)\/?$/.exec(pathname.slice(base.length));
  return match ? `${base}${match[1]}.html` : undefined;
}
