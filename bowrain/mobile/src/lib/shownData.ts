// How old the data on a screen is. Each query a screen shows is noted here,
// and the offline line of that screen (components/OfflineLine.tsx) gives the
// time of the oldest one.
import { createContext, useContext, useEffect, useId, useSyncExternalStore } from "react";

export interface ShownData {
  note(id: string, updatedAt: number): void;
  forget(id: string): void;
  subscribe(listener: () => void): () => void;
  /** When the oldest data on the screen was loaded, or undefined with none. */
  oldest(): number | undefined;
}

export function createShownData(): ShownData {
  const times = new Map<string, number>();
  const listeners = new Set<() => void>();
  const emit = () => listeners.forEach((l) => l());
  return {
    note(id, updatedAt) {
      times.set(id, updatedAt);
      emit();
    },
    forget(id) {
      if (times.delete(id)) emit();
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => void listeners.delete(listener);
    },
    oldest: () => (times.size > 0 ? Math.min(...times.values()) : undefined),
  };
}

/** One per screen, set by the frame the stacks put around it. */
export const ShownDataContext = createContext<ShownData | null>(null);

/** Note when the data a component shows was loaded. 0 or undefined notes nothing. */
export function useNoteShown(updatedAt: number | undefined): void {
  const shown = useContext(ShownDataContext);
  const id = useId();
  useEffect(() => {
    if (!shown || !updatedAt) return;
    shown.note(id, updatedAt);
    return () => shown.forget(id);
  }, [shown, id, updatedAt]);
}

export function useOldestShown(): number | undefined {
  const shown = useContext(ShownDataContext);
  return useSyncExternalStore(
    (listener) => shown?.subscribe(listener) ?? (() => undefined),
    () => shown?.oldest(),
  );
}
