import { describe, it, expect } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AuditLogView, type AuditLogViewProps } from "../components/AuditLogView";
import { auditActorName } from "../hooks/useMembersApi";
import type { AuditEntry } from "../types/api";

const entry: AuditEntry = {
  id: 1,
  chain_key: "ws-1",
  workspace_id: "ws-1",
  project_id: "p1",
  event_type: "member.role_changed",
  actor: "u-ada",
  source: "server",
  resource_type: "project_member",
  resource_id: "u-sam",
  data: "{}",
  created_at: "2026-12-24T08:00:00Z",
};

const nameOf = auditActorName([
  { user_id: "u-ada", workspace_id: "ws-1", role: "owner", user: { id: "u-ada", name: "Ada" } },
  { user_id: "u-sam", workspace_id: "ws-1", role: "member", user: { id: "u-sam", name: "Sam" } },
]);

const link: AuditLogViewProps["link"] = (at, project, props) => (
  <a href={`#${project}:${at.stream}:${at.doc}:${at.block ?? ""}:${at.edition ?? ""}`} {...props} />
);

describe("AuditLogView", () => {
  it("names who acted and the member it was about, and keeps the ids in the details", async () => {
    render(<AuditLogView title="Audit log" entries={[entry]} nameOf={nameOf} link={link} />);
    expect(screen.getByText("Ada")).toBeInTheDocument();
    expect(screen.getByText(/· Sam/)).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent("u-ada");
    expect(document.body).not.toHaveTextContent("u-sam");

    await userEvent.click(screen.getByRole("button", { name: "Details" }));
    expect(screen.getByText("u-ada")).toBeInTheDocument();
    expect(screen.getByText("project_member u-sam")).toBeInTheDocument();
  });

  it("shows both people of a hand-over, also when one has left", () => {
    const handedOver = (id: number, from: string, to: string) => ({
      ...entry,
      id,
      event_type: "member.owner_changed",
      resource_type: "workspace_member",
      resource_id: "u-gone",
      data: JSON.stringify({ from_user: "u-ada", from_name: from, to_user: "u-sam", to_name: to }),
    });
    render(
      <AuditLogView
        title="Audit log"
        entries={[handedOver(1, "Ada Lovelace", "Kim Ito"), handedOver(2, "", "")]}
        nameOf={nameOf}
        link={link}
      />,
    );
    expect(
      screen.getByText("Handed over the workspace from Ada Lovelace to Kim Ito"),
    ).toBeInTheDocument();
    expect(screen.getByText("Handed over the workspace from Ada to Sam")).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent("Not a member");
  });

  it("shows a deleted account as a former member", () => {
    const former = {
      ...entry,
      event_type: "member.owner_changed",
      resource_type: "workspace_member",
      data: JSON.stringify({ from_user: "u-kim", to_user: "u-sam", to_name: "Sam" }),
      actor: "u-kim",
      former: ["u-kim"],
    };
    const left = { ...entry, id: 2, event_type: "member.removed", resource_id: "u-kim" };
    render(
      <AuditLogView
        title="Audit log"
        entries={[former, { ...left, former: ["u-kim"] }]}
        nameOf={nameOf}
        link={link}
      />,
    );
    expect(
      screen.getByText("Handed over the workspace from Former member to Sam"),
    ).toBeInTheDocument();
    expect(screen.getAllByText("Former member", { exact: false })).toHaveLength(3);
    expect(document.body).not.toHaveTextContent("Not a member");
  });

  it("says that the owner approved their own work alone", () => {
    const alone = (event_type: string, data: Record<string, string>) => ({
      ...entry,
      id: Object.keys(data).length + event_type.length,
      event_type,
      data: JSON.stringify(data),
    });
    render(
      <AuditLogView
        title="Audit log"
        entries={[
          alone("changeset.approved", { review_basis: "solo_owner" }),
          alone("context.self_review", { basis: "solo_owner" }),
          alone("changeset.merged", { review_basis: "peer" }),
          alone("context.self_review", { basis: "self_warned", mode: "warn" }),
          alone("context.self_review", { basis: "unknown_author", mode: "off", item: "c-1" }),
        ]}
        nameOf={nameOf}
        link={link}
      />,
    );
    expect(screen.getAllByText(/approved alone, as the only reviewer/)).toHaveLength(2);
    expect(screen.getByText(/Approved a change/)).toBeInTheDocument();
    expect(screen.getAllByText(/Kept their own work/)).toHaveLength(2);
    expect(screen.getByText(/Kept an item without a known author/)).toBeInTheDocument();
  });

  it("tells a change that somebody withdrew from one that had nothing left to do", () => {
    const closed = (id: number, data: Record<string, string>) => ({
      ...entry,
      id,
      event_type: "changeset.abandoned",
      data: JSON.stringify(data),
    });
    render(
      <AuditLogView
        title="Audit log"
        entries={[closed(1, {}), closed(2, { nothing_left: "true" })]}
        nameOf={nameOf}
      />,
    );
    expect(screen.getByText(/Withdrew a change/)).toBeInTheDocument();
    expect(screen.getByText(/Closed a change that had nothing left to do/)).toBeInTheDocument();
  });

  it("keeps a resource's code out of the row", () => {
    render(
      <AuditLogView
        title="Audit log"
        entries={[
          { ...entry, event_type: "role.template.deleted", resource_type: "role_template" },
        ]}
        nameOf={nameOf}
        link={link}
      />,
    );
    expect(document.body).not.toHaveTextContent("role_template");
  });

  it("links an entry to the text it is about, and counts several", async () => {
    const block = (id: number, data: Record<string, string>, at?: AuditEntry["at"]) => ({
      ...entry,
      id,
      event_type: "block.updated",
      resource_type: undefined,
      resource_id: undefined,
      data: JSON.stringify(data),
      at,
    });
    render(
      <AuditLogView
        title="Audit log"
        entries={[
          block(
            1,
            { block_id: "4be1f0aa-01", item_name: "help/returns.md" },
            { stream: "main", doc: "help/returns.md", block: "intro", edition: "nb" },
          ),
          block(2, { block_ids: "a,b,c", block_count: "3", item_name: "app/en.json" }),
          block(3, { block_id: "77aa21cc-02" }),
        ]}
        nameOf={nameOf}
        link={link}
      />,
    );
    const place = screen.getByRole("link", { name: "help/returns.md" });
    expect(place).toHaveAttribute("href", "#p1:main:help/returns.md:intro:nb");
    expect(screen.getAllByText(/help\/returns\.md/)).toHaveLength(1);
    expect(screen.getByText(/app\/en\.json · 3 blocks/)).toBeInTheDocument();
    // A code says nothing to a reader. The details hold it.
    expect(document.body).not.toHaveTextContent("4be1f0aa");
    expect(document.body).not.toHaveTextContent("77aa21cc");

    await userEvent.click(place);
    expect(document.body).not.toHaveTextContent("4be1f0aa");
  });
});
