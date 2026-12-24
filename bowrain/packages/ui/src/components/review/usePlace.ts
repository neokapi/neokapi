import { useCallback, useState } from "react";
import type { PassageRead } from "@neokapi/ui-primitives/passage";

/**
 * Reads the place of one wording: another wording is another function, which
 * reads it again. `placeRead` says whether the document showed the text.
 */
export function usePlace(read: PassageRead, revision: string) {
  const [placeRead, setPlaceRead] = useState<"read" | "failed">();
  const readPlace = useCallback<PassageRead>(
    async (request) => {
      try {
        return await read(request);
      } catch (error) {
        // A page of more text can fail with the place still on screen.
        setPlaceRead((was) => was ?? "failed");
        throw error;
      }
    },
    // oxlint-disable-next-line react-hooks/exhaustive-deps
    [read, revision],
  );
  const onPlaceRead = useCallback(() => setPlaceRead("read"), []);
  return { readPlace, placeRead, onPlaceRead };
}
