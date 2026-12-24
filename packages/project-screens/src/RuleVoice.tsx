import { useState, type ReactNode } from "react";
import { ArrowRight, ChevronRight } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { cn } from "@neokapi/ui-primitives";
import type { VoiceBrief } from "./types";

/**
 * A voice among the rules of a document: its name and the one line that says
 * what it is for. What it asks for opens on a press, a part at a time.
 */
export function RuleVoice({ voice, line }: { voice: VoiceBrief; line: string }) {
  const [open, setOpen] = useState(false);
  const { name, about, manner, guidelines, comments } = voice;
  const { avoid = [], requires = [], examples = [], constraints = [] } = voice;
  const lists = avoid.length + requires.length + examples.length + constraints.length > 0;
  const more = lists || !!comments || [about, manner, guidelines].some((s) => s && s !== line);
  const head = (
    <span className="min-w-0 flex-1 text-sm">
      <span className="font-medium" translate="no">
        {name}
      </span>
      {!open && line !== name && (
        <span className="block text-muted-foreground" translate="no">
          {line}
        </span>
      )}
    </span>
  );
  if (!more) return <div className="flex">{head}</div>;
  return (
    <div data-slot="rule-voice">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex w-full items-start gap-1 rounded-sm text-left outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {head}
        <ChevronRight
          aria-hidden
          className={cn(
            "mt-0.5 size-3.5 shrink-0 text-muted-foreground transition-transform",
            open && "rotate-90",
          )}
        />
      </button>
      {open && (
        <div className="space-y-3 pt-1 text-sm">
          {[about, manner, guidelines].map(
            (part, i) =>
              part && (
                <p key={i} className="whitespace-pre-line" translate="no">
                  {part}
                </p>
              ),
          )}
          <Part title={t("Never write")} items={avoid} />
          <Part title={t("Always write")} items={requires} />
          <Part
            title={t("Examples")}
            items={examples.map(({ before, after }) => (
              <>
                <span className="text-muted-foreground line-through">{before}</span>
                <ArrowRight aria-hidden className="mx-1 inline size-3 text-muted-foreground" />
                {after}
              </>
            ))}
          />
          <Part title={t("Shared rules", "rules several voices hold to")} items={constraints} />
          <Part title={t("Code comments")} items={comments ? [comments] : []} />
        </div>
      )}
    </div>
  );
}

/** One part of a voice as a list, or nothing when it has none. */
function Part({ title, items }: { title: string; items: ReactNode[] }) {
  if (items.length === 0) return null;
  return (
    <div>
      <p className="text-xs font-medium">{title}</p>
      <ul className="divide-y divide-border/60 text-muted-foreground" translate="no">
        {items.map((item, i) => (
          <li key={i} className="py-1 break-words">
            {item}
          </li>
        ))}
      </ul>
    </div>
  );
}
