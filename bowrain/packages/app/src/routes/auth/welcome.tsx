import { useNavigate, useSearch } from "@tanstack/react-router";
import { WelcomePage } from "../../auth/WelcomePage";
import { readIntendedPlan, clearIntendedPlan } from "../intended-plan";
import { safeReturnTo } from "../safe-return";

export function WelcomeRoute() {
  const navigate = useNavigate();
  const { return_to } = useSearch({ strict: false }) as { return_to?: string };
  const returnTo = safeReturnTo(return_to);
  return (
    <WelcomePage
      onComplete={(slug) => {
        // Plan passthrough (brand-new user): a plan stashed before OIDC survived
        // onboarding: the workspace exists now, so land on the payment page of
        // that plan instead of the dashboard.
        const intended = readIntendedPlan();
        if (intended) {
          clearIntendedPlan();
          void navigate({
            to: "/$workspace/settings/billing/pay",
            params: { workspace: slug },
            search: { plan: intended.plan },
            replace: true,
          });
          return;
        }
        if (returnTo) {
          // A hard navigation re-bootstraps the app with the fresh workspace,
          // and carries any query string (e.g. installation_id) intact.
          window.location.assign(returnTo);
          return;
        }
        void navigate({ to: "/$workspace", params: { workspace: slug }, replace: true });
      }}
    />
  );
}
