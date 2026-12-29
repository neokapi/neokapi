// The context deck as this person sees it right now: the server's cards in
// the server's order, minus the ones decided on this device and with the
// ones put off moved to the end. Which cards exist, in what order, and which
// actions each offers is the server's; the app applies what the person did.
import {
  ApiError,
  isNetworkError,
  wordingDecision,
  type BowrainClient,
  type ContextCard,
  type ContextDecision,
  type ContextDecisionResult,
  type ContextSessionSince,
  type FeedEntry,
  type ProposedWording,
  type WordingEdit,
} from "@neokapi/bowrain-client";
import { personName } from "./labels";

/**
 * What became of a context decision. `landed`: an earlier attempt whose
 * answer was lost made it, as the feed shows. `decided_by`: someone else
 * decided the item first, with what they did. `gone`: the item no longer
 * waits, and the feed does not say who decided it.
 */
export type ContextSendResult =
  | ContextDecisionResult
  | { outcome: "landed" }
  | { outcome: "decided_by"; name: string; action: "keep" | "reject" }
  | { outcome: "gone" };

/** How long to wait before sending a context decision again, per attempt. */
const RESEND_MS = [1000, 2000];

/** The feed operations a keep and a reject record. */
const KEEP_OPS = ["keep", "attest"];
const REJECT_OPS = ["drop", "reject", "forget"];

/**
 * What the newest feed entry about an item says was decided, and whether the
 * reader decided it. Undefined when no entry on the first page names the item.
 */
export function feedDecision(
  entries: readonly FeedEntry[],
  itemId: string,
): { mine: boolean; name: string; action: "keep" | "reject" } | undefined {
  for (const e of entries) {
    // Every field is read as possibly absent or null: this runs in the
    // resend path, where a throw would read as "not reached".
    if (e?.kind !== "context_change" || !e.link?.items?.includes(itemId)) continue;
    const ops = Object.keys(e.counts ?? {});
    const action = ops.some((o) => REJECT_OPS.includes(o))
      ? "reject"
      : ops.some((o) => KEEP_OPS.includes(o))
        ? "keep"
        : undefined;
    if (!action) continue;
    const mine = e.actor?.viewer === true || e.on_behalf_of?.viewer === true;
    return { mine, name: e.on_behalf_of?.name ?? personName(e.actor?.name) ?? "", action };
  }
  return undefined;
}

/**
 * The decision about a card: its item, the revision it showed, and the base
 * revision a decision that writes a concept acts at, so the server refuses
 * it when the concept moved since the deal. A card that approves a waiting
 * change sends back what it showed of it, so the server refuses the keep
 * when the change moved. edit is the reviewer's wording for a proposed term
 * or a rule's replacement, sent only where it differs from the proposal. forms
 * is what a keep answers about the other forms the card showed (useWordForms).
 */
export function contextDecision(
  card: Pick<
    ContextCard,
    "item" | "revision" | "base_revision" | "translation" | "term" | "approval"
  >,
  action: ContextDecision["action"],
  edit?: WordingEdit,
  forms?: Pick<ContextDecision, "word_forms" | "exact">,
): ContextDecision {
  return {
    item: card.item,
    revision: card.revision,
    base_revision: card.base_revision,
    approval: card.approval
      ? { waiting: card.approval.waiting, digest: card.approval.digest }
      : undefined,
    action,
    ...wordingDecision(proposedWording(card), edit),
    ...(action === "keep" && forms),
  };
}

/** The wording an edit starts from: the proposed term with its forms, or the rule's replacement. */
export function proposedWording(card: Pick<ContextCard, "translation" | "term">): ProposedWording {
  return card.translation ?? { proposed: card.term?.replacement ?? "" };
}

/**
 * Send a context decision. When no answer comes back, it is sent again, up to
 * twice. A repeat refused as no longer pending may be the first attempt's
 * landing or a teammate's decision, so the app reads the project's feed: the
 * decision landed only when the newest entry about the item is the reader's
 * and records the same action.
 */
export async function sendContextDecision(
  client: Pick<BowrainClient, "decideContext" | "feed">,
  ws: string,
  project: string,
  decision: ContextDecision,
  wait: (ms: number) => Promise<void> = (ms) => new Promise((r) => setTimeout(r, ms)),
): Promise<ContextSendResult> {
  let lost = false;
  for (let attempt = 0; ; attempt++) {
    try {
      return await client.decideContext(ws, project, decision);
    } catch (err) {
      if (lost && err instanceof ApiError && refusalCode(err) === "not_pending") {
        const page = await client.feed(ws, project, { limit: 50 });
        const found = feedDecision(page.entries, decision.item.id);
        if (!found) return { outcome: "gone" };
        if (found.mine && found.action === decision.action) return { outcome: "landed" };
        return { outcome: "decided_by", name: found.name, action: found.action };
      }
      if (!isNetworkError(err) || attempt >= RESEND_MS.length) throw err;
      lost = true;
      await wait(RESEND_MS[attempt]);
    }
  }
}

/** A card's identity at one revision: a new revision is a new card. */
export function contextCardId(card: Pick<ContextCard, "item" | "revision">): string {
  return `${card.item.kind}:${card.item.profile ?? ""}:${card.item.id}@${card.revision}`;
}

