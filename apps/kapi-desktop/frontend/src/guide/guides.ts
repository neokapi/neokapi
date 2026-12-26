// The guided tours Kapi Desktop offers from Help, the Overview's first steps
// and the home's Get started card. Each step points at an element by its
// data-slot; guides.test.ts checks that every selector names a slot the
// frontend draws.

import { t } from "@neokapi/i18n-react/runtime";
import type { Guide } from "@neokapi/ui-primitives";
import type { Place } from "../lib/places";

/** The tour ids, for the places that start one. */
export const GUIDE_IDS = {
  project: "project-tour",
  decide: "decide-tour",
  check: "check-tour",
  languages: "languages-tour",
  assistant: "assistant-tour",
} as const;

/** What a tour can do in the app around it. */
export interface GuideNavigation {
  /** Open a page of the project in front, by its address ("home:overview", "review", …). */
  navigate: (view: string) => void;
  /** A project tab is open. */
  hasProject: () => boolean;
}

/** A selector for one data-slot. */
export const slot = (name: string) => `[data-slot="${name}"]`;

/** A selector for the rail's entry for one place. */
export const railItem = (place: Place) => `[data-slot="sidebar-item"][data-view="${place}"]`;

/** How long a step waits for a page that reads from the backend, in ms. */
const PAGE_WAIT = 8000;

/** Open the first of the listed documents, unless one is already open. */
function openFirstFile(): void {
  if (document.querySelector(slot("document-page"))) return;
  document.querySelector<HTMLElement>(slot("overview-file-open"))?.click();
}

