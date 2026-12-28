import { useEffect, useRef, useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { ChangeButton } from "@neokapi/ui-primitives";
import type { PlaceText } from "@neokapi/ui-primitives/passage";
import { Tag } from "lucide-react";
import { useCallerPermissions } from "../../hooks/useCallerPermissions";
import { AddTermDialog } from "../AddTermDialog";
import { chosenText } from "../review/chosenText";
import { termHitViews } from "../review/reviewContext";
import { useTextKnowledge } from "./useTextKnowledge";

/**
 * Adds words of the original to the terms. It stands inside the place of a
 * document, and appears once the reader has selected words of the original
 * there.
 */
export function AddTerm({
  projectId,
  stream,
  at,
  onAdded,
}: {
  projectId: string;
  stream: string;
  /** The text at the place. */
  at: PlaceText;
  /** Once the term is written: the page reads what the terms say again. */
  onAdded: () => void;
}) {
  const { data: held, can } = useCallerPermissions(projectId);
  const root = useRef<HTMLSpanElement>(null);
  const [words, setWords] = useState<string>();
  const [adding, setAdding] = useState<string>();
  const [said, setSaid] = useState<string>();
  // A tap on the button can end the selection before it is a click.
  const pressed = useRef<string>(undefined);
  const { data: known } = useTextKnowledge(projectId, stream, at, adding !== undefined);
  const place = () => root.current?.closest<HTMLElement>("[data-passage-place]");

  useEffect(() => {
    const follow = () => {
      const chosen = chosenText(place() ?? null);
      const now = chosen?.side === "source" ? chosen.words : undefined;
      setWords(now);
      if (now) setSaid(undefined);
    };
    // Selecting words can be what made this the place.
    follow();
    document.addEventListener("selectionchange", follow);
    return () => document.removeEventListener("selectionchange", follow);
  }, []);

  const source = at.document.language;
  // The server takes a term from everybody who may change the project's texts.
  const may =
    held && (can("manage_terms") || can("edit_source") || can("translate") || can("review"));
  if (!may || !source) return null;
  return (
    <>
      <span
        ref={root}
        role="status"
        // Its words start where the ones on a button of the row do.
        className="pl-2 text-xs text-muted-foreground empty:hidden"
      >
        {said}
      </span>
      {words && (
        <ChangeButton
          variant="ghost"
          size="xs"
          className="text-muted-foreground"
          // Pressing a button must not take the selection it is about.
          onMouseDown={(e) => e.preventDefault()}
          onPointerDown={() => (pressed.current = words)}
          onClick={() => setAdding(pressed.current ?? words)}
        >
          <Tag aria-hidden />
          {t("Add a term")}
        </ChangeButton>
      )}
      {adding !== undefined && (
        <AddTermDialog
          projectId={projectId}
          words={adding}
          sourceLocale={source}
          {...(at.ref.edition && at.locale && { locale: at.locale })}
          known={known ? termHitViews(known.terms) : undefined}
          onClose={() => {
            pressed.current = undefined;
            setAdding(undefined);
          }}
          onAdded={(message) => {
            setSaid(message);
            onAdded();
          }}
          // The button went with the selection, so the reader goes on from the text.
          onCloseAutoFocus={(e) => {
            e.preventDefault();
            const text = place();
            const writing = text?.querySelector<HTMLElement>("[contenteditable=true]");
            (writing ?? text)?.focus({ preventScroll: true });
          }}
        />
      )}
    </>
  );
}
