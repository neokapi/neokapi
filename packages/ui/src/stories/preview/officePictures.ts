import type { PassagePicture, PassageUnit, Run } from "@neokapi/contract-types";
import type { LoadedPicture } from "../../components/passage";
import { passage, unit } from "./passages";

/** Documents with pictures, as a passage names them, and an app that reads them. */

const drawing = (width: number, height: number, body: string) =>
  `data:image/svg+xml,${encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}">${body}</svg>`,
  )}`;

const HARBOUR = drawing(
  600,
  360,
  '<rect width="600" height="360" fill="#bfdbfe"/><rect y="210" width="600" height="150" fill="#1d4ed8"/><rect x="60" y="196" width="300" height="18" fill="#78350f"/><path d="M400 210h140l-24 44h-92z" fill="#b91c1c"/><path d="M468 210V90l58 104z" fill="#fff"/>',
);
/** Dark lines on nothing, as a drawing for white paper is. */
const PLAN = drawing(
  400,
  200,
  '<g fill="none" stroke="#111" stroke-width="4"><path d="M20 180V40h260v140M20 110h260M150 40v140"/><circle cx="340" cy="60" r="28"/><path d="M340 40v40M320 60h40"/></g>',
);
const BUOY = drawing(
  32,
  32,
  '<circle cx="16" cy="16" r="14" fill="#dc2626"/><circle cx="16" cy="16" r="6" fill="#fff"/>',
);

const FILES: Record<string, LoadedPicture> = {
  "media/harbour.png": { url: HARBOUR },
  "media/plan.png": { url: PLAN },
  "media/buoy.png": { url: BUOY },
  "media/chart.wmf": { withheld: "kind" },
  "media/aerial.png": { withheld: "size" },
  "media/torn.png": { withheld: "failed" },
};

/** Answers for the pictures of these documents, as an app with the files does. */
export const loadFromFile = (_doc: string, id: string): Promise<LoadedPicture> =>
  Promise.resolve(FILES[id] ?? { withheld: "failed" });

/** Answers for none, so that a picture stays as it is before it is read. */
export const neverLoads = (): Promise<LoadedPicture> => new Promise(() => {});

const picture = (over: Partial<PassagePicture>): PassagePicture => ({ at: "below", ...over });

const inText = (code: string): Run => ({
  ph: { id: code, type: "media:image", equiv: "img", data: "" },
});

const DOC = "guides/harbour.docx";
const at = (block: string) => ({ doc: DOC, block });
const word = (units: PassageUnit[], block = "p1", edition?: string) =>
  passage({
    ref: { ...at(block), ...(edition ? { edition } : {}) },
    document: { doc: DOC, title: "Harbour guide", format: "openxml", language: "en" },
    container: { kind: "section", title: "Arriving", more_before: false, more_after: false },
    units,
  });

const heading = unit("h1", "heading", "Arriving by boat", { level: 2 }, DOC);

/** A paragraph with a small picture in it, a picture with a caption, and one on its own. */
export const guideWithPictures = word([
  heading,
  unit(
    "p1",
    "paragraph",
    [{ text: "Keep the red buoy " }, inText("c1"), { text: " to your left and slow down." }],
    {
      pictures: [
        picture({
          id: "media/buoy.png",
          at: "in_text",
          code: "c1",
          text: "Buoy",
          width: 18,
          height: 18,
        }),
        picture({
          id: "media/harbour.png",
          text: "The north pier at low tide",
          captioned: true,
          width: 600,
          height: 360,
        }),
      ],
    },
    DOC,
  ),
  unit("cap", "caption", "The north pier at low tide", { fixed: true }, DOC),
  unit(
    "p2",
    "paragraph",
    "The plan shows the berths for guests.",
    {
      pictures: [
        picture({
          id: "media/plan.png",
          text: "A plan of the guest berths",
          width: 400,
          height: 200,
        }),
      ],
    },
    DOC,
  ),
]);

const NB: [PassageUnit, Run[]][] = [
  [heading, [{ text: "Komme med båt" }]],
  [
    guideWithPictures.units[1]!,
    [{ text: "Hold den røde bøyen " }, inText("c1"), { text: " til venstre, og sakk farten." }],
  ],
];

/** The same place in Norwegian, with the English under it. */
export const guideTranslated = word(
  NB.map(([u, runs]) => ({ ...u, edition: { runs, status: "translated" } })),
  "p1",
  "nb",
);

/** Every reason for a picture that isn't drawn. */
export const picturesNotShown = word([
  heading,
  unit(
    "p1",
    "paragraph",
    "The office sends a chart each spring.",
    {
      pictures: [
        picture({
          linked: true,
          text: "The harbour from the air",
          width: 360,
          height: 200,
        }),
        picture({
          id: "media/chart.wmf",
          text: "Visitors for each month",
          width: 360,
          height: 160,
        }),
        picture({ id: "media/aerial.png", text: "All berths", width: 360, height: 160 }),
        picture({ id: "media/torn.png", width: 360, height: 160 }),
        picture({ id: "media/chart.wmf", text: "Flag", width: 40, height: 28 }),
        picture({ linked: true, text: "A picture with no size" }),
      ],
    },
    DOC,
  ),
]);

const DECK = "slides/season.pptx";

/** Slides: a picture beside a text, a cropped one, and a slide with a picture and no text. */
export const slidesWithPictures = passage({
  ref: { doc: DECK, block: "s2" },
  document: { doc: DECK, title: "The season", format: "openxml", language: "en" },
  container: { kind: "document", title: "The season", more_before: false, more_after: false },
  units: [
    unit(
      "s1",
      "heading",
      "The season in pictures",
      {
        level: 1,
        pictures: [picture({ id: "media/harbour.png", width: 480, height: 288 })],
      },
      DECK,
    ),
    unit(
      "s2",
      "paragraph",
      "Forty boats came in May.",
      {
        pictures: [
          picture({
            id: "media/harbour.png",
            text: "A boat at anchor",
            width: 220,
            height: 220,
            crop: { left: 0.6, top: 0.2, right: 0.05, bottom: 0.21 },
          }),
          picture({ id: "media/plan.png", slide: 3, width: 400, height: 200 }),
          picture({ id: "media/buoy.png", slide: 3, width: 64, height: 64 }),
        ],
      },
      DECK,
    ),
  ],
});

const BOOK = "plans/berths.xlsx";
const cell = (row: number, column: number) => ({ table: "Berths", row, column });

/** A sheet with a picture in a cell that has no text. */
export const sheetWithPictures = passage({
  ref: { doc: BOOK, block: "Berths:2:1" },
  document: { doc: BOOK, title: "berths.xlsx", format: "openxml", language: "en" },
  container: { kind: "table", title: "Berths", more_before: false, more_after: false },
  units: [
    unit("Berths:1:1", "cell", "Berth", { cell: { ...cell(1, 1), header: true } }, BOOK),
    unit(
      "Berths:1:2",
      "cell",
      "Seen from the sea",
      { cell: { ...cell(1, 2), header: true } },
      BOOK,
    ),
    unit(
      "Berths:2:1",
      "cell",
      "North pier",
      {
        cell: cell(2, 1),
        pictures: [
          picture({
            id: "media/harbour.png",
            text: "The north pier",
            row: 2,
            column: 2,
            width: 600,
            height: 360,
          }),
        ],
      },
      BOOK,
    ),
    unit("Berths:3:1", "cell", "South pier", { cell: cell(3, 1) }, BOOK),
  ],
});
