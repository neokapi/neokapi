import {
  catalogLanguageName,
  contextRefusedText,
  entryOf,
  feedKindLabel,
  kindLabel,
  lensToneLabel,
  measureLabel,
  opKindUnansweredLabel,
  personName,
  termsOpLabel,
  unitLabel,
} from "../lib/labels";

// The server sends these values; a name that Object.prototype carries must
// read like any other value the app does not know.
const PROTOTYPE_NAMES = ["constructor", "__proto__", "toString", "hasOwnProperty"];

describe("labels for server values", () => {
  it("finds only a table's own entries", () => {
    const table = { a: 1 };
    expect(entryOf(table, "a")).toBe(1);
    for (const name of PROTOTYPE_NAMES) expect(entryOf(table, name)).toBeUndefined();
  });

  it.each(PROTOTYPE_NAMES)("treats %s as an unknown value", (name) => {
    expect(kindLabel(name)).toBe(name);
    expect(measureLabel(name, 3)).toBe("3");
    expect(unitLabel(name, 3, "en")).toBe("3");
    expect(termsOpLabel(name, 3)).toBeUndefined();
    expect(contextRefusedText(name)).toBeUndefined();
    expect(feedKindLabel(name)).toBe("Change");
    expect(catalogLanguageName(name)).toBeUndefined();
    expect(lensToneLabel("terms", name)).toBeUndefined();
    expect(lensToneLabel(name, "alert")).toBeUndefined();
    expect(opKindUnansweredLabel(name)).toBe(name);
  });

  it("still words the values it knows", () => {
    expect(kindLabel("concept")).toBe("Term");
    expect(unitLabel("blocks", 3, "en")).toBe("3 blocks");
    expect(catalogLanguageName("nb-NO")).toBe("Norwegian Bokmål");
  });

  it("words each tone of a lens map's key", () => {
    expect(lensToneLabel("terms", "alert")).toBe("Breaks");
    expect(lensToneLabel("voices", "alert")).toBe("Findings or failing tone");
    expect(lensToneLabel("people", "alert")).toBeUndefined();
    expect(lensToneLabel("people", "attention")).toBe("Waiting or suggested");
    expect(lensToneLabel("terms", "unanswered")).toBe("Not available");
  });

  it("words a kind of change the server could not count as a sentence of its own", () => {
    expect(opKindUnansweredLabel("push")).toBe("Pushes: not available");
    expect(opKindUnansweredLabel("rule")).toBe("Rule changes: not available");
  });
});

describe("the name of a person", () => {
  it("is as the server sent it, and a deleted account is a former member", () => {
    expect(personName("Ada")).toBe("Ada");
    expect(personName("Former member")).toBe("Former member");
    expect(personName(undefined)).toBeUndefined();
  });
});
