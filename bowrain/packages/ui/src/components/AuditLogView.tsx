import { Badge, Button, Card, PageHeader, When } from "@neokapi/ui-primitives";
import {
  useState,
  useMemo,
  useCallback,
  type MouseEvent,
  type ReactElement,
  type ReactNode,
} from "react";
import { t, useNeokapi } from "@neokapi/i18n-react/runtime";
import { formerMember } from "@neokapi/project-screens";
import type { AuditChainVerification, AuditEntry, AuditPlace, ProjectInfo } from "../types/api";
import type { FilterToken, FilterField, FilterPreset } from "./FilterBar";
import { FilterBar } from "./FilterBar";
import {
  ChevronDown,
  ChevronUp,
  Clock,
  Sparkles,
  GitBranch,
  Layers,
  Package,
  Globe,
  Plug,
  FileCode,
  ArrowRight,
  Search,
  Shield,
  KeyRound,
  UserPlus,
  LogIn,
  AlertTriangle,
} from "./icons";
import { AuditEntriesShape } from "./skeletons";

// ---------------------------------------------------------------------------
// Event description helpers
// ---------------------------------------------------------------------------

const EVENT_CATEGORIES: Record<string, { label: string; icon: typeof Package }> = {
  project: { label: "Project", icon: Package },
  block: { label: "Block", icon: FileCode },
  stream: { label: "Stream", icon: GitBranch },
  collection: { label: "Collection", icon: Layers },
  item: { label: "Item", icon: Globe },
  connector: { label: "Connector", icon: Plug },
  version: { label: "Version", icon: Clock },
  flow: { label: "Flow", icon: ArrowRight },
  brand: { label: "Voice", icon: Sparkles },
  quality: { label: "Quality", icon: Sparkles },
  extraction: { label: "Extraction", icon: Search },
  // Security & governance
  member: { label: "Membership", icon: UserPlus },
  role: { label: "Roles", icon: Shield },
  invite: { label: "Invites", icon: UserPlus },
  token: { label: "API Tokens", icon: KeyRound },
  auth: { label: "Authentication", icon: LogIn },
  authz: { label: "Access Denials", icon: AlertTriangle },
  rollback: { label: "Rollbacks", icon: ArrowRight },
  review: { label: "Review", icon: Shield },
  sod: { label: "Separation of Duties", icon: AlertTriangle },
};

