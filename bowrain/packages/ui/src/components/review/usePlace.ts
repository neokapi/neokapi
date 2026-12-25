import { useCallback, useState } from "react";
import type { Passage, PassageOwner } from "@neokapi/contract-types";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import { shownText, type ShownText } from "@neokapi/editor";

/**
 * Reads the place of one wording: another wording is another function, which
 * reads it again, and so is each call of `readPlaceAgain`. `placeRead` says
 * whether the document showed the text, `shown` which text it shows, and
 * `owner` who edits the document's original, where that is not Bowrain.
 */
export function usePlace(read: PassageRead, revision: string) {
  const [placeRead, setPlaceRead] = useState<"read" | "failed">();
  const [shown, setShown] = useState<ShownText>();
  const [owner, setOwner] = useState<PassageOwner>();
  const [again, setAgain] = useState(0);
  const readPlaceAgain = useCallback(() => setAgain((n) => n + 1), []);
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
    [read, revision, again],
  );
  const onPlaceRead = useCallback((passage: Passage) => {
    setPlaceRead("read");
    setShown(shownText(passage));
    setOwner(passage.document.owner);
  }, []);
  return { readPlace, readPlaceAgain, placeRead, shown, onPlaceRead, owner };
}
