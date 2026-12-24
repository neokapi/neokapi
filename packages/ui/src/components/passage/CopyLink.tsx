import { t } from "@neokapi/i18n-react/runtime";
import { Check, Link2 } from "lucide-react";
import * as React from "react";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { chosenWords, type ChosenWords } from "./selection";
import styles from "./PassageView.module.css";

/** How long the button says that the link is copied. */
const SAID_MS = 2000;

/**
 * Copies the link to a place, or to the words the reader has selected in it.
 *
 * It stands inside the place, and follows the selection in the text drawn
 * there with `side`.
 */
export function CopyLink({
  side,
  text,
  linkTo,
}: {
  side: string;
  /** The text as it is drawn. Left out for one whose words cannot be named. */
  text?: string;
  linkTo: (words: ChosenWords | undefined) => string | undefined;
}): React.ReactElement {
  const root = React.useRef<HTMLDivElement>(null);
  const [chosen, setChosen] = React.useState<ChosenWords | undefined>();
  const [state, setState] = React.useState<"" | "copied" | { byHand: string }>("");
  // A tap on the button can end the selection before it is a click.
  const pressed = React.useRef<ChosenWords | undefined>(undefined);

  React.useEffect(() => {
    if (text === undefined) return;
    const follow = () => {
      const drawn = root.current
        ?.closest("[data-passage-place]")
        ?.querySelector(`[data-passage-side="${side}"]`);
      setChosen((was) => {
        const now = chosenWords(drawn, text, document.getSelection());
        return was?.words === now?.words && was?.occurrence === now?.occurrence ? was : now;
      });
    };
    // Selecting words can be what made this the place.
    follow();
    document.addEventListener("selectionchange", follow);
    return () => document.removeEventListener("selectionchange", follow);
  }, [side, text]);

  // Other words have a link of their own to copy.
  React.useEffect(() => {
    if (chosen) setState("");
  }, [chosen]);

  React.useEffect(() => {
    if (state !== "copied") return;
    const timer = setTimeout(() => setState(""), SAID_MS);
    return () => clearTimeout(timer);
  }, [state]);

  const copy = () => {
    const link = linkTo(pressed.current ?? chosen);
    pressed.current = undefined;
    if (!link) return;
    const byHand = () => setState({ byHand: link });
    if (!navigator.clipboard) return byHand();
    navigator.clipboard.writeText(link).then(() => setState("copied"), byHand);
  };

  return (
    <div ref={root} className={styles.actions}>
      <Button
        variant="ghost"
        size="xs"
        className="text-muted-foreground"
        // Pressing a button must not take the selection it is about.
        onMouseDown={(e) => e.preventDefault()}
        onPointerDown={() => (pressed.current = chosen)}
        onClick={copy}
      >
        {state === "copied" ? <Check aria-hidden /> : <Link2 aria-hidden />}
        {state === "copied"
          ? t("Link copied")
          : chosen
            ? t("Copy link to these words")
            : t("Copy link")}
      </Button>
      <span role="status" className="sr-only">
        {state === "copied" ? t("Link copied") : ""}
      </span>
      {typeof state === "object" && (
        <Input
          readOnly
          autoFocus
          size={24}
          className="h-7 max-w-xs text-xs"
          aria-label={t("Copy this link")}
          value={state.byHand}
          onFocus={(e) => e.target.select()}
          onBlur={() => setState("")}
        />
      )}
    </div>
  );
}