const EVENT_DESCRIPTIONS: Record<string, string> = {
  "project.created": "Created project",
  "project.updated": "Updated project",
  "project.deleted": "Deleted project",
  "project.setting_changed": "Changed a project setting by push",
  "recipe.changed": "Changed what the project declares",
  "block.created": "Added text",
  "block.updated": "Changed text",
  "block.deleted": "Removed text",
  "block.redraft_requested": "Asked for a new draft of a text",
  "stream.created": "Created stream",
  "stream.merged": "Merged stream",
  "stream.deleted": "Deleted stream",
  "stream.locked": "Locked stream",
  "stream.unlocked": "Unlocked stream",
  "stream.tagged": "Tagged stream",
  "collection.created": "Created collection",
  "collection.updated": "Updated collection",
  "collection.deleted": "Deleted collection",
  "item.created": "Added document",
  "item.deleted": "Removed document",
  "item.retired": "Retired documents whose files are gone",
  "item.converged": "Documents are up to date",
  "language.passed_check": "Languages are up to date",
  "language.fell_behind": "Languages have new work",
  "work.drafted": "Drafted translations",
  "work.check_failed": "Translations failed a check",
  "work.held": "Blocked translations",
  "work.needs_person": "Translations need a person",
  "work.tried_again": "Asked to try translations again",
  "work.rechecked": "Asked to check translations again",
  "work.older_prompt_decided": "Decided about translations from an older prompt",
  "convergence.stream.changed": "A run started or ended",
  "convergence.activity.summarized": "Summed up recent runs",
  "connector.push.completed": "Push completed",
  "push.automations.completed": "Automations after a push completed",
  "source.preview.pushed": "Pushed a preview of a pull request",
  "connector.push.sent_for_review": "Push sent source approvals for review",
  "connector.pull.completed": "Pull completed",
  "connector.sync.completed": "Sync completed",
  "version.created": "Created version",
  "flow.started": "Started flow",
  "flow.completed": "Completed flow",
  "flow.failed": "Flow failed",
  "extraction.completed": "Extraction completed",
  "quality.gate.pass": "Quality gate passed",
  "quality.gate.fail": "Quality gate failed",
  "voice.check.completed": "Voice check completed",
  "voice.profile.updated": "Updated voice profile",
  "voice.check.started": "Voice check started",
  "voice.drift": "Text moved away from the voice",
  "voice.corrected": "Corrected a text for the voice",
  "voice.rule_promoted": "Kept a rule from corrections",
  "voice.rule_auto_promoted": "Kept a rule from corrections automatically",
  "voice.rule_rejected": "Rejected a rule from corrections",
  "brand.rule.demoted": "Took back a rule from corrections",
  "terms.changed": "Terms changed",
  "context.recorded": "Recorded context changes",
  "context.answered": "Answered changes that waited for review",
  "context.scan.completed": "Term scan completed",
  // The audit log is hash-chained over the event type, so rows recorded before
  // the rename keep their spelling: rewriting them would read as tampering,
  // which is what the chain exists to detect. Both spellings are labelled so a
  // reader sees an event rather than a raw type.
  "brand.voice.check.completed": "Voice check completed",
  "brand.profile.updated": "Updated voice profile",
  "member.added": "Added member",
  "member.removed": "Removed member",
  "member.role_changed": "Changed member role",
  "role.template.created": "Created role",
  "role.template.updated": "Updated role permissions",
  "role.template.deleted": "Deleted role",
  "invite.created": "Created invite",
  "invite.accepted": "Accepted invite",
  "invite.revoked": "Revoked invite",
  "token.created": "Created API token",
  "token.revoked": "Revoked API token",
  "auth.login": "Signed in",
  "auth.logout": "Signed out",
  "auth.failed": "Failed sign-in",
  "authz.denied": "Access denied",
  "review.decided": "Decided a review",
  "review.bulk_approved": "Approved everything passing",
  "review.push_decided": "Moved review states by push",
  "review.completed": "Reviewed everything that waited",
  "source.review.completed": "Reviewed every original text",
  "source.approval.proposed": "Sent a source approval for review",
  "source.approval.accepted": "Accepted a source approval",
  "source.approval.declined": "Declined a source approval",
  "source.approval.lapsed": "Source changed before its approval was decided",
  "source.proposal.settled": "Wrote a wording that had been suggested",
  "sod.violation": "Acted on own work",
  "context.self_review": "Kept work they co-authored with an agent",
  "changeset.created": "Opened a change",
  "changeset.submitted": "Sent a change for review",
  "changeset.approved": "Approved a change",
  "changeset.rejected": "Rejected a change",
  "changeset.returned": "Sent a change back for another approval",
  "changeset.merged": "Applied a change",
  "changeset.abandoned": "Withdrew a change",
  "changeset.superseded": "Replaced a change",
  "rollback.performed": "Rolled back changes",
  "content.changed": "Changed content",
  "content.publish_requested": "Asked to publish translations",
  "content.revoke_requested": "Asked to take published translations down",
  "forge.installation.connected": "Connected a code host",
  "forge.account.linked": "Linked an account on a code host",
  "forge.account.unlinked": "Unlinked an account on a code host",
  "forge.draft_label.refused": "Refused a request for drafts on a pull request",
  "platform_config.changed": "Changed the platform settings",
  "account.internal_changed": "Changed the mark of an internal or test account",
  "content.access_changed": "Changed who may edit a text",
};

/** A workspace that changed its owner in one step. Its description has both names. */
const OWNER_CHANGED = "member.owner_changed";

/** Whether the owner approved work of their own, which nobody else could approve. */
function ownerAlone(data: Record<string, string>): boolean {
  return data.review_basis === "solo_owner" || data.basis === "solo_owner";
}

