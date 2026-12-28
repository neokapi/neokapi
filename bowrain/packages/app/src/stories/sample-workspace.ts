import { ALL_PERMISSIONS, type ApiAdapter } from "@neokapi/ui";
import type { ProjectInfo, User, Workspace } from "@neokapi/ui";
import type { ServerReviewPlan } from "@neokapi/bowrain-client";
import { feedEveryKind } from "@neokapi/ui/project-feed/fixtures";
import { createMockAdapter } from "@neokapi/ui/stories/mock-adapter";

// The workspace of the page stories: an invented company, Acme, with a help
// centre and a shop. Every page story reads the same workspace, so the pages
// show the same people, projects and numbers.

const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString();

export const SAMPLE_USER: User = {
  id: "u-ada",
  email: "ada@acme.example",
  name: "Ada Lindqvist",
  shown_name: "Ada Lindqvist",
  handle: "ada",
  avatar_url: "",
  onboarded_at: "2026-05-04T09:00:00Z",
  usage_data: { allowed: false, ask: false, server_sends: false },
};

export const SAMPLE_WORKSPACE: Workspace = {
  id: "ws-acme",
  name: "Acme",
  slug: "acme",
  description: "",
  logo_url: "",
  type: "team",
  languages: ["de", "nb", "fr"],
  role: "owner",
};

export const SAMPLE_PROJECTS: ProjectInfo[] = [
  {
    id: "help",
    name: "Help Center",
    default_source_language: "en",
    target_languages: ["de", "nb", "fr"],
    default_stream: "main",
    workspace_id: "ws-acme",
    type: "connected",
    editable: false,
    item_count: 48,
    block_count: 2140,
    word_count: 18_400,
    stream_count: 1,
    created_at: "2026-05-04T09:00:00Z",
    modified_at: minutesAgo(4),
  },
  {
    id: "shop",
    name: "Shop",
    default_source_language: "en",
    target_languages: ["de", "nb"],
    default_stream: "main",
    workspace_id: "ws-acme",
    type: "connected",
    editable: false,
    item_count: 12,
    block_count: 640,
    word_count: 3900,
    stream_count: 2,
    created_at: "2026-06-11T09:00:00Z",
    modified_at: minutesAgo(90),
  },
];

/** A review in full swing: the parts are confirmed, and terms wait. */
export const SAMPLE_PLAN: ServerReviewPlan = {
  stream: "main",
  involvement: "context",
  next: "context",
  held: "context",
  coordinates: {
    source_language: "en",
    target_languages: ["de", "nb", "fr"],
    points: [
      { collection: "app", coordinates: { product: "App", channel: "Interface" }, voice: "Acme" },
      { collection: "help", coordinates: { product: "App", channel: "Help" }, voice: "Acme" },
      { collection: "site", coordinates: { product: "Website", channel: "Marketing" } },
    ],
    confirmed: true,
    confirmed_by: "u-ada",
    confirmed_by_name: "Ada Lindqvist",
    confirmed_at: minutesAgo(3 * 24 * 60),
  },
  context: {
    waiting: 14,
    concepts: 61,
    untranslated: { nb: 3 },
    scan: {
      id: "scan-1",
      status: "completed",
      progress: 100,
      created_at: minutesAgo(70),
      updated_at: minutesAgo(60),
    },
  },
  exceptions: {
    source_findings: 9,
    checked_at: minutesAgo(40),
    by_rule: {
      source: [
        { key: "r1", rule: "terms.vocabulary", message: "Say sign in, not log in", count: 6 },
        { key: "r2", rule: "voice.sentence", message: "Sentence over 25 words", count: 3 },
      ],
      targets: {
        de: [
          { key: "r3", rule: "terms.vocabulary", message: "Say Rechnung, not Faktura", count: 12 },
          { key: "r4", rule: "placeholders", message: "A placeholder is missing", count: 2 },
        ],
        nb: [
          { key: "r5", rule: "terms.vocabulary", message: "Say faktura, not regning", count: 5 },
        ],
      },
    },
  },
  languages: [
    {
      locale: "de",
      waiting: 420,
      failing: 14,
      pages: 5,
      pages_total: 48,
      settleable: 0,
      held: 390,
    },
    { locale: "nb", waiting: 260, failing: 5, pages: 4, pages_total: 48, settleable: 0, held: 240 },
    { locale: "fr", waiting: 610, failing: 0, pages: 5, pages_total: 48, settleable: 0, held: 590 },
  ],
  policy: { settle: "held", context_open: 14 },
  steps: [
    { level: "coordinates", state: "done", count: 0, done: true, progress: 100 },
    { level: "context", state: "open", count: 14, mine: 14, progress: 77 },
    { level: "exceptions", state: "open", count: 28, mine: 28, progress: 0 },
    { level: "interfaces", state: "open", count: 14, mine: 14, progress: 0 },
    { level: "policy", state: "not_started", count: 1220, mine: 1220, progress: 0 },
  ],
};

