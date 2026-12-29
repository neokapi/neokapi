import type { Meta, StoryObj } from "@storybook/react-vite";
import type { ReactNode } from "react";
import { fn } from "storybook/test";
import type { QueueEntry } from "@neokapi/project-screens";
import { readKapiMart } from "@neokapi/project-screens/fixtures";
import { ListDetailEmpty } from "@neokapi/ui-primitives";
import { ChangeDetail } from "../../components/review/ChangeDetail";
import { ConflictDetail } from "../../components/review/ConflictDetail";
import { CorrectionDetail } from "../../components/review/CorrectionDetail";
import { SourceDetail } from "../../components/review/SourceDetail";
import { TermDetail } from "../../components/review/TermDetail";
import { TranslationDetail } from "../../components/review/TranslationDetail";
import { ApiError } from "../../errors/ApiError";
import { createProvidersDecorator } from "../decorators";
import { emptyReviewContext, sampleProject } from "../fixtures";
import type { MockAdapter } from "../mock-adapter";
import {
  changeEntry,
  conflictEntry,
  conflictLong,
  conflictRemoved,
  conflictTexts,
  conflictWithCodes,
  correctionEntry,
  morePlaces,
  readConflict,
  sampleChange,
  sampleCorrection,
  sampleProposal,
  shopPlace,
  sourceEntry,
  elsewhereTermCard,
  otherProjectTermCard,
  otherProjectTermEntry,
  removedTermsCard,
  removedTermsEntry,
  suggestedTermCard,
  suggestedTermEntry,
  termCard,
  termEntry,
  termItem,
  readWaiting,
  translationEntry,
  waitingBlock,
  waitingPlace,
} from "../reviewFixtures";

const acts = {
  onAnswered: fn(),
  onOpenChange: fn(),
  gone: <ListDetailEmpty title="It no longer waits." />,
};
const read = { read: readKapiMart, onOpenDocument: fn() };

/**
 * The pane of the review queue, for each kind of item. Every pane has the acts
 * in one bar at its top, the item in its document below, and what is known
 * about it after that. An item that no single place holds says why in one line.
 */
const meta: Meta = {
  title: "Review/Queue panes",
  parameters: { layout: "fullscreen" },
  decorators: [
    (Story) => (
      <div className="h-[760px] overflow-auto rounded-lg border border-border bg-background">
        <Story />
      </div>
    ),
  ],
};

export default meta;

const dark = { globals: { theme: "dark" } };

function story(pane: ReactNode, overrides: Partial<MockAdapter> = {}, blocks = [waitingBlock()]) {
  return {
    render: () => <>{pane}</>,
    decorators: [createProvidersDecorator(blocks, overrides)],
  } satisfies StoryObj;
}

const translation = (entry: QueueEntry = { ...translationEntry, place: waitingPlace }) => (
  <TranslationDetail
    {...acts}
    read={readWaiting}
    onOpenDocument={fn()}
    entry={entry}
    project={sampleProject}
    stream="main"
  />
);

/** A translation that passes every check, in its document. */
export const Translation: StoryObj = story(translation(), {
  blockEvidence: { b1: { term_compliance: "compliant", voice_score: 94, voice_bar: 90 } },
});

export const TranslationDark: StoryObj = { ...dark, name: "Translation (dark)", ...Translation };

/** A translation below its voice score, with an error a check reports. */
export const TranslationFails: StoryObj = story(translation(), {
  blockEvidence: { b1: { term_compliance: "compliant", voice_score: 62, voice_bar: 90 } },
  runCheck: async () => [
    {
      type: "terminology",
      severity: "error",
      message: "Uses a forbidden rendering.",
      original_text: "mot de passe",
      suggestion: "code secret",
      position: { kind: "range", start: { run: 0, offset: 20 }, end: { run: 0, offset: 32 } },
    },
  ],
});

/** Nothing scored it for its voice, and the header says so. */
export const TranslationNotChecked: StoryObj = story(translation(), {
  blockEvidence: { b1: { term_compliance: "compliant", voice_bar: 90 } },
});

/**
 * No document holds it, so its two texts stand side by side. Nothing else is
 * known about it, and it reads from the right.
 */
export const TranslationBare: StoryObj = story(
  translation({ ...translationEntry, id: "b1::ar", locale: "ar" }),
  { getReviewContext: async () => emptyReviewContext("b1", "auth.json", "ar") },
  [waitingBlock({ targets: { ar: { text: "أعد تعيين كلمة المرور", status: "translated" } } })],
);

