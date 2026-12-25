// The list of projects: what waits in each project, the rules a person applied
// to every project, and the project rows.
//
// Four suggestions wait in Acme Help Center and in Handbook. KapiMart has two
// and one disagreement. Nothing waits in Field Guide.

import type {
  ContextProjectStanding,
  WorkspaceHome,
  WorkspaceProject,
  WorkspaceRule,
} from "../../types/api";

const hour = 3_600_000;
const ago = (hours: number) => new Date(Date.now() - hours * hour).toISOString();

export const LOCATION = "/fakehome/.local/share/kapi/workspaces/default";

export function standing(
  over: Partial<ContextProjectStanding> & { project: string },
): ContextProjectStanding {
  return { suggested: 0, conflicts: 0, ...over };
}

const ACME = standing({
  project: "prj_acmehelp",
  project_name: "Acme Help Center",
  suggested: 4,
});

const KAPIMART = standing({
  project: "prj_kapimart",
  project_name: "KapiMart",
  suggested: 2,
  conflicts: 1,
});

const FIELD_GUIDE = standing({ project: "prj_fieldguide", project_name: "Field Guide" });

const HANDBOOK = standing({
  project: "prj_handbook",
  project_name: "Handbook",
  suggested: 4,
});

/** Two rules a person applied to every project. */
export const WORKSPACE_RULES: WorkspaceRule[] = [
  {
    id: "0nk2workspace0000000001",
    short: "0nk2worksp",
    sentence: "Write sign in, not log in",
    subject: { kind: "term", term: { term: "log in", replacement: "sign in" } },
    project_key: "prj_acmehelp",
    project_name: "Acme Help Center",
    at: "2026-09-12T10:04:00Z",
    how: ["kept by you"],
  },
  {
    id: "0nk2workspace0000000002",
    short: "0nk2worksq",
    sentence: "Address the reader as you",
    subject: { kind: "voice", text: "Address the reader as you" },
    project_key: "prj_kapimart",
    project_name: "KapiMart",
    at: "2026-10-02T15:30:00Z",
    how: ["merged in #412"],
  },
];

function checkout(dir: string) {
  return { path: `/fakehome/src/${dir}`, recipe: `/fakehome/src/${dir}/kapi.yaml`, missing: false };
}

const ACME_ROW: WorkspaceProject = {
  key: "prj_acmehelp",
  name: "Acme Help Center",
  last_active: ago(0.05),
  checkouts: [checkout("acme-help")],
  context: ACME,
  voice: "Fernwell",
  sharing: { kind: "local", from: "default", workspace: LOCATION },
};

const KAPIMART_ROW: WorkspaceProject = {
  key: "prj_kapimart",
  name: "KapiMart",
  last_active: ago(3),
  checkouts: [checkout("kapimart"), checkout("kapimart-release")],
  context: KAPIMART,
  voice: "kapimart-store",
  sharing: {
    kind: "server",
    location: "https://app.bowrain.cloud/acme/kapimart",
    from: "venue",
    workspace: LOCATION,
    venue_host: "app.bowrain.cloud",
  },
};

const FIELD_GUIDE_ROW: WorkspaceProject = {
  key: "prj_fieldguide",
  name: "Field Guide",
  last_active: ago(26),
  checkouts: [],
  context: FIELD_GUIDE,
  sharing: {
    kind: "server",
    location: "https://app.bowrain.cloud/acme/field-guide",
    from: "venue",
    workspace: LOCATION,
    venue_host: "app.bowrain.cloud",
  },
};

const HANDBOOK_ROW: WorkspaceProject = {
  key: "prj_handbook",
  name: "Handbook",
  last_active: ago(6),
  checkouts: [checkout("handbook")],
  context: HANDBOOK,
  sharing: { kind: "local", from: "default", workspace: LOCATION },
};

export function workspaceOf(projects: WorkspaceProject[], readOnly = false): WorkspaceHome {
  return { location: LOCATION, read_only: readOnly, projects };
}

/** The rows of the one-project home. */
export const ONE_PROJECT_ROWS: WorkspaceProject[] = [ACME_ROW];

/** The rows of the several-project home. */
export const SEVERAL_ROWS: WorkspaceProject[] = [
  ACME_ROW,
  KAPIMART_ROW,
  FIELD_GUIDE_ROW,
  HANDBOOK_ROW,
];

/** A project whose data this version of the app can't open. */
export const NEWER_ROW: WorkspaceProject = {
  key: "prj_fernwell",
  name: "Fernwell",
  last_active: ago(1),
  checkouts: [checkout("fernwell")],
  context: standing({
    project: "prj_fernwell",
    project_name: "Fernwell",
    unreadable: "terms: the database is at version 12, and this kapi knows up to 8",
    newer: true,
  }),
};
