import {
  Badge,
  Button,
  ChangeButton,
  Card,
  CoordinatesEditor,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Label,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  incompleteAxes,
} from "@neokapi/ui-primitives";
import { useState, useEffect, useCallback } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { Membership, ProjectMembership, RoleTemplate, Workspace } from "../types/api";
import { useApi } from "../context/ApiContext";
import { ErrorNotice } from "../errors";
import { CoordinateLine } from "../context-hub/profiles/Coordinates";
import { memberLabel } from "../hooks/useMembersApi";
import { RoleItem, SeatNote } from "./billing/SeatChoice";
import { editorSeatsKey, makesEditor, seatCost, useSeatPrice } from "./billing/seatPrice";
import { SettingsSection } from "./SettingsSection";
import { SettingsTableShape } from "./skeletons";
import { Users, UserPlus, Trash2, Pencil } from "./icons";
import { t } from "@neokapi/i18n-react/runtime";

interface ProjectMemberManagerProps {
  workspace: Workspace;
  projectId: string;
  projectLanguages: string[];
  /** Opens the Billing page. Absent for a person who cannot buy a seat. */
  onOpenBilling?: () => void;
}

export function ProjectMemberManager({
  workspace,
  projectId,
  projectLanguages,
  onOpenBilling,
}: ProjectMemberManagerProps) {
  const api = useApi();
  const queryClient = useQueryClient();
  const [members, setMembers] = useState<ProjectMembership[]>([]);
  const [roleTemplates, setRoleTemplates] = useState<RoleTemplate[]>([]);
  const [loading, setLoading] = useState(true);
  const [showDialog, setShowDialog] = useState(false);
  const [editingMember, setEditingMember] = useState<ProjectMembership | null>(null);
  const [people, setPeople] = useState<Membership[]>([]);
  const [userId, setUserId] = useState("");
  const [roleId, setRoleId] = useState("");
  const [selectedLanguages, setSelectedLanguages] = useState<string[]>([]);
  const [coordinates, setCoordinates] = useState<Record<string, string>>({});
  const [coordinateError, setCoordinateError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<{ title: string; cause?: unknown } | null>(null);

  const loadMembers = useCallback(async () => {
    try {
      const list = await api.listProjectMembers(workspace.slug, projectId);
      setMembers(list);
    } catch {
      setMembers([]);
    } finally {
      setLoading(false);
    }
  }, [api, workspace.slug, projectId]);

  const loadRoleTemplates = useCallback(async () => {
    try {
      const list = await api.listRoleTemplates(workspace.slug);
      setRoleTemplates(list);
    } catch {
      setRoleTemplates([]);
    }
  }, [api, workspace.slug]);

  useEffect(() => {
    void loadMembers();
    void loadRoleTemplates();
  }, [loadMembers, loadRoleTemplates]);

  const seatsChanged = () =>
    void queryClient.invalidateQueries({ queryKey: editorSeatsKey(workspace.slug) });

  const handleSave = async () => {
    if (!editingMember && !userId.trim()) return;
    if (!roleId) return;
    // A region naming an axis without a value is refused rather than dropped:
    // an axis the region does not constrain is an axis the grant is unbounded
    // on, so discarding the row would widen the grant instead of failing it.
    const blank = incompleteAxes(coordinates);
    if (blank.length > 0) {
      setCoordinateError(`${blank.join(", ")}: an axis needs a value, or remove it`);
      return;
    }
    setCoordinateError(null);
    const region = Object.keys(coordinates).length > 0 ? coordinates : undefined;
    setSaving(true);
    setError(null);
    try {
      if (editingMember) {
        const updated = await api.updateProjectMember(
          workspace.slug,
          projectId,
          editingMember.user_id,
          {
            role_id: roleId,
            languages: selectedLanguages.length > 0 ? selectedLanguages : undefined,
            coordinates: region,
          },
        );
        setMembers((prev) => prev.map((m) => (m.user_id === editingMember.user_id ? updated : m)));
      } else {
        const added = await api.addProjectMember(workspace.slug, projectId, {
          user_id: userId.trim(),
          role_id: roleId,
          languages: selectedLanguages.length > 0 ? selectedLanguages : undefined,
          coordinates: region,
        });
        setMembers((prev) => [added, ...prev]);
      }
      resetDialog();
      seatsChanged();
    } catch (e: unknown) {
      setError({ title: "Couldn't save the member", cause: e });
    } finally {
      setSaving(false);
    }
  };

  const handleRemove = async (memberId: string) => {
    try {
      await api.removeProjectMember(workspace.slug, projectId, memberId);
      setMembers((prev) => prev.filter((m) => m.user_id !== memberId));
      seatsChanged();
    } catch (e: unknown) {
      setError({ title: "Couldn't remove the member", cause: e });
    }
  };

  const handleEdit = (member: ProjectMembership) => {
    setEditingMember(member);
    setUserId(member.user_id);
    setRoleId(member.role_id);
    setSelectedLanguages(member.languages ?? []);
    setCoordinates(member.coordinates ?? {});
    setCoordinateError(null);
    setError(null);
    setShowDialog(true);
  };

  const handleOpenAdd = async () => {
    resetDialog();
    setShowDialog(true);
    try {
      setPeople(await api.listMembers(workspace.slug));
    } catch (e: unknown) {
      setError({ title: "Couldn't load the workspace's members", cause: e });
    }
  };
  // The workspace's members who are not on the project yet.
  const addable = people.filter((p) => !members.some((m) => m.user_id === p.user_id));

  const resetDialog = () => {
    setEditingMember(null);
    setUserId("");
    setRoleId("");
    setSelectedLanguages([]);
    setCoordinates({});
    setCoordinateError(null);
    setError(null);
    setShowDialog(false);
  };

  const handleDialogChange = (open: boolean) => {
    if (!open) {
      resetDialog();
    }
    setShowDialog(open);
  };

  const toggleLanguage = (lang: string) => {
    setSelectedLanguages((prev) =>
      prev.includes(lang) ? prev.filter((l) => l !== lang) : [...prev, lang],
    );
  };

  const getRoleName = (rId: string) => {
    const tmpl = roleTemplates.find((r) => r.id === rId);
    return tmpl?.display_name ?? tmpl?.name ?? rId;
  };

  const canManage = workspace.role === "owner" || workspace.role === "admin";
  const seats = useSeatPrice(canManage ? workspace.slug : "");
  const role = roleTemplates.find((r) => r.id === roleId);
  const costOf = (template: RoleTemplate) =>
    makesEditor(template.permission_names) ? seatCost(seats, userId) : undefined;

  if (!canManage) return null;

  return (
    <>
      <SettingsSection
        title={t("Members")}
        icon={<Users size={14} />}
        count={loading ? undefined : members.length}
        data-testid="project-member-manager"
        action={
          <ChangeButton size="sm" onClick={handleOpenAdd} data-testid="project-member-add-btn">
            <UserPlus className="h-4 w-4 mr-1" />
            Add member
          </ChangeButton>
        }
      >
        {error && (
          <ErrorNotice title={error.title} error={error.cause} variant="panel" className="mb-4" />
        )}

        <Card className="p-4">
          {loading ? (
            <SettingsTableShape columns={5} rows={2} />
          ) : members.length === 0 ? (
            <div className="py-8 text-center text-sm text-muted-foreground">No project members</div>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full border-collapse">
                <thead>
                  <tr className="border-b border-border">
                    <th className="px-4 py-2.5 text-left text-sm font-medium text-muted-foreground">
                      User
                    </th>
                    <th className="px-4 py-2.5 text-left text-sm font-medium text-muted-foreground">
                      Role
                    </th>
                    <th className="px-4 py-2.5 text-left text-sm font-medium text-muted-foreground">
                      Languages
                    </th>
                    <th className="px-4 py-2.5 text-left text-sm font-medium text-muted-foreground">
                      Part of the content
                    </th>
                    <th className="px-4 py-2.5 text-sm font-medium text-muted-foreground w-[100px]">
                      Actions
                    </th>
                  </tr>
                </thead>
                <tbody data-testid="project-member-list">
                  {members.map((member) => (
                    <tr
                      key={member.user_id}
                      className="border-b border-border/50 transition-colors hover:bg-accent/50"
                    >
                      <td className="min-w-40 px-4 py-2.5 text-sm font-medium">
                        {memberLabel(member)}
                      </td>
                      <td className="px-4 py-2.5">
                        <Badge variant="secondary" className="text-xs">
                          {getRoleName(member.role_id)}
                        </Badge>
                      </td>
                      <td className="px-4 py-2.5">
                        {member.languages && member.languages.length > 0 ? (
                          <div className="flex flex-wrap gap-1">
                            {member.languages.map((lang) => (
                              <Badge key={lang} variant="outline" className="text-xs">
                                {lang}
                              </Badge>
                            ))}
                          </div>
                        ) : (
                          <span className="text-xs text-muted-foreground">All languages</span>
                        )}
                      </td>
                      <td className="px-4 py-2.5">
                        {member.coordinates && Object.keys(member.coordinates).length > 0 ? (
                          <CoordinateLine coordinates={member.coordinates} />
                        ) : (
                          <span className="text-xs text-muted-foreground">Everywhere</span>
                        )}
                      </td>
                      <td className="px-4 py-2.5">
                        <div className="flex gap-1 justify-end">
                          <Button
                            variant="ghost"
                            size="sm"
                            className="h-7 w-7 p-0"
                            onClick={() => handleEdit(member)}
                            title="Edit member"
                            data-testid="project-member-edit-btn"
                          >
                            <Pencil className="h-3.5 w-3.5" />
                          </Button>
                          <Button
                            variant="ghost"
                            size="sm"
                            className="h-7 w-7 p-0 text-destructive hover:text-destructive"
                            onClick={() => handleRemove(member.user_id)}
                            title="Remove member"
                            data-testid="project-member-remove-btn"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
      </SettingsSection>

      {/* Add/Edit member dialog */}
      <Dialog open={showDialog} onOpenChange={handleDialogChange}>
        <DialogContent
          className="sm:max-w-[480px]"
          onInteractOutside={(e: Event) => e.preventDefault()}
        >
          <DialogHeader>
            <DialogTitle>{editingMember ? "Edit member" : "Add member"}</DialogTitle>
          </DialogHeader>

          <div className="flex flex-col gap-4 py-2">
            <div>
              <Label className="text-muted-foreground">Person</Label>
              {editingMember ? (
                <p className="mt-1 text-sm" translate="no">
                  {memberLabel(editingMember)}
                </p>
              ) : (
                <Select value={userId} onValueChange={setUserId}>
                  <SelectTrigger
                    className="mt-1"
                    aria-label={t("Person")}
                    data-testid="project-member-person-select"
                  >
                    <SelectValue placeholder={t("Choose a member of the workspace")} />
                  </SelectTrigger>
                  <SelectContent>
                    {addable.map((m) => (
                      <SelectItem key={m.user_id} value={m.user_id}>
                        {memberLabel(m)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
            </div>
            <div>
              <Label className="text-muted-foreground">Role</Label>
              <Select value={roleId} onValueChange={setRoleId}>
                <SelectTrigger className="mt-1" data-testid="project-member-role-select">
                  <SelectValue placeholder="Select a role">
                    {role && (role.display_name || role.name)}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {roleTemplates.map((tmpl) => (
                    <RoleItem
                      key={tmpl.id}
                      value={tmpl.id}
                      label={tmpl.display_name || tmpl.name}
                      cost={costOf(tmpl)}
                    />
                  ))}
                </SelectContent>
              </Select>
              {makesEditor(role?.permission_names) && (
                <SeatNote known={seats} userId={userId} onOpenBilling={onOpenBilling} />
              )}
            </div>
            <div>
              <Label className="text-muted-foreground">Languages</Label>
              <p className="text-xs text-muted-foreground mt-0.5 mb-2">
                Leave empty for access to all languages.
              </p>
              <div className="flex flex-wrap gap-1.5">
                {projectLanguages.map((lang) => {
                  const active = selectedLanguages.includes(lang);
                  return (
                    <Badge
                      key={lang}
                      variant={active ? "default" : "outline"}
                      className="cursor-pointer text-xs select-none"
                      onClick={() => toggleLanguage(lang)}
                      data-testid={`project-member-lang-${lang}`}
                    >
                      {lang}
                    </Badge>
                  );
                })}
              </div>
            </div>
            <div>
              <Label className="text-muted-foreground">Part of the content</Label>
              <p className="text-xs text-muted-foreground mt-0.5 mb-2">
                Leave empty for all of the content, or enter a part, such as brand and acme. An
                editor of a part changes the terms there, and suggests changes elsewhere.
              </p>
              <CoordinatesEditor
                value={coordinates}
                onChange={(next) => {
                  setCoordinates(next ?? {});
                  setCoordinateError(null);
                }}
                allowNewAxis
                requireValues
                emptyText="All of the content."
                testId="project-member-coordinates"
              />
              {coordinateError && (
                <p
                  className="mt-1.5 text-xs text-destructive"
                  data-testid="project-member-coordinates-error"
                >
                  {coordinateError}
                </p>
              )}
            </div>
            {error && <ErrorNotice title={error.title} error={error.cause} variant="inline" />}
          </div>

          <DialogFooter>
            <Button variant="outline" onClick={() => handleDialogChange(false)}>
              Cancel
            </Button>
            <Button
              onClick={handleSave}
              disabled={saving || (!editingMember && !userId.trim()) || !roleId}
              data-testid="project-member-save-btn"
            >
              {saving ? "Saving..." : editingMember ? "Update" : "Add Member"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