/** The reader may not review this language. */
export const TranslationNotAllowed: StoryObj = story(translation(), {
  getCallerPermissions: async () => ({
    permissions: ["view_content", "translate"],
    languages: [],
  }),
});

const source = (entry = sourceEntry) => (
  <SourceDetail {...acts} {...read} entry={entry} project={sampleProject} />
);

/** A proposed wording of the source, beside the wording it replaces. */
export const SourceText: StoryObj = story(source({ ...sourceEntry, place: shopPlace }), {
  sourceProposals: [sampleProposal],
});

const wrote = (source: string) => [waitingBlock({ source, source_runs: [{ text: source }] })];

/** The text is another one now, so the proposal can only be rejected. */
export const SourceTextChanged: StoryObj = story(
  source({ ...sourceEntry, outdated: "changed", place: shopPlace }),
  { sourceProposals: [{ ...sampleProposal, outdated: "changed" }] },
  wrote("Pick a colour"),
);

/** Somebody wrote the wording already, so there is nothing to approve. */
export const SourceTextWritten: StoryObj = story(
  source({ ...sourceEntry, outdated: "written", place: shopPlace }),
  { sourceProposals: [{ ...sampleProposal, outdated: "written" }] },
  wrote("Color picker"),
);

/** The document no longer has the text. */
export const SourceTextGone: StoryObj = story(
  source({ ...sourceEntry, outdated: "gone", place: shopPlace }),
  { sourceProposals: [{ ...sampleProposal, outdated: "gone" }] },
  [],
);

/** A proposed wording that changes a number and leaves out a date. */
export const SourceTextWithNumbers: StoryObj = story(source({ ...sourceEntry, place: shopPlace }), {
  sourceProposals: [
    {
      ...sampleProposal,
      original_source: "Ready in 40 seconds, from 12 January 2027.",
      proposed_source: "Done in 30 seconds.",
      changed_values: [
        { kind: "number", was: "40 seconds", now: "30 seconds" },
        { kind: "date", was: "12 January 2027" },
      ],
    },
  ],
});

/** A text that a push sent and that waits before it is translated. */
export const SourceApproval: StoryObj = story(source(), {
  sourceProposals: [
    { ...sampleProposal, kind: "approve", proposed_source: "", source_revision: "r:01" },
  ],
});

const conflict = (of = conflictTexts) => (
  <ConflictDetail
    {...acts}
    read={readConflict(of)}
    onOpenDocument={fn()}
    entry={conflictEntry(of)}
    project={sampleProject}
  />
);

/** A text that changed in Bowrain and in its file. What differs is marked in both. */
export const Conflict: StoryObj = story(conflict());

export const ConflictDark: StoryObj = { ...dark, name: "Conflict (dark)", ...Conflict };

/** The texts name other variables, and the same words lead to another page. */
export const ConflictCodes: StoryObj = story(conflict(conflictWithCodes));

export const ConflictCodesDark: StoryObj = {
  ...dark,
  name: "Conflict Codes (dark)",
  ...ConflictCodes,
};

/** A long text that differs in a few words. */
export const ConflictLong: StoryObj = story(conflict(conflictLong));

/** The file no longer has the text. What removing it does stands under the button. */
export const ConflictRemoved: StoryObj = story(conflict(conflictRemoved));

export const ConflictRemovedDark: StoryObj = {
  ...dark,
  name: "Conflict Removed (dark)",
  ...ConflictRemoved,
};

const change = (over = {}) => (
  <ChangeDetail
    {...acts}
    entry={{ ...changeEntry, ...over }}
    readIn={() => readKapiMart}
    onOpenDocumentIn={fn()}
  />
);

/** A change to the terms: what it does, and the texts it affects. */
export const Change: StoryObj = story(change(), { getChangeset: async () => sampleChange });

export const ChangeDark: StoryObj = { ...dark, name: "Change (dark)", ...Change };

/** The reader wrote it, so another member decides it. */
export const ChangeOwn: StoryObj = story(change({ own: true }), {
  getChangeset: async () => sampleChange,
});

/** Approved, and applied by a member who may. */
export const ChangeApproved: StoryObj = story(change(), {
  getChangeset: async () => ({ ...sampleChange, status: "approved" as const }),
});

