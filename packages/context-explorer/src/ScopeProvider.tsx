// The scope a subtree asks its questions at, and the source that answers them
// (Apache-2.0).
//
// The provider owns two things and nothing else: the tuple, and the source. A
// mount decides which dimensions are free by what it passes as `pinned` — every
// dimension not pinned is free, so a surface that forgets to declare one gets a
// movable dimension rather than a silently frozen view.

import { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import { LADDER, FILTERS, contextAddress, withDimension } from "./scope";
import type { Dimension, LadderRung, ScopeTuple } from "./scope";
import { ladderOf } from "./scope";
import { deriveCapabilities } from "./source";
import type { ContextDataSource, ExplorerCapabilities } from "./source";

export interface ScopeContextValue {
  scope: ScopeTuple;
  /** Move one dimension; every finer ladder rung is cleared. */
  setDimension: (d: Dimension, value: string | undefined) => void;
  /** Replace the whole tuple — what a breadcrumb rung and a result row do. */
  setScope: (next: ScopeTuple) => void;
  source: ContextDataSource;
  capabilities: ExplorerCapabilities;
  /** Dimensions the mount pins. */
  pinned: Dimension[];
  /** Dimensions the reader may move. */
  free: Dimension[];
  /** Free dimensions the page around the explorer has a control for. */
  outside: Dimension[];
  /** The tuple's `context://` address. */
  address: string;
  ladder: LadderRung[];
}

const ScopeContext = createContext<ScopeContextValue | undefined>(undefined);

export interface ScopeProviderProps {
  source: ContextDataSource;
  /**
   * The dimensions this mount fixes. Their values come from `scope` and cannot
   * be moved: kapi pins workspace/project/stream to the project on disk,
   * Bowrain pins nothing.
   */
  pinned?: Dimension[];
  /**
   * Free dimensions that a control outside the explorer moves, such as the
   * project picker over Bowrain's pages. The filter bar draws no second control
   * for them; a breadcrumb or a row still moves them.
   */
  outside?: Dimension[];
  /**
   * The tuple to start at, and to move to when it changes. Pinned dimensions
   * must carry their values here.
   */
  scope: ScopeTuple;
  /** Called whenever the tuple moves, for surfaces that mirror it into a URL. */
  onScopeChange?: (next: ScopeTuple) => void;
  children: ReactNode;
}

export function ScopeProvider({
  source,
  pinned = [],
  outside = [],
  scope: initial,
  onScopeChange,
  children,
}: ScopeProviderProps) {
  const [scope, setScopeState] = useState<ScopeTuple>(initial);
  // A mount that passes the same values under a new identity moves nothing, so
  // a move the reader made inside stays.
  const given = [...LADDER, ...FILTERS].map((d) => initial[d] ?? "").join("\n");
  useEffect(() => setScopeState(initial), [given]);

  const free = useMemo(
    () => [...LADDER, ...FILTERS].filter((d) => !pinned.includes(d)),
    // The array identity changes on every render at most mounts; its contents
    // are what matters.
    [pinned.join(",")],
  );

  const capabilities = useMemo(() => {
    const derived = deriveCapabilities(source);
    // The mount's pinning is the authority on which dimensions move: a source
    // may be able to answer across projects while this mount shows exactly one.
    // Intersecting rather than preferring one side keeps the filter bar and
    // setDimension from disagreeing — a picker that renders and refuses to move
    // is worse than one that is absent.
    const declared = derived.free.length ? derived.free.filter((d) => free.includes(d)) : free;
    return { ...derived, free: declared };
  }, [source, free]);

  const setScope = useCallback(
    (next: ScopeTuple) => {
      // Pinned values are the mount's, not the caller's: a rung or a result row
      // carrying a stale pin must not be able to move the view off its project.
      const held: ScopeTuple = { ...next };
      for (const d of pinned) held[d] = initial[d];
      setScopeState(held);
      onScopeChange?.(held);
    },
    [onScopeChange, pinned.join(","), initial],
  );

  const setDimension = useCallback(
    (d: Dimension, value: string | undefined) => {
      if (pinned.includes(d)) return;
      setScopeState((current) => {
        const next = withDimension(current, d, value);
        onScopeChange?.(next);
        return next;
      });
    },
    [onScopeChange, pinned.join(",")],
  );

  const value = useMemo<ScopeContextValue>(
    () => ({
      scope,
      setDimension,
      setScope,
      source,
      capabilities,
      pinned,
      free: capabilities.free,
      outside,
      address: contextAddress(scope, capabilities.free),
      ladder: ladderOf(scope, capabilities.free),
    }),
    [scope, setDimension, setScope, source, capabilities, pinned.join(","), outside.join(",")],
  );

  return <ScopeContext.Provider value={value}>{children}</ScopeContext.Provider>;
}

/** The scope and source of the nearest ScopeProvider. */
export function useScope(): ScopeContextValue {
  const ctx = useContext(ScopeContext);
  if (!ctx) throw new Error("useScope must be used inside a ScopeProvider");
  return ctx;
}
