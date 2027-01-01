import { useQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { PlanNotice, useApi, workspacePermissionsQueryOptions } from "@neokapi/ui";

/** The days left in a trial, or a failed payment, for the owner of the workspace `slug`. */
export function PlanNoticeOf({ slug }: { slug: string }) {
  const navigate = useNavigate();
  const { data } = useQuery(workspacePermissionsQueryOptions(useApi(), slug));
  if (!data?.plan_notice) return null;
  return (
    <PlanNotice
      notice={data.plan_notice}
      onOpen={() =>
        void navigate({ to: "/$workspace/settings/billing", params: { workspace: slug } })
      }
    />
  );
}
