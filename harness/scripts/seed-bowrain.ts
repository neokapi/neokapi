#!/usr/bin/env -S vpx tsx
/**
 * Unified, idempotent bowrain seeder for the staged video pipeline.
 *
 * Provisions ONE shared workspace (`bowmart`) holding everything all five
 * bowrain-web walkthroughs need, including the review walk's separation-of-
 * duties state, then writes the record-phase tokens + ids to `harness/.env`
 * (which the recorder's loadEnv() reads). This supersedes the
 * per-demo seed-collaboration.mjs / seed-correction-loop.mjs scripts for the
 * staged pass: those each minted a separate, uniquely-slugged workspace and a
 * different token, but the recorder resolves ONE workspace via
 * bowrainWorkspaceSlug() and reads ONE BOWRAIN_SESSION_TOKEN.
 *
 * Auth uses the bowrain server's own device flow (no Keycloak password). All
 * creation is check-then-create against a FIXED slug, so re-running reuses the
 * workspace/projects/profile and just re-mints tokens + rewrites .env — no
 * accretion, no duplicate projects, no exploding correction counts.
 *
 *   make -C bowrain stack-up-web        # stack must be running
 *   vpx tsx scripts/seed-bowrain.ts     # (or: make -C harness seed)
 *
 * Tokens expire in 15 min, so the staged target runs this immediately before
 * the record phase.
 */
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { run } from "../src/lib/exec.ts";
import { KAPI_BIN, REPO_ROOT, kapiIsolationEnv } from "../src/lib/paths.ts";
import {
  observationOf,
  queueShortfall,
  resetPoint,
} from "../src/lib/screens-seed.ts";
import type { DecideQuestion, LoggedOp, SeedIdentity, SeedNote } from "../src/lib/screens-seed.ts";
import {
  describeReadiness,
  isRunnable,
  needsPendingWork,
  needsSettle,
  targetsToClear,
} from "../src/lib/seed-state.ts";
import type { ConvergenceEstimate, EditorBlock } from "../src/lib/seed-state.ts";
import {
  describeMissingAnchor,
  describeTermAnchor,
  lookupCandidates,
  pickTermAnchor,
} from "../src/lib/term-anchor.ts";
import type { SourceBlock, TermAnchor, TermMatch } from "../src/lib/term-anchor.ts";

const BASE = process.env.BOWRAIN_BACKEND_URL || "http://localhost:8080";
const API = `${BASE}/api/v1`;
const SLUG = "bowmart";

// Two real device-flow users: Alice owns the workspace + is the on-camera user;
// Bob is the off-camera teammate whose live presence the collaboration walk
// records. (Content inside the project is still the proven demo content; a
// BowMart content rebrand is a follow-up that moves with the walk anchors.)
const ALICE = {
  email: process.env.BOWRAIN_ALICE_EMAIL || "admin@example.com",
  name: process.env.BOWRAIN_ALICE_NAME || "Alex Rivera",
};
const BOB = {
  email: process.env.BOWRAIN_BOB_EMAIL || "maria@acme.example",
  name: process.env.BOWRAIN_BOB_NAME || "Maria Schmidt",
};

const FILE_NAME = "about-us.html";
const COLLAB_LOCALE = "fr";

// The locale the automations walk translates on camera. The seed pre-translates
// the other two targets, so this one is the project's pending work: "Translate
// all now" is offered, a real run starts, and its row lands in the runs table.
const PENDING_LOCALE = "ja";

// The two blocks the review walk addresses, named by their source text: the
// block list comes back in id order and ids are minted per seed, so a position
// in it names a different heading every time. Bob's block carries a French
// rendering of its own heading, because the editor and collaboration walks
// open it beside the source and the memory learns the pair.
const PEER_BLOCK_SOURCE = "About Acme Inc.";
const PEER_BLOCK_TARGET = "À propos de la société Acme Inc.";
const SELF_BLOCK_SOURCE = "Our Mission";

// The words the governance walk's closing beat is about. ABOUT_US_HTML carries
// them and CONCEPTS agrees a wording for them in every target language, so the
// block they sit in is where the term sidebar has a decision to show. Named
// here so a seed whose two halves stop meeting says which one moved, rather
// than leaving a take to film an editing card with nothing beside it.
const TERM_ANCHOR_PHRASE = "cloud infrastructure";

// ── low-level HTTP ──────────────────────────────────────────────────────────

interface DeviceStart {
  device_code: string;
  user_code: string;
}
interface DevicePoll {
  access_token?: string;
}

/** Run the bowrain device flow for an email/name and return a bowrain JWT. */
async function deviceAuth(email: string, name: string): Promise<string> {
  const form = (body: string) =>
    fetch(`${API}/auth/device/start`, {
      method: "POST",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body,
    });
  const start = (await (await form("client_id=e2e-shared")).json()) as DeviceStart;
  await fetch(`${API}/auth/device/verify`, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: `user_code=${start.user_code}&email=${encodeURIComponent(email)}&name=${encodeURIComponent(name)}`,
    redirect: "manual",
  });
  const poll = (await (
    await fetch(`${API}/auth/device/poll`, {
      method: "POST",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body: `device_code=${start.device_code}&grant_type=urn:ietf:params:oauth:grant-type:device_code`,
    })
  ).json()) as DevicePoll;
  if (!poll.access_token) throw new Error(`device auth (${email}): no access_token`);
  return poll.access_token;
}

const authJSON = (token: string) => ({
  Authorization: `Bearer ${token}`,
  "Content-Type": "application/json",
});

async function jget<T>(p: string, token: string): Promise<T> {
  const r = await fetch(`${API}${p}`, { headers: { Authorization: `Bearer ${token}` } });
  if (!r.ok) throw new Error(`GET ${p} → ${r.status}: ${(await r.text()).slice(0, 300)}`);
  return (await r.json()) as T;
}

async function jpost<T>(p: string, body: unknown, token: string): Promise<T> {
  const r = await fetch(`${API}${p}`, {
    method: "POST",
    headers: authJSON(token),
    body: JSON.stringify(body),
  });
  if (!r.ok) throw new Error(`POST ${p} → ${r.status}: ${(await r.text()).slice(0, 300)}`);
  return (await r.json()) as T;
}

/**
 * Best-effort POST for content memory and terms: a refused write is logged and
 * the seed goes on, so one rejected entry does not stop the pass. A 404 is
 * different: it means the script posts to a route the server no longer serves,
 * and it fails the seed rather than leaving a card empty in the recording.
 */
async function jpostSoft(p: string, body: unknown, token: string): Promise<void> {
  try {
    await jpost(p, body, token);
  } catch (e) {
    const message = (e as Error).message;
    if (/ → 404:/.test(message)) throw new Error(`route not served: ${message}`);
    console.error(`  (skipped ${p}: ${message})`);
  }
}

async function jput<T>(p: string, body: unknown, token: string): Promise<T> {
  const r = await fetch(`${API}${p}`, {
    method: "PUT",
    headers: authJSON(token),
    body: JSON.stringify(body),
  });
  if (!r.ok) throw new Error(`PUT ${p} → ${r.status}: ${(await r.text()).slice(0, 300)}`);
  const text = await r.text();
  return (text ? JSON.parse(text) : {}) as T;
}

async function jpatch<T>(p: string, body: unknown, token: string): Promise<T> {
  const r = await fetch(`${API}${p}`, {
    method: "PATCH",
    headers: authJSON(token),
    body: JSON.stringify(body),
  });
  if (!r.ok) throw new Error(`PATCH ${p} → ${r.status}: ${(await r.text()).slice(0, 300)}`);
  return (await r.json()) as T;
}

