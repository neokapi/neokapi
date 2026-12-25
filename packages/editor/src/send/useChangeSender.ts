import { useCallback, useRef, useState } from "react";
import type {
  ChangeFinding,
  CodeRead,
  ChangeOp,
  ChangeResult,
  CurrentEdition,
  OpResult,
  StructureRead,
} from "@neokapi/contract-types";

import {
  type ChangePort,
  changeSet,
  gateFindings,
  originalMoved,
  rebaseOps,
  refusalMessage,
  staleRefusal,
} from "../changes";
import { ChangeRefusedError, readOutcome } from "../changes/content";

/** What a person was doing when the change was refused. */
export type ChangeAction = "save" | "establish" | "reject" | "withdraw";

/**
 * A change on one translation, as the prompts speak of it: what the person
 * was doing, in which language, and for a save the wording they meant.
 */
export interface ChangeContext {
  action: ChangeAction;
  /** The language of the translation. */
  locale: string;
  /** For a save: the wording the person meant to apply, in placeholder form. */
  mine?: string;
  /** The plurals and selects of `mine`, each with every branch. */
  mineStructures?: StructureRead[];
  /** The codes the translation's placeholder text names, which type and label each chip. */
  codes?: Readonly<Record<string, CodeRead>>;
}

/** What one change set asks of the sender beyond its operations. */
export interface SendOptions {
  note?: string;
  /** The change in a person's terms, for the prompts. */
  context?: ChangeContext;
  /** Called when this change lands, the first time or after a prompt. */
  onApplied?: (res: ChangeResult) => void | Promise<void>;
  /** Called when the person keeps the text that changed and drops this change. */
  onKept?: (current: CurrentEdition) => void | Promise<void>;
  /**
   * Reads the text again when a decision was refused because the original
   * beside it changed. Without it the sender's onReload does.
   */
  onReadAgain?: () => void | Promise<void>;
  /**
   * Called when this change is refused for a reason no prompt answers, or does
   * not reach the change service. A refusal is a `ChangeRefusedError`.
   */
  onRefused?: (err: unknown) => void;
}

/** A change that was refused because the content moved, held until the person decides. */
export interface PendingStale extends SendOptions {
  ops: ChangeOp[];
  op: OpResult;
  /** The text as it stands now: the original, where that is what moved. */
  current: CurrentEdition;
  /**
   * The original changed after the person read it beside the text they decided
   * on. Nothing was decided, and there is nothing to send again.
   */
  original?: true;
}

/**
 * A change a rule in force refused (gate_failed), held with the findings the
 * person reads before saving it anyway.
 */
export interface PendingGate extends SendOptions {
  ops: ChangeOp[];
  findings: ChangeFinding[];
}

/** What became of a change set the sender sent. */
export type SendOutcome =
  /** It landed. */
  | { status: "applied"; result: ChangeResult }
  /** The content moved; the change is held for the stale prompt. */
  | { status: "stale"; result: ChangeResult }
  /** A rule in force refused it; the change is held for the gate prompt. */
  | { status: "gated"; result: ChangeResult }
  /** It was refused for another reason; `error` says why. */
  | { status: "refused"; result: ChangeResult; error: ChangeRefusedError }
  /** It did not reach the change service. */
  | { status: "failed"; error: unknown };

export interface ChangeSenderOptions {
  /** Called with the result of every change set that landed. */
  onApplied?: (res: ChangeResult) => void | Promise<void>;
  /** Read the content again, after the person kept the text that changed. */
  onReload?: () => void | Promise<void>;
  /**
   * Rewrites an operation sent again over the current text, beyond taking its
   * revision: a check's fix finds its words again rather than trusting a run
   * range in text that moved.
   */
  rebase?: (op: ChangeOp) => ChangeOp;
}

export interface ChangeSender {
  /**
   * Send a change set. Resolves to what became of it, or null when the host
   * has no change service.
   */
  send: (ops: ChangeOp[], opts?: string | SendOptions) => Promise<SendOutcome | null>;
  busy: boolean;
  /** A change refused because the content moved since it was read. */
  stale: PendingStale | null;
  /** A change a rule in force refused, which the person may save anyway. */
  gated: PendingGate | null;
  /** Why the last change did not land, when it was not a moved revision. */
  error: string | null;
  /**
   * Send the held change again over the content as it stands, or `ops` in its
   * place: an editor's edits as they are now, typed after the refusal too.
   * `opts` describes those, where what was said of the held change names its
   * wording.
   */
  reapply: (ops?: ChangeOp[], opts?: SendOptions) => Promise<SendOutcome | null>;
  /**
   * Save the change a rule refused anyway: the same change set, whose
   * findings the person was shown, sent with gate report, which the person at
   * the keyboard may choose. It lands with its findings, and the record of the
   * edit lists them as overridden. Wording changed after the refusal is a new
   * change set, sent with `send` and checked again.
   */
  override: () => Promise<SendOutcome | null>;
  /** Drop the held change, keeping the content as it stands, and read it again. */
  discard: () => Promise<void>;
  /** Forget a refusal, as a new selection does. */
  clear: () => void;
}

