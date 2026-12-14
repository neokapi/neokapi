import {
  catalogLanguageName,
  contextRefusedText,
  entryOf,
  feedKindLabel,
  kindLabel,
  measureLabel,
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
  });

  it("still words the values it knows", () => {
    expect(kindLabel("concept")).toBe("Term");
    expect(unitLabel("blocks", 3, "en")).toBe("3 blocks");
    expect(catalogLanguageName("nb-NO")).toBe("Norwegian Bokmål");
  });
});
