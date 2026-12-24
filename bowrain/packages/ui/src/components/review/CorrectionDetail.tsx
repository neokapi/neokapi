import { useState } from "react";
import {
  DecisionBar,
  isSubmitKey,
  proposalLine,
  shown,
  type QueueCorrection,
} from "@neokapi/project-screens";
import { t } from "@neokapi/i18n-react/runtime";
import { Input, Label, ListDetailPane } from "@neokapi/ui-primitives";
import { usePromoteVoiceRule, useRejectVoiceRule, useVoiceProfiles } from "../../hooks/useVoiceApi";
import { ErrorNotice } from "../../errors";
import { dimensionLabel } from "../../voice/dimensions";
import { Fact, Facts, HiddenIn, NoPlace, type EntryDetailProps } from "./entryDetail";
import { Uses } from "./Uses";

export interface CorrectionDetailProps extends EntryDetailProps {
  correction: QueueCorrection;
  /** The project to look for the wording in, where the reader picked one. */
  scope?: { projectId: string; stream: string };
}

/**
 * One word rule that members' corrections suggest. Keeping it makes a rule of
 * the workspace, in the wording the reader leaves in the field.
 */
export function CorrectionDetail({
  correction: c,
  scope,
  read,
  onOpenDocument,
  onAnswered,
}: CorrectionDetailProps) {
  const promote = usePromoteVoiceRule(c.profile_id);
  const reject = useRejectVoiceRule(c.profile_id);
  const { data: profiles } = useVoiceProfiles();
  const profile = profiles?.find((p) => p.id === c.profile_id);
  const [form, setForm] = useState(c.replacement);
  const decided = { onSuccess: () => onAnswered({ outcome: "decided" }) };
  const keep = () =>
    promote.mutate(
      { term: c.term, replacement: form.trim(), correction_count: c.corrections },
      decided,
    );
  const busy = promote.isPending || reject.isPending;
  const failure = promote.error ?? reject.error;
  return (
    <ListDetailPane
      data-slot="review-correction"
      className="*:not-first:max-w-3xl"
      toolbar={
        <DecisionBar
          title={<span translate="no">{proposalLine({ text: c.replacement, avoid: c.term })}</span>}
          meta={t("{count, plural, one {Corrected # time} other {Corrected # times}}", {
            count: c.corrections,
          })}
          busy={busy}
          actions={[
            {
              id: "review-keep",
              label: t("Keep", "answer a suggestion"),
              role: "confirm",
              shortcut: "a",
              onAct: keep,
            },
            {
              id: "review-reject",
              label: t("Not a rule", "answer a suggestion"),
              role: "refuse",
              shortcut: "r",
              onAct: () => reject.mutate({ term: c.term, replacement: c.replacement }, decided),
            },
            {
              id: "review-later",
              label: t("Later", "answer a suggestion"),
              role: "other",
              shortcut: "l",
              onAct: () => onAnswered({ outcome: "later" }),
            },
          ]}
        />
      }
    >
      {failure != null && (
        <ErrorNotice error={failure} title={t("The decision was not recorded")} variant="inline" />
      )}
      <div className="flex max-w-md flex-col gap-1.5">
        <Label htmlFor="review-correction-form">Write instead</Label>
        <Input
          id="review-correction-form"
          value={form}
          translate="no"
          onChange={(e) => setForm(e.target.value)}
          onKeyDown={(e) => isSubmitKey(e) && !busy && keep()}
        />
        <HiddenIn text={form} />
      </div>
      <Facts>
        <Fact name="Kind">{dimensionLabel(c.dimension)}</Fact>
        {profile && (
          <Fact name="Voice profile">
            <span translate="no">{profile.name}</span>
          </Fact>
        )}
      </Facts>
      {scope ? (
        <Uses {...scope} forms={[c.term]} read={read} onOpenDocument={onOpenDocument} />
      ) : (
        <NoPlace>
          {t(
            "This applies to the whole workspace. Pick a project to see where it writes “{term}”.",
            {
              term: shown(c.term),
            },
          )}
        </NoPlace>
      )}
    </ListDetailPane>
  );
}