function describeEvent(
  eventType: string,
  data: Record<string, string>,
  nameOf: (id: string) => string,
): string {
  if (eventType === OWNER_CHANGED) {
    // The server adds the names, also of somebody who has left the workspace.
    return t("Handed over the workspace from {from} to {to}", {
      from: data.from_name || nameOf(data.from_user ?? ""),
      to: data.to_name || nameOf(data.to_user ?? ""),
    });
  }
  if (eventType === "context.self_review") {
    if (ownerAlone(data) || data.basis === "self_warned") return "Kept their own work";
    if (data.basis === "unknown_author") return "Kept an item without a known author";
  }
  if (eventType === "changeset.abandoned" && data.nothing_left) {
    return "Closed a change that had nothing left to do";
  }
  return EVENT_DESCRIPTIONS[eventType] ?? eventType.replace(/\./g, " ");
}

function getCategoryFromType(eventType: string): string {
  return eventType.split(".")[0] ?? "other";
}

function getEventIcon(eventType: string) {
  const category = getCategoryFromType(eventType);
  return EVENT_CATEGORIES[category]?.icon ?? Package;
}

function parseData(dataStr: string): Record<string, string> {
  try {
    return JSON.parse(dataStr);
  } catch {
    return {};
  }
}

function buildDetails(entry: AuditEntry, data: Record<string, string>): string {
  const parts: string[] = [];
  if (data.name) parts.push(data.name);
  // The link says where the text stands.
  if (data.item_name && !entry.at) parts.push(data.item_name);
  if (data.stream && data.stream !== "main") {
    parts.push(t("on stream {stream}", { stream: data.stream }));
  }
  if (data.parent) parts.push(t("from {parent}", { parent: data.parent }));
  if (data.format) parts.push("(" + data.format + ")");
  if (data.kind) parts.push("[" + data.kind + "]");
  if (data.items && data.items !== entry.at?.doc) {
    const count = data.items.split(",").length;
    parts.push(t("{count, plural, one {# document} other {# documents}}", { count }));
  }
  const texts = Number(data.block_count);
  if (Number.isFinite(texts) && texts > 1) {
    parts.push(t("{count, plural, one {# block} other {# blocks}}", { count: texts }));
  }
  // A push that proposes or lapses many source approvals records them in one
  // entry per batch, listed in proposals.
  const proposals = Number(data.proposal_count);
  if (Number.isFinite(proposals) && proposals > 1) {
    parts.push(
      t("{count, plural, one {# source approval} other {# source approvals}}", {
        count: proposals,
      }),
    );
  }
  if (ownerAlone(data)) parts.push(t("approved alone, as the only reviewer"));
  if (data.collection_id) {
    parts.push(t("collection {id}", { id: data.collection_id.slice(0, 8) }));
  }
  return parts.join(" · ");
}

// ---------------------------------------------------------------------------
// Component
// ---------------------------------------------------------------------------

export interface AuditLinkProps {
  className?: string;
  children: ReactNode;
}

/** Keeps a click on a link from opening the details of its row. */
const stayClosed = (e: MouseEvent) => e.stopPropagation();

export interface AuditLogViewProps {
  /** The page's title. It names the workspace. */
  title: string;
  entries: AuditEntry[];
  /** The name to show for an entry's actor, which the log holds as a user id. */
  nameOf?: (actor: string) => string;
  projects?: ProjectInfo[];
  /** Draws a link to the text or document an entry is about, around `props.children`. */
  link: (at: AuditPlace, projectId: string, props: AuditLinkProps) => ReactElement;
  loading?: boolean;
  hasMore?: boolean;
  onLoadMore?: () => void;
  onFiltersChange?: (filters: FilterToken[]) => void;
  onSearchChange?: (search: string) => void;
  activeFilters?: FilterToken[];
  activeSearch?: string;
  /** Tamper-evidence verification of the workspace audit chain. */
  verification?: AuditChainVerification | null;
  onVerify?: () => void;
  verifying?: boolean;
  /** Error message from a failed verification request (network/permission). */
  verifyError?: string | null;
}

