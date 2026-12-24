import type { ContextDecision } from "./types.ts";

/** The wording a context card proposes: a term, and its other forms. */
export interface ProposedWording {
  proposed: string;
  forms?: readonly string[];
}

/**
 * A reader's edit of a proposed wording: the term as the field holds it, and
 * the other forms once the reader changed one.
 */
export interface WordingEdit {
  text: string;
  forms?: readonly string[];
}

/**
 * The other forms a keep writes while an edit stands: the reader's, or else
 * the proposed ones, which are forms of the proposed term and of no other.
 */
export function wordingForms(p: ProposedWording, edit?: WordingEdit): readonly string[] {
  if (edit?.forms) return edit.forms;
  return !edit || edit.text.trim() === p.proposed ? (p.forms ?? []) : [];
}

/** What a keep says of an edit: the term and the forms, each only where it differs. */
export function wordingDecision(
  p: ProposedWording,
  edit?: WordingEdit,
): Pick<ContextDecision, "text" | "forms"> {
  const text = edit?.text.trim();
  const own = !!text && text !== p.proposed;
  const forms = edit?.forms?.map((f) => f.trim()).filter(Boolean);
  const proposed = own ? [] : (p.forms ?? []);
  const changed =
    forms && (forms.length !== proposed.length || forms.some((f, i) => f !== proposed[i]));
  return { ...(own && { text }), ...(changed && { forms }) };
}