/** The queue lists it for a guest who may not read the workspace. */
export const ChangeNotAllowed: StoryObj = story(change(), {
  getChangeset: async () => {
    throw new ApiError({ message: "forbidden", status: 403, bodyText: "" });
  },
});

const term = (
  <TermDetail {...acts} {...read} entry={termEntry} item={termItem} projectId="p1" stream="main" />
);

/** A translation of a term, and where the project writes the term. */
export const Term: StoryObj = story(term, {
  contextCards: [termCard],
  contextUses: { blocks: 12, places: [shopPlace, ...morePlaces], complete: false },
});

/** The reader wrote it, so another member keeps it. */
export const TermOwn: StoryObj = story(term, {
  contextCards: [{ ...termCard, actions: ["reject"], keep_refused: "own_work" }],
  contextUses: { blocks: 0, places: [], complete: true },
});

/** Two members who may not decide it have suggested a term. */
export const TranslationSuggested: StoryObj = story(term, {
  contextCards: [
    {
      ...termCard,
      translation: {
        ...termCard.translation!,
        suggested: [
          { by: "Mai Berg", text: "sporing", forms: ["sporingen"], at: "2026-12-24T10:00:00Z" },
          { by: "", text: "sporingsside", at: "2026-12-24T11:00:00Z" },
        ],
      },
    },
  ],
  contextUses: { blocks: 12, places: [shopPlace, ...morePlaces], complete: false },
});

/** The term applies in projects where the reader decides none, and they have suggested one. */
export const TranslationSuggestedByReader: StoryObj = story(term, {
  contextCards: [
    {
      ...termCard,
      actions: ["later"],
      keep_refused: "suggested",
      translation: {
        ...termCard.translation!,
        suggested: [
          {
            by: "Mai Berg",
            mine: true,
            text: "sporing",
            forms: ["sporingen"],
            at: "2026-12-24T10:00:00Z",
          },
        ],
      },
    },
  ],
  contextUses: { blocks: 12, places: [shopPlace, ...morePlaces], complete: false },
});

/** A change to a term, from a member who may not write the terms. */
export const TermSuggested: StoryObj = story(
  <TermDetail
    {...acts}
    {...read}
    entry={suggestedTermEntry}
    item={suggestedTermCard.item}
    projectId="p1"
    stream="main"
  />,
  {
    contextCards: [suggestedTermCard],
    contextUses: { blocks: 2, places: [shopPlace], complete: true },
  },
);

/** A suggestion that removes terms and changes links between others. */
export const TermsRemoved: StoryObj = story(
  <TermDetail
    {...acts}
    {...read}
    entry={removedTermsEntry}
    item={removedTermsCard.item}
    projectId="p1"
    stream="main"
  />,
  {
    contextCards: [removedTermsCard],
    contextUses: { blocks: 2, places: [shopPlace], complete: true },
  },
);

/** The reader manages the terms of this project, and not of the others the term applies in. */
export const TermAlsoElsewhere: StoryObj = story(
  <TermDetail
    {...acts}
    {...read}
    entry={suggestedTermEntry}
    item={elsewhereTermCard.item}
    projectId="p1"
    stream="main"
  />,
  {
    contextCards: [elsewhereTermCard],
    contextUses: { blocks: 2, places: [shopPlace], complete: true },
  },
);

/** A suggestion that would replace a term of another project offers no Keep. */
export const TermOfAnotherProject: StoryObj = story(
  <TermDetail
    {...acts}
    {...read}
    entry={otherProjectTermEntry}
    item={otherProjectTermCard.item}
    projectId="p1"
    stream="main"
  />,
  {
    contextCards: [otherProjectTermCard],
    contextUses: { blocks: 2, places: [shopPlace], complete: true },
  },
);

const correction = (scope?: { projectId: string; stream: string }) => (
  <CorrectionDetail
    {...acts}
    {...read}
    entry={correctionEntry}
    correction={sampleCorrection}
    scope={scope}
  />
);

/** A word rule that corrections suggest, and where the project writes the word. */
export const WordRule: StoryObj = story(correction({ projectId: "p1", stream: "main" }), {
  contextUses: { blocks: 2, places: [shopPlace], complete: true },
});

/** The rule holds in the whole workspace, and no project is picked. */
export const WordRuleNoProject: StoryObj = story(correction());
