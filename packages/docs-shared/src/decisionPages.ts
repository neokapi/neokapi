/**
 * An architecture decision and its implementation pages, read from a docs
 * site's menu. The menu holds the pages under their decision, which gives each
 * its breadcrumb, but shows the decisions alone: the pages stand beside the
 * text, under its table of contents.
 */

export interface PageLink {
  label: string;
  href: string;
}

/** The parts of a Docusaurus menu entry this reads. */
export interface MenuItem {
  type: string;
  label?: string;
  href?: string;
  items?: readonly MenuItem[];
  customProps?: Record<string, unknown>;
}

/** What a menu entry of a decision carries in its `customProps`. */
export const DECISION_PROPS = { decision: true } as const;

export function isDecision(item: MenuItem): item is MenuItem & PageLink {
  return item.type === "category" && item.customProps?.decision === true && item.href !== undefined;
}

export interface DecisionPages {
  /** The decisions the page implements; none on a decision's own page. */
  decisions: PageLink[];
  /** The implementation pages of the decision, or of the first of `decisions`. */
  notes: PageLink[];
}

const isPage = (item: MenuItem): item is MenuItem & PageLink =>
  item.type === "link" && item.href !== undefined && item.label !== undefined;

const link = ({ label, href }: PageLink): PageLink => ({ label, href });

/**
 * The pages that belong to the one `isHere` accepts, or undefined where that is
 * neither a decision with implementation pages nor one of those.
 */
export function decisionPages(
  menu: readonly MenuItem[],
  isHere: (href: string) => boolean,
): DecisionPages | undefined {
  const all: (PageLink & { notes: PageLink[] })[] = [];
  const collect = (items: readonly MenuItem[]) => {
    for (const item of items) {
      if (isDecision(item))
        all.push({ ...link(item), notes: (item.items ?? []).filter(isPage).map(link) });
      else collect(item.items ?? []);
    }
  };
  collect(menu);

  const own = all.find((decision) => isHere(decision.href));
  if (own) return own.notes.length === 0 ? undefined : { decisions: [], notes: own.notes };
  // A page of several decisions stands under the first; the rest link to it.
  const over = all.filter(({ notes }) => notes.some(({ href }) => isHere(href)));
  if (over.length === 0) return undefined;
  return { decisions: over.map(link), notes: over[0].notes };
}
