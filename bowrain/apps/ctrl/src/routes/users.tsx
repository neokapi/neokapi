import { useState, useCallback } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { FilterBar, useSetBreadcrumb, PageContainer } from "@neokapi/ui";
import { listUsers, getUser, setInternalAccount } from "../api";
import { UserDetails } from "../components/UserDetails";
import { UserTable } from "../components/UserTable";
import { useUrlFilters } from "../hooks/useUrlFilters";

export function UsersRoute() {
  useSetBreadcrumb("Users");
  const queryClient = useQueryClient();
  const { filters, search, setFilters, setSearch } = useUrlFilters([], "/users");
  const [selectedUserId, setSelectedUserId] = useState<string | null>(null);

  const { data: users, isLoading } = useQuery({
    queryKey: ["admin", "users", search],
    queryFn: () => listUsers({ q: search || undefined }),
  });

  const { data: userDetail } = useQuery({
    queryKey: ["admin", "user", selectedUserId],
    queryFn: () => getUser(selectedUserId!),
    enabled: !!selectedUserId,
  });

  const mark = useMutation({
    mutationFn: ({ id, internal }: { id: string; internal: boolean }) =>
      setInternalAccount(id, internal),
    onSuccess: (_, { id }) =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["admin", "users"] }),
        queryClient.invalidateQueries({ queryKey: ["admin", "user", id] }),
      ]),
  });
  const { reset } = mark;

  const handleRowClick = useCallback(
    (id: string) => {
      reset();
      setSelectedUserId((prev) => (prev === id ? null : id));
    },
    [reset],
  );

  return (
    <PageContainer width="wide" className="space-y-4">
      <FilterBar
        filters={filters}
        onFiltersChange={setFilters}
        search={search}
        onSearchChange={setSearch}
        fields={[]}
        placeholder="Search by email..."
      />

      <UserTable
        users={users ?? []}
        loading={isLoading}
        selectedUserId={selectedUserId}
        onRowClick={handleRowClick}
      />

      {selectedUserId && userDetail && (
        <UserDetails
          detail={userDetail}
          onInternalAccountChange={(internal) => mark.mutate({ id: userDetail.user.id, internal })}
          saving={mark.isPending}
          error={mark.isError ? "The mark was not saved. Try again." : undefined}
        />
      )}
    </PageContainer>
  );
}
