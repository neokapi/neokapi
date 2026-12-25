// The normalized convergence-run render model shared across the Apache/AGPL
// boundary. Both sides fold their own event stream into this shape — kapi-desktop
// from the desktop job-feed's typed `converge_event`s, bowrain from the server's
// SSE `ConvergenceEvent`s — and pass it to <ConvergenceRunView />. The reducers
// stay app-side (they know their own wire types); only the render model and the
// presentational view are shared.

/** A locale's lifecycle within a pass, mirroring the CLI live renderer. */
export type LocaleRowState = "queued" | "running" | "done";

/** One locale in a pass: how far it is, and where its translations came from. */
export interface ConvergenceLocaleRow {
  locale: string;
  /** How many texts there are (0 until locale_start). */
  units: number;
  /** How many have a translation so far. */
  done: number;
  viaMemory: number;
  viaAI: number;
  /** Translations an earlier run or an earlier pass drafted. */
  viaDraft: number;
  state: LocaleRowState;
}

/** One pass of a run: its locale rows, and what its checks found. */
export interface ConvergencePassView {
  pass: number;
  /** Cap on passes (0 when unknown). */
  maxPasses: number;
  rows: ConvergenceLocaleRow[];
  /** How many translations fail a check. Absent until the pass is checked. */
  failingChecks?: number;
  /** `failingChecks` by locale, without the locales where nothing fails. */
  failing?: Record<string, number>;
}

/** The reduced run model the live view renders. */
export interface ConvergenceRunModel {
  passes: ConvergencePassView[];
  /** Human-readable run log lines (auto-extract, transport notes). Optional. */
  logs?: string[];
  materializedFiles?: number;
  /** True once the terminal `done` event has been folded in. */
  done?: boolean;
}

/** A locale over all the passes of a run. */
export interface ConvergenceRunLocale extends ConvergenceLocaleRow {
  /** Translations that failed a check when the last pass was checked. */
  failing: number;
}

/**
 * Where each locale of a run stands now, in the order the run took them up. It
 * counts the way convergence.Standing in core/convergence does: what the passes
 * recycled and drafted adds up, a text drafted again counts once, and what the
 * first pass found drafted is from before the run, as long as no pass drafted it
 * again.
 */
export function runLocales(passes: readonly ConvergencePassView[]): ConvergenceRunLocale[] {
  const now = new Map<string, ConvergenceRunLocale>();
  for (const { rows, failing } of passes) {
    for (const row of rows) {
      const before = now.get(row.locale);
      now.set(row.locale, before ? addPass(before, row) : { ...row, failing: 0 });
    }
    if (failing) for (const l of now.values()) l.failing = failing[l.locale] ?? 0;
  }
  return [...now.values()];
}

/** A locale after one more pass. */
function addPass(before: ConvergenceRunLocale, row: ConvergenceLocaleRow): ConvergenceRunLocale {
  // The pass counts its texts from zero, or had nothing to do. What an earlier
  // pass drafted still stands.
  if (row.done < before.done) return { ...before, state: row.state };
  const { done } = row;
  // A local run recycles every text again in each pass. A server counts the
  // texts an earlier pass recycled as drafts it found, so there are more of
  // those than were drafted.
  const recycled =
    row.viaDraft > before.viaAI + before.viaDraft
      ? before.viaMemory + row.viaMemory
      : Math.max(before.viaMemory, row.viaMemory);
  const viaMemory = Math.min(recycled, done);
  const viaAI = Math.min(before.viaAI + row.viaAI, done - viaMemory);
  return {
    ...before,
    units: row.units || before.units,
    done,
    viaMemory,
    viaAI,
    viaDraft: Math.min(before.viaDraft, done - viaMemory - viaAI),
    state: row.state,
  };
}

/** A parked (locale, collection) scope — a deep-link target into review. */
export interface ParkedScope {
  locale: string;
  collection?: string;
}

/**
 * The structured terminal outcome of a run, when the caller has it out-of-band
 * from the reduced model (kapi-desktop reads it from the job feed's `complete`
 * event). Drives the converged/parked outcome block with parked-scope links.
 */
/** One locale's ship standing at the end of a run. */
export interface ConvergenceLocaleOutcome {
  locale: string;
  /** established | translated | withheld | not_gated */
  ship_state?: string;
  /** Whether a ship gate matches any of the locale's scopes. */
  gated?: boolean;
}

export interface ConvergenceOutcome {
  converged: boolean;
  passes: number;
  /** The run's per-locale ship standing. With it, the converged line claims the
   *  gates only where a gate matches; without it, the line claims every gated
   *  scope shippable. */
  locales?: ConvergenceLocaleOutcome[];
  parked_scopes?: ParkedScope[];
  materialized_files?: number;
  /** Translatable source blocks the run held below the project's translate_after
   *  level.
   *  Their translations were not produced, in any language: source content is
   *  shared, so this is one count for the whole fan-out rather than one per
   *  locale. */
  blocked_on_source?: number;
  /** The translate_after level the run applied (none|written|established). */
  translate_after?: string;
  /** Why the run did not converge. `source_not_ready` means every pending
   *  locale had nothing producible, because the source is unsettled. */
  stall_reason?: string;
  /** The server run this outcome is of, with the state the server held after
   *  the pull. Absent for a local run. */
  run?: ServerRunRef;
  /** Whether the caller saw the whole of a server run, and what ended the
   *  watch when it did not. Absent for a local run. */
  watch?: RunWatch;
  /** The translations the pull at the end of a server run could not write
   *  into their files. Every other translation was written. */
  unwritten?: UnwrittenTranslation[];
  /** A server run's results were not pulled: the watch ended early and the
   *  caller asked for all of the run or nothing. */
  pull_skipped?: boolean;
}

/** A server run as `kapi status` names one. */
export interface ServerRunRef {
  id: string;
  /** running | converged | parked | failed | canceled */
  state: string;
  passes: number;
  /** The loop phase the server reports the run in, while it is going. */
  stage?: string;
}

/** What happened to the caller's view of a server run. */
export interface RunWatch {
  /** The event stream reached the run's terminal event. */
  complete: boolean;
  /** done | timeout | stream_error */
  reason: string;
  /** The loop phase of the last event seen, for a watch that ended early. */
  stage?: string;
}

/** One translation a pull could not write into its file. */
export interface UnwrittenTranslation {
  file: string;
  block: string;
  language: string;
  reason: string;
}