/**
 * Send a change set (kapi.change/v1) to the project's main stream, as the
 * editor saves: each operation names the revision of the translation it read.
 * The seed writes with `gate: "report"`, so governance findings land with the
 * wording rather than refusing it; any refusal fails the seed with the
 * server's reason.
 */
async function applyChanges(
  ws: string,
  pid: string,
  ops: unknown[],
  token: string,
): Promise<void> {
  const p = `/${ws}/projects/${pid}/streams/main/changes`;
  const r = await fetch(`${API}${p}`, {
    method: "POST",
    headers: authJSON(token),
    body: JSON.stringify({ schema: "kapi.change/v1", gate: "report", ops }),
  });
  const res = (await r.json().catch(() => ({}))) as {
    status?: string;
    error?: { message?: string };
    ops?: { status?: string; error?: { message?: string } }[];
  };
  if (!r.ok || res.status === "refused") {
    const why = res.error?.message ?? res.ops?.find((o) => o.status === "refused")?.error?.message;
    throw new Error(`POST ${p} → ${r.status}: ${why ?? "refused"}`);
  }
}

async function jdelete(p: string, token: string): Promise<void> {
  const r = await fetch(`${API}${p}`, {
    method: "DELETE",
    headers: { Authorization: `Bearer ${token}` },
  });
  if (!r.ok && r.status !== 404) {
    throw new Error(`DELETE ${p} → ${r.status}: ${(await r.text()).slice(0, 200)}`);
  }
}

/**
 * The collaboration + correction-loop seeders mint timestamp-suffixed workspaces
 * (collab-<n>, brand-loop-<n>) every run and never remove the old ones, so the
 * demo user's `kapi workspace list` accretes test artifacts. Prune those strays
 * here so the workspace list stays the canonical set (the bowmart workspace, plus
 * whatever a fresh collab/brand-loop seed creates for those demos).
 */
async function pruneStrayWorkspaces(token: string): Promise<void> {
  const all = listOf<Workspace>(await jget("/workspaces", token), "workspaces");
  const stray = all.filter((w) => /^(collab|brand-loop)-\d+$/.test(w.slug));
  for (const w of stray) {
    await jdelete(`/${w.slug}`, token);
    console.log(`  · pruned stray workspace ${w.slug}`);
  }
}

function listOf<T>(data: unknown, key: string): T[] {
  if (Array.isArray(data)) return data as T[];
  const obj = (data ?? {}) as Record<string, unknown>;
  return (Array.isArray(obj[key]) ? (obj[key] as T[]) : []) as T[];
}

async function uploadIfAbsent(
  ws: string,
  pid: string,
  token: string,
  fileName: string,
  content: string,
): Promise<void> {
  const proj = await jget<{ items?: Array<{ name: string }> }>(`/${ws}/${pid}`, token);
  if ((proj.items ?? []).some((i) => i.name === fileName)) {
    console.log(`  · ${fileName} already uploaded`);
    return;
  }
  const form = new FormData();
  form.append("files", new Blob([content], { type: "text/html" }), fileName);
  const r = await fetch(`${API}/${ws}/${pid}/items/main`, {
    method: "POST",
    headers: { Authorization: `Bearer ${token}` },
    body: form,
  });
  if (!r.ok) throw new Error(`upload ${fileName} → ${r.status}: ${(await r.text()).slice(0, 300)}`);
  console.log(`  · uploaded ${fileName}`);
}

// ── idempotent provisioning ─────────────────────────────────────────────────

interface Workspace {
  slug: string;
}
interface Project {
  id?: string;
  name: string;
  project?: { id?: string };
}
interface BrandProfile {
  id: string;
  name: string;
}
interface Member {
  user_id?: string;
  user?: { id?: string };
}
interface Invite {
  id: string;
  email?: string;
  use_count?: number;
}

async function ensureWorkspace(token: string): Promise<string> {
  const existing = listOf<Workspace>(await jget("/workspaces", token), "workspaces");
  if (existing.some((w) => w.slug === SLUG)) {
    console.log(`  · workspace ${SLUG} exists`);
    return SLUG;
  }
  const ws = await jpost<Workspace>(
    "/workspaces",
    { name: "BowMart", slug: SLUG },
    token,
  );
  console.log(`  · created workspace ${SLUG}`);
  return ws.slug || SLUG;
}

async function ensureProject(
  ws: string,
  token: string,
  name: string,
  src: string,
  targets: string[],
): Promise<string> {
  const existing = listOf<Project>(await jget(`/${ws}/projects`, token), "projects");
  const match = existing.find((p) => p.name === name);
  if (match) {
    console.log(`  · project "${name}" exists`);
    return (match.id || match.project?.id) as string;
  }
  const p = await jpost<Project>(
    `/${ws}/projects`,
    { name, default_source_language: src, target_languages: targets },
    token,
  );
  console.log(`  · created project "${name}"`);
  return (p.id || p.project?.id) as string;
}

async function ensureBrandProfile(ws: string, token: string, name: string): Promise<string> {
  const existing = listOf<BrandProfile>(
    await jget(`/${ws}/voice-profiles`, token),
    "brand_profiles",
  );
  const match = existing.find((p) => p.name === name);
  if (match) {
    console.log(`  · voice profile "${name}" exists`);
    return match.id;
  }
  const p = await jpost<BrandProfile>(
    `/${ws}/voice-profiles`,
    {
      name,
      description: "Acme's voice profile — clear, direct, no jargon.",
      tone: {
        personality: ["clear", "direct"],
        formality: "neutral",
        emotion: "warm",
        humor: "light",
      },
    },
    token,
  );
  console.log(`  · created voice profile "${name}"`);
  return p.id;
}

/**
 * Bob joins the workspace through a real invitation, once. The member list
 * carries user ids and no emails, so membership is read against Bob's own id;
 * matching on an email that is never there re-invited him on every run and the
 * unused invitations piled up on the Members page the collaboration walk films.
 * Invitations for Bob that were never used are removed on the way through.
 */
async function ensureMember(ws: string, aliceToken: string, bobToken: string): Promise<boolean> {
  const bobMe = await jget<{ id?: string; user?: { id?: string } }>("/auth/me", bobToken);
  const bobId = bobMe.id || bobMe.user?.id;
  const members = listOf<Member>(await jget(`/${ws}/members`, aliceToken), "members");
  const isMember = !!bobId && members.some((m) => (m.user_id || m.user?.id) === bobId);
  const invites = listOf<Invite>(await jget(`/${ws}/invites`, aliceToken), "invites");
  for (const inv of invites) {
    if (inv.email !== BOB.email || (inv.use_count ?? 0) > 0) continue;
    if (!isMember) continue;
    await jdelete(`/${ws}/invites/${inv.id}`, aliceToken);
    console.log(`  · removed an unused invitation for ${BOB.email}`);
  }
  if (isMember) {
    console.log(`  · ${BOB.email} already a member`);
    return true;
  }
  const invite = await jpost<{ code?: string; invite?: { code?: string } }>(
    `/${ws}/invites`,
    { role: "member", email: BOB.email, max_uses: 1, ttl_days: 1 },
    aliceToken,
  );
  const code = invite.code || invite.invite?.code;
  if (!code) throw new Error(`no invite code: ${JSON.stringify(invite)}`);
  await jpost(`/join/${code}`, {}, bobToken);
  const bobWs = listOf<Workspace>(await jget("/workspaces", bobToken), "workspaces");
  const joined = bobWs.some((w) => w.slug === ws);
  console.log(`  · invited + joined ${BOB.email} (joined=${joined})`);
  return joined;
}

interface MemoryEntry {
  source?: string;
  target?: string;
  source_language?: string;
  target_language?: string;
}
interface Concept {
  domain?: string;
  definition?: string;
}

