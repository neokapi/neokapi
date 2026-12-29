// Workspace-member hooks. Authored content across the Brand hub (AD-021) records
// who acted as the OIDC user_id — a UUID — on change-sets (created_by), reviews
// (reviewer), story actors, and comment authors. These hooks resolve those UUIDs
// to the human display names the navigator should show, backed by GET /:ws/members.
import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { formerMember, personName, unnamedMember } from "@neokapi/project-screens";
import { formatWhen } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { useApi } from "../context/ApiContext";
import { useWorkspace } from "../context/WorkspaceContext";
import type { Membership, ProjectMembership } from "../types/api";

/** Maps a user_id to a display name. */
export type NameResolver = (id: string | null | undefined) => string;

/**
 * What a member is called in a list of people. The date they joined tells two
 * members with no name apart.
 */
export function memberLabel(member: Membership | ProjectMembership): string {
  const name = member.user?.name.trim();
  if (name) return name;
  const joined = "joined_at" in member ? member.joined_at : undefined;
  const since = joined ?? ("created_at" in member ? member.created_at : undefined);
  const date = formatWhen(since, { dateStyle: "medium", timeStyle: "none" }).text;
  if (!date) return unnamedMember();
  return t("Unnamed member, joined {date}", { date });
}

/**
 * The id of an account: a UUID, or eight letters and digits with a capital that are no
 * word. A handle has no capitals, and an agent or an author in git has another form.
 */
const ACCOUNT_ID =
  /^(?:[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}|(?=.*[A-Z])(?!\p{Lu}\p{Ll}+$)[0-9A-Za-z]{8})$/u;

/**
 * Build a stable user_id → display-name resolver from a workspace's members. A
 * member with no name is called an unnamed member, and the id of an account that is
 * no member's a former member. Any other actor comes back as it is.
 */
export function buildNameResolver(members: Membership[] | undefined): NameResolver {
  const byId = new Map<string, string>();
  for (const member of members ?? []) {
    byId.set(member.user_id, member.user?.name.trim() || unnamedMember());
  }
  return (id) => {
    if (!id) return "";
    return byId.get(id) ?? (members && ACCOUNT_ID.test(id) ? formerMember() : id);
  };
}

/** The workspace's members (GET /:ws/members), cached for name resolution. */
export function useWorkspaceMembers() {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  return useQuery<Membership[]>({
    queryKey: ["members", ws],
    queryFn: () => api.listMembers(ws),
    enabled: !!ws,
    staleTime: 5 * 60_000,
  });
}

/** An actor that is no person: the server itself, an agent, or a tool. */
const MACHINE_ACTOR = /^(system|server)$|\//;

/**
 * What to call who did something, given the id and the name the server sent
 * with it. A person without a name is "Someone", never their id.
 */
export function actorLabel(id: string | undefined, name: string | undefined): string {
  const shown = personName(name?.trim());
  if (shown) return shown;
  return id && MACHINE_ACTOR.test(id) ? id : t("Someone");
}

/**
 * Names the actor of an audit log entry. The log holds a user id, which is no
 * name to show: a person who is not a member is said to be that, and nobody is
 * named until the members are read.
 */
export function auditActorName(members: Membership[] | undefined): NameResolver {
  const nameOf = buildNameResolver(members);
  return (actor) => {
    if (!actor || MACHINE_ACTOR.test(actor)) return actor ?? "";
    if (!members) return "";
    if (members.some((m) => m.user_id === actor)) return nameOf(actor);
    return t("Not a member", "who did something: a person who is not in the workspace");
  };
}

/**
 * Resolve user_id UUIDs to display names. Returns a stable `nameOf(id)`; members
 * load lazily, so until they arrive `nameOf` returns the id, degrading to the raw
 * value rather than blanking.
 */
export function useUserDisplayNames(): { nameOf: NameResolver; isLoading: boolean } {
  const { data, isLoading } = useWorkspaceMembers();
  const nameOf = useMemo(() => buildNameResolver(data), [data]);
  return { nameOf, isLoading };
}
