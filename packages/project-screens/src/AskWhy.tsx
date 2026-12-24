// What is wrong with a text a person turns down, asked beside its button. The
// next draft is written with the answer, and none is needed to go on.

import { useRef, useState, type ReactNode } from "react";
import { MAX_DECISION_NOTE, PERSON_REASONS, type PersonReason } from "@neokapi/contract-types";
import {
  Button,
  Input,
  PopoverContent,
  ToggleGroup,
  ToggleGroupItem,
  reasonLabel,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";

/** Why a person turned a text down, as far as they said. */
export interface Why {
  reasons?: PersonReason[];
  note?: string;
}

/** The question, in the popover of the button that turns the text down. */
export function AskWhy({ label, onAnswer }: { label: ReactNode; onAnswer: (why: Why) => void }) {
  const [reasons, setReasons] = useState<PersonReason[]>([]);
  const [note, setNote] = useState("");
  const go = useRef<HTMLButtonElement>(null);
  const question = t("What is wrong?", "about a translation that is turned down");
  return (
    <PopoverContent
      align="start"
      collisionPadding={8}
      aria-label={question}
      data-slot="ask-why"
      // Enter goes on with nothing said.
      onOpenAutoFocus={(e) => {
        e.preventDefault();
        go.current?.focus();
      }}
    >
      <form
        className="flex flex-col gap-2.5"
        onSubmit={(e) => {
          e.preventDefault();
          const said = note.trim();
          onAnswer({ ...(reasons.length > 0 && { reasons }), ...(said && { note: said }) });
        }}
      >
        <ToggleGroup
          type="multiple"
          variant="outline"
          size="sm"
          spacing={1}
          className="flex-wrap"
          aria-label={question}
          value={reasons}
          onValueChange={(on) => setReasons(PERSON_REASONS.filter((r) => on.includes(r)))}
        >
          {PERSON_REASONS.map((r) => (
            <ToggleGroupItem key={r} value={r}>
              {reasonLabel(r)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <Input
          value={note}
          maxLength={MAX_DECISION_NOTE}
          aria-label={t("Note for the next draft")}
          placeholder={t("Note for the next draft")}
          onChange={(e) => setNote(e.target.value)}
        />
        <Button
          ref={go}
          type="submit"
          size="sm"
          variant="destructive"
          className="self-end"
          // The Enter that opened the question can still be held.
          onKeyDown={(e) => e.repeat && e.key === "Enter" && e.preventDefault()}
        >
          {label}
        </Button>
      </form>
    </PopoverContent>
  );
}
