// The app's own source files, for tests that search them.
import { readdirSync, statSync } from "node:fs";
import { join } from "node:path";

export const src = join(__dirname, "..");

/** Every source file under a folder, tests left out. */
export function sourceFiles(dir = src): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) return name === "__tests__" ? [] : sourceFiles(path);
    return /\.tsx?$/.test(path) ? [path] : [];
  });
}
