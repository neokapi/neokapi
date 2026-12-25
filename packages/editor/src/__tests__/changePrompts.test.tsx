// @vitest-environment jsdom
/**
 * The inline prompts a refused change opens, as they speak of a translation,
 * and which refusals the sender holds for them.
 */
import { describe, it, expect, vi } from "vite-plus/test";
import { act, render, renderHook, screen } from "@testing-library/react";
import {
  CHANGE_RESULT_SCHEMA_ID,
  type ChangeResult,
  type ChangeSet,
} from "@neokapi/contract-types";

import { decideOp } from "../changes";
import { GatePrompt, StalePrompt, useChangeSender } from "../send";

const noop = () => {};

describe("StalePrompt for a translation", () => {
  it("offers the decision again on a translation that changed", () => {
    render(
      <StalePrompt
        current={{ rev: "r:0000000000000001", text: "Salut" }}
        translation={{ action: "establish", language: "French" }}
        onReapply={noop}
        onDiscard={noop}
      />,
    );
    expect(screen.getByTestId("stale-reapply").textContent).toBe("Approve this version");
    expect(screen.getByTestId("stale-current").textContent).toBe("Salut");
    expect(screen.getByText("French now")).toBeTruthy();
  });

  it("offers only to close when the translation was removed", () => {
    render(
      <StalePrompt
        current={{ rev: "absent" }}
        translation={{ action: "establish", language: "French" }}
        onReapply={noop}
        onDiscard={noop}
      />,
    );
    expect(screen.queryByTestId("stale-reapply")).toBeNull();
    expect(screen.getByTestId("stale-keep").textContent).toBe("Close");
    expect(screen.getByText(/removed this translation/)).toBeTruthy();
  });

  it("still offers a save over a translation that was removed", () => {
    render(
      <StalePrompt
        current={{ rev: "absent" }}
        translation={{ action: "save", language: "French", mine: "Salut" }}
        onReapply={noop}
        onDiscard={noop}
      />,
    );
    expect(screen.getByTestId("stale-reapply").textContent).toBe("Save my version");
    expect(screen.getByTestId("stale-mine").textContent).toBe("Salut");
  });

  it("shows every branch of a plural that changed, not only other", () => {
    const { container } = render(
      <StalePrompt
        current={{
          rev: "r:0000000000000002",
          text: '<x id="n"/> filer',
          structures: [
            {
              path: [0],
              kind: "plural",
              pivot: "count",
              branches: { other: '<x id="n"/> filer', one: "Ei fil" },
            },
          ],
        }}
        codes={{ n: { kind: "ph", type: "code:variable", disp: "{n}" } }}
        translation={{ action: "save", language: "Norwegian" }}
        onReapply={noop}
        onDiscard={noop}
      />,
    );
    const branches = [...container.querySelectorAll('[data-slot="edition-branch"]')];
    expect(branches.map((b) => b.getAttribute("data-form"))).toEqual(["one", "other"]);
    expect(branches[0].textContent).toContain("Ei fil");
    expect(branches[1].textContent).toContain("filer");
    expect(screen.getByText("Plural forms of count")).toBeTruthy();
    // The edition is the plural alone, so its text is not shown a second time.
    expect(screen.getByTestId("stale-current").textContent?.match(/filer/g)).toHaveLength(1);
  });

  it("shows the branch the person edited in their version", () => {
    render(
      <StalePrompt
        current={{
          rev: "r:0000000000000002",
          text: '<x id="n/"/> filer',
          structures: [
            {
              path: [0],
              kind: "plural",
              pivot: "count",
              branches: { one: "Ei fil", other: '<x id="n/"/> filer' },
            },
          ],
        }}
        codes={{ "n/": { kind: "placeholder", type: "code:variable", disp: "{n}" } }}
        translation={{
          action: "save",
          language: "Norwegian",
          mine: '<x id="n/"/> filer',
          mineStructures: [
            {
              path: [0],
              kind: "plural",
              pivot: "count",
              branches: { one: "Én fil", other: '<x id="n/"/> filer' },
            },
          ],
        }}
        onReapply={noop}
        onDiscard={noop}
      />,
    );
    const mine = screen.getByTestId("stale-mine");
    expect(mine.textContent).toContain("Én fil");
    expect(screen.getByTestId("stale-current").textContent).toContain("Ei fil");
  });

  it("shows the text around a select beside its cases", () => {
    const { container } = render(
      <StalePrompt
        current={{
          rev: "r:0000000000000003",
          text: "Visning: gjest",
          structures: [
            {
              path: [1],
              kind: "select",
              pivot: "role",
              branches: { admin: "admin", other: "gjest" },
            },
          ],
        }}
        translation={{ action: "save", language: "Norwegian" }}
        onReapply={noop}
        onDiscard={noop}
      />,
    );
    expect(screen.getByTestId("stale-current").textContent).toContain("Visning: gjest");
    const names = [...container.querySelectorAll('[data-slot="edition-branch"]')].map((b) =>
      b.getAttribute("data-form"),
    );
    expect(names).toEqual(["admin", "other"]);
  });
});

