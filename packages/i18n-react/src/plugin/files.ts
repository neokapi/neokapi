/**
 * Which files the transform rewrites, shared by every bundler adapter: the
 * unplugin one (Vite, webpack, Rollup, esbuild) and Metro's.
 */

/** The module a `t()` call has to be imported from for the transform to rewrite it. */
export const RUNTIME_MODULE = "@neokapi/i18n-react/runtime";

/**
 * Whether the transform rewrites the file `id`, holding `code`.
 *
 * A JSX or TSX file is always rewritten, since its JSX text is. A `.ts` or
 * `.js` file holds no JSX, so the only thing to rewrite in one is a `t()`
 * call, and the transform rewrites only calls bound to the runtime: a file
 * that does not name the runtime is passed on without being parsed, and so is
 * one inside `node_modules`, whose strings belong to its own package's
 * catalog. A declaration file holds no code.
 *
 * Without `code` the answer is whether the file could need rewriting, which
 * is what a bundler asks before it reads the file. A bundler's id may carry a
 * query (`?v=…`), which is not part of the name.
 */
export function transformsFile(id: string, code?: string): boolean {
  const name = id.replace(/[?#].*$/, "");
  if (/\.d\.[cm]?ts$/.test(name)) return false;
  if (/\.[jt]sx$/.test(name)) return true;
  if (!/\.[cm]?[jt]s$/.test(name)) return false;
  if (/(^|[\\/])node_modules[\\/]/.test(name)) return false;
  return code === undefined || code.includes(RUNTIME_MODULE);
}
