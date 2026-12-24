/**
 * The mock backend's two answers about one waiting translation have to agree.
 *
 * What the queue's pane judges by and the review context are separate calls
 * over one persisted block score on the server, so a story that seeds one and
 * hardcodes the other shows a contradiction: "Passes every check" beside a
 * 62-of-90 voice score. These read both for every seeded block and hold them to
 * each other.
 */
import { describe, it, expect } from "vite-plus/test";

import { missedBars, uncheckedBars, verdictOf, type Judged } from "../components/review/verdict";
import { createMockAdapter } from "../stories/mock-adapter";
import { waitingBlock } from "../stories/reviewFixtures";

const blocks = ["b1", "b2", "b3", "b4"].map((id) => waitingBlock({ id }));

/**
 * One block below its bar, one clearing it, one a governing profile has not
 * scored, and one in a language nothing governs.
 */
const blockEvidence = {
  b1: { term_compliance: "compliant" as const, voice_score: 62, voice_bar: 90 },
  b2: { term_compliance: "compliant" as const, voice_score: 94, voice_bar: 90 },
  b3: { term_compliance: "compliant" as const, voice_bar: 90 },
};

async function waitingWithContexts() {
  const adapter = createMockAdapter(blocks);
  adapter.blockEvidence = blockEvidence;
  return Promise.all(
    blocks.map(async ({ id }) => {
      const waiting = await adapter.getPendingTranslation("demo", "prj-1", id, "fr-FR", "main");
      const judged: Judged = {
        issues: [],
        termCompliance: waiting!.term_compliance ?? "",
        voiceScore: waiting!.voice_score,
        voiceBar: waiting!.voice_bar,
      };
      const context = await adapter.getReviewContext(
        "demo",
        "prj-1",
        waiting!.item_name,
        id,
        "fr-FR",
      );
      return { id, judged, context };
    }),
  );
}

describe("the mock's waiting translations and their review context", () => {
  it("read one voice score, for every seeded block", async () => {
    for (const { judged, context } of await waitingWithContexts()) {
      expect(context.voice_score).toBe(judged.voiceScore);
      expect(context.voice_bar).toBe(judged.voiceBar);
    }
  });

  it("carry voice findings exactly where the verdict misses the voice bar", async () => {
    for (const { judged, context } of await waitingWithContexts()) {
      expect((context.judgement.findings ?? []).length > 0).toBe(
        missedBars(judged).includes("voice"),
      );
    }
  });

  it("seed one below the bar, one clearing it, one not scored, and one nothing governs", async () => {
    const [low, high, unscored, ungoverned] = await waitingWithContexts();
    expect(missedBars(low.judged)).toEqual(["voice"]);
    expect(verdictOf(high.judged)).toBe("passing");
    // A governing profile holds b3 to a bar nothing has scored it against.
    expect(verdictOf(unscored.judged)).toBe("not_checked");
    expect(uncheckedBars(unscored.judged)).toEqual(["voice"]);
    expect(ungoverned.judged.termCompliance).toBe("not_governed");
    expect(verdictOf(ungoverned.judged)).toBe("passing");
  });

  it("approve only what passes, and name the rest as the server does", async () => {
    const adapter = createMockAdapter(blocks);
    adapter.blockEvidence = blockEvidence;
    const result = await adapter.approvePassingReview("demo", "prj-1", {});
    expect(result.approved).toBe(2);
    expect(result.skipped_below_voice_bar).toBe(1);
    expect(result.skipped_voice_not_checked).toBe(1);
    expect(result.skipped_terms_not_checked).toBe(0);
    expect(result.skipped).toBe(2);
    expect(result.review_completed).toBe(false);
  });
});
