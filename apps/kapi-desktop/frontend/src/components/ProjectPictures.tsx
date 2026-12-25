import type { ReactNode } from "react";
import { LoadPictureContext } from "@neokapi/ui-primitives/passage";
import { usePictures } from "../lib/passages";

/** Gives every document drawn inside the pictures of a tab's project. */
export function ProjectPictures({ tabID, children }: { tabID: string; children: ReactNode }) {
  return (
    <LoadPictureContext.Provider value={usePictures(tabID)}>{children}</LoadPictureContext.Provider>
  );
}
