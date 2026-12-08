// Which side of a block a person reads on review surfaces: the translation,
// the source, or both, the source above the translation. Kept on the device
// per signed-in person, so two people sharing a phone each keep their own,
// and one choice holds on the deck's cards and on the context page.
import Storage from "expo-sqlite/kv-store";
import { useCallback, useEffect, useSyncExternalStore } from "react";

import { useSignedInUserId } from "./auth";

export type Reading = "translation" | "source" | "both";

export const READINGS: readonly Reading[] = ["translation", "source", "both"];

const PREFIX = "bowrain.reading.";

const chosen = new Map<string, Reading>();
const loaded = new Set<string>();
const listeners = new Set<() => void>();

function emit() {
  for (const l of listeners) l();
}

export function isReading(v: unknown): v is Reading {
  return v === "translation" || v === "source" || v === "both";
}

/** The storage key for one person; outside a session every reader shares one. */
export function readingKey(userId: string | undefined): string {
  return PREFIX + (userId || "anonymous");
}

async function load(key: string): Promise<void> {
  if (loaded.has(key)) return;
  loaded.add(key);
  try {
    const stored = await Storage.getItem(key);
    if (isReading(stored) && !chosen.has(key)) {
      chosen.set(key, stored);
      emit();
    }
  } catch {
    // The surface's default holds until the person chooses.
  }
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => listeners.delete(l);
}

/** Forget every choice read or made in this run. For tests. */
export function resetReadings(): void {
  chosen.clear();
  loaded.clear();
  emit();
}

/**
 * The person's reading, or `fallback` until they choose one, and the setter
 * that remembers a new one. The deck's cards fall back to both sides, which
 * a reviewer needs to judge one against the other; the context page to the
 * translation, as a reader meets it.
 */
export function useReading(fallback: Reading): [Reading, (next: Reading) => void] {
  const key = readingKey(useSignedInUserId());
  useEffect(() => {
    void load(key);
  }, [key]);
  const reading = useSyncExternalStore(subscribe, () => chosen.get(key) ?? fallback);
  const set = useCallback(
    (next: Reading) => {
      chosen.set(key, next);
      emit();
      Storage.setItem(key, next).catch(() => {
        // The choice holds for this run.
      });
    },
    [key],
  );
  return [reading, set];
}
