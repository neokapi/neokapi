// Entry: the workspace list when signed in, the sign-in screen when not.
//
// The stack also shows this screen in place of one that needs a session, when a
// link starts the app signed out. The router sends no focus event for a screen
// shown that way, and Redirect waits for one (expo/expo#55445), so this screen
// reads its focus and moves on itself.
import { router, useIsFocused } from "expo-router";
import { useEffect } from "react";

import { useAuth } from "../lib/auth";

export default function Index() {
  const { session } = useAuth();
  const focused = useIsFocused();
  const next = session ? "/workspaces" : "/sign-in";
  useEffect(() => {
    if (focused) router.replace(next);
  }, [focused, next]);
  return null;
}
