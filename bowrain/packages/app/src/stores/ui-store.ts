import { create } from "zustand";
import { persist } from "zustand/middleware";

interface UIState {
  /** Last active workspace slug — used to restore workspace on reload. */
  lastWorkspaceSlug: string | null;
  setLastWorkspaceSlug: (slug: string | null) => void;
}

export const useUIStore = create<UIState>()(
  persist(
    (set) => ({
      lastWorkspaceSlug: null,
      setLastWorkspaceSlug: (slug) => set({ lastWorkspaceSlug: slug }),
    }),
    { name: "bowrain-ui" },
  ),
);
