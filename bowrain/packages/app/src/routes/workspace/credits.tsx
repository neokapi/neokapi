// What a reader can do when the AI credits of a workspace are used up, or do not
// cover a run.

import type { ComponentProps } from "react";
import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  useApi,
  workspacePermissionsQueryOptions,
  type ConvergenceEstimate,
  type ConvergenceEstimateCredits,
} from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { billingPlansQueryOptions } from "../../queries";
import { allProjects, inProject, type ProjectSearch } from "../project-scope";

/** Credits to buy, or an AI key of the workspace that uses none. */
export type CreditsRemedy = "buy" | "own_key";

/**
 * What a reader with `role` can do: an owner buys credits where the server sells
 * them, and an owner or an admin adds an AI key. Undefined for anybody else, until
 * the answer is known, and in a read-only workspace, which has to subscribe first.
 * Nothing is read unless it is `needed`.
 */
export function useCreditsRemedy(
  ws: string,
  role: string | undefined,
  needed = true,
): CreditsRemedy | undefined {
  const api = useApi();
  const owner = role === "owner";
  const { data: may, isPending: unread } = useQuery({
    ...workspacePermissionsQueryOptions(api, ws),
    enabled: needed && !!ws,
  });
  const { data: plans, isPending } = useQuery({
    ...billingPlansQueryOptions(api, ws),
    enabled: needed && owner && !!ws,
  });
  if (!needed || unread || may?.read_only) return undefined;
  if (!owner) return role === "admin" ? "own_key" : undefined;
  if (isPending) return undefined;
  return plans?.credit_pack?.purchasable ? "buy" : "own_key";
}

/** The page where the remedy is. */
export function CreditsRemedyLink({
  remedy,
  ws,
  search,
  ...rest
}: {
  remedy: CreditsRemedy;
  ws: string;
  search: ProjectSearch;
} & Omit<ComponentProps<"a">, "href" | "children">) {
  return remedy === "buy" ? (
    <Link to="/$workspace/settings/billing" params={{ workspace: ws }} search={search} {...rest}>
      {t("Buy credits")}
    </Link>
  ) : (
    <Link
      to="/$workspace/settings/connections"
      params={{ workspace: ws }}
      search={allProjects}
      {...rest}
    >
      {t("AI settings")}
    </Link>
  );
}

/**
 * Whether a run could draft none of its texts: the AI part uses credits the workspace has
 * none of, and the content memory has none of the texts.
 */
export const creditsStopAll = ({ credits, totals }: ConvergenceEstimate) =>
  !!credits &&
  !credits.unlimited &&
  credits.balance <= 0 &&
  totals.via_ai > 0 &&
  totals.via_memory === 0;

/** An estimate, with two significant digits. */
export const rounded = (n: number) => Number(n.toPrecision(2));

/** What a run costs where the workspace drafts with an AI provider of its own. */
export const ownAI = () => t("Runs on your workspace's own AI, no credits used");

/** How far the credits go when they do not cover a run, and what the reader can do. */
export function CreditsShort({
  credits,
  ws,
  role,
  projectId,
  stream,
}: {
  credits: ConvergenceEstimateCredits;
  ws: string;
  role?: string;
  projectId: string;
  stream?: string;
}) {
  const short = !credits.unlimited && !credits.covers_all_ai;
  const remedy = useCreditsRemedy(ws, role, short);
  if (!short) return null;
  return (
    <>
      <span className="text-warning-ink">
        {credits.balance > 0
          ? t("{count, plural, one {Enough for about # block} other {Enough for about # blocks}}", {
              count: credits.covers_ai_units,
            })
          : t(
              "{count, plural, one {None left, about # credit missing} other {None left, about # credits missing}}",
              { count: rounded(credits.estimated_credits - credits.balance) },
            )}
      </span>{" "}
      {remedy && (
        <CreditsRemedyLink
          remedy={remedy}
          ws={ws}
          search={inProject(projectId, stream)}
          className="text-primary hover:underline"
        />
      )}
    </>
  );
}