/** Post each content-memory entry the walks read, skipping the ones already
 *  in the workspace store (matched on source text and language pair). */
async function ensureMemoryEntries(
  ws: string,
  projectId: string,
  token: string,
  entries: typeof MEMORY_ENTRIES = MEMORY_ENTRIES,
): Promise<void> {
  const have = listOf<MemoryEntry>(await jget(`/${ws}/translation-memory`, token), "entries");
  const key = (e: MemoryEntry) => `${e.source_language}→${e.target_language}: ${e.source}`;
  const present = new Set(have.map(key));
  let posted = 0;
  for (const e of entries) {
    if (present.has(key({ source: e.source, source_language: e.source_locale, target_language: e.target_locale })))
      continue;
    await jpostSoft(`/${ws}/translation-memory`, { ...e, project_id: projectId }, token);
    posted++;
  }
  console.log(`  · content memory: ${posted} entries posted, ${entries.length - posted} already present`);
}

/** Create each concept the walks read, skipping the ones the workspace already
 *  holds (matched on domain and definition). */
async function ensureConcepts(ws: string, projectId: string, token: string): Promise<void> {
  const have = listOf<Concept>(await jget(`/${ws}/concepts`, token), "concepts");
  const present = new Set(have.map((c) => `${c.domain}: ${c.definition}`));
  let posted = 0;
  for (const c of CONCEPTS) {
    if (present.has(`${c.domain}: ${c.definition}`)) continue;
    await jpostSoft(`/${ws}/concepts`, { ...c, project_id: projectId }, token);
    posted++;
  }
  console.log(`  · concepts: ${posted} created, ${CONCEPTS.length - posted} already present`);
}

/**
 * Leave the recording file with a block the term sidebar has a decision to
 * show, and name that block for the walk.
 *
 * The governance walk closes on the terms in force beside the editing card, and
 * `VisualEditorLayout` docks that sidebar for a block the terms store answers
 * for and for no other. Most blocks in the file carry a content-memory match
 * instead, so a walk that settles for the first block with anything beside it
 * films the memory matches under narration about terms (#2605).
 *
 * Both halves of the guarantee are created above and each is idempotent:
 * `uploadIfAbsent` puts the words on the server and `ensureConcepts` agrees a
 * wording for them. This asks the server whether the two meet, over the same
 * route the editor calls, and names the half that moved when they do not.
 * Posting a fresh concept here instead would put a second row in the concept
 * list the same walk films two beats earlier.
 */
async function ensureTermAnchor(ws: string, pid: string, token: string): Promise<TermAnchor> {
  const blocks = listOf<SourceBlock>(
    await jget(
      `/${ws}/${pid}/blocks/main?item=${encodeURIComponent(FILE_NAME)}&limit=500`,
      token,
    ),
    "blocks",
  );
  const candidates = lookupCandidates(blocks);
  const found = new Map<string, TermMatch[]>();
  for (const b of candidates) {
    found.set(
      b.id,
      listOf<TermMatch>(
        await jget(
          `/${ws}/${pid}/blocks/main/${b.id}/term-matches?target_locale=${COLLAB_LOCALE}`,
          token,
        ),
        "terms",
      ),
    );
  }
  const matchesOf = (id: string) => found.get(id) ?? [];
  const anchor = pickTermAnchor(candidates, matchesOf);
  if (!anchor) {
    throw new Error(
      `term sidebar: ${describeMissingAnchor(FILE_NAME, TERM_ANCHOR_PHRASE, COLLAB_LOCALE, candidates, matchesOf)}`,
    );
  }
  console.log(`  · term sidebar: ${describeTermAnchor(anchor, COLLAB_LOCALE)}`);
  return anchor;
}

interface Role {
  id: string;
  name?: string;
  permission_names?: string[];
}
interface ProjectMember {
  user_id?: string;
  user?: { id?: string };
}
interface Block {
  id: string;
  translatable?: boolean;
  source?: string;
  target_revisions?: Record<string, string>;
}

/**
 * The state the review walk's closing beats read (record-desktop.ts
 * bowrainReviewWalk): a row the recorded user may approve, a row the server
 * refuses her, and a reviewer who can decide that one instead.
 *
 * The workspace policy on approving one's own writing is `warn` by default
 * (auth/governance.go GetSoDMode), which files an audit record and lets the
 * approval through; only `block` puts the refusal on screen
 * (server/handlers_governance.go), so the seed sets it. `ai-translate` runs
 * in Alice's request context, so every target it wrote is hers, and a plain
 * member carries translate but not review (core/auth
 * DefaultPermissionsForRole). Bob therefore gets the reviewer role scoped to
 * the target locale and writes one target of his own.
 *
 * Idempotent: the policy PUT and Bob's block PUT rewrite the same values, and
 * the project membership is added only when absent. The two block ids are
 * written to harness/.env, because the walk fails its `duties` beat when the
 * refusal does not arrive and only rehearses it when the ids are missing.
 */
async function ensureReviewGovernance(
  ws: string,
  projectId: string,
  aliceToken: string,
  bobToken: string,
): Promise<{ peerBlockId: string; selfBlockId: string }> {
  const sod = await jput<{ mode?: string }>(`/${ws}/sod`, { mode: "block" }, aliceToken);
  console.log(`  · separation of duties: ${sod.mode ?? "block"}`);

  const bobMe = await jget<{ id?: string; user?: { id?: string } }>("/auth/me", bobToken);
  const bobId = bobMe.id || bobMe.user?.id;
  if (!bobId) throw new Error("review governance: no user id for Bob");

  const roles = listOf<Role>(await jget(`/${ws}/roles`, aliceToken), "roles");
  const reviewer =
    roles.find((r) => r.name === "reviewer") ||
    roles.find((r) => (r.permission_names ?? []).includes("review"));
  if (!reviewer) throw new Error("review governance: no reviewer role template");

  const members = listOf<ProjectMember>(await jget(`/${ws}/${projectId}/members`, aliceToken), "members");
  if (members.some((m) => (m.user_id || m.user?.id) === bobId)) {
    console.log(`  · ${BOB.email} already reviews ${COLLAB_LOCALE} on the project`);
  } else {
    await jpost(
      `/${ws}/${projectId}/members`,
      { user_id: bobId, role_id: reviewer.id, languages: [COLLAB_LOCALE] },
      aliceToken,
    );
    console.log(`  · granted ${BOB.email} the reviewer role on ${COLLAB_LOCALE}`);
  }

  const blocks = listOf<Block>(
    await jget(`/${ws}/${projectId}/blocks/main?item=${encodeURIComponent(FILE_NAME)}`, aliceToken),
    "blocks",
  );
  const translatable = blocks.filter((b) => b.translatable !== false);
  const byText = (text: string) => translatable.find((b) => (b.source ?? "").trim() === text);
  const peerBlockId = byText(PEER_BLOCK_SOURCE)?.id ?? "";
  const selfBlockId = byText(SELF_BLOCK_SOURCE)?.id ?? "";
  if (!peerBlockId || !selfBlockId) {
    throw new Error(
      `review governance: ${FILE_NAME} has no block reading "${PEER_BLOCK_SOURCE}" or "${SELF_BLOCK_SOURCE}" ` +
        `(${translatable.length} translatable blocks)`,
    );
  }
  // Bob's save is the newest target_modified row for that block and locale, so
  // LastTargetAuthors answers with Bob for it and with Alice for the rest.
  const peer = translatable.find((b) => b.id === peerBlockId);
  await applyChanges(
    ws,
    projectId,
    [
      {
        op: "set_content",
        at: { doc: FILE_NAME, block: peerBlockId, edition: COLLAB_LOCALE },
        if_match: peer?.target_revisions?.[COLLAB_LOCALE] ?? "absent",
        text: PEER_BLOCK_TARGET,
      },
    ],
    bobToken,
  );
  console.log(`  · ${BOB.email} wrote block ${peerBlockId} (${COLLAB_LOCALE})`);
  return { peerBlockId, selfBlockId };
}

