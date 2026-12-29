import { useNavigate } from "@tanstack/react-router";
import { usePlatform } from "../platform";

const PAGE = "/account/delete";

/**
 * Opens the page that deletes the account. It ends with a fresh sign-in, which needs a
 * browser, so the desktop app opens it there.
 */
export function useAccountDeletion(): () => void {
  const navigate = useNavigate();
  const platform = usePlatform();
  return () => {
    if (platform.kind === "web") {
      void navigate({ to: PAGE, search: { problem: undefined } });
      return;
    }
    void platform.webBaseUrl?.().then((base) => {
      if (base) platform.openExternal(base.replace(/\/+$/, "") + PAGE);
    });
  };
}
