import { useEffect, useState } from "react";

/**
 * What the server put in the address as `name` when a fresh sign-in returned to this
 * page. It leaves the address, so that a reload does not show it again.
 */
export function useOutcome(name: string): string | null {
  const [outcome, setOutcome] = useState<string | null>(null);
  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const value = params.get(name);
    if (value === null) return;
    setOutcome(value);
    params.delete(name);
    const rest = params.toString();
    window.history.replaceState(null, "", window.location.pathname + (rest ? `?${rest}` : ""));
  }, [name]);
  return outcome;
}

/**
 * Calls `reset` when the browser's Back button shows the page as it was left for the
 * fresh sign-in, with its button off.
 */
export function useShownAgain(reset: () => void): void {
  useEffect(() => {
    const back = (e: PageTransitionEvent) => {
      if (e.persisted) reset();
    };
    window.addEventListener("pageshow", back);
    return () => window.removeEventListener("pageshow", back);
  }, [reset]);
}