interface ConvergenceRun {
  id: string;
  state: string;
  error?: string;
  stall_reason?: string;
}

const estimate = (ws: string, pid: string, token: string) =>
  jget<ConvergenceEstimate>(`/${ws}/${pid}/convergence/estimate`, token);

/**
 * Settle the project's source by running one convergence pass over a locale the
 * seed has already covered.
 *
 * Every run settles the source first (server/convergence_orchestrator.go
 * `runSettleSource`): it stamps each block's SourceStatus and clears the
 * project's `written` gate. Until something does that, `ready` is 0, every
 * locale's pending count is 0 over the ready source, and the Run now dialog
 * has nothing to start. Scoping the run to COLLAB_LOCALE, which the
 * pre-translate step already covered, leaves PENDING_LOCALE untouched, so the
 * settled project still owes a locale the work the walk starts on camera.
 *
 * The alternative, `translate_after: none` on the project, would route around the
 * gate the demo is about.
 */
async function settleSourceWithRun(ws: string, pid: string, token: string): Promise<void> {
  const run = await jpost<ConvergenceRun>(
    `/${ws}/${pid}/convergence/runs`,
    { trigger: "seed", scope: "all", locales: [COLLAB_LOCALE] },
    token,
  );
  console.log(`  · settling source through run ${run.id}`);
  const deadline = Date.now() + 180_000;
  for (;;) {
    const cur = await jget<ConvergenceRun>(`/${ws}/${pid}/convergence/runs/${run.id}`, token);
    if (cur.state !== "running") {
      const why = cur.stall_reason || cur.error;
      console.log(`  · settle run ${cur.state}${why ? ` (${why})` : ""}`);
      return;
    }
    if (Date.now() > deadline) throw new Error(`settle run ${run.id} still running after 180s`);
    await new Promise((res) => setTimeout(res, 2000));
  }
}

/**
 * Clear the pending locale's targets on the recording item, so the walk has
 * work to start whether or not the last take's run already did it.
 *
 * The seed runs immediately before every recording, and the take it precedes
 * translates this locale on camera. Removing a translation is one change set of
 * remove_edition operations, each on the revision the seed read, and a block
 * with no target is pending again (jobs/decision_basis.go `needsDraft`).
 */
async function clearPendingLocale(ws: string, pid: string, token: string): Promise<number> {
  const blocks = listOf<EditorBlock>(
    await jget(
      `/${ws}/${pid}/blocks/main?item=${encodeURIComponent(FILE_NAME)}&limit=500`,
      token,
    ),
    "blocks",
  );
  const ids = new Set(targetsToClear(blocks, PENDING_LOCALE));
  const ops = blocks
    .filter((b) => ids.has(b.id))
    .map((b) => ({
      op: "remove_edition",
      at: { doc: FILE_NAME, block: b.id, edition: PENDING_LOCALE },
      if_match: b.target_revisions?.[PENDING_LOCALE] ?? "*",
    }));
  if (ops.length > 0) await applyChanges(ws, pid, ops, token);
  return ops.length;
}

/**
 * Leave the recording project able to start a real run: source past its gate,
 * and one target locale with pending work.
 *
 * Without both, the Run now dialog has nothing to draft and its button stays
 * off, so no run starts and the automations walk
 * times out (#2597). Both halves are checked rather than assumed: a seed that
 * leaves the project unable to run should say so here rather than in a take.
 */
async function ensureRunnableProject(ws: string, pid: string, token: string): Promise<void> {
  let est = await estimate(ws, pid, token);
  console.log(`  · convergence: ${describeReadiness(est)}`);
  if (needsSettle(est)) {
    await settleSourceWithRun(ws, pid, token);
    est = await estimate(ws, pid, token);
  }
  if (needsPendingWork(est)) {
    const cleared = await clearPendingLocale(ws, pid, token);
    console.log(`  · cleared ${cleared} ${PENDING_LOCALE} target(s) so the walk has work to start`);
    est = await estimate(ws, pid, token);
  }
  if (!isRunnable(est)) {
    throw new Error(
      `the Run now dialog would have nothing to draft: ${describeReadiness(est)}`,
    );
  }
  console.log(`  · convergence: ${describeReadiness(est)}, so Run now starts a real run`);
}

// ── the project behind the project-screens screenshots ───────────────────────────────

/**
 * The project the screenshots of Home, a document and Review open
 * (shoot-docs-screens.ts). A checkout connects it with
 * `kapi init --server`, sends its files with `kapi push`, and keeps its
 * context on the server the `server:` block names, so Home and Review
 * read a ledger a checkout wrote.
 *
 * The recipe's id is fixed: the server keeps the id a connecting recipe sends
 * and answers a second connect with the project it already holds, which is
 * what makes the step idempotent.
 */
const SCREENS_PROJECT = {
  id: "prj_harnessprojectscreens",
  name: "Help Center",
  source: "en",
  targets: ["fr", "de"],
};

/**
 * The agent session the seed's notes carry, and the person who keeps the
 * kept rule: Bob, with his own sign-in, so Kept by names a teammate beside the
 * rule the take keeps as the on-camera user. A screen shows the signed-in
 * member's own name as "you".
 */
const SCREENS_IDENTITY: SeedIdentity = { session: "harness-seed", person: BOB.name };

// account.md carries two blocks the "sign in, not log in" term rule finds, and
// billing.md one: the document screenshot opens account.md.
const SCREENS_FILES: Record<string, string> = {
  "docs/account.md": `# Your account

To log in, open the app and enter your email address. You receive a code by email.

After you log in, the dashboard shows your projects.

## Profile

Your profile shows your name and the teams you belong to.
`,
  "docs/billing.md": `# Billing

You can change your plan at any time from the billing page.

## Invoices

Each invoice lists the seats on your plan. You can download it as a PDF.

## Payment methods

Log in as an owner to add a card. Only owners can change payment methods.
`,
  "docs/getting-started.md": `# Getting started

Welcome to the Acme Help Center. You can find answers to common questions here.

## Your first project

Create a project from the dashboard. You can invite teammates once it exists.
`,
};

