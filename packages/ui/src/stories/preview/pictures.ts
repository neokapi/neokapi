import type { ContentTree, Run } from "../../components/preview/types";

/** Documents whose pictures and media are at an address, for the preview kit. */

const ON_THE_WEB = "https://example.com/seen.png";
const OWN = `data:image/svg+xml,${encodeURIComponent(
  '<svg xmlns="http://www.w3.org/2000/svg" width="120" height="48"><rect width="120" height="48" rx="6" fill="#0f766e"/></svg>',
)}`;

const picture = (id: string, src: string, alt: string): Run => ({
  ph: { id, type: "media:image", equiv: "img", attrs: { src, alt } },
});

const stats = { layers: 0, groups: 0, blocks: 2, data: 0, media: 0, runs: 0 };

/** A page with one picture on the web and one that holds its own bytes. */
export const ofTheWeb = {
  format: "html",
  stats,
  root: [
    {
      kind: "block",
      id: "p1",
      name: "p1",
      type: "paragraph",
      translatable: true,
      source: [{ text: "The harbour opens at six. " }, picture("1", ON_THE_WEB, "Harbour at noon")],
    },
  ],
  render: {
    role: "document",
    children: [
      {
        role: "paragraph",
        runs: [{ text: "The harbour opens at six. " }, picture("1", ON_THE_WEB, "Harbour at noon")],
      },
      { role: "paragraph", runs: [picture("2", OWN, "Harbour flag")] },
    ],
  },
} as unknown as ContentTree;

/** A file that is a picture, a sound or a film, at the address it names. */
export const withMedia = (mimeType: string, uri = "https://example.com/seen"): ContentTree =>
  ({
    format: mimeType.split("/")[0],
    stats: { ...stats, media: 1 },
    root: [{ kind: "media", id: "m1", name: "m1", media: { mimeType, uri } }],
  }) as unknown as ContentTree;
