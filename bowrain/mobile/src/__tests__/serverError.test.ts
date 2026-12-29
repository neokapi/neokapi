import { readFileSync } from "node:fs";
import { basename } from "node:path";
import { ApiError } from "@neokapi/bowrain-client";

import { errorText, ownErrorText } from "../lib/serverError";
import purchaseCodes from "./purchaseCodes.json";
import { sourceFiles } from "./sources";

/** Words of a purchase, which no text of the app has (App Store Review Guidelines 3.1.1(a)). */
const PURCHASE =
  /\b(to subscribe|subscribe (in|on|under)|subscriptions?|invoices?|billing|pay|pays|paid|payments?|buy|purchases?|upgrade|seats?|prices?)\b/i;

const sentence = "The owner can subscribe under Settings, Billing.";

describe("the text of a server error", () => {
  it.each(purchaseCodes)("has a sentence of the app and no way to buy: %s", (code) => {
    // The server puts the code in `error`, or in `code` beside the sentence.
    const byName = new ApiError(403, code, { error: code, message: sentence });
    const byCode = new ApiError(403, sentence, { error: sentence, message: sentence, code });
    const inResult = { code, message: sentence };
    for (const error of [byName, byCode, inResult]) {
      expect(ownErrorText(error)).toBeTruthy();
      expect(errorText(error)).toBe(ownErrorText(byName));
      expect(errorText(error)).not.toMatch(PURCHASE);
    }
  });

  it("has the day of the next credits when the server sends one", () => {
    const body = { error: "credits_exhausted", message: sentence, can_buy: true };
    const text = (more: object) => errorText(new ApiError(429, body.error, { ...body, ...more }));
    expect(text({})).toBe("This workspace has no AI credits left.");
    expect(text({ resets_at: "soon" })).toBe("This workspace has no AI credits left.");
    const dated = text({ resets_at: "2027-02-28T12:00:00Z" });
    expect(dated).toMatch(
      /^This workspace has no AI credits left\. The next ones come on \D*28\D*\.$/,
    );
    expect(dated).not.toMatch(PURCHASE);
  });

  it("is the server's sentence for any other error", () => {
    const body = { error: "insufficient permissions", message: "Ask an admin for access." };
    expect(errorText(new ApiError(403, body.error, body))).toBe(body.message);
    expect(errorText(new ApiError(502, "request failed with status 502", null))).toBe(
      "request failed with status 502",
    );
    expect(errorText({ code: "not_permitted", message: "you may not reject it" })).toBe(
      "you may not reject it",
    );
    expect(errorText(new Error("fetch failed"))).toBe("fetch failed");
    expect(errorText(undefined)).toBeUndefined();
    expect(
      ownErrorText(new ApiError(400, "constructor", { error: "constructor" })),
    ).toBeUndefined();
  });

  const code = sourceFiles().map((path) => ({
    name: basename(path),
    text: readFileSync(path, "utf8").replace(/\/\*[\s\S]*?\*\/|(^|\s)\/\/.*/g, ""),
  }));

  it("comes from errorText on every screen", () => {
    const direct = code.filter((f) => /\b(e|err|error)\??\.message\b/.test(f.text));
    expect(direct.map((f) => f.name)).toEqual([]);
  });

  it("is the only text about a plan: no text of the app leads to a purchase", () => {
    expect(code.filter((f) => PURCHASE.test(f.text)).map((f) => f.name)).toEqual([]);
    expect("The owner can subscribe in Bowrain on the web.").toMatch(PURCHASE);
  });
});
