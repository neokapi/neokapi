// Types for scripts/vite-version-file.mjs, which the web app's vite config
// imports.

/** The content of version.json. */
export interface VersionFile {
  version: string;
  commit: string;
  build_date: string;
  component: "web";
}

export function versionFile(cwd?: string): VersionFile | undefined;

export default function versionFilePlugin(): {
  name: string;
  generateBundle(this: {
    emitFile(file: { type: "asset"; fileName: string; source: string }): void;
  }): void;
};
