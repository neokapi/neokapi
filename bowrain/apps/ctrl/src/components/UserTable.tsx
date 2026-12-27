import { Badge, cn } from "@neokapi/ui";
import type { AdminUser } from "../types";

interface UserTableProps {
  users: AdminUser[];
  loading: boolean;
  selectedUserId: string | null;
  onRowClick: (id: string) => void;
}

export function UserTable({ users, loading, selectedUserId, onRowClick }: UserTableProps) {
  if (loading) {
    return (
      <div className="rounded-lg border p-8 text-center text-sm text-muted-foreground">
        Loading users...
      </div>
    );
  }

  if (users.length === 0) {
    return (
      <div className="rounded-lg border p-8 text-center text-sm text-muted-foreground">
        No users found.
      </div>
    );
  }

  return (
    <div className="rounded-lg border">
      <table className="w-full text-sm">
        <thead>
          <tr className="border-b bg-muted/50">
            <th className="px-4 py-2 text-left font-medium">Email</th>
            <th className="px-4 py-2 text-left font-medium">Name</th>
            <th className="px-4 py-2 text-left font-medium">Created</th>
          </tr>
        </thead>
        <tbody className="divide-y">
          {users.map((user) => (
            <tr
              key={user.id}
              onClick={() => onRowClick(user.id)}
              className={cn(
                "hover:bg-muted/30 cursor-pointer",
                selectedUserId === user.id && "bg-muted/50",
              )}
            >
              <td className="px-4 py-2 font-medium">
                <span className="mr-2">{user.email}</span>
                {user.internal_account && <Badge variant="secondary">Internal or test</Badge>}
              </td>
              <td className="px-4 py-2">{user.name}</td>
              <td className="px-4 py-2 text-muted-foreground">
                {new Date(user.created_at).toLocaleDateString()}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