/** Each text of the project's files, with its French and its German. */
const SCREENS_TRANSLATIONS: [en: string, fr: string, de: string][] = [
  ["Your account", "Votre compte", "Ihr Konto"],
  [
    "To log in, open the app and enter your email address. You receive a code by email.",
    "Pour vous connecter, ouvrez l’application et saisissez votre adresse e-mail. Vous recevez un code par e-mail.",
    "Öffnen Sie zum Anmelden die App und geben Sie Ihre E-Mail-Adresse ein. Sie erhalten einen Code per E-Mail.",
  ],
  [
    "After you log in, the dashboard shows your projects.",
    "Une fois connecté, vous voyez vos projets dans le tableau de bord.",
    "Nach dem Anmelden sehen Sie im Dashboard Ihre Projekte.",
  ],
  ["Profile", "Profil", "Profil"],
  [
    "Your profile shows your name and the teams you belong to.",
    "Votre profil affiche votre nom et les équipes dont vous faites partie.",
    "Ihr Profil zeigt Ihren Namen und die Teams, zu denen Sie gehören.",
  ],
  ["Billing", "Facturation", "Abrechnung"],
  [
    "You can change your plan at any time from the billing page.",
    "Vous pouvez changer de forfait à tout moment depuis la page de facturation.",
    "Sie können Ihren Tarif jederzeit auf der Abrechnungsseite ändern.",
  ],
  ["Invoices", "Factures", "Rechnungen"],
  [
    "Each invoice lists the seats on your plan. You can download it as a PDF.",
    "Chaque facture indique les postes de votre forfait. Vous pouvez la télécharger au format PDF.",
    "Jede Rechnung führt die Plätze Ihres Tarifs auf. Sie können sie als PDF herunterladen.",
  ],
  ["Payment methods", "Moyens de paiement", "Zahlungsarten"],
  [
    "Log in as an owner to add a card. Only owners can change payment methods.",
    "Connectez-vous en tant que propriétaire pour ajouter une carte. Seuls les propriétaires peuvent modifier les moyens de paiement.",
    "Melden Sie sich als Inhaber an, um eine Karte hinzuzufügen. Nur Inhaber können Zahlungsarten ändern.",
  ],
  ["Getting started", "Premiers pas", "Erste Schritte"],
  [
    "Welcome to the Acme Help Center. You can find answers to common questions here.",
    "Bienvenue dans le centre d’aide Acme. Vous y trouverez les réponses aux questions fréquentes.",
    "Willkommen im Acme-Hilfecenter. Hier finden Sie Antworten auf häufige Fragen.",
  ],
  ["Your first project", "Votre premier projet", "Ihr erstes Projekt"],
  [
    "Create a project from the dashboard. You can invite teammates once it exists.",
    "Créez un projet depuis le tableau de bord. Vous pourrez ensuite inviter vos collègues.",
    "Erstellen Sie ein Projekt im Dashboard. Danach können Sie Ihr Team einladen.",
  ],
];

/** The content-memory pairs of those texts. */
const SCREENS_MEMORY = SCREENS_TRANSLATIONS.flatMap(([source, fr, de]) => [
  { source, target: fr, source_locale: "en", target_locale: "fr" },
  { source, target: de, source_locale: "en", target_locale: "de" },
]);

/** The suggestions the queue holds: two names or words and two notes, so each theme of a take keeps one. */
const SCREENS_SUGGESTIONS: SeedNote[] = [
  {
    term: "Help Center",
    insteadOf: "Help Centre",
    seenIn: "docs/getting-started.md",
    quote: "Welcome to the Acme Help Center.",
  },
  {
    text: "the guides address the reader as you",
    seenIn: "docs/getting-started.md",
    quote: "You can find answers to common questions here.",
  },
  {
    term: "teammates",
    insteadOf: "team members",
    seenIn: "docs/getting-started.md",
    quote: "You can invite teammates once it exists.",
  },
  {
    text: "headings use sentence case",
    seenIn: "docs/getting-started.md",
    quote: "Your first project",
  },
];

/** The suggestion a person keeps, so Kept by lists a rule before the take keeps another. */
const SCREENS_KEPT: SeedNote = {
  term: "dashboard",
  insteadOf: "home screen",
  seenIn: "docs/account.md",
  quote: "the dashboard shows your projects",
};

/**
 * The workspace term behind a document's finding. The checks at the
 * source language read the workspace's terms store with the voice bound at the
 * file's point, and a deprecated term whose note names a replacement is a
 * finding with a fix. The project's files come from a checkout, so the document
 * shows the finding and leaves the fix to the checkout.
 */
const SCREENS_CONCEPT = {
  domain: "account",
  definition: "Opening a session with an account and its credentials.",
  terms: [
    { text: "sign in", locale: "en", status: "approved" },
    { text: "log in", locale: "en", status: "deprecated", note: "use: sign in" },
  ],
};

/** Who a checkout command runs as: an assistant, or Alice herself. */
type CheckoutActor = "agent" | "alice";

/** A scratch checkout of the screens project, outside the repository, and the kapi it runs. */
interface Checkout {
  dir: string;
  kapi: (args: string[], actor?: CheckoutActor) => Promise<string>;
  dispose: () => void;
}

/**
 * Open a scratch checkout under the in-repo isolation contract, with a data
 * root of its own: every run starts with no local context, and everything it
 * reads comes from the server. The kapi-bowrain plugin is installed into the
 * checkout's own plugin root, as the bowrain CLI demos install it.
 *
 * The coding-agent markers of the shell the seed runs in are removed, so the
 * notes carry the seed's own session and a decision is a person's. Alice is
 * named through the version-control identity kapi names a person by
 * (host/contextactor.go PersonName). An assistant's command runs with her
 * sign-in, as an assistant in her checkout would.
 */
function openCheckout(aliceToken: string): Checkout {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "harness-screens-"));
  const dir = path.join(root, "help-center");
  fs.mkdirSync(dir, { recursive: true });
  const plugin = path.join(REPO_ROOT, "bin", "kapi-bowrain");
  if (!fs.existsSync(KAPI_BIN)) throw new Error(`kapi not found at ${KAPI_BIN}: run \`make build\` first`);
  if (!fs.existsSync(plugin)) {
    throw new Error(`kapi-bowrain not found at ${plugin}: run \`make build-bowrain-plugin\` first`);
  }
  const plugins = path.join(root, "plugins");
  const pluginDir = path.join(plugins, "bowrain");
  fs.mkdirSync(pluginDir, { recursive: true });
  fs.copyFileSync(
    path.join(REPO_ROOT, "bowrain", "plugin", "cmd", "kapi-bowrain", "manifest.json"),
    path.join(pluginDir, "manifest.json"),
  );
  fs.copyFileSync(plugin, path.join(pluginDir, "kapi-bowrain"));
  fs.chmodSync(path.join(pluginDir, "kapi-bowrain"), 0o755);

  // KAPI_PROJECT names a project ahead of discovery, so a shell that exports
  // one (direnv, the dogfood recipe) would point every command at it.
  const inherited = { ...process.env };
  for (const marker of [
    "CLAUDECODE",
    "CLAUDE_CODE_SESSION_ID",
    "CODEX_SESSION_ID",
    "KAPI_AGENT_NAME",
    "KAPI_AGENT_SESSION",
    "KAPI_PROJECT",
  ]) {
    delete inherited[marker];
  }
  const base: NodeJS.ProcessEnv = {
    ...inherited,
    // Discovery stays off: every command names the checkout with -p.
    ...kapiIsolationEnv(),
    KAPI_DATA_DIR: path.join(root, "data"),
    KAPI_CONFIG_DIR: path.join(root, "config"),
    XDG_DATA_HOME: path.join(root, "xdg-data"),
    XDG_CACHE_HOME: path.join(root, "cache"),
    XDG_CONFIG_HOME: path.join(root, "xdg-config"),
    KAPI_SERVER_CONFIG_DIR: path.join(root, "kapi-server-config"),
    KAPI_PLUGINS_DIR: plugins,
    KAPI_SERVER_URL: BASE,
    GIT_CONFIG_GLOBAL: "/dev/null",
    GIT_CONFIG_NOSYSTEM: "1",
    GIT_CONFIG_COUNT: "1",
    GIT_CONFIG_KEY_0: "user.name",
  };
  const kapi = async (args: string[], actor: CheckoutActor = "alice"): Promise<string> => {
    const signedIn = { KAPI_SERVER_TOKEN: aliceToken, GIT_CONFIG_VALUE_0: ALICE.name };
    const env: NodeJS.ProcessEnv =
      actor === "agent"
        ? {
            ...base,
            ...signedIn,
            KAPI_ACTOR: "agent",
            KAPI_AGENT_NAME: "claude-code",
            KAPI_AGENT_SESSION: SCREENS_IDENTITY.session,
          }
        : { ...base, ...signedIn, KAPI_ACTOR: "person" };
    // `init` makes the project in the working directory and takes no -p.
    const at = args[0] === "init" ? [] : ["-p", dir];
    const r = await run(KAPI_BIN, [...args, ...at], { cwd: dir, env, timeoutMs: 180_000 });
    if (r.code !== 0) {
      throw new Error(`kapi ${args.join(" ")} exited ${r.code}: ${r.combined.trim().slice(-600)}`);
    }
    return r.stdout;
  };
  return { dir, kapi, dispose: () => fs.rmSync(root, { recursive: true, force: true }) };
}

