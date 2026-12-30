import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  ActorMark,
  Badge,
  Button,
  Card,
  Select,
  SelectContent,
  SelectTrigger,
  SelectValue,
  RowsShape,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { useApi } from "../context/ApiContext";
import { memberLabel, useWorkspaceMembers } from "../hooks/useMembersApi";
import { useWorkspacePermissions } from "../hooks/useWorkspacePermissions";
import type { Membership, Workspace } from "../types/api";
import { ErrorNotice } from "../errors";
import { RoleItem } from "./billing/SeatChoice";
import { seatCost, useSeatPrice, useSeatsChanged } from "./billing/seatPrice";
import { ConfirmDialog } from "./ConfirmDialog";
import { HandOverDialog } from "./HandOverDialog";
import { SettingsSection } from "./SettingsSection";
import { Users } from "./icons";

type Role = Membership["role"];

const roleLabels = (): Record<Role, string> => ({
  owner: t("Owner"),
  admin: t("Admin"),
  member: t("Member"),
  viewer: t("Viewer"),
});

/**
 * The people of a workspace and the role each holds. An owner or admin changes
 * roles and removes people. Only an owner changes an owner, or makes one, so an
 * admin reads those rows.
 */
export function WorkspaceMembers({
  workspace,
  onHandedOver,
}: {
  workspace: Workspace;
  /** Called when the reader has handed the workspace over, with the role they have now. */
  onHandedOver?: (role: Role) => void;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const { data: members, isLoading, error } = useWorkspaceMembers();
  const [removing, setRemoving] = useState<Membership | null>(null);
  const [heir, setHeir] = useState<Membership | null>(null);
  const labels = roleLabels();
  const isOwner = workspace.role === "owner";
  const manages = isOwner || workspace.role === "admin";

  const seats = useSeatPrice(manages ? workspace.slug : "");
  const { data: may } = useWorkspacePermissions();
  const seatsChanged = useSeatsChanged(workspace.slug);
  // A read-only workspace accepts no change of a role, unless it has too many editors.
  // Its owner can hand it over.
  const readOnly = !!may?.read_only && may.read_only.reason !== "too_many_editors";
  const handsOver = isOwner && readOnly;
  const rolesFor = (m: Membership) =>
    (Object.keys(labels) as Role[]).filter(
      (role) => role === m.role || (role === "owner" ? isOwner : !readOnly),
    );
  const costOf = (role: Role, userId: string) => {
    if (role === "owner" && handsOver) return t("Hands over the workspace");
    return seats?.seats.roles.includes(role) ? seatCost(seats, userId) : undefined;
  };

  const settled = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: ["members", workspace.slug] }),
      seatsChanged(),
    ]);
  const changeRole = useMutation({
    mutationFn: ({ id, role }: { id: string; role: Role }) =>
      api.updateMemberRole(workspace.slug, id, role),
    onSettled: settled,
  });
  const remove = useMutation({
    mutationFn: (id: string) => api.removeMember(workspace.slug, id),
    onSettled: settled,
  });
  const handOver = useMutation({
    mutationFn: (id: string) => api.handOverWorkspace(workspace.slug, id),
    onSuccess: (done) => onHandedOver?.(done.former_owner_role),
    onSettled: async () => {
      setHeir(null);
      await settled();
    },
  });
  const failed = changeRole.error ?? remove.error ?? handOver.error;

  const choose = (m: Membership, role: Role) => {
    if (role === "owner" && m.role !== "owner" && handsOver) {
      handOver.reset();
      setHeir(m);
    } else {
      changeRole.mutate({ id: m.user_id, role });
    }
  };

  // Only an owner changes an owner, and a workspace keeps at least one.
  const owners = members?.filter((m) => m.role === "owner").length ?? 0;
  const canChange = (m: Membership) => (m.role === "owner" ? isOwner && owners > 1 : manages);

  return (
    <SettingsSection
      title={t("Members")}
      icon={<Users size={14} />}
      count={members?.length}
      data-testid="workspace-members"
    >
      {error && (
        <ErrorNotice title={t("Couldn't load the members")} error={error} variant="panel" />
      )}
      {failed && (
        <ErrorNotice
          title={t("Couldn't change the member")}
          error={failed}
          variant="panel"
          className="mb-3"
        />
      )}
      {!error && (
        <Card className="overflow-hidden p-0">
          {isLoading ? (
            <RowsShape rows={2} mark="avatar" trail rowClassName="min-h-12 px-4 py-2" />
          ) : (
            <ul className="divide-y divide-border/50">
              {members?.map((m) => (
                <li
                  key={m.user_id}
                  className="flex min-h-12 flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2"
                >
                  <span className="flex min-w-0 flex-1 basis-48 items-center gap-3">
                    <ActorMark actor="person" name={m.user?.name} size="sm" decorative />
                    <span className="truncate text-sm" translate="no">
                      {memberLabel(m)}
                    </span>
                  </span>
                  {canChange(m) && rolesFor(m).length > 1 ? (
                    <Select value={m.role} onValueChange={(role) => choose(m, role as Role)}>
                      <SelectTrigger
                        size="sm"
                        className="w-28"
                        aria-label={t("Role of {name}", { name: memberLabel(m) })}
                      >
                        <SelectValue>{labels[m.role]}</SelectValue>
                      </SelectTrigger>
                      <SelectContent>
                        {rolesFor(m).map((role) => (
                          <RoleItem
                            key={role}
                            value={role}
                            label={labels[role]}
                            cost={costOf(role, m.user_id)}
                          />
                        ))}
                      </SelectContent>
                    </Select>
                  ) : (
                    <Badge variant="secondary">{labels[m.role] ?? m.role}</Badge>
                  )}
                  {canChange(m) && (
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => setRemoving(m)}
                      aria-label={t("Remove {name}", { name: memberLabel(m) })}
                    >
                      {t("Remove")}
                    </Button>
                  )}
                </li>
              ))}
            </ul>
          )}
        </Card>
      )}
      <HandOverDialog
        name={heir ? memberLabel(heir) : ""}
        open={heir !== null}
        pending={handOver.isPending}
        onConfirm={() => heir && handOver.mutate(heir.user_id)}
        onClose={() => setHeir(null)}
      />
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={(open) => {
          if (!open) setRemoving(null);
        }}
        title={t("Remove {name}", { name: removing ? memberLabel(removing) : "" })}
        description={t(
          "They lose access to every project of {workspace}. What they wrote and decided stays.",
          { workspace: workspace.name },
        )}
        confirmLabel={t("Remove")}
        variant="destructive"
        onConfirm={() => {
          if (removing) remove.mutate(removing.user_id);
          setRemoving(null);
        }}
      />
    </SettingsSection>
  );
}
