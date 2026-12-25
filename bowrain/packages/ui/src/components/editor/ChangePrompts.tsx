import { GatePrompt, StalePrompt, type ChangeSender, type SavedTranslation } from "@neokapi/editor";
import { useLocales } from "../../hooks/useLocales";

export interface ChangePromptsProps {
  /** The surface's change loop (`useContentChanges().sender`). */
  sender: ChangeSender;
  /**
   * The translation in an editor that is open under the prompt, and how it is
   * saved over the one that changed: the person can have typed on since their
   * save was refused.
   */
  editing?: { written: SavedTranslation; onReapply: () => void };
  className?: string;
}

/**
 * The prompts for a change the surface holds: a translation that changed
 * since the person opened it, shown as it stands with their version, an
 * original that changed under a decision, or a save the project's checks
 * refused, with what they found. Nothing shows while no change is held.
 */
export function ChangePrompts({ sender, editing, className }: ChangePromptsProps) {
  const { getDisplayName } = useLocales();
  const { stale, gated, busy } = sender;
  if (!stale && !gated) return null;
  const context = stale?.context ?? gated?.context;
  const { mine, mineStructures } = editing?.written ?? context ?? {};
  const locale = context?.locale ?? "";
  const language = getDisplayName(locale) || locale;

  return (
    <div className={className}>
      {stale && (
        <StalePrompt
          current={stale.current}
          original={stale.original}
          codes={stale.context?.codes}
          locale={locale}
          translation={{
            action: stale.context?.action ?? "save",
            language,
            mine,
            mineStructures,
          }}
          busy={busy}
          onReapply={editing?.onReapply ?? (() => void sender.reapply())}
          onDiscard={() => void sender.discard()}
        />
      )}
      {gated && (
        <GatePrompt
          findings={gated.findings}
          locale={locale}
          translation={{ language, mine }}
          busy={busy}
          onOverride={() => void sender.override()}
          onDismiss={sender.clear}
        />
      )}
    </div>
  );
}