describe("GatePrompt for a translation", () => {
  it("names the language and lists what the checks found", () => {
    render(
      <GatePrompt
        findings={[{ rule: "terms.vocabulary", message: "Use the approved term", fails: true }]}
        translation={{ language: "French", mine: "Salut" }}
        onOverride={noop}
        onDismiss={noop}
      />,
    );
    expect(screen.getByText(/Your French translation has not been saved/)).toBeTruthy();
    expect(screen.getByTestId("check-finding").textContent).toContain("Use the approved term");
    expect(screen.getByTestId("findings-override").textContent).toBe("Save anyway");
  });
});

/** A change service that refuses every set with a gate_failed finding. */
function gatingClient() {
  const sets: ChangeSet[] = [];
  const apply = vi.fn(async (set: ChangeSet): Promise<ChangeResult> => {
    sets.push(set);
    const result: ChangeResult = {
      schema: CHANGE_RESULT_SCHEMA_ID,
      status: "refused",
      record: null,
      ops: [
        {
          i: 0,
          op: "decide",
          status: "refused",
          error: { code: "gate_failed", message: "a rule failed" },
        },
      ],
      docs: [
        {
          doc: "a.json",
          written: false,
          after: null,
          findings: [{ rule: "terms.vocabulary", message: "say sign in", fails: true }],
        },
      ],
    };
    return result;
  });
  return { apply, sets };
}

describe("useChangeSender with a translation context", () => {
  const op = {
    op: "decide",
    at: { doc: "a.json", block: "b1", locale: "fr" },
    outcome: "establish",
  } as never;

  it("holds a save a rule refuses for the gate prompt", async () => {
    const client = gatingClient();
    const { result } = renderHook(() => useChangeSender(client));
    await act(async () => {
      await result.current.send([op], { context: { action: "save", locale: "fr" } });
    });
    expect(result.current.gated?.context?.action).toBe("save");
  });

  it("reads the text again when the original moved, and has nothing to send again", async () => {
    const at = { doc: "a.json", block: "b1", edition: "fr" };
    const apply = vi.fn(async (): Promise<ChangeResult> => ({
      schema: CHANGE_RESULT_SCHEMA_ID,
      status: "refused",
      record: null,
      docs: [],
      ops: [
        {
          i: 0,
          op: "decide",
          at,
          status: "refused",
          error: { code: "stale", field: "basis", message: "the original moved" },
          current: { rev: "r:5", text: "Welcome back" },
        },
      ],
    }));
    const onReadAgain = vi.fn();
    const onKept = vi.fn();
    const { result } = renderHook(() => useChangeSender({ apply }));
    const decided = decideOp(at, { rev: "r:1", basis: "r:0" }, "establish");
    await act(async () => {
      const sent = await result.current.send([decided], { onReadAgain, onKept });
      expect(sent?.status).toBe("stale");
    });
    expect(apply).toHaveBeenCalledWith({ ops: [decided], require_basis: true });
    expect(result.current.stale?.original).toBe(true);
    expect(onReadAgain).toHaveBeenCalledOnce();
    await act(async () => expect(await result.current.reapply()).toBeNull());
    await act(async () => result.current.discard());
    expect(result.current.stale).toBeNull();
    expect(onKept).not.toHaveBeenCalled();
    expect(apply).toHaveBeenCalledOnce();
  });

  it("never holds a decision a rule refuses: it is an error", async () => {
    const client = gatingClient();
    const onRefused = vi.fn();
    const { result } = renderHook(() => useChangeSender(client));
    let outcome: Awaited<ReturnType<typeof result.current.send>> = null;
    await act(async () => {
      outcome = await result.current.send([op], {
        context: { action: "establish", locale: "fr" },
        onRefused,
      });
    });
    expect(result.current.gated).toBeNull();
    expect(outcome).toMatchObject({ status: "refused" });
    expect(onRefused).toHaveBeenCalledTimes(1);
    expect(result.current.error).not.toBeNull();
  });
});
