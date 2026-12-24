import type { CodeRead, StructureRead } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { cn } from "@neokapi/ui-primitives";
import { PlaceholderText } from "./PlaceholderText";

/** The order a person reads plural forms in. */
const FORM_ORDER = ["zero", "one", "two", "few", "many", "other"];

function branchNames(st: StructureRead): string[] {
  const names = Object.keys(st.branches);
  if (st.kind !== "plural") return names.sort();
  return [
    ...FORM_ORDER.filter((f) => names.includes(f)),
    ...names.filter((n) => !FORM_ORDER.includes(n)).sort(),
  ];
}

export interface EditionTextProps {
  /** The wording in the placeholder form a read shows. */
  text: string;
  /** Its plurals and selects, each with every branch. */
  structures?: readonly StructureRead[];
  codes?: Readonly<Record<string, CodeRead>>;
  /** The language the text is written in. */
  locale?: string;
  /** The size and the ink of the words. */
  className?: string;
  "data-slot"?: string;
}

/**
 * The whole wording of an edition, to read. Placeholder text shows one branch
 * of each plural or select, so wording that holds one also lists every branch.
 * Wording that is one plural or select and nothing around it is shown by its
 * branches alone.
 */
export function EditionText({
  text,
  structures = [],
  codes,
  locale,
  className = "text-sm",
  "data-slot": dataSlot,
}: EditionTextProps) {
  const top = structures.filter((st) => st.path.length === 1);
  const whole = top.length === 1 && Object.values(top[0].branches).includes(text);
  return (
    <div className="space-y-1.5" data-slot={dataSlot}>
      {!whole && (
        <PlaceholderText
          text={text}
          codes={codes}
          locale={locale}
          className={cn("whitespace-pre-wrap", className)}
        />
      )}
      {structures.map((st, i) => (
        <div key={i} className="space-y-0.5" data-slot="edition-structure">
          <p className="text-[11px] text-muted-foreground">
            {st.kind === "select"
              ? st.pivot
                ? t("Cases of {pivot}", { pivot: st.pivot })
                : t("Cases")
              : st.pivot
                ? t("Plural forms of {pivot}", { pivot: st.pivot })
                : t("Plural forms")}
          </p>
          {branchNames(st).map((name) => (
            <div key={name} className="flex gap-3" data-slot="edition-branch" data-form={name}>
              <span
                className="w-16 shrink-0 text-right text-xs text-muted-foreground"
                translate="no"
              >
                {name}
              </span>
              <PlaceholderText
                text={st.branches[name]}
                codes={codes}
                locale={locale}
                className={cn("min-w-0 flex-1 whitespace-pre-wrap", className)}
              />
            </div>
          ))}
        </div>
      ))}
    </div>
  );
}
