// The sample the front page opens: a Word document of the KapiMart sample, and
// the words its team keeps to. The document says "seller" and "the Portal" in a
// few places, so opening it shows real findings. The excerpt is its first page
// in brief, drawn before anything loads.

import type { Word } from "./words";

export const SAMPLE_FILE = "kapimart-partner-handbook.docx";

export const SAMPLE_WORDS: readonly Word[] = [
  { use: ["partner", "partners"], avoid: ["seller", "sellers"] },
  { use: ["Partner Portal"], avoid: ["Portal"] },
  { use: ["payout", "payouts"], avoid: [] },
];

export interface ExcerptLine {
  text: string;
  /** The words of the line to mark, in order, and as what. */
  marks: readonly { text: string; as: "term" | "word" }[];
}

export const SAMPLE_EXCERPT = {
  title: "KapiMart Partner Handbook",
  lines: [
    {
      text: "Everything a new marketplace seller needs in the first ninety days",
      marks: [{ text: "seller", as: "word" }],
    },
    {
      text: "Payouts are made in euros to the account on file.",
      marks: [{ text: "Payouts", as: "term" }],
    },
    {
      text: "Create your Seller Account in the Partner Portal and verify your business identity.",
      marks: [
        { text: "Seller", as: "word" },
        { text: "Partner Portal", as: "term" },
      ],
    },
  ] satisfies ExcerptLine[],
};
