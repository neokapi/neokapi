import { describe, expect, it } from "vite-plus/test";

import { wordingDecision, wordingForms, type WordingEdit } from "../src/index.ts";

const alert = { proposed: "varsel", forms: ["varsler", "varselet"] };

describe("a proposed wording as a reader edits it", () => {
  const cases: {
    name: string;
    edit?: WordingEdit;
    shows: string[];
    sends: ReturnType<typeof wordingDecision>;
  }[] = [
    { name: "as proposed", shows: alert.forms, sends: {} },
    { name: "opened and left", edit: { text: " varsel " }, shows: alert.forms, sends: {} },
    { name: "in other words", edit: { text: "melding" }, shows: [], sends: { text: "melding" } },
    {
      name: "without one form",
      edit: { text: "varsel", forms: ["varsler"] },
      shows: ["varsler"],
      sends: { forms: ["varsler"] },
    },
    { name: "without forms", edit: { text: "varsel", forms: [] }, shows: [], sends: { forms: [] } },
    {
      name: "with a form added and left empty",
      edit: { text: "varsel", forms: [...alert.forms, " "] },
      shows: [...alert.forms, " "],
      sends: {},
    },
    {
      name: "in other words, with forms of their own",
      edit: { text: "melding", forms: ["meldinger "] },
      shows: ["meldinger "],
      sends: { text: "melding", forms: ["meldinger"] },
    },
    { name: "with the term emptied", edit: { text: " " }, shows: [], sends: {} },
  ];
  for (const c of cases) {
    it(c.name, () => {
      expect(wordingForms(alert, c.edit)).toEqual(c.shows);
      expect(wordingDecision(alert, c.edit)).toEqual(c.sends);
    });
  }
});
