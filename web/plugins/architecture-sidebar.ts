import { posix } from "node:path";
import type { Options } from "@docusaurus/plugin-content-docs";

/**
 * The Architecture section's menu: the areas, the decisions of each, and under
 * a decision the implementation notes that name it in their front matter
 * (`architecture:`). A new decision or note is in the menu as soon as its file
 * exists; sidebars.ts lists none of them.
 */

export const DECISIONS = "contribute/architecture";
export const NOTES = "contribute/implementation";

type Generator = NonNullable<Options["sidebarItemsGenerator"]>;
type Args = Parameters<Generator>[0];
export type Doc = Args["docs"][number];
type Items = Awaited<ReturnType<Generator>>;
type Item = Items[number];

/**
 * The page's file under the docs directory. `source` has it too, but names the
 * translated file for a page that has one, which lies in another directory.
 */
const file = (doc: Doc) => posix.join(doc.sourceDirName, posix.basename(doc.source));
const isOverview = (doc: Doc) => posix.basename(doc.source).startsWith("README.");
const inTree = (doc: Doc, tree: string) => file(doc).startsWith(`${tree}/`);
const area = (doc: Doc) => file(doc).slice(`${DECISIONS}/`.length).split("/")[0];

const byPosition = (a: Doc, b: Doc) =>
  (a.sidebarPosition ?? Infinity) - (b.sidebarPosition ?? Infinity) ||
  a.title.localeCompare(b.title);

/** A page's name in the menu, without the packages its title ends in. */
function label(doc: Doc): string {
  const own = doc.frontMatter.sidebar_label;
  return typeof own === "string" ? own : doc.title.replace(/ \([^()]*\)$/, "");
}

/** The files of the decisions a note names, the first being its home. */
function decisionsOf(note: Doc): string[] {
  const named = (note.frontMatter as Record<string, unknown>).architecture;
  if (named === undefined || named === "none") return [];
  return (Array.isArray(named) ? named : [named]).map((path) =>
    posix.join(note.sourceDirName, String(path)),
  );
}

function page(doc: Doc, className?: string): Item {
  return { type: "doc", id: doc.id, label: label(doc), key: doc.id, className };
}

export function architectureItems(docs: Doc[], areas: Args["categoriesMetadata"]): Items {
  const decisions = docs.filter((d) => inTree(d, DECISIONS) && !isOverview(d)).sort(byPosition);
  const notes = docs.filter((d) => inTree(d, NOTES) && !isOverview(d)).sort(byPosition);

  const known = new Set(decisions.map(file));
  for (const note of notes)
    for (const decision of decisionsOf(note))
      if (!known.has(decision))
        throw new Error(`${file(note)}: \`architecture:\` names ${decision}, which is no decision`);

  // A page has one place in a menu, where its breadcrumb and its next page come
  // from. So a note that serves several decisions sits under the first, and the
  // others link to it.
  const notesUnder = (decision: Doc): Items => [
    ...notes
      .filter((note) => decisionsOf(note)[0] === file(decision))
      .map((note) => page(note, "sidebar-note")),
    ...notes
      .filter((note) => decisionsOf(note).indexOf(file(decision)) > 0)
      .map((note): Item => ({
        type: "ref",
        id: note.id,
        label: label(note),
        key: `${decision.id}:${note.id}`,
        className: "sidebar-note",
      })),
  ];

  const decisionItem = (decision: Doc): Item => {
    const items = notesUnder(decision);
    if (items.length === 0) return page(decision);
    return {
      type: "category",
      label: label(decision),
      key: decision.id,
      collapsible: true,
      collapsed: true,
      link: { type: "doc", id: decision.id },
      items,
    };
  };

  const names = [...new Set(decisions.map(area))];
  const about = (name: string) => areas[`${DECISIONS}/${name}`] ?? {};
  const sections = names
    .sort((a, b) => (about(a).position ?? Infinity) - (about(b).position ?? Infinity))
    .map((name): Item => {
      const { label: text = name, key = name } = about(name);
      return {
        type: "category",
        label: text,
        key,
        collapsible: true,
        collapsed: true,
        items: decisions.filter((d) => area(d) === name).map(decisionItem),
      };
    });

  const alone = notes.filter((note) => decisionsOf(note).length === 0);
  return alone.length === 0
    ? sections
    : [
        ...sections,
        {
          type: "category",
          label: "Other notes",
          key: "notes-without-a-decision",
          collapsible: true,
          collapsed: true,
          items: alone.map((note) => page(note, "sidebar-note")),
        },
      ];
}

/** The site's menu generator: this module for the decisions, the default for the rest. */
export const sidebarItemsGenerator: Generator = (args) =>
  args.item.dirName === DECISIONS
    ? architectureItems(args.docs, args.categoriesMetadata)
    : args.defaultSidebarItemsGenerator(args);