/** The recipe the checkout starts from; `kapi init --server` adds the `server:` block. */
function screensRecipe(): string {
  return [
    "version: v1",
    `id: ${SCREENS_PROJECT.id}`,
    `name: ${SCREENS_PROJECT.name}`,
    "",
    "defaults:",
    `  source_language: ${SCREENS_PROJECT.source}`,
    `  target_languages: [${SCREENS_PROJECT.targets.join(", ")}]`,
    "",
    "collections:",
    "  - name: docs",
    "    content:",
    "      - path: docs/*.md",
    "",
  ].join("\n");
}

/** The note's arguments to `kapi context note`. */
function noteArgs(n: SeedNote): string[] {
  const where = ["--seen-in", n.seenIn, "--quote", n.quote];
  if (n.term !== undefined) return ["context", "note", "--term", n.term, "--instead-of", n.insteadOf ?? "", ...where];
  return ["context", "note", n.text ?? "", ...where];
}

async function contextLog(co: Checkout): Promise<LoggedOp[]> {
  const out = JSON.parse(await co.kapi(["context", "log", "--json"])) as { operations?: LoggedOp[] };
  return out.operations ?? [];
}

/**
 * Bring the checkout's context to the state a take starts from, and share it:
 * the decisions an earlier take made on the server set aside, every seed
 * suggestion recorded once, and the kept rule kept once.
 */
async function settleScreensContext(co: Checkout, ws: string, pid: string, bobToken: string): Promise<void> {
  await co.kapi(["context", "sync"]);
  let ops = await contextLog(co);

  const point = resetPoint(ops, SCREENS_IDENTITY, SCREENS_KEPT);
  if (point) {
    await co.kapi(["context", "reset", "--before", point.id, "--note", "the seed sets the last take's decisions aside"]);
    // Alice recorded the reset, so her sync sends it.
    await co.kapi(["context", "sync"]);
    console.log(`  · set aside the decisions recorded since ${point.short ?? point.id}`);
  }

  let recorded = 0;
  for (const n of [...SCREENS_SUGGESTIONS, SCREENS_KEPT]) {
    if (observationOf(ops, SCREENS_IDENTITY, n)) continue;
    await co.kapi(noteArgs(n), "agent");
    recorded++;
  }
  if (recorded > 0) ops = await contextLog(co);
  console.log(`  · context: ${recorded} suggestion(s) recorded, ${SCREENS_SUGGESTIONS.length + 1 - recorded} already present`);

  const keep = observationOf(ops, SCREENS_IDENTITY, SCREENS_KEPT);
  if (!keep) throw new Error("screens project: the kept suggestion was not recorded");
  await co.kapi(["context", "sync"]);
  // Bob answers on the server, where his keep is in force at once. A keep he
  // pushed from a checkout would wait for another member's approval.
  const decide = `/${ws}/${pid}/rules/main/decide`;
  const { decisions } = await jget<{ decisions?: DecideQuestion[] }>(decide, bobToken);
  if (decisions?.some((q) => q.id === keep.id)) {
    await jpost(decide, { id: keep.id, answer: "keep" }, bobToken);
    console.log(`  · kept "${SCREENS_KEPT.term}" as ${SCREENS_IDENTITY.person}`);
  } else {
    console.log(`  · "${SCREENS_KEPT.term}" already decided`);
  }
}

/**
 * Build the project the screenshots show: connected and pushed
 * from a checkout, with the voice and the workspace term that give a document
 * a fixable finding, Bob as a member who governs rules there, and a context on
 * the server whose queue holds undecided suggestions beside one kept rule.
 *
 * Every step is idempotent. A second run connects to the same project,
 * pushes the same files, sets aside what the last take decided, clears its
 * assignments, and rejects the source proposals its fixes filed, so each take
 * starts from the same queue. A take's project-wide check leaves its tally,
 * so after the first take the Overview's findings count reads that check rather
 * than "Not checked yet".
 *
 * That reset covers the whole project. The reset goes back to the first
 * decision after the seed's own, so it also sets aside a rule a person kept
 * here by hand. Clearing assignments and rejecting open proposals take in
 * every question and proposal of the project, and a rejection is final. The
 * harness owns this project, and nothing else is meant to be decided in it.
 */
async function ensureScreensProject(
  ws: string,
  aliceToken: string,
  bobToken: string,
  profileId: string,
): Promise<string> {
  const pid = SCREENS_PROJECT.id;
  const co = openCheckout(aliceToken);
  try {
    for (const [rel, body] of Object.entries(SCREENS_FILES)) {
      fs.mkdirSync(path.dirname(path.join(co.dir, rel)), { recursive: true });
      fs.writeFileSync(path.join(co.dir, rel), body);
    }
    fs.writeFileSync(path.join(co.dir, "kapi.yaml"), screensRecipe());
    await co.kapi(["init", `--server=${BASE}`, `--workspace=${ws}`]);
    const recipe = fs.readFileSync(path.join(co.dir, "kapi.yaml"), "utf8");
    // The `server:` block is what keeps the project's context on the server.
    if (!recipe.includes(`/${ws}/${pid}`)) {
      throw new Error(`screens project: kapi init connected another place than ${ws}/${pid}:\n${recipe}`);
    }
    console.log(`  · checkout connected to ${BASE}/${ws}/${pid}`);
    // Before the push, so the drafts the push starts are recycled from these
    // pairs and a screen shows French and German rather than the demo
    // provider's stand-in text.
    await ensureMemoryEntries(ws, pid, aliceToken, SCREENS_MEMORY);
    await co.kapi(["push"]);
    console.log(`  · pushed ${Object.keys(SCREENS_FILES).length} files`);

    // The voice bound at the project's point: without one, the checks at the
    // source language run nothing and the document has no finding.
    const proj = await jget<{ properties?: Record<string, string> }>(`/${ws}/${pid}`, aliceToken);
    if (proj.properties?.voice_profile_id !== profileId) {
      await jpatch(`/${ws}/${pid}`, { properties: { voice_profile_id: profileId } }, aliceToken);
    }
    const concepts = listOf<Concept>(await jget(`/${ws}/concepts`, aliceToken), "concepts");
    if (!concepts.some((c) => c.domain === SCREENS_CONCEPT.domain && c.definition === SCREENS_CONCEPT.definition)) {
      await jpost(`/${ws}/concepts`, SCREENS_CONCEPT, aliceToken);
      console.log(`  · created the "${SCREENS_CONCEPT.domain}" concept (sign in, not log in)`);
    }

    // Bob governs rules on the project, so the assignee picker lists the
    // teammate the walk names (BOWRAIN_PEER_NAME).
    const bobMe = await jget<{ id?: string; user?: { id?: string } }>("/auth/me", bobToken);
    const bobId = bobMe.id || bobMe.user?.id;
    if (!bobId) throw new Error("screens project: no user id for Bob");
    const members = listOf<ProjectMember>(await jget(`/${ws}/${pid}/members`, aliceToken), "members");
    if (!members.some((m) => (m.user_id || m.user?.id) === bobId)) {
      const roles = listOf<Role>(await jget(`/${ws}/roles`, aliceToken), "roles");
      const governs = roles.find(
        (r) => (r.permission_names ?? []).includes("manage_terms") && (r.permission_names ?? []).includes("manage_voice"),
      );
      if (!governs) throw new Error("screens project: no role carries manage_terms and manage_voice");
      await jpost(`/${ws}/${pid}/members`, { user_id: bobId, role_id: governs.id }, aliceToken);
      console.log(`  · granted ${BOB.email} the ${governs.name} role on ${SCREENS_PROJECT.name}`);
    }

    await settleScreensContext(co, ws, pid, bobToken);
  } finally {
    co.dispose();
  }

  // What the last take left on the server outside the context: its
  // assignments and the source proposals its fixes filed.
  const view = await jget<{ decisions?: DecideQuestion[] }>(`/${ws}/${pid}/rules/main/decide`, aliceToken);
  for (const q of view.decisions ?? []) {
    if (q.assignee_id) await jpost(`/${ws}/${pid}/rules/main/assign`, { id: q.id, user_id: null }, aliceToken);
  }
  const open = listOf<{ id: string }>(await jget(`/${ws}/${pid}/source-proposals`, aliceToken), "proposals");
  for (const p of open) {
    await jpost(`/${ws}/${pid}/source-proposals/${p.id}/decide`, { decision: "reject" }, aliceToken);
  }
  if (open.length > 0) console.log(`  · rejected ${open.length} open source proposal(s) from the last take`);

  // What the walk waits for, read back from the routes it reads.
  const questions = (await jget<{ decisions?: DecideQuestion[] }>(`/${ws}/${pid}/rules/main/decide`, aliceToken))
    .decisions ?? [];
  const kept = listOf<unknown>(await jget(`/${ws}/${pid}/rules/main/kept`, aliceToken), "rules");
  const short = queueShortfall(questions, kept.length);
  if (short) throw new Error(`screens project: ${short}`);
  const reader = await jget<{ fixable?: number }>(
    `/${ws}/${pid}/reader/main?item=${encodeURIComponent("docs/account.md")}`,
    aliceToken,
  );
  if (!reader.fixable) throw new Error("screens project: docs/account.md has no fixable finding in its checks");
  const map = await jget<{ findings?: number | null }>(`/${ws}/${pid}/map/main`, aliceToken);
  console.log(
    `  · screens: ${questions.length} waiting (${questions.map((q) => q.kind).join(", ")}), ${kept.length} kept, ` +
      `${reader.fixable} fixable in docs/account.md, findings ${map.findings == null ? "not checked yet" : map.findings}`,
  );
  return pid;
}

