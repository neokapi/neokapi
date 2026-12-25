import { useRef } from "react";
import { Plus, X } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
  directionAttrs,
} from "@neokapi/ui-primitives";

/**
 * The other forms a term is kept with, such as its plural: each a field that
 * can be changed or taken out.
 */
export function TermForms({
  forms,
  locale,
  onChange,
}: {
  forms: readonly string[];
  locale: string;
  onChange: (forms: string[]) => void;
}) {
  const group = useRef<HTMLDivElement>(null);
  const add = useRef<HTMLButtonElement>(null);
  const remove = (i: number) => {
    // The button that had the focus goes, so a neighbour of its field takes it.
    const fields = group.current?.querySelectorAll("input");
    ((i + 1 < forms.length ? fields?.[i] : fields?.[i - 1]) ?? add.current)?.focus();
    onChange(forms.filter((_, at) => at !== i));
  };
  return (
    <div className="flex flex-col gap-1.5">
      <span aria-hidden className="text-sm text-muted-foreground">
        {t("Forms", "of a term")}
      </span>
      <div
        ref={group}
        role="group"
        aria-label={t("Forms", "of a term")}
        data-slot="term-forms"
        className="flex flex-wrap items-center gap-1.5"
      >
        {forms.map((form, i) => (
          <InputGroup key={i} className="w-auto max-w-full">
            <InputGroupInput
              aria-label={t("Form", "of a term")}
              value={form}
              translate="no"
              autoFocus={form === ""}
              size={Math.max(form.length, 6)}
              className="field-sizing-content min-w-16"
              onChange={(e) => onChange(forms.map((f, at) => (at === i ? e.target.value : f)))}
              {...directionAttrs(locale)}
            />
            <InputGroupAddon align="inline-end">
              <InputGroupButton
                size="icon-xs"
                aria-label={t("Remove “{form}”", { form })}
                onClick={() => remove(i)}
              >
                <X />
              </InputGroupButton>
            </InputGroupAddon>
          </InputGroup>
        ))}
        <Button ref={add} variant="ghost" size="sm" onClick={() => onChange([...forms, ""])}>
          <Plus />
          {t("Add form", "of a term")}
        </Button>
      </div>
    </div>
  );
}
