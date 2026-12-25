import { useMutation } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import type { Term } from "@neokapi/concept-ui";
import { newEntityId } from "../api/entityId";
import { useProposeChange } from "./useChangesetsApi";
import { useCreateConcept, useUpdateConcept } from "./useConceptsApi";

/** A term as somebody adds it to a project. */
export interface NewTerm {
  text: string;
  sourceLocale: string;
  /** `use` it in the original, `keep` it untranslated everywhere, or `avoid` it. */
  use: "use" | "keep" | "avoid";
  /** How a term that is used is translated. */
  translation?: { text: string; locale: string };
  definition: string;
  /** The term the store holds already, which takes the translation. */
  held?: string;
}

/**
 * Adds a term to a project, and says whether it holds or waits for approval. A
 * word to keep as it is or to avoid changes what every text is checked against,
 * so it is always proposed. It holds at once where nobody else may approve it.
 */
export function useAddTerm(projectId: string) {
  const create = useCreateConcept();
  const update = useUpdateConcept();
  const propose = useProposeChange();
  return useMutation({
    mutationFn: async (term: NewTerm): Promise<"holds" | "waits"> => {
      const { text, use } = term;
      const translated: Term[] = term.translation
        ? [{ ...term.translation, status: "approved" }]
        : [];
      if (term.held) {
        const saved = await update.mutateAsync({
          conceptId: term.held,
          changes: translated.map((now) => ({ field: "terms", now })),
        });
        return saved ? "holds" : "waits";
      }
      const original: Term = {
        text,
        locale: term.sourceLocale,
        status: use === "avoid" ? "forbidden" : "approved",
      };
      const concept = {
        project_id: projectId,
        domain: "",
        definition: term.definition,
        terms: [original, ...(use === "use" ? translated : [])],
      };
      if (use === "use") {
        // The server gives a term a revision once it holds.
        return (await create.mutateAsync(concept)).revision ? "holds" : "waits";
      }
      const now = new Date().toISOString();
      const sent = await propose.mutateAsync({
        name:
          use === "keep"
            ? t("Do not translate “{text}”", { text })
            : t("Do not use “{text}”", { text }),
        op: {
          op: "concept.create",
          payload: {
            concept: {
              ...concept,
              id: newEntityId(),
              ...(use === "keep" && { do_not_translate: true }),
              // The property the server reads a concept's project limit from.
              properties: { project_id: projectId },
              created_at: now,
              updated_at: now,
            },
          },
        },
      });
      return sent.status === "merged" ? "holds" : "waits";
    },
  });
}
