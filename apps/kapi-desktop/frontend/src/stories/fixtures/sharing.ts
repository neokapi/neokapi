// Where the Fernwell project's context lives, one fixture per rung of the
// ladder: this Mac only, and connected to Bowrain (in step, with pushes
// waiting, never synced, the server unreachable, and a recipe that keeps the
// context on this Mac while it connects to Bowrain).

import type {
  ContextSyncResult,
  ProjectSharing,
  ShareRungID,
  ShareView,
  SyncStatus,
} from "../../types/api";

/** The workspace directory, under a home that resolves on no machine. */
export const WORKSPACE_DIR = "/fakehome/.local/share/kapi/workspaces/default";

/** The last contact with the server: 10:03 today, local time. */
export const CONTACTED = (() => {
  const d = new Date();
  d.setHours(10, 3, 0, 0);
  return d.toISOString();
})();

const PROJECT_URL = "https://app.bowrain.cloud/acme/help";
const BOWRAIN_REMOTE = { Kind: "bowrain", Location: PROJECT_URL };

function status(over: Partial<SyncStatus>): SyncStatus {
  return {
    remote: BOWRAIN_REMOTE,
    to_push: 0,
    to_push_logged: 0,
    to_pull: 0,
    contacted: CONTACTED,
    ...over,
  };
}

/** On this Mac: kapi.yaml connects the project to no server. */
export const LOCAL_SHARING: ProjectSharing = {
  kind: "local",
  from: "default",
  workspace: WORKSPACE_DIR,
};

/** Connected to Bowrain, which keeps the context, with nothing waiting either way. */
export const BOWRAIN_IN_SYNC: ProjectSharing = {
  kind: "bowrain",
  location: PROJECT_URL,
  from: "venue",
  status: status({}),
  workspace: WORKSPACE_DIR,
  venue_host: "app.bowrain.cloud",
  venue_url: PROJECT_URL,
};

/** Connected to Bowrain, with two operations this Mac has not pushed. */
export const BOWRAIN_PUSHES_WAITING: ProjectSharing = {
  ...BOWRAIN_IN_SYNC,
  status: status({ to_push: 2, to_push_logged: 2 }),
};

/** Connected to Bowrain, and never synced from this Mac. */
export const BOWRAIN_NEVER_SYNCED: ProjectSharing = {
  ...BOWRAIN_IN_SYNC,
  status: status({ to_push: 4, to_push_logged: 4, contacted: undefined }),
};

/** Connected to Bowrain, whose server could not be reached at the last attempt. */
export const BOWRAIN_UNREACHABLE: ProjectSharing = {
  ...BOWRAIN_IN_SYNC,
  status: status({
    to_push: 2,
    to_push_logged: 2,
    error:
      'Get "https://app.bowrain.cloud/api/v1/projects/help/context": dial tcp: lookup app.bowrain.cloud: no such host',
  }),
};

/** Connected to Bowrain, with a recipe that keeps the context on this Mac. */
export const BOWRAIN_SPLIT: ProjectSharing = {
  ...LOCAL_SHARING,
  venue_host: "app.bowrain.cloud",
  venue_url: PROJECT_URL,
};

/** The Share page over one of the places above, with twelve rules in force. */
function view(sharing: ProjectSharing, over: Partial<ShareView> = {}): ShareView {
  const rung: ShareRungID = sharing.venue_host ? "bowrain" : "machine";
  return { rung, sharing, rules: 12, bowrain_plugin: false, ...over };
}

/** On this Mac, with the kapi-bowrain plugin not installed. */
export const LOCAL_VIEW = view(LOCAL_SHARING);
/** A `context:` block the recipe check refuses, as the backend words it. */
export const BROKEN_PLACE_ERROR =
  "context.backend: the git backend is retired. Use local to keep the context on this machine, or bowrain to share it through a Bowrain server (kapi share --via bowrain <server-url>)";
/** On this Mac, because the recipe's `context:` block cannot be read. */
export const BROKEN_PLACE_VIEW = view(LOCAL_SHARING, { error: BROKEN_PLACE_ERROR });
/** On this Mac, with the kapi-bowrain plugin installed. */
export const LOCAL_VIEW_WITH_PLUGIN = view(LOCAL_SHARING, { bowrain_plugin: true });
export const BOWRAIN_VIEW = view(BOWRAIN_IN_SYNC, { bowrain_plugin: true });
export const BOWRAIN_PUSHES_WAITING_VIEW = view(BOWRAIN_PUSHES_WAITING, { bowrain_plugin: true });
export const BOWRAIN_NEVER_SYNCED_VIEW = view(BOWRAIN_NEVER_SYNCED, { bowrain_plugin: true });
export const BOWRAIN_UNREACHABLE_VIEW = view(BOWRAIN_UNREACHABLE, { bowrain_plugin: true });
/** The error a recipe connected to Bowrain that keeps the context here reports. */
export const BOWRAIN_SPLIT_ERROR =
  "kapi.yaml connects the project to Bowrain (https://app.bowrain.cloud/acme/help) and keeps its context on this machine. A project on Bowrain keeps its context there: run `kapi share --via bowrain` to move it.";
export const BOWRAIN_SPLIT_VIEW = view(BOWRAIN_SPLIT, {
  bowrain_plugin: true,
  error: BOWRAIN_SPLIT_ERROR,
});
/** Connected to Bowrain, with a sign-in on this Mac for its server. */
export const BOWRAIN_SIGNED_IN_VIEW = view(BOWRAIN_IN_SYNC, {
  bowrain_plugin: true,
  signed_in: true,
  signed_in_as: "Mira Holt",
});

/** A sync that pulled three operations, pushed two and wrote the rules files. */
export const SYNC_RESULT: ContextSyncResult = {
  pull: { ...status({}), segments: 1, merged: 3, seconds: 0.4 },
  push: {
    ...status({}),
    pushed: 2,
    pushed_logged: 2,
    segments: 1,
    blobs: 0,
    seconds: 0.6,
  },
  rules_files: {
    files: [
      { path: "AGENTS.md", action: "updated" },
      { path: "CLAUDE.md", action: "unchanged" },
    ],
  },
};

/** The error a sync returns when the server cannot be reached, as the backend words it. */
export const SYNC_ERROR =
  "the backend cannot be reached: Bowrain (https://app.bowrain.cloud/acme/help): dial tcp: lookup app.bowrain.cloud: no such host";
