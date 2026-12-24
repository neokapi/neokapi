import { t } from "@neokapi/i18n-react/runtime";
import { Search, X } from "lucide-react";
import * as React from "react";
import { cn } from "../../lib/utils";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "./input-group";

/** How long the reader stops typing before the words are sent. */
const TYPING_MS = 250;

export interface FindFieldProps {
  /** What is searched, for a screen reader. */
  label: string;
  /** The words searched for. */
  text: string;
  /** The reader stopped typing, pressed Enter or cleared the field. */
  onText: (text: string) => void;
  /** Leads from the field to what it found, on Arrow Down. */
  onDown?: () => void;
  className?: string;
}

/** The words that something on the page is narrowed to, sent when the reader stops typing. */
export function FindField({
  label,
  text,
  onText,
  onDown,
  className,
}: FindFieldProps): React.ReactElement {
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
    <InputGroup className={cn("h-7 w-56 rounded-[min(var(--radius-md),12px)]", className)}>
      <InputGroupAddon className="pl-2">
        <Search aria-hidden className="size-3.5" />
      </InputGroupAddon>
      <InputGroupInput
        type="text"
        role="searchbox"
        aria-label={label}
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
          } else if (e.key === "ArrowDown" && onDown) {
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
