import { useNavigate, useSearch } from "@tanstack/react-router";
import { DeleteAccountPage } from "../../auth/DeleteAccountPage";

export { AccountDeletedPage } from "../../auth/DeleteAccountPage";

export function DeleteAccountRoute() {
  const { problem } = useSearch({ strict: false }) as { problem?: string };
  const navigate = useNavigate();
  return (
    <DeleteAccountPage problem={problem} onCancel={() => void navigate({ to: "/settings" })} />
  );
}
