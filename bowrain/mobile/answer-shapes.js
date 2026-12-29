// A hash of the files that determine the shape of the server's answers as the app
// keeps them on the device: the client, the packages it takes its types from,
// and the files of the app that put an answer of their own together. app.config.ts
// puts it in `extra`, so each build and each update carries the one of its
// source, and src/lib/queryClient.ts keeps what is on the device while it stays
// the same.
const { createHash } = require("node:crypto");
const { readdirSync, readFileSync } = require("node:fs");
const { join, relative, sep } = require("node:path");

const PACKAGES = join(__dirname, "..", "..", "packages");
const SOURCES = [
  ...["bowrain-client", "contract-types", "kapi-format", "context-explorer"].map((name) =>
    join(PACKAGES, name, "src"),
  ),
  ...["src/lib/decisions.ts", "src/lib/passage.ts", "src/app/review-languages.tsx"].map((path) =>
    join(__dirname, path),
  ),
];

/** The files below `path` that are not a test or a component, or `path` itself when it is a file. */
function filesOf(path) {
  if (/\.tsx?$/.test(path)) return [path];
  return readdirSync(path, { recursive: true })
    .filter((name) => name.endsWith(".ts") && !/__tests__|\.test\.ts$|test-setup/.test(name))
    .map((name) => join(path, name));
}

function answerShapes() {
  const hash = createHash("sha256");
  const files = SOURCES.flatMap(filesOf)
    .map((file) => ({ file, name: relative(PACKAGES, file).split(sep).join("/") }))
    .sort((a, b) => (a.name < b.name ? -1 : 1));
  for (const { file, name } of files) {
    hash.update(`${name}\0`).update(readFileSync(file)).update("\0");
  }
  return hash.digest("hex").slice(0, 16);
}

module.exports = { answerShapes };