export function AuditLogView({
  title,
  entries,
  nameOf = (actor) => actor,
  projects,
  link,
  loading,
  hasMore,
  onLoadMore,
  onFiltersChange,
  onSearchChange,
  activeFilters = [],
  activeSearch = "",
  verification,
  onVerify,
  verifying,
  verifyError,
}: AuditLogViewProps) {
  const { locale } = useNeokapi();
  const [expandedIds, setExpandedIds] = useState<Set<number>>(new Set());

  const toggleExpanded = useCallback((id: number) => {
    setExpandedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  // Build filter field definitions for the FilterBar
  const filterFields = useMemo<FilterField[]>(() => {
    const fields: FilterField[] = [
      {
        key: "type",
        label: "Event type",
        hint: "filter by event category",
        values: Object.entries(EVENT_CATEGORIES).map(([k, v]) => ({
          value: k,
          label: v.label,
        })),
      },
      {
        key: "actor",
        label: "Actor",
        hint: "filter by who performed the action",
      },
    ];
    if (projects && projects.length > 0) {
      fields.unshift({
        key: "project",
        label: "Project",
        hint: "filter by project",
        values: projects.map((p) => ({ value: p.id, label: p.name })),
      });
    }
    return fields;
  }, [projects]);

  // Quick filter presets
  const filterPresets = useMemo<FilterPreset[]>(
    () => [
      { label: "Content changes", filters: [{ key: "type", value: "block" }] },
      {
        label: "Membership & roles",
        filters: [{ key: "type", value: "member" }],
      },
      { label: "Access denials", filters: [{ key: "type", value: "authz" }] },
      { label: "Sign-ins", filters: [{ key: "type", value: "auth" }] },
      {
        label: "Push & sync events",
        filters: [{ key: "type", value: "connector" }],
      },
    ],
    [],
  );

  // Group entries by date
  const groupedEntries = useMemo(() => {
    const groups: { label: string; entries: AuditEntry[] }[] = [];
    let currentLabel = "";
    for (const entry of entries) {
      const date = new Date(entry.created_at);
      const today = new Date();
      const yesterday = new Date(today);
      yesterday.setDate(yesterday.getDate() - 1);

      let label: string;
      if (date.toDateString() === today.toDateString()) {
        label = t("Today", "day heading");
      } else if (date.toDateString() === yesterday.toDateString()) {
        label = t("Yesterday", "day heading");
      } else {
        label = date.toLocaleDateString(locale || undefined, {
          weekday: "long",
          month: "long",
          day: "numeric",
          year: date.getFullYear() !== today.getFullYear() ? "numeric" : undefined,
        });
      }

      if (label !== currentLabel) {
        groups.push({ label, entries: [] });
        currentLabel = label;
      }
      groups[groups.length - 1].entries.push(entry);
    }
    return groups;
  }, [entries, locale]);

  const projectNames = useMemo(() => {
    const map: Record<string, string> = {};
    if (projects) {
      for (const p of projects) map[p.id] = p.name;
    }
    return map;
  }, [projects]);

  const hasActiveFilters = activeFilters.length > 0 || activeSearch !== "";

  return (
    <div className="flex-1 min-h-0 overflow-auto">
      <PageHeader
        title={title}
        actions={
          onVerify && (
            <div className="flex items-center gap-2 shrink-0">
              {verifyError && !verifying && (
                <Badge variant="destructive" className="gap-1 text-[11px]" title={verifyError}>
                  <AlertTriangle className="w-3 h-3" /> Verification failed
                </Badge>
              )}
              {verification &&
                (verification.valid ? (
                  <Badge
                    variant="secondary"
                    className="gap-1 text-[11px] text-emerald-600 dark:text-emerald-400"
                  >
                    <Shield className="w-3 h-3" /> Chain verified ({verification.rows})
                  </Badge>
                ) : (
                  <Badge variant="destructive" className="gap-1 text-[11px]">
                    <AlertTriangle className="w-3 h-3" /> Tampering detected
                    {verification.broken_at ? ` (#${verification.broken_at})` : ""}
                  </Badge>
                ))}
              <Button variant="outline" size="sm" onClick={onVerify} disabled={verifying}>
                {verifying ? "Verifying…" : "Verify integrity"}
              </Button>
            </div>
          )
        }
      />
      <Card className="p-4 mb-4">
        {/* FilterBar */}
        <FilterBar
          filters={activeFilters}
          onFiltersChange={onFiltersChange ?? (() => {})}
          search={activeSearch}
          onSearchChange={onSearchChange ?? (() => {})}
          fields={filterFields}
          presets={filterPresets}
          placeholder="Search audit logs..."
        />
      </Card>

      {/* Event list */}
      <Card className="p-0 overflow-hidden">
        {entries.length === 0 && loading && <AuditEntriesShape />}
        {entries.length === 0 && !loading && (
          <div className="flex flex-col items-center justify-center py-16 text-center">
            <Clock className="w-10 h-10 text-muted-foreground/30 mb-3" />
            <p className="text-sm text-muted-foreground">No audit events found</p>
            <p className="text-[12px] text-muted-foreground/60 mt-1">
              {hasActiveFilters
                ? "Try adjusting your filters"
                : "Events will appear here as activity occurs"}
            </p>
          </div>
        )}

        {groupedEntries.map((group) => (
          <div key={group.label}>
            <div className="sticky top-0 z-10 px-5 py-2 bg-muted/40 backdrop-blur-sm border-b border-border/30">
              <span className="text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                {group.label}
              </span>
            </div>

            {group.entries.map((entry) => {
              const data = parseData(entry.data);
              const personOf = (id: string) =>
                entry.former?.includes(id) ? formerMember() : nameOf(id);
              const details = buildDetails(entry, data);
              const isExpanded = expandedIds.has(entry.id);
              const isDenied = entry.effect === "deny";
              const Icon = isDenied ? AlertTriangle : getEventIcon(entry.event_type);
              const projectName = entry.project_id
                ? (projectNames[entry.project_id] ?? entry.project_id.slice(0, 8))
                : entry.workspace_id
                  ? "workspace"
                  : "system";
              const dataEntries = Object.entries(data);
              const before = parseData(entry.before ?? "");
              const after = parseData(entry.after ?? "");
              const diffKeys = Array.from(new Set([...Object.keys(before), ...Object.keys(after)]));
              // The member the entry is about, by name. Anything else it is about is
              // a code, which the details hold.
              const about =
                entry.resource_type?.endsWith("_member") && entry.event_type !== OWNER_CHANGED
                  ? personOf(entry.resource_id ?? "")
                  : "";

              return (
                <div
                  key={entry.id}
                  className="border-b border-border/20 last:border-b-0 transition-colors hover:bg-accent/30"
                >
                  <div
                    className="flex items-start gap-3 px-5 py-3 cursor-pointer"
                    onClick={() => toggleExpanded(entry.id)}
                  >
                    <div
                      className={
                        "mt-0.5 w-8 h-8 rounded-full flex items-center justify-center shrink-0 " +
                        (isDenied ? "bg-destructive/10" : "bg-muted/60")
                      }
                    >
                      <Icon
                        className={
                          "w-4 h-4 " + (isDenied ? "text-destructive" : "text-muted-foreground")
                        }
                      />
                    </div>

                    <div className="flex-1 min-w-0">
                      <div className="flex items-center gap-2 flex-wrap">
                        {entry.actor && (
                          <span className="text-sm font-medium text-primary">
                            {personOf(entry.actor)}
                          </span>
                        )}
                        {isDenied && (
                          <Badge variant="destructive" className="text-[11px] px-1.5 py-0">
                            denied
                          </Badge>
                        )}
                      </div>

                      <p className="text-sm text-foreground/80 mt-0.5">
                        {describeEvent(entry.event_type, data, personOf)}
                        {entry.at && (
                          <span className="text-muted-foreground" onClick={stayClosed}>
                            {" · "}
                            {link(entry.at, entry.project_id, {
                              className: "hover:text-primary hover:underline",
                              children: entry.at.doc,
                            })}
                          </span>
                        )}
                        {[about, details].filter(Boolean).map((said) => (
                          <span key={said} className="text-muted-foreground">
                            {" · "}
                            {said}
                          </span>
                        ))}
                      </p>

                      <div className="flex flex-wrap items-center gap-x-3 mt-1 text-[12px] text-muted-foreground/60">
                        <span>{projectName}</span>
                        <span>·</span>
                        <When iso={entry.created_at} relative uiLocale={locale} />
                        {entry.ip && (
                          <>
                            <span>·</span>
                            <span className="font-mono">{entry.ip}</span>
                          </>
                        )}
                        {entry.source && (
                          <>
                            <span>·</span>
                            <span>{entry.source}</span>
                          </>
                        )}
                      </div>
                    </div>

                    <button
                      type="button"
                      aria-label={t("Details")}
                      aria-expanded={isExpanded}
                      className="mt-1 p-1 rounded text-muted-foreground/40 hover:text-muted-foreground transition-colors bg-transparent border-none cursor-pointer"
                      onClick={(e) => {
                        e.stopPropagation();
                        toggleExpanded(entry.id);
                      }}
                    >
                      {isExpanded ? (
                        <ChevronUp className="w-4 h-4" />
                      ) : (
                        <ChevronDown className="w-4 h-4" />
                      )}
                    </button>
                  </div>

                  {isExpanded && (
                    <div className="mx-5 mb-3 ml-16 rounded-lg bg-muted/30 border border-border/30 overflow-hidden">
                      {diffKeys.length > 0 && (
                        <table className="w-full text-[12px] border-b border-border/30">
                          <thead>
                            <tr className="bg-muted/40 text-muted-foreground">
                              <th className="px-3 py-1 text-left font-medium w-[140px]">field</th>
                              <th className="px-3 py-1 text-left font-medium">before</th>
                              <th className="px-3 py-1 text-left font-medium">after</th>
                            </tr>
                          </thead>
                          <tbody>
                            {diffKeys.map((key) => (
                              <tr key={key} className="border-b border-border/20 last:border-b-0">
                                <td className="px-3 py-1.5 text-muted-foreground font-medium align-top">
                                  {key}
                                </td>
                                <td className="px-3 py-1.5 font-mono break-all text-destructive/80">
                                  {before[key] ?? "·"}
                                </td>
                                <td className="px-3 py-1.5 font-mono break-all text-emerald-600 dark:text-emerald-400">
                                  {after[key] ?? "·"}
                                </td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      )}
                      {dataEntries.length > 0 && (
                        <table className="w-full text-[12px]">
                          <tbody>
                            {dataEntries.map(([key, value]) => (
                              <tr key={key} className="border-b border-border/20 last:border-b-0">
                                <td className="px-3 py-1.5 text-muted-foreground font-medium whitespace-nowrap align-top w-[140px]">
                                  {key}
                                </td>
                                <td className="px-3 py-1.5 text-foreground/80 font-mono break-all">
                                  {value}
                                </td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      )}
                      <div className="px-3 py-2 flex flex-wrap gap-x-4 gap-y-1 text-[11px] text-muted-foreground/70 border-t border-border/30 bg-muted/20">
                        <span className="font-mono" translate="no">
                          {entry.event_type}
                        </span>
                        {entry.actor && (
                          <span className="font-mono" translate="no">
                            {entry.actor}
                          </span>
                        )}
                        {entry.resource_type && (
                          <span className="font-mono" translate="no">
                            {[entry.resource_type, entry.resource_id].filter(Boolean).join(" ")}
                          </span>
                        )}
                        {entry.user_agent && <span>UA: {entry.user_agent}</span>}
                        {entry.request_id && <span>req: {entry.request_id}</span>}
                        {entry.hash && (
                          <span className="font-mono" title={entry.hash}>
                            hash: {entry.hash.slice(0, 12)}…
                          </span>
                        )}
                      </div>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        ))}

        {hasMore && (
          <div className="flex justify-center py-4 border-t border-border/20">
            <Button
              variant="ghost"
              size="sm"
              onClick={onLoadMore}
              disabled={loading}
              className="text-muted-foreground"
            >
              {loading ? "Loading..." : "Load more events"}
            </Button>
          </div>
        )}
      </Card>
    </div>
  );
}
