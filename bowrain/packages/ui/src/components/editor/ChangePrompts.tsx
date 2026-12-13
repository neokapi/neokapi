import { GatePrompt, StalePrompt, type ChangeSender } from "@neokapi/editor";
import { useLocales } from "../../hooks/useLocales";

export interface ChangePromptsProps {
  /** The surface's change loop (`useContentChanges().sender`). */
  sender: ChangeSender;
  className?: string;
}

/**
 * The prompts for a change the surface holds: a translation that changed
 * since the person opened it, shown as it stands with their version, or a
 * save the project's checks refused, with what they found. Nothing shows
 * while no change is held.
 */
export function ChangePrompts({ sender, className }: ChangePromptsProps) {
  const { getDisplayName } = useLocales();
  const { stale, gated, busy } = sender;
  if (!stale && !gated) return null;
  const context = stale?.context ?? gated?.context;
  const locale = context?.locale ?? "";
  const language = getDisplayName(locale) || locale;

  return (
    <div className={className}>
      {stale && (
        <StalePrompt
          current={stale.current}
          codes={stale.context?.codes}
          locale={locale}
          translation={{
            action: stale.context?.action ?? "save",
            language,
            mine: stale.context?.mine,
            mineStructures: stale.context?.mineStructures,
          }}
          busy={busy}
          onReapply={() => void sender.reapply()}
          onDiscard={() => void sender.discard()}
        />
      )}
      {gated && (
        <GatePrompt
          findings={gated.findings}
          locale={locale}
          translation={{ language, mine: gated.context?.mine }}
          busy={busy}
          onOverride={() => void sender.override()}
          onDismiss={sender.clear}
        />
      )}
    </div>
  );
}
