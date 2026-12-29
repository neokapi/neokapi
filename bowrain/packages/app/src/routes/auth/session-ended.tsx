import { useSearch } from "@tanstack/react-router";
import { SessionEndedPage } from "../../auth/SessionEndedPage";

export function SessionEndedRoute() {
  const { return: returnPath } = useSearch({ strict: false }) as { return?: string };
  return <SessionEndedPage returnPath={returnPath} />;
}