// ── demo content (proven; same as the two reference seeds) ───────────────────

const ABOUT_US_HTML = `<!doctype html>
<html lang="en">
  <head><meta charset="UTF-8" /><title>About Us - Acme Inc.</title></head>
  <body>
    <header>
      <h1>About Acme Inc.</h1>
      <p>Building the future of <strong>cloud infrastructure</strong> since 2018.</p>
    </header>
    <section id="mission">
      <h2>Our Mission</h2>
      <p>We believe every developer deserves reliable, fast, and secure infrastructure. Our platform
        handles over <em>10 million</em> requests per day across 42 countries.</p>
      <p>From startups to Fortune 500 companies, our customers trust us with their most critical
        workloads. We take that responsibility seriously.</p>
    </section>
    <section id="team">
      <h2>Our Team</h2>
      <p>We are a distributed team of 120 engineers, designers, and product specialists across
        <a href="/offices">12 offices worldwide</a>.</p>
    </section>
    <section id="values">
      <h2>Our Values</h2>
      <ul>
        <li><strong>Transparency</strong> &mdash; We share our roadmap and pricing openly.</li>
        <li><strong>Reliability</strong> &mdash; We maintain 99.99% uptime across all services.</li>
        <li><strong>Security</strong> &mdash; SOC 2 Type II certified with end-to-end encryption.</li>
      </ul>
    </section>
    <section id="contact">
      <h2>Get in Touch</h2>
      <p>Have questions? Reach out at <a href="mailto:hello@acme-inc.example">hello@acme-inc.example</a>.</p>
    </section>
  </body>
</html>
`;

const MARKETING_HTML = `<!doctype html>
<html lang="en">
  <head><meta charset="UTF-8" /><title>Acme — Marketing</title></head>
  <body>
    <h1>Utilize Acme to ship faster</h1>
    <p>Teams utilize our platform to leverage their existing infrastructure and
      utilize every hour of the day. We help you leverage automation.</p>
    <section>
      <h2>Best-in-class synergy</h2>
      <p>Our best-in-class tooling drives synergy across your org. Leverage the
        synergy of a best-in-class platform and utilize proven workflows.</p>
    </section>
    <section>
      <h2>Why teams leverage Acme</h2>
      <p>Utilize one dashboard. Leverage one pipeline. Best-in-class support,
        real synergy, and a platform teams utilize daily.</p>
    </section>
  </body>
</html>
`;

const MEMORY_ENTRIES = [
  {
    source: "About Acme Inc.",
    target: "À propos d'Acme Inc.",
    source_locale: "en",
    target_locale: "fr",
  },
  { source: "Our Mission", target: "Notre mission", source_locale: "en", target_locale: "fr" },
  { source: "Our Team", target: "Notre équipe", source_locale: "en", target_locale: "fr" },
  { source: "Our Values", target: "Nos valeurs", source_locale: "en", target_locale: "fr" },
  { source: "Get in Touch", target: "Contactez-nous", source_locale: "en", target_locale: "fr" },
  {
    source: "We believe every developer deserves reliable, fast, and secure infrastructure.",
    target:
      "Nous pensons que chaque développeur mérite une infrastructure fiable, rapide et sécurisée.",
    source_locale: "en",
    target_locale: "fr",
  },
  { source: "Our Mission", target: "Unsere Mission", source_locale: "en", target_locale: "de" },
  { source: "Our Team", target: "Unser Team", source_locale: "en", target_locale: "de" },
];

// Workspace terms are concepts (POST /:ws/concepts, server/handlers_concepts.go).
// The direct route creates a term `approved` or `deprecated`; `preferred` and
// `forbidden` are governed statuses it refuses with a 409, because they travel
// through a reviewed change-set.
const CONCEPTS = [
  {
    domain: "cloud",
    definition: "Managed, multi-tenant compute and storage delivered over the network.",
    terms: [
      { text: "cloud infrastructure", locale: "en", status: "approved" },
      { text: "infrastructure cloud", locale: "fr", status: "approved" },
      { text: "Cloud-Infrastruktur", locale: "de", status: "approved" },
    ],
  },
  {
    domain: "reliability",
    definition: "The proportion of time a service is operational and reachable.",
    terms: [
      { text: "uptime", locale: "en", status: "approved" },
      { text: "disponibilité", locale: "fr", status: "approved" },
      { text: "Verfügbarkeit", locale: "de", status: "approved" },
    ],
  },
  {
    domain: "security",
    definition: "Protecting data so only authorised parties can read it, end to end.",
    terms: [
      { text: "encryption", locale: "en", status: "approved" },
      { text: "chiffrement", locale: "fr", status: "approved" },
      { text: "cryptage", locale: "fr", status: "deprecated" },
      { text: "Verschlüsselung", locale: "de", status: "approved" },
    ],
  },
];

// Each (original → corrected) repeated past the min-count threshold (3) so it
// surfaces as a candidate rule on the correction-loop review page.
const CORRECTION_STREAM = [
  { original: "utilize", corrected: "use", n: 5 },
  { original: "leverage", corrected: "use", n: 4 },
  { original: "synergy", corrected: "collaboration", n: 3 },
  { original: "best-in-class", corrected: "proven", n: 3 },
  { original: "kindly", corrected: "please", n: 1 }, // below threshold — stays a non-candidate
];

