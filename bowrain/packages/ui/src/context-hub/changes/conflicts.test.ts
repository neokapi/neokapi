import { describe, it, expect } from "vite-plus/test";
import { apiErrorFromResponse } from "../../errors/ApiError";
import { mergeConflicts } from "./conflicts";

describe("mergeConflicts", () => {
  it("reads the conflicts a refused merge names", () => {
    const conflict = {
      seq: 2,
      concept_id: "c-checkout",
      reason: "op authored against revision 4 but concept is at revision 5",
    };
    const body = JSON.stringify({ error: "stale-draft conflicts", conflicts: [conflict] });
    expect(mergeConflicts(apiErrorFromResponse(409, body))).toEqual([conflict]);
  });

  it("is empty for any other error", () => {
    const refused = '{"error":"governed change-set requires an approval from someone else"}';
    expect(mergeConflicts(apiErrorFromResponse(409, refused))).toEqual([]);
    expect(mergeConflicts(new Error("network unreachable"))).toEqual([]);
  });
});