/** Cards from consecutive pages, each once, the first occurrence kept. */
export function mergeContextPages(pages: readonly (readonly ContextCard[])[]): ContextCard[] {
  const seen = new Set<string>();
  const out: ContextCard[] = [];
  for (const page of pages) {
    for (const c of page) {
      const id = contextCardId(c);
      if (seen.has(id)) continue;
      seen.add(id);
      out.push(c);
    }
  }
  return out;
}

/** The cards to swipe, top first. */
export function contextDeckView<T extends ContextCard>(
  cards: readonly T[],
  decided: ReadonlySet<string>,
  later: readonly string[],
): T[] {
  const open = cards.filter((c) => !decided.has(contextCardId(c)));
  const rank = new Map(later.map((k, i) => [k, i]));
  const now = open.filter((c) => !rank.has(contextCardId(c)));
  const putOff = open
    .filter((c) => rank.has(contextCardId(c)))
    .sort((a, b) => (rank.get(contextCardId(a)) ?? 0) - (rank.get(contextCardId(b)) ?? 0));
  return [...now, ...putOff];
}

/**
 * Which words a card's actions use (`contextCopy` in labels.ts): a proposed
 * translation of a term, a candidate term and a voice rule each have words for
 * what keep and reject do to them, and every other card has the plain wording.
 */
export function contextCopyKind(
  card: Pick<ContextCard, "kind" | "proposed"> | undefined,
): "translation" | "candidate" | "voice" | "item" {
  if (card?.kind === "term_translation") return "translation";
  if (card?.kind === "voice_rule") return "voice";
  if (card?.proposed) return "candidate";
  return "item";
}

/**
 * Why a card offers no keep (`keepRefusedText` in labels.ts words it), from
 * the reason the server sends (`keep_refused`). A server older than the
 * reason sends none; a card the reader wrote by hand still says so. Undefined
 * when the card offers a keep, or no reason is known.
 */
export function keepRefusedReason(
  card: Pick<ContextCard, "actions" | "keep_refused" | "own_work"> | undefined,
): string | undefined {
  if (!card || card.actions.includes("keep")) return undefined;
  return card.keep_refused ?? (card.own_work ? "own_work" : undefined);
}

/**
 * Whether a card's refusal is about who wrote it, which the card shows in
 * its body. A refusal for lack of permission shows only on the dimmed button
 * and when a keep is tried.
 */
export function keepRefusedShown(
  card: Pick<ContextCard, "actions" | "keep_refused" | "own_work">,
): boolean {
  const reason = keepRefusedReason(card);
  return reason !== undefined && reason !== "no_permission";
}

/** Whether the item applies already: a keep then records that a person checked it. */
export function inForce(card: Pick<ContextCard, "kind" | "status">): boolean {
  return card.kind === "voice_rule" || card.status === "established";
}

type Droppable = Pick<
  ContextCard,
  "kind" | "item" | "actions" | "keep_refused" | "own_work" | "drop_refused"
>;

/**
 * Whether the card's voice rule has no drop for a reader who manages voices
 * here: they may keep it, or who wrote it is all that prevents the keep.
 */
function withoutDrop(card: Droppable): boolean {
  if (card.kind !== "voice_rule" || card.actions.includes("reject")) return false;
  return card.actions.includes("keep") || keepRefusedShown(card);
}

/**
 * Why a voice rule has no drop for a reader who manages voices
 * (`dropRefusedText` in labels.ts has the words), from the reason the server
 * sends (`drop_refused`).
 */
export function dropRefusedReason(card: Droppable): string | undefined {
  return withoutDrop(card) ? card.drop_refused : undefined;
}

/**
 * Whether the reader removes the voice rule on the web: a channel or a persona
 * of the voice has it in a style of its own, or the server is older than the
 * drop of a voice rule and sends no reason.
 */
export function removedOnWeb(card: Droppable): boolean {
  return (
    withoutDrop(card) &&
    !!card.item.profile &&
    (card.drop_refused === undefined || card.drop_refused === "override")
  );
}

/** The refusal code a failed decision carries, or "failed" when it carries none. */
export function refusalCode(err: unknown): string {
  const body = (err as { body?: { code?: unknown } } | undefined)?.body;
  return typeof body?.code === "string" && body.code !== "" ? body.code : "failed";
}

/**
 * The widest reach among a session's cards, which each card's reach bar is
 * drawn against. Zero when no card carries a reach.
 */
export function widestReach(cards: readonly Pick<ContextCard, "reach">[]): number {
  return cards.reduce((max, c) => Math.max(max, c.reach?.blocks ?? 0), 0);
}

/** The share of the bar a reach fills, 0 to 1, against the widest in the session. */
export function reachShare(blocks: number | undefined, widest: number): number {
  if (!blocks || widest <= 0) return 0;
  return Math.min(1, blocks / widest);
}

/** Whether the "since the last session" header has anything to say. */
export function sinceHasNews(since: ContextSessionSince | undefined): since is ContextSessionSince {
  return !!since && (since.added_total > 0 || since.grew_total > 0 || since.decided_by_others > 0);
}

/**
 * Whether a session is through its cards: each one decided, or put off once.
 * A session with no cards is through at once.
 */
export function sessionThrough(
  cards: readonly ContextCard[],
  decided: ReadonlySet<string>,
  later: readonly string[],
): boolean {
  const putOff = new Set(later);
  return cards.every((c) => decided.has(contextCardId(c)) || putOff.has(contextCardId(c)));
}
