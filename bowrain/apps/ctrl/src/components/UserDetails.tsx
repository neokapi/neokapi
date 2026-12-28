import { Alert, AlertDescription, Badge, SubscriptionBadge, Switch } from "@neokapi/ui";
import type { BillingPlan } from "@neokapi/ui";
import type { AdminUserDetail } from "../types";

interface UserDetailsProps {
  detail: AdminUserDetail;
  /** Sets or removes the mark "Internal or test account". */
  onInternalAccountChange: (internal: boolean) => void;
  saving?: boolean;
  error?: string;
}

/** The details of one account: its mark for the usage figures and its workspaces. */
export function UserDetails({
  detail,
  onInternalAccountChange,
  saving = false,
  error,
}: UserDetailsProps) {
  const { user } = detail;
  const workspaces = detail.workspaces ?? [];
  return (
    <div className="space-y-4 rounded-lg border p-4">
      <h3 className="text-sm font-medium">{user.email}</h3>

      <div className="flex items-start justify-between gap-4">
        <div className="space-y-1">
          <label htmlFor="internal-account" className="text-sm font-medium">
            Internal or test account
          </label>
          <p id="internal-account-help" className="text-xs text-muted-foreground">
            With this mark, you can leave the account out of the usage figures in PostHog. Bowrain
            sends the mark only for a person who said yes to usage data.
          </p>
        </div>
        <Switch
          id="internal-account"
          aria-describedby="internal-account-help"
          checked={user.internal_account}
          onCheckedChange={onInternalAccountChange}
          disabled={saving}
        />
      </div>
      {error && (
        <Alert variant="destructive">
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      )}

      <div className="space-y-2">
        <h4 className="text-sm font-medium">Workspaces</h4>
        <div className="divide-y rounded-md border">
          {workspaces.map((ws) => (
            <div key={ws.id} className="flex items-center justify-between px-4 py-2">
              <div>
                <p className="text-sm font-medium">{ws.name}</p>
                <p className="text-xs text-muted-foreground">{ws.slug}</p>
              </div>
              <div className="flex items-center gap-2">
                {ws.role && <Badge variant="outline">{ws.role}</Badge>}
                <SubscriptionBadge plan={ws.plan as BillingPlan} />
              </div>
            </div>
          ))}
          {workspaces.length === 0 && (
            <p className="px-4 py-2 text-sm text-muted-foreground">No workspaces</p>
          )}
        </div>
      </div>
    </div>
  );
}