/**
 * Sends change sets for one surface and holds what came back. A change that
 * lands calls onApplied. One refused because its revision moved is held with
 * the edition as it now stands, so the surface can show it and ask before
 * sending it again. A decision refused because the original beside it moved is
 * held too, to say so, and the text is read again at once. One a rule in force
 * refused is held with the findings, so the person can save it anyway. Any
 * other refusal is an error sentence. A gated refusal sets the sentence too,
 * for a surface that offers no override.
 *
 * Overriding a rule is a person's call on their own wording, so a change
 * whose context names a decision is never held for the gate prompt: a rule
 * that refuses a decision is an error.
 */
export function useChangeSender(
  client: Pick<ChangePort, "apply">,
  opts: ChangeSenderOptions = {},
): ChangeSender {
  const { onApplied, onReload, rebase } = opts;
  const [busy, setBusy] = useState(false);
  const [stale, setStaleState] = useState<PendingStale | null>(null);
  const [gated, setGatedState] = useState<PendingGate | null>(null);
  const [error, setError] = useState<string | null>(null);
  // The held change, read and taken synchronously, so a prompt is answered
  // once however often its buttons are clicked before the next render.
  const staleRef = useRef<PendingStale | null>(null);
  const gatedRef = useRef<PendingGate | null>(null);
  const setStale = useCallback((next: PendingStale | null) => {
    staleRef.current = next;
    setStaleState(next);
  }, []);
  const setGated = useCallback((next: PendingGate | null) => {
    gatedRef.current = next;
    setGatedState(next);
  }, []);

  const submit = useCallback(
    async (ops: ChangeOp[], send: SendOptions, gate?: "report"): Promise<SendOutcome | null> => {
      const { note } = send;
      setBusy(true);
      setError(null);
      setStale(null);
      setGated(null);
      try {
        let res: ChangeResult | null;
        try {
          res = await client.apply(changeSet(ops, { note, gate }));
        } catch (err) {
          setError(err instanceof Error ? err.message : String(err));
          send.onRefused?.(err);
          return { status: "failed", error: err };
        }
        if (!res) return null;
        if (res.status === "applied") {
          await send.onApplied?.(res);
          await onApplied?.(res);
          return { status: "applied", result: res };
        }
        const moved = staleRefusal(res);
        if (moved) {
          const original = originalMoved(moved.op);
          setStale({ ...send, ops, ...moved, ...(original && { original }) });
          if (original) await (send.onReadAgain ?? onReload)?.();
          return { status: "stale", result: res };
        }
        const findings = gateFindings(res);
        const overridable = !send.context || send.context.action === "save";
        if (findings && overridable) {
          setGated({ ...send, ops, findings });
          setError(refusalMessage(res));
          return { status: "gated", result: res };
        }
        setError(refusalMessage(res));
        const outcome = readOutcome(res);
        const refused = new ChangeRefusedError(
          res,
          "error" in outcome ? outcome.error : { code: "invalid", message: refusalMessage(res) },
        );
        send.onRefused?.(refused);
        return { status: "refused", result: res, error: refused };
      } finally {
        setBusy(false);
      }
    },
    [client, onApplied, onReload, setStale, setGated],
  );

  const send = useCallback(
    (ops: ChangeOp[], opts?: string | SendOptions) =>
      submit(ops, typeof opts === "string" ? { note: opts } : (opts ?? {})),
    [submit],
  );

  const reapply = useCallback(
    async (ops?: ChangeOp[], opts?: SendOptions) => {
      const held = staleRef.current;
      if (!held || held.original) return null;
      setStale(null);
      const { ops: heldOps, op, current, ...rest } = held;
      return submit(rebaseOps(ops ?? heldOps, { op, current }, rebase), opts ?? rest);
    },
    [submit, rebase, setStale],
  );

  const override = useCallback(async () => {
    const held = gatedRef.current;
    if (!held) return null;
    setGated(null);
    const { ops, findings: _findings, ...rest } = held;
    return submit(ops, rest, "report");
  }, [submit, setGated]);

  const discard = useCallback(async () => {
    const kept = staleRef.current;
    setStale(null);
    setGated(null);
    setError(null);
    // The text was read again when the refusal came.
    if (kept?.original) return;
    if (kept) await kept.onKept?.(kept.current);
    await onReload?.();
  }, [onReload, setStale, setGated]);

  const clear = useCallback(() => {
    setStale(null);
    setGated(null);
    setError(null);
  }, [setStale, setGated]);

  return { send, busy, stale, gated, error, reapply, override, discard, clear };
}