const answers = {
  getConfig: async () => ({
    mode: "server",
    version: "1.6.0",
    commit: "",
    build_date: "",
    features: { context_scan: true, email: true },
    provider_types: [],
  }),
  getPublicPlatformConfig: async () => ({
    signups_open: true,
    maintenance: { enabled: false },
    ai_customer_choice: false,
    payment_open: true,
  }),
  getCurrentUser: async () => SAMPLE_USER,
  listWorkspaces: async () => [SAMPLE_WORKSPACE],
  listProjects: async () => SAMPLE_PROJECTS,
  getProject: async (_ws, id) => SAMPLE_PROJECTS.find((p) => p.id === id) ?? SAMPLE_PROJECTS[0],
  confirmReviewCoordinates: async () => {},
  getCallerPermissions: async () => ({ permissions: [...ALL_PERMISSIONS], languages: [] }),
  getWorkspacePermissions: async () => ({
    permissions: [...ALL_PERMISSIONS],
    languages: [],
    suggests_voices: false,
  }),
  getKnownLocales: async () => [
    { code: "en", display_name: "English" },
    { code: "de", display_name: "German" },
    { code: "nb", display_name: "Norwegian Bokm\u00e5l" },
    { code: "fr", display_name: "French" },
  ],
  listNotifications: async () => ({ notifications: [], unread_count: 0 }),
  listStreams: async () => [],
  listStoppedDrafting: async () => [],
  listFeed: async () => ({ entries: feedEveryKind }),
  getReviewLanguages: async () => ({
    followed: ["de", "nb", "fr"],
    saved: true,
    allowed: ["de", "nb", "fr"],
  }),
  getReviewPlan: async () => SAMPLE_PLAN,
  getReviewQueue: async () => ({
    entries: [
      {
        id: "c-invoice",
        kind: "suggestion",
        project: "help",
        project_name: "Help Center",
        stream: "main",
        line: "invoice",
        term: { item: { kind: "concept", id: "c-invoice" }, text: "invoice", blocks: 42 },
        at: minutesAgo(60),
      },
      {
        id: "c-workspace",
        kind: "suggestion",
        project: "help",
        project_name: "Help Center",
        stream: "main",
        line: "workspace",
        term: { item: { kind: "concept", id: "c-workspace" }, text: "workspace", blocks: 31 },
        at: minutesAgo(61),
      },
      {
        id: "u-renews::nb",
        kind: "translation",
        project: "help",
        project_name: "Help Center",
        stream: "main",
        locale: "nb",
        block_id: "u-renews",
        line: "Abonnementet ditt fornyes den f\u00f8rste dagen i hver m\u00e5ned.",
        at: minutesAgo(80),
      },
    ],
    counts: {
      kinds: [
        { kind: "suggestion", waiting: 14 },
        { kind: "translation", waiting: 70 },
      ],
      languages: [
        { locale: "de", waiting: 30 },
        { locale: "nb", waiting: 20 },
        { locale: "fr", waiting: 20 },
      ],
    },
  }),
} satisfies Partial<ApiAdapter>;

/**
 * The server of the sample workspace: the shared in-memory server of the stories,
 * with Acme's people and projects.
 */
export function sampleApi(more: Partial<ApiAdapter> = {}): ApiAdapter {
  return Object.assign(createMockAdapter(), answers, more);
}
