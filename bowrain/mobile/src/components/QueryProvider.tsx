// The query client the screens read through, with what is kept on the device:
// the server responses, and apart from them the person's decisions. It also
// applies a downloaded update, because both are saved before a reload.
import { onlineManager } from "@tanstack/react-query";
import {
  persistQueryClientSave,
  PersistQueryClientProvider,
} from "@tanstack/react-query-persist-client";
import * as SplashScreen from "expo-splash-screen";
import { useEffect, useState, type ReactNode } from "react";
import { AppState } from "react-native";

import { createUpdateController, loadUpdates, useUpdateReady } from "../lib/appUpdates";
import { useAuth } from "../lib/auth";
import { isBusy } from "../lib/busy";
import { releaseDue, resendLost } from "../lib/decisions";
import { createDecisionStore } from "../lib/decisionStore";
import { LoadAhead } from "../lib/loadAhead";
import {
  CACHE_BUSTER,
  CACHE_MAX_AGE,
  createPersister,
  createQueryClient,
  dehydrateOptions,
  startDecisionClock,
} from "../lib/queryClient";
import { forgetOpened } from "../lib/lastOpened";
import { useOnline } from "../lib/online";
import { resetReadings } from "../lib/reading";
import { setRecentProject } from "../lib/recentProject";
import { UpdateBanner } from "./UpdateBanner";

export function QueryProvider({ children }: { children: ReactNode }) {
  const { ready, client, session, run, ended } = useAuth();
  const [{ queryClient, decisions, persister }] = useState(() => {
    const queryClient = createQueryClient();
    const decisions = createDecisionStore(queryClient);
    return { queryClient, decisions, persister: createPersister(decisions) };
  });
  useEffect(() => {
    if (ready) void SplashScreen.hideAsync();
  }, [ready]);

  const serverUrl = session?.serverUrl;
  const userId = session?.userId;
  const email = session?.email;
  // Queued decisions are sent with this session's client, and kept for its account.
  useEffect(() => {
    if (serverUrl) decisions.open({ run, serverUrl, userId, email }, client);
  }, [decisions, client, run, serverUrl, userId, email]);

  useEffect(() => () => void decisions.close(false), [decisions]);

  useEffect(() => startDecisionClock(queryClient), [queryClient]);

  // Updates: checked on launch and on each return to the foreground, applied
  // at the next safe foreground or from the banner.
  const [updates] = useState(() =>
    createUpdateController({
      updates: loadUpdates(),
      // A new version may have to read everything again, so it waits for a connection.
      isBusy: () => isBusy() || !onlineManager.isOnline(),
      beforeReload: async () => {
        releaseDue(queryClient, Date.now(), true);
        await decisions.flush();
        await persistQueryClientSave({
          queryClient,
          persister,
          buster: CACHE_BUSTER,
          dehydrateOptions,
        });
      },
    }),
  );
  useEffect(() => {
    void updates.check(Date.now());
    const sub = AppState.addEventListener("change", (status) => {
      if (status === "active") void updates.foreground(Date.now());
    });
    return () => sub.remove();
  }, [updates]);
  const online = useOnline();
  const updateReady = useUpdateReady(updates) && online;

  // The end of a session drops the responses, the project the app shows and
  // what was opened last, so the next person on the device starts from nothing.
  // The decisions and the choice of what to read leave the device too when the
  // person signed out, which asks first. When the server ended the session,
  // they stay for the same person's next sign-in. The session's end has asked
  // for the removals on the device already (auth.tsx); this clears the memory.
  const signedOut = ready && !session;
  useEffect(() => {
    if (!signedOut) return;
    decisions.close(ended === "signed_out").catch(() => {
      // The removal is tried again (savedData.ts).
    });
    queryClient.clear();
    void persister.removeClient();
    setRecentProject(null);
    forgetOpened();
    if (ended === "signed_out") resetReadings();
  }, [signedOut, ended, queryClient, decisions, persister]);

  if (!ready) return null;
  return (
    <PersistQueryClientProvider
      client={queryClient}
      persistOptions={{
        persister,
        maxAge: CACHE_MAX_AGE,
        buster: CACHE_BUSTER,
        dehydrateOptions,
      }}
      onSuccess={() => {
        resendLost(queryClient);
        void queryClient.resumePausedMutations();
      }}
    >
      {children}
      {session ? <LoadAhead /> : null}
      {updateReady ? <UpdateBanner onRestart={() => void updates.apply()} /> : null}
    </PersistQueryClientProvider>
  );
}
