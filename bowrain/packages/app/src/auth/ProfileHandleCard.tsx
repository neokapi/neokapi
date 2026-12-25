import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams } from "@tanstack/react-router";
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  ErrorNotice,
  Input,
  Label,
  serverOrigin,
  useApi,
} from "@neokapi/ui";
import { useDebounced } from "@neokapi/ui-primitives";
import { currentUserQueryOptions, workspacesQueryOptions } from "../queries";

const HANDLE = /^[a-z0-9][a-z0-9-]{0,62}[a-z0-9]$/;

/** The address of the person's own workspace, and the form that changes it. */
export function ProfileHandleCard() {
  const api = useApi();
  const { data: user } = useQuery(currentUserQueryOptions(api));
  const [editing, setEditing] = useState(false);
  // The list of workspaces can hold somebody else's personal workspace. The
  // server says which one is this person's own.
  const handle = user?.handle;
  if (!handle) return null;

  return (
    <Card>
      <CardHeader>
        <CardTitle>Handle</CardTitle>
        <CardDescription>
          The address of your personal workspace. When you change it, links to the old address stop
          working, and each repository connected with kapi needs the new address in its kapi.yaml.
          Nobody else can take the old address for 30 days.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="flex items-center justify-between gap-3">
          <div className="text-sm" translate="no">
            <div className="font-medium">{handle}</div>
            <code className="text-xs text-muted-foreground">
              {new URL(serverOrigin()).host}/{handle}
            </code>
          </div>
          {!editing && (
            <Button variant="outline" size="sm" onClick={() => setEditing(true)}>
              Change handle
            </Button>
          )}
        </div>
        {editing && <HandleForm slug={handle} onClose={() => setEditing(false)} />}
      </CardContent>
    </Card>
  );
}

function HandleForm({ slug, onClose }: { slug: string; onClose: () => void }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { workspace: open } = useParams({ strict: false });
  const [draft, setDraft] = useState(slug);
  const settled = useDebounced(draft, 250);
  const changed = draft !== slug;
  const valid = HANDLE.test(draft);

  const check = useQuery({
    queryKey: ["slug-check", settled],
    queryFn: () => api.checkSlug(settled),
    enabled: settled !== slug && HANDLE.test(settled),
    gcTime: 0,
  });
  const answer = settled === draft ? check.data : undefined;
  // A reserved handle can be the one this workspace had, which the server
  // knows when the form is saved.
  const free = answer?.available || answer?.reason === "reserved";

  const save = useMutation({
    mutationFn: () => api.updateWorkspace(slug, { slug: draft }),
    onSuccess: (updated) => {
      // The workspace route looks an address up in this list.
      queryClient.setQueryData(workspacesQueryOptions(api).queryKey, (all) =>
        all?.map((w) => (w.id === updated.id ? { ...w, slug: updated.slug } : w)),
      );
      queryClient.setQueryData(
        currentUserQueryOptions(api).queryKey,
        (me) => me && { ...me, handle: updated.slug },
      );
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
      void queryClient.invalidateQueries({ queryKey: ["currentUser"] });
      onClose();
      if (open === slug)
        void navigate({
          to: "/$workspace/user-settings",
          params: { workspace: updated.slug },
          replace: true,
        });
    },
  });

  let hint = "";
  if (changed && !valid) hint = "Use 2 to 64 lowercase letters, numbers and hyphens.";
  else if (changed && answer?.available) hint = "Available";
  else if (changed && answer?.reason === "reserved")
    hint = "A workspace had that handle before. You can take it back if it was yours.";
  else if (changed && answer) hint = "That handle is not available.";

  return (
    <form
      className="space-y-3 border-t pt-4"
      onSubmit={(e: FormEvent) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <div className="space-y-1.5">
        <Label htmlFor="profile-handle">New handle</Label>
        <Input
          id="profile-handle"
          value={draft}
          onChange={(e) => setDraft(e.target.value.toLowerCase())}
          aria-describedby="profile-handle-hint"
          autoComplete="off"
          spellCheck={false}
          autoFocus
        />
        <p id="profile-handle-hint" role="status" className="text-xs text-muted-foreground">
          {hint}
        </p>
      </div>
      {save.error && (
        <ErrorNotice title="The handle was not changed" error={save.error} variant="inline" />
      )}
      <div className="flex gap-2">
        <Button type="submit" disabled={!changed || !valid || !free || save.isPending}>
          Save
        </Button>
        <Button type="button" variant="ghost" onClick={onClose} disabled={save.isPending}>
          Cancel
        </Button>
      </div>
    </form>
  );
}
