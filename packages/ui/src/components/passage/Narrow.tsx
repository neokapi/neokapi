import type {
  PassageCounts,
  PassageOnly,
  PassageStanding,
  PassageText,
} from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { Search, X } from "lucide-react";
import * as React from "react";
import { cn } from "../../lib/utils";
import { CountToggle } from "../ui/count-toggle";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "../ui/input-group";

/** How long the reader stops typing before the document is searched. */
const TYPING_MS = 250;

/** Whether a translation stands so, as the answer the reader sees says it. */
export function standsSo(edition: PassageText | undefined, standing: PassageStanding): boolean {
  switch (standing) {
    case "untranslated":
      return !edition || edition.runs.length === 0 || edition.status === "untranslated";
    case "waiting":
      return edition?.waiting ?? false;
    case "rejected":
      return edition?.rejected ?? false;
  }
}

/** `only` without what narrows nothing, and nothing when that is all of it. */
export function narrowing(only: PassageOnly): PassageOnly | undefined {
  const text = only.text?.trim();
  if (!text && !only.standing) return undefined;
  return { ...(text && { text }), ...(only.standing && { standing: only.standing }) };
}

interface NarrowProps {
  /** How the texts that say the words stand, and nothing while that is not known. */
  counts: PassageCounts | undefined;
  /** Whether the page shows a translation. How a text stands is asked of one. */
  translation: boolean;
  only: PassageOnly | undefined;
  onOnly: (only: PassageOnly | undefined) => void;
  /** Leads from the field to the text it found. */
  onDown: () => void;
  className?: string;
}

/** What a document can be narrowed to: the words in its texts, and how each stands. */
export function Narrow({
  counts,
  translation,
  only,
  onOnly,
  onDown,
  className,
}: NarrowProps): React.ReactElement {
  const standing = translation ? only?.standing : undefined;
  const stand = (to: PassageStanding | undefined) =>
    onOnly(narrowing({ ...only, standing: standing === to ? undefined : to }));
  const chip = (of: PassageStanding, label: string) => {
    const count = counts?.[of];
    const pressed = standing === of;
    return (
      <CountToggle
        pressed={pressed}
        count={count}
        disabled={!pressed && !count}
        // A narrow page has no room for what would show nothing.
        className="shrink-0 max-sm:disabled:hidden"
        data-slot={`document-only-${of}`}
        onPress={() => stand(of)}
      >
        {label}
      </CountToggle>
    );
  };
  return (
    <div className={cn("flex min-w-0 items-center gap-2", className)}>
      <Find
        text={only?.text ?? ""}
        onText={(text) => onOnly(narrowing({ ...only, text }))}
        onDown={onDown}
      />
      {translation ? (
        <div
          role="group"
          aria-label={t("Show")}
          className="-m-1 flex min-w-0 items-center gap-1.5 overflow-x-auto p-1 [scrollbar-width:none]"
        >
          <CountToggle
            pressed={!standing}
            count={counts?.all}
            className="shrink-0"
            data-slot="document-only-all"
            onPress={() => standing && stand(undefined)}
          >
            {t("All", "every text of a document")}
          </CountToggle>
          {chip("untranslated", t("Not translated"))}
          {chip("waiting", t("Waiting for approval"))}
          {(!!counts?.rejected || standing === "rejected") && chip("rejected", t("Rejected"))}
        </div>
      ) : (
        only?.text &&
        counts && (
          <span role="status" className="text-xs whitespace-nowrap text-muted-foreground">
            {t("{count, plural, one {# text} other {# texts}}", { count: counts.all })}
          </span>
        )
      )}
    </div>
  );
}

/** The words to find in the texts. The document follows when the reader stops typing. */
function Find({
  text,
  onText,
  onDown,
}: {
  text: string;
  onText: (text: string) => void;
  onDown: () => void;
}): React.ReactElement {
  const [typed, setTyped] = React.useState(text);
  const sent = React.useRef(text);
  // The filter was taken off, or came with the page, and not from this field.
  React.useEffect(() => {
    if (text === sent.current) return;
    sent.current = text;
    setTyped(text);
  }, [text]);
  const send = React.useRef(onText);
  send.current = onText;
  const search = (to: string) => {
    const words = to.trim();
    if (words === sent.current) return;
    sent.current = words;
    send.current(words);
  };
  React.useEffect(() => {
    if (typed.trim() === sent.current) return;
    const wait = setTimeout(() => search(typed), TYPING_MS);
    return () => clearTimeout(wait);
  }, [typed]);
  const clear = () => {
    setTyped("");
    search("");
  };
  return (
    <InputGroup className="h-7 w-56 shrink-0 rounded-[min(var(--radius-md),12px)] max-sm:w-32">
      <InputGroupAddon className="pl-2">
        <Search aria-hidden className="size-3.5" />
      </InputGroupAddon>
      <InputGroupInput
        type="text"
        role="searchbox"
        aria-label={t("Find in the document")}
        placeholder={t("Find")}
        autoComplete="off"
        spellCheck={false}
        value={typed}
        onChange={(e) => setTyped(e.target.value)}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing) return;
          if (e.key === "Enter") {
            e.preventDefault();
            search(typed);
          } else if (e.key === "ArrowDown") {
            e.preventDefault();
            onDown();
          } else if (e.key === "Escape" && typed) {
            e.preventDefault();
            clear();
          }
        }}
        className="text-[0.8rem] md:text-[0.8rem]"
      />
      {typed && (
        <InputGroupAddon align="inline-end">
          <InputGroupButton size="icon-xs" aria-label={t("Clear")} onClick={clear}>
            <X aria-hidden />
          </InputGroupButton>
        </InputGroupAddon>
      )}
    </InputGroup>
  );
}

/** What a narrowed document says when it kept no text. */
export function nothingFound({ text, standing }: PassageOnly): string {
  if (text) return t("Nothing found");
  switch (standing) {
    case "waiting":
      return t("No text waits for approval.");
    case "rejected":
      return t("No text is rejected.");
    default:
      return t("Every text is translated.");
  }
}