/** Every tour, built with the app's navigation so a step can open its page. */
export function buildGuides({ navigate, hasProject }: GuideNavigation): Guide[] {
  const needsProject = () =>
    hasProject()
      ? ({ ok: true } as const)
      : ({
          ok: false,
          reason: t("Open a project first.", "why a guided tour cannot start"),
        } as const);

  return [
    {
      id: GUIDE_IDS.project,
      title: t("Find your way around a project", "a guided tour"),
      summary: t("What needs you, what changed, and the places on the left.", "a guided tour"),
      available: needsProject,
      topic: "overview",
      steps: [
        {
          id: "needs-you",
          target: slot("needs-you"),
          // A sample that was just created takes a moment to open.
          waitFor: 20000,
          before: () => navigate("home:overview"),
          placement: "bottom",
          title: t("What needs you", "tour step title"),
          body: t(
            "A project opens on **Home**. **Needs you** shows what you have to decide, such as suggested rules and translations. Click a row to open it in **Review**.",
            "tour step",
          ),
        },
        {
          id: "steps",
          target: slot("overview-steps"),
          placement: "bottom",
          title: t("First steps", "tour step title"),
          body: t(
            "Follow these steps to set up a new project. Click a step to open its page. Each step you have done gets a check mark.",
            "tour step",
          ),
        },
        {
          id: "changed",
          target: slot("what-changed"),
          placement: "top",
          title: t("What changed", "tour step title"),
          body: t(
            "**What changed** shows the latest work of your assistants and the people on the project. Click an entry to open it.",
            "tour step",
          ),
        },
        {
          id: "counts",
          target: slot("overview-counts"),
          placement: "left",
          title: t("Files and findings", "tour step title"),
          body: t(
            "Here you see how many files the project has and how many findings the last check reported. Click a number to see the list.",
            "tour step",
          ),
        },
        {
          id: "review",
          target: railItem("review"),
          placement: "right",
          title: t("Review", "tour step title"),
          body: t("In **Review** you answer suggestions and approve translations.", "tour step"),
        },
        {
          id: "content",
          target: railItem("content"),
          placement: "right",
          title: t("Content", "tour step title"),
          body: t(
            "In **Content** you read the project's documents and see what the checks found. You also see what is left to translate.",
            "tour step",
          ),
        },
        {
          id: "context",
          target: railItem("context"),
          placement: "right",
          title: t("Context", "tour step title"),
          body: t(
            "In **Context** you find the project's terms, rules, voice and content memory.",
            "tour step",
          ),
        },
        {
          id: "settings",
          target: railItem("settings"),
          placement: "right",
          title: t("Settings", "tour step title"),
          body: t(
            "In **Settings** you set up languages, files, assistants, flows and sharing. **App settings** opens the settings of Kapi itself.",
            "tour step",
          ),
        },
        {
          id: "help",
          target: slot("sidebar-help"),
          placement: "right",
          title: t("Help", "tour step title"),
          body: t(
            "Click **Help** at any time to start another tour or read about a part of the app.",
            "tour step",
          ),
        },
      ],
    },
    {
      id: GUIDE_IDS.decide,
      title: t("Decide what becomes a rule", "a guided tour"),
      summary: t("Answer a suggestion with Keep or Not a rule.", "a guided tour"),
      available: needsProject,
      topic: "decide",
      steps: [
        {
          id: "list",
          target: slot("review-item"),
          waitFor: PAGE_WAIT,
          before: () => navigate("review:suggestions"),
          placement: "right",
          title: t("One row per suggestion", "tour step title"),
          body: t(
            "Each row is a suggestion, such as a name spelled in two ways or a word to avoid. Click a row to see its question.",
            "tour step",
          ),
        },
        {
          id: "question",
          target: slot("decide-question"),
          placement: "right",
          title: t("The question", "tour step title"),
          body: t(
            "Each suggestion has one question. If there are several options, choose the one your project uses.",
            "tour step",
          ),
        },
        {
          id: "consequence",
          target: slot("decide-consequence"),
          optional: true,
          waitFor: 1500,
          placement: "bottom",
          title: t("What keeping it does", "tour step title"),
          body: t("Here you see what changes if you keep the option you chose.", "tour step"),
        },
        {
          id: "evidence",
          target: slot("decide-evidence"),
          optional: true,
          waitFor: 1500,
          placement: "top",
          title: t("Seen in", "tour step title"),
          body: t(
            "**Seen in** shows the sentence the suggestion came from, its file, and who recorded it.",
            "tour step",
          ),
        },
        {
          id: "answer",
          target: slot("decide-actions"),
          placement: "top",
          title: t("Keep or Not a rule", "tour step title"),
          body: t(
            "**Keep** (`a`) makes it a rule of the project. **Not a rule** (`r`) removes it. **Later** (`l`) leaves it for another time. After you answer, the next question opens.",
            "tour step",
          ),
        },
      ],
    },
    {
      id: GUIDE_IDS.check,
      title: t("Check the files and fix a finding", "a guided tour"),
      summary: t("Run the checks, open a document and fix what failed.", "a guided tour"),
      available: needsProject,
      topic: "checks",
      steps: [
        {
          id: "run",
          target: slot("overview-run"),
          waitFor: PAGE_WAIT,
          before: () => navigate("home:overview"),
          placement: "bottom",
          title: t("Run on everything", "tour step title"),
          body: t(
            "**Run on everything** checks every file against the project's rules. The numbers on this page update when it is done.",
            "tour step",
          ),
        },
        {
          id: "findings",
          target: `${slot("overview-counts")} > ${slot("stat")}:last-child`,
          placement: "left",
          title: t("Findings", "tour step title"),
          body: t(
            "This is how many findings the last check reported. Click it to see them all in one list.",
            "tour step",
          ),
        },
        {
          id: "open-file",
          target: slot("overview-file-open"),
          waitFor: PAGE_WAIT,
          before: () => navigate("content:documents"),
          placement: "bottom",
          advanceOn: "target",
          title: t("Open a file", "tour step title"),
          body: t(
            "**Content** lists the documents. Those with the most findings come first. Click one to read it, or click Next to open the first one.",
            "tour step",
          ),
        },
        {
          id: "finding",
          // Every mark in an original is a finding, of whichever kind of rule.
          target: `${slot("document-page")} [data-passage-mark]`,
          optional: true,
          waitFor: PAGE_WAIT,
          before: openFirstFile,
          placement: "bottom",
          title: t("A finding", "tour step title"),
          body: t(
            "This is the document. The words of each finding are underlined. Click them to see what failed.",
            "tour step",
          ),
        },
        {
          id: "fix",
          target: `${slot("document-page")} [data-passage-fix="open"] button`,
          optional: true,
          waitFor: 1500,
          placement: "left",
          title: t("Fix", "tour step title"),
          body: t(
            "You see **Fix** when the rule has a replacement. Click it to write the replacement into the file. The page then shows the new text.",
            "tour step",
          ),
        },
      ],
    },
    {
      id: GUIDE_IDS.languages,
      title: t("Translate into another language", "a guided tour"),
      summary: t("Add a language, see what a run would do, and translate it.", "a guided tour"),
      available: needsProject,
      topic: "languages",
      steps: [
        {
          id: "translate-into",
          target: slot("languages-section"),
          waitFor: PAGE_WAIT,
          before: () => navigate("settings:general"),
          placement: "bottom",
          title: t("Translate into", "tour step title"),
          body: t(
            "Add languages under **Translate into**. **Source language** is the language your files are written in. Then click **Save Changes** at the bottom of the window.",
            "tour step",
          ),
        },
        {
          id: "standing",
          target: slot("language-standing"),
          waitFor: PAGE_WAIT,
          before: () => navigate("content:languages"),
          placement: "bottom",
          title: t("What is left to translate", "tour step title"),
          body: t(
            "Here you see how many blocks are left to translate and how many translations wait for review, in all your languages.",
            "tour step",
          ),
        },
        {
          id: "plan",
          target: slot("hero-plan"),
          placement: "bottom",
          title: t("Plan…", "tour step title"),
          body: t(
            "**Plan…** shows what will be translated in each language. Nothing is written until you click **Translate**.",
            "tour step",
          ),
        },
        {
          id: "bring-up-to-date",
          target: slot("hero-bring-up-to-date"),
          // The run button is there only when the run has work.
          optional: true,
          placement: "bottom",
          title: t("Translate", "tour step title"),
          body: t(
            "The button shows how much there is to do, such as **Translate 12 blocks**. Click it to reuse earlier translations and translate the rest. Translations that need a person wait in **Review**. The run opens in its own view.",
            "tour step",
          ),
        },
      ],
    },
    {
      id: GUIDE_IDS.assistant,
      title: t("Connect an assistant", "a guided tour"),
      summary: t(
        "Connect Claude Code or another assistant, and see what it records.",
        "a guided tour",
      ),
      available: needsProject,
      topic: "assistants",
      steps: [
        {
          id: "hosts",
          target: slot("assistants-hosts"),
          waitFor: PAGE_WAIT,
          before: () => navigate("settings:assistants"),
          placement: "bottom",
          title: t("Assistants", "tour step title"),
          body: t(
            "These are the assistants you can connect, such as Claude Code or Cursor. A connected one is marked **Connected**.",
            "tour step",
          ),
        },
        {
          id: "connect",
          target: slot("assistant-host-connect"),
          placement: "left",
          title: t("Connect", "tour step title"),
          body: t(
            "Click **Connect** to write the files this assistant reads. `kapi connect` writes the same files. The assistant then reads the project's rules each time it starts.",
            "tour step",
          ),
        },
        {
          id: "reads",
          target: slot("assistants-reads"),
          placement: "bottom",
          title: t("Show what it reads", "tour step title"),
          body: t(
            "Click **Show what it reads** to see the rules files kapi writes. `AGENTS.md` and `CLAUDE.md` load them. You can also choose a file and read its full brief.",
            "tour step",
          ),
        },
        {
          id: "sessions",
          target: slot("assistants-sessions"),
          placement: "top",
          title: t("Sessions", "tour step title"),
          body: t(
            "Each row is a session you or an assistant worked in. Suggestions from an assistant wait for you in **Review**.",
            "tour step",
          ),
        },
      ],
    },
  ];
}
