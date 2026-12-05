// The rules files kapi writes for the Fernwell project: written for the root
// and for one folder, and not written yet.

import type { RulesFileView, RulesFilesResult } from "../../types/api";

const OWNED =
  "<!-- kapi:owned (written by kapi from this project's context; kapi replaces this file when the context changes) -->";

const ROOT_SECTION = `${OWNED}
## Writing rules

These rules hold for every file in this project.

Voice: Fernwell help center. Plain, warm, second person (you).

Say this, not that:
- studio, not "business"
- sign in, not "log in"
- Fernwell: the product name. Never translate.`;

const DOCS_SECTION = `---
paths:
  - "docs/**"
---
${OWNED}
## Writing rules for docs/

Voice: Fernwell documentation. Precise, neutral, short sentences.

Say this, not that:
- select, not "click on"`;

/** The root's .kapi/rules.md and the docs folder's file, both written. */
export const RULES_FILES_WRITTEN: RulesFileView[] = [
  { path: ".kapi/rules.md", folder: "", section: ROOT_SECTION, exists: true },
  { path: ".claude/rules/kapi-docs.md", folder: "docs", section: DOCS_SECTION, exists: true },
];

/** The same files, before kapi has written any of them. */
export const RULES_FILES_NOT_WRITTEN: RulesFileView[] = RULES_FILES_WRITTEN.map((f) => ({
  ...f,
  exists: false,
}));

/** The root's files written, the docs folder's not yet. */
export const RULES_FILES_PARTLY_WRITTEN: RulesFileView[] = RULES_FILES_WRITTEN.map((f) => ({
  ...f,
  exists: f.folder === "",
}));

/** What writing them did. */
export const WRITE_RULES_RESULT: RulesFilesResult = {
  files: [
    { path: ".claude/rules/kapi-docs.md", action: "created" },
    { path: ".kapi/rules.md", action: "created" },
    { path: "AGENTS.md", action: "created" },
    { path: "CLAUDE.md", action: "created" },
  ],
};