// ── env bridge ──────────────────────────────────────────────────────────────

function writeEnv(vars: Record<string, string>): string {
  const envPath = path.resolve(import.meta.dirname!, "..", ".env");
  const body = Object.entries(vars)
    .map(([k, v]) => `${k}=${v}`)
    .join("\n");
  fs.writeFileSync(envPath, `${body}\n`);
  return envPath;
}

// ── orchestration ────────────────────────────────────────────────────────────

async function main(): Promise<void> {
  console.log(`Seeding bowrain @ ${BASE} (workspace=${SLUG}) …`);

  // Wait for the server to be ready (the staged target may call us right after
  // `docker compose up`, and the one-shot web-init makes --wait unreliable).
  await waitForServer();

  const aliceToken = await deviceAuth(ALICE.email, ALICE.name);
  const bobToken = await deviceAuth(BOB.email, BOB.name);

  await pruneStrayWorkspaces(aliceToken);
  const ws = await ensureWorkspace(aliceToken);

  // Project 1 — "Company Website": the editor / review / collaboration walks.
  const projectId = await ensureProject(ws, aliceToken, "Company Website", "en", [
    "fr",
    "de",
    "ja",
  ]);
  await uploadIfAbsent(ws, projectId, aliceToken, FILE_NAME, ABOUT_US_HTML);
  const proj = await jget<{ items?: Array<{ id: string; name: string }> }>(
    `/${ws}/${projectId}`,
    aliceToken,
  );
  const item = (proj.items ?? []).find((i) => i.name === FILE_NAME) ?? (proj.items ?? [])[0];
  const itemId = item?.id;
  if (!itemId)
    throw new Error(`no item id for ${FILE_NAME} (items: ${JSON.stringify(proj.items)})`);

  // Pre-translate fr so the review walk has translated-but-unreviewed rows and
  // the editor shows target content, and de so the editor walk's locale switch
  // lands on a translated file rather than an empty one. Best-effort (offline
  // demo provider); a re-run re-translates a block only where no target exists.
  for (const target of [COLLAB_LOCALE, "de"]) {
    await jpostSoft(
      `/${ws}/${projectId}/actions/main/ai-translate`,
      { item: FILE_NAME, target_locale: target },
      aliceToken,
    );
  }

  // content memory + terminology: the governance walk (content-memory search
  // "mission", multi-locale concepts) + the editor context panel. Each entry
  // and concept is posted once: the seed runs before every recording so the
  // record tokens stay fresh, and a duplicate row is on camera in the memory
  // list and the concept list.
  await ensureMemoryEntries(ws, projectId, aliceToken);
  await ensureConcepts(ws, projectId, aliceToken);

  // The governance walk's closing beat: one block of the file the terms store
  // decides for, so the term sidebar is on screen when the narration says so.
  const termAnchor = await ensureTermAnchor(ws, projectId, aliceToken);

  // Bob joins (collaboration walk).
  const joined = await ensureMember(ws, aliceToken, bobToken);

  // The review walk's separation-of-duties beats: Bob reviews the target
  // locale and owns one target, so the queue holds both a row Alice may approve
  // and a row the server refuses her.
  const review = await ensureReviewGovernance(ws, projectId, aliceToken, bobToken);

  // The automations walk starts a pass on camera, which needs source past the
  // gate and a locale still owing drafts. Runs last, so it settles the source
  // the pre-translate and the review governance have finished writing.
  await ensureRunnableProject(ws, projectId, aliceToken);

  // Voice profile + Project 2 "Marketing Site" (the correction-loop dropdown
  // needs a SECOND project) + non-compliant content + correction stream.
  const profileId = await ensureBrandProfile(ws, aliceToken, "Acme Voice");
  const marketingId = await ensureProject(ws, aliceToken, "Marketing Site", "en", ["fr", "de"]);
  await uploadIfAbsent(ws, marketingId, aliceToken, "marketing.html", MARKETING_HTML);

  // Guard: only post the correction stream if candidates aren't already there,
  // else re-running multiplies the counts and the demo shows wrong numbers.
  const existingCands = listOf<unknown>(
    await jget(`/${ws}/voice-profiles/${profileId}/candidates?min_count=3`, aliceToken),
    "candidates",
  );
  if (existingCands.length > 0) {
    console.log(
      `  · correction candidates already present (${existingCands.length}) — skipping stream`,
    );
  } else {
    let posted = 0;
    for (const c of CORRECTION_STREAM) {
      for (let i = 0; i < c.n; i++) {
        await jpostSoft(
          `/${ws}/${marketingId}/voice/main/corrections`,
          {
            profile_id: profileId,
            block_id: `seed-${c.original}-${i}`,
            dimension: "vocabulary",
            original_text: c.original,
            corrected_text: c.corrected,
          },
          aliceToken,
        );
        posted++;
      }
    }
    console.log(`  · posted ${posted} corrections`);
  }

  // Project 3: the Overview, document and Rules screenshots.
  const screensId = await ensureScreensProject(ws, aliceToken, bobToken, profileId);

  const envPath = writeEnv({
    BOWRAIN_BACKEND_URL: BASE,
    BOWRAIN_SESSION_TOKEN: aliceToken,
    BOWRAIN_PEER_TOKEN: bobToken,
    BOWRAIN_PEER_NAME: BOB.name,
    BOWRAIN_WORKSPACE_SLUG: ws,
    BOWRAIN_PROJECT_ID: projectId,
    BOWRAIN_ITEM_ID: itemId,
    BOWRAIN_ITEM_NAME: FILE_NAME,
    BOWRAIN_COLLAB_LOCALE: COLLAB_LOCALE,
    BOWRAIN_PEER_BLOCK_ID: review.peerBlockId,
    BOWRAIN_SELF_BLOCK_ID: review.selfBlockId,
    BOWRAIN_TERM_BLOCK_TEXT: (termAnchor.block.source ?? "").replace(/\s+/g, " ").trim(),
    BOWRAIN_TERM_TEXT: termAnchor.term,
    BOWRAIN_DEMO_PROFILE_ID: profileId,
    BOWRAIN_SCREENS_PROJECT_ID: screensId,
  });

  console.log("\n✓ seed complete");
  console.log(`  workspace : ${BASE}/${ws}`);
  console.log(`  project   : Company Website (${projectId}), item ${itemId}`);
  console.log(`  pending   : ${PENDING_LOCALE} (the locale the automations walk translates on camera)`);
  console.log(`  term      : ${describeTermAnchor(termAnchor, COLLAB_LOCALE)}`);
  console.log(`  marketing : Marketing Site (${marketingId})`);
  console.log(`  brand     : Acme Voice (${profileId})`);
  console.log(`  screens   : ${SCREENS_PROJECT.name} (${screensId})`);
  console.log(`  peer Bob  : joined=${joined}`);
  console.log(`  wrote     : ${envPath}`);
}

/** Poll the server until it answers (handles stack-up race + spurious --wait). */
async function waitForServer(timeoutMs = 60_000): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    try {
      const r = await fetch(`${BASE}/`, { signal: AbortSignal.timeout(3000) });
      if (r.ok || r.status === 401) return;
    } catch {
      /* not up yet */
    }
    if (Date.now() > deadline) throw new Error(`server at ${BASE} not ready after ${timeoutMs}ms`);
    await new Promise((res) => setTimeout(res, 2000));
  }
}

main().catch((e) => {
  console.error("seed failed:", (e as Error).message);
  process.exit(1);
});
