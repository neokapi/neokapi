import {
  Badge,
  Button,
  ChangeButton,
  Card,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Input,
  Label,
  Select,
  SelectContent,
  SelectTrigger,
  SelectValue,
} from "@neokapi/ui-primitives";
import { useState, useEffect, useCallback } from "react";
import type { Invite, Workspace } from "../types/api";
import { useApi } from "../context/ApiContext";
import { useAnalytics } from "../context/AnalyticsContext";
import { AnalyticsEvents } from "../analytics-events";
import { serverOrigin } from "../serverOrigin";
import { ErrorNotice } from "../errors";
import { RoleItem, SeatNote } from "./billing/SeatChoice";
import { seatCost, useSeatPrice } from "./billing/seatPrice";
import { SettingsSection } from "./SettingsSection";
import { SettingsTableShape } from "./skeletons";
import { UserPlus, Trash2, Copy, Clock } from "./icons";
import { t } from "@neokapi/i18n-react/runtime";

interface InviteManagerProps {
  workspace: Workspace;
  /** Whether the server sends the invitation. Without that, it is a link to copy. */
  sendsEmail?: boolean;
  /** Opens the Billing page. Absent for a person who cannot buy a seat. */
  onOpenBilling?: () => void;
}

export function InviteManager({ workspace, sendsEmail = true, onOpenBilling }: InviteManagerProps) {
  const api = useApi();
  const { capture } = useAnalytics();
  const [invites, setInvites] = useState<Invite[]>([]);
  const [loading, setLoading] = useState(true);
  const [showInviteDialog, setShowInviteDialog] = useState(false);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState("member");
  const [creating, setCreating] = useState(false);
  const [error, setError] = useState<{ title: string; cause?: unknown } | null>(null);
  const [copied, setCopied] = useState<string | null>(null);

  const loadInvites = useCallback(async () => {
    try {
      const list = await api.listInvites(workspace.slug);
      setInvites(list);
    } catch {
      setInvites([]);
    } finally {
      setLoading(false);
    }
  }, [api, workspace.slug]);

  useEffect(() => {
    void loadInvites();
  }, [loadInvites]);

  const handleCreate = async () => {
    if (!email.trim()) return;
    setCreating(true);
    setError(null);
    try {
      const invite = await api.createInvite(workspace.slug, email.trim(), role, 1);
      capture(AnalyticsEvents.memberInviteSent, { role });
      setInvites((prev) => [invite, ...prev]);
      setEmail("");
      setRole("member");
      setShowInviteDialog(false);
    } catch (e: unknown) {
      setError({ title: "Couldn't create the invite", cause: e });
    } finally {
      setCreating(false);
    }
  };

  const handleDelete = async (inviteId: string) => {
    try {
      await api.deleteInvite(workspace.slug, inviteId);
      setInvites((prev) => prev.filter((i) => i.id !== inviteId));
    } catch (e: unknown) {
      setError({ title: "Couldn't revoke the invite", cause: e });
    }
  };

  const handleCopyLink = (code: string) => {
    const url = `${serverOrigin()}/join/${code}`;
    void navigator.clipboard.writeText(url);
    setCopied(code);
    setTimeout(() => setCopied(null), 2000);
  };

  const handleDialogChange = (open: boolean) => {
    if (!open) {
      setEmail("");
      setRole("member");
      setError(null);
    }
    setShowInviteDialog(open);
  };

  const isExpired = (inv: Invite) => new Date(inv.expires_at) < new Date();
  const isUsedUp = (inv: Invite) => inv.max_uses > 0 && inv.use_count >= inv.max_uses;

  const canManage = workspace.role === "owner" || workspace.role === "admin";
  const seats = useSeatPrice(canManage ? workspace.slug : "");
  const takesSeat = (invited: string) => seats?.seats.roles.includes(invited) ?? false;
  const costOf = (invited: string) => (takesSeat(invited) ? seatCost(seats) : undefined);
  const roles = { member: t("Member"), admin: t("Admin"), viewer: t("Viewer") };

  if (!canManage) return null;

  return (
    <>
      <SettingsSection
        title={t("Invitations")}
        icon={<UserPlus size={14} />}
        data-testid="invite-manager"
        action={
          <ChangeButton
            size="sm"
            onClick={() => setShowInviteDialog(true)}
            data-testid="invite-open-dialog-btn"
          >
            Invite
          </ChangeButton>
        }
      >
        {error && (
          <ErrorNotice title={error.title} error={error.cause} variant="panel" className="mb-4" />
        )}

        <Card className="p-4">
          {loading ? (
            <SettingsTableShape columns={4} rows={1} />
          ) : invites.length === 0 ? (
            <div className="py-2 text-center text-sm text-muted-foreground">
              No pending invitations
            </div>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full border-collapse">
                <thead>
                  <tr className="border-b border-border">
                    <th className="px-4 py-2.5 text-left text-sm font-medium text-muted-foreground">
                      Recipient
                    </th>
                    <th className="px-4 py-2.5 text-left text-sm font-medium text-muted-foreground">
                      Role
                    </th>
                    <th className="px-4 py-2.5 text-left text-sm font-medium text-muted-foreground">
                      Expires
                    </th>
                    <th className="px-4 py-2.5 text-sm font-medium text-muted-foreground w-[100px]">
                      Actions
                    </th>
                  </tr>
                </thead>
                <tbody data-testid="invite-list">
                  {invites.map((inv) => {
                    const expired = isExpired(inv);
                    const usedUp = isUsedUp(inv);
                    const inactive = expired || usedUp;

                    return (
                      <tr
                        key={inv.id}
                        className={`border-b border-border/50 transition-colors hover:bg-accent/50 ${inactive ? "opacity-50" : ""}`}
                      >
                        <td className="px-4 py-2.5 text-sm font-medium">
                          {inv.email || "Anyone with link"}
                          {inv.max_uses > 0 && (
                            <span className="text-xs text-muted-foreground ml-2">
                              ({inv.use_count}/{inv.max_uses} used)
                            </span>
                          )}
                        </td>
                        <td className="px-4 py-2.5">
                          <Badge variant={inactive ? "outline" : "secondary"} className="text-xs">
                            {inv.role}
                          </Badge>
                        </td>
                        <td className="px-4 py-2.5 text-sm text-muted-foreground">
                          <span className="inline-flex items-center gap-1.5">
                            <Clock className="h-3 w-3" />
                            {expired ? "Expired" : new Date(inv.expires_at).toLocaleDateString()}
                          </span>
                        </td>
                        <td className="px-4 py-2.5">
                          <div className="flex gap-1 justify-end">
                            <Button
                              variant="ghost"
                              size="sm"
                              className="h-7 w-7 p-0"
                              onClick={() => handleCopyLink(inv.code)}
                              title="Copy invite link"
                              data-testid="invite-copy-link-btn"
                            >
                              {copied === inv.code ? (
                                <span className="text-xs text-success">OK</span>
                              ) : (
                                <Copy className="h-3.5 w-3.5" />
                              )}
                            </Button>
                            <Button
                              variant="ghost"
                              size="sm"
                              className="h-7 w-7 p-0 text-destructive hover:text-destructive"
                              onClick={() => handleDelete(inv.id)}
                              title="Revoke invite"
                              data-testid="invite-revoke-btn"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </Card>
      </SettingsSection>

      {/* Invite dialog */}
      <Dialog open={showInviteDialog} onOpenChange={handleDialogChange}>
        <DialogContent
          className="sm:max-w-[480px]"
          onInteractOutside={(e: Event) => e.preventDefault()}
        >
          <DialogHeader>
            <DialogTitle>Invite a person</DialogTitle>
          </DialogHeader>

          <div className="flex flex-col gap-4 py-2">
            <div>
              <Label className="text-muted-foreground">Email</Label>
              <Input
                value={email}
                onChange={(e: React.ChangeEvent<HTMLInputElement>) => setEmail(e.target.value)}
                placeholder="colleague@example.com"
                autoFocus
                className="mt-1"
                data-testid="invite-email-input"
                onKeyDown={(e: React.KeyboardEvent<HTMLInputElement>) =>
                  e.key === "Enter" && handleCreate()
                }
              />
            </div>
            <div>
              <Label className="text-muted-foreground">Role</Label>
              <Select value={role} onValueChange={setRole}>
                <SelectTrigger className="mt-1" data-testid="invite-role-select">
                  <SelectValue>{roles[role as keyof typeof roles]}</SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {Object.entries(roles).map(([value, label]) => (
                    <RoleItem key={value} value={value} label={label} cost={costOf(value)} />
                  ))}
                </SelectContent>
              </Select>
              {takesSeat(role) && <SeatNote known={seats} onOpenBilling={onOpenBilling} />}
            </div>
            {!sendsEmail && (
              <p className="text-sm text-muted-foreground">
                This server sends no emails. Copy the link from the list and send it yourself.
              </p>
            )}
            {error && <ErrorNotice title={error.title} error={error.cause} variant="inline" />}
          </div>

          <DialogFooter>
            <Button variant="outline" onClick={() => handleDialogChange(false)}>
              Cancel
            </Button>
            <Button
              onClick={handleCreate}
              disabled={creating || !email.trim()}
              data-testid="invite-submit-btn"
            >
              {sendsEmail
                ? creating
                  ? "Sending..."
                  : "Send invitation"
                : creating
                  ? "Creating..."
                  : "Create link"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
