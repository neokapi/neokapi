// The session: sign-in through the server, tokens in the platform keychain,
// and one shared API client that refreshes its access token on a 401.
//
// The server brokers the OIDC flow with the workspace's identity provider
// (Keycloak locally, Cognito in production), because the API accepts only the
// server's own tokens. The app opens the server's sign-in route in a browser
// session with a PKCE challenge and a random state; the person signs in at the
// identity provider; the server redirects to bowrain://auth/callback with a
// one-time code and the state. The app checks the state and redeems the code
// with the PKCE verifier by POST, so the tokens arrive only in a response body.
//
// Sign-out revokes the session on the server and, where the platform keeps the
// identity provider's cookie, ends the provider's session too, so the next
// sign-in can be another account (authSession.ts).
import {
  ApiError,
  createBowrainClient,
  isAccountDeleted,
  type BowrainClient,
  type User,
} from "@neokapi/bowrain-client";
import { onlineManager } from "@tanstack/react-query";
import { makeRedirectUri } from "expo-auth-session";
import * as Crypto from "expo-crypto";
import * as SecureStore from "expo-secure-store";
import * as WebBrowser from "expo-web-browser";
import { Platform } from "react-native";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { ReactNode } from "react";

import { authSessionOptions, endProviderSession } from "./authSession";
import { readCallback } from "./callback";
import { authRedirectPath, defaultServerUrl, signedOutRedirectUri } from "./config";
import { createPkce } from "./pkce";
import { serverReach } from "./reachability";
import {
  closeSavedData,
  endSavedData,
  hasEndedSession,
  keysOfSession,
  startSavedData,
} from "./savedData";
import { loadServerChoice } from "./serverChoice";

WebBrowser.maybeCompleteAuthSession();

const SESSION_KEY = "bowrain.session";

export interface Session {
  serverUrl: string;
  accessToken: string;
  refreshToken?: string;
  userId?: string;
  email?: string;
  name?: string;
}

export type SignInResult =
  | { ok: true }
  | { ok: false; reason: "cancelled" | "failed"; message?: string };

/** How the last session of this run ended: the person signed out, or the server refused it. */
export type SessionEnd = "signed_out" | "refused";

interface AuthState {
  ready: boolean;
  session: Session | null;
  /**
   * The number of the session in this run of the app: 0 for the one the app
   * started with, and one more for each sign-in.
   */
  run: number;
  /** Set once a session ends while the app runs, until the next one starts. */
  ended: SessionEnd | null;
  client: BowrainClient;
  signIn: (serverUrl: string) => Promise<SignInResult>;
  signOut: () => Promise<void>;
  /**
   * Opens the page that deletes the account, in a browser session. Once the account is
   * deleted there, the session ends and nothing of the person stays on the device.
   */
  deleteAccount: () => Promise<void>;
}

const AuthContext = createContext<AuthState | null>(null);

const deleteSession = () => SecureStore.deleteItemAsync(SESSION_KEY);

async function loadSession(): Promise<Session | null> {
  try {
    // Finish the end of a session that the last run began.
    if (hasEndedSession()) await endSavedData([], deleteSession);
    const raw = await SecureStore.getItemAsync(SESSION_KEY);
    if (raw) return JSON.parse(raw) as Session;
  } catch {
    // Without a session that can be read, the person signs in again.
  }
  // Nothing of an earlier session is read or kept, except the decisions that
  // wait for their person.
  closeSavedData(keysOfSession(null, false));
  return null;
}

/** How often the account of an unconfirmed session is asked for again. */
const CONFIRM_AGAIN_MS = 30 * 1000;

/** What a session keeps of the server's answer about its person. */
const accountOf = (me: User): Pick<Session, "userId" | "email" | "name"> => ({
  userId: me.id,
  email: me.email,
  name: me.shown_name || me.name,
});

export function AuthProvider({ children }: { children: ReactNode }) {
  const [ready, setReady] = useState(false);
  const [session, setSession] = useState<Session | null>(null);
  const [ended, setEnded] = useState<SessionEnd | null>(null);
  const [run, setRun] = useState(0);
  const sessionRef = useRef<Session | null>(null);
  /** The session that ended last, until the next one starts. */
  const endedRef = useRef<Session | null>(null);
  /** The last save of the session. Its deletion waits for it, so that it stays deleted. */
  const saving = useRef<Promise<void>>(Promise.resolve());
  const refreshing = useRef<Promise<string | null> | null>(null);
  const signingOut = useRef<Promise<void> | null>(null);
  const deleting = useRef(false);
  const serverUrl = session?.serverUrl;

  const update = useCallback(async (s: Session) => {
    sessionRef.current = s;
    setSession(s);
    saving.current = SecureStore.setItemAsync(SESSION_KEY, JSON.stringify(s));
    await saving.current;
  }, []);

  const end = useCallback(async (how: SessionEnd) => {
    // The server can end the session while the person signs out, and the
    // sign-out that follows is for that session.
    const who = sessionRef.current ?? endedRef.current;
    const saved = endSavedData(keysOfSession(who, how === "signed_out"), async () => {
      await saving.current.catch(() => undefined);
      await deleteSession();
    });
    endedRef.current = who;
    sessionRef.current = null;
    setEnded(how);
    setSession(null);
    await saved;
  }, []);

  useEffect(() => {
    void Promise.all([loadSession(), loadServerChoice()]).then(([s]) => {
      sessionRef.current = s;
      setSession(s);
      setReady(true);
    });
  }, []);

  const client = useMemo(() => {
    // One refresh at a time: concurrent 401s wait for the same rotation,
    // because the server consumes a refresh token on use.
    const refresh = (): Promise<string | null> => {
      if (refreshing.current) return refreshing.current;
      const current = sessionRef.current;
      if (!current?.refreshToken) return Promise.resolve(null);
      const run = createBowrainClient({
        baseUrl: current.serverUrl,
        fetch: serverReach.fetch,
        getAccessToken: () => null,
      })
        .refresh(current.refreshToken)
        .then(async (tokens) => {
          // The session ended, or another one started, while this one was
          // refreshed, so the new tokens are not used.
          const now = sessionRef.current;
          if (!now || now.refreshToken !== current.refreshToken) return null;
          await update({
            ...now,
            accessToken: tokens.access_token,
            refreshToken: tokens.refresh_token ?? current.refreshToken,
          });
          return tokens.access_token;
        })
        .catch(async (err: unknown) => {
          // Only a refusal ends the session. A lost connection and a failure of
          // the server keep it.
          const refused = err instanceof ApiError && err.status < 500 && err.status !== 429;
          if (!refused) throw err;
          // The server refuses with JSON. Any other text is the page of a filter in the
          // network, which says nothing about the session.
          if (typeof err.body !== "object") {
            throw new TypeError("the network answered in place of the server");
          }
          // A session the person has signed out of has ended already, and how it
          // ended decides what stays on the device (QueryProvider.tsx).
          if (sessionRef.current?.refreshToken === current.refreshToken) await end("refused");
          return null;
        })
        .finally(() => {
          refreshing.current = null;
        });
      refreshing.current = run;
      return run;
    };
    // The client reads the tokens through the ref, so it is built once per server.
    return createBowrainClient({
      baseUrl: serverUrl ?? defaultServerUrl,
      fetch: serverReach.fetch,
      getAccessToken: () => sessionRef.current?.accessToken ?? null,
      onUnauthorized: refresh,
    });
  }, [update, end, serverUrl]);

  useEffect(() => serverReach.setServer(serverUrl), [serverUrl]);

  // A sign-in keeps its session when the server could not be asked who the
  // person is. The account is asked for again until it is known, because the
  // person's decisions are kept on the device under it.
  const unconfirmed = session !== null && !session.userId;
  useEffect(() => {
    if (!unconfirmed) return;
    let live = true;
    const ask = () =>
      client.me().then(
        (me) => {
          const now = sessionRef.current;
          if (live && now && !now.userId) void update({ ...now, ...accountOf(me) });
        },
        () => undefined,
      );
    void ask();
    const timer = setInterval(() => void ask(), CONFIRM_AGAIN_MS);
    const unsubscribe = onlineManager.subscribe((online) => {
      if (online) void ask();
    });
    return () => {
      live = false;
      clearInterval(timer);
      unsubscribe();
    };
  }, [unconfirmed, client, run, update]);

  const signIn = useCallback(
    async (serverUrl: string): Promise<SignInResult> => {
      const base = serverUrl.replace(/\/+$/, "");
      const redirectUri = makeRedirectUri({ scheme: "bowrain", path: authRedirectPath });
      const pkce = await createPkce();
      const state = Crypto.randomUUID();
      const anon = createBowrainClient({ baseUrl: base, getAccessToken: () => null });
      const result = await WebBrowser.openAuthSessionAsync(
        anon.loginUrl(redirectUri, pkce.challenge, state),
        redirectUri,
        authSessionOptions(Platform.OS),
      );
      if (result.type !== "success") return { ok: false, reason: "cancelled" };
      const cb = readCallback(result.url, state);
      if (!cb.ok) return { ok: false, reason: "failed", message: cb.message };
      // The tokens come only from the response body of the code exchange.
      const tokens = await anon.exchangeCode(cb.code, pkce.verifier, redirectUri);
      const next: Session = {
        serverUrl: base,
        accessToken: tokens.access_token,
        refreshToken: tokens.refresh_token,
      };
      try {
        const me = await createBowrainClient({
          baseUrl: base,
          getAccessToken: () => next.accessToken,
        }).me();
        Object.assign(next, accountOf(me));
      } catch {
        // The session stands without it, and the account is asked for again.
      }
      await startSavedData();
      endedRef.current = null;
      setEnded(null);
      setRun((n) => n + 1);
      await update(next);
      return { ok: true };
    },
    [update],
  );

  // One sign-out at a time: a second tap waits for the first rather than
  // opening a second browser session over it.
  const signOut = useCallback((): Promise<void> => {
    if (signingOut.current) return signingOut.current;
    const run = (async () => {
      let endSessionUrl: string | undefined;
      try {
        ({ endSessionUrl } = await client.logout({ postLogoutRedirectUri: signedOutRedirectUri }));
      } catch {
        // Signing out on the device does not depend on reaching the server.
      }
      await end("signed_out");
      await endProviderSession({
        platform: Platform.OS,
        endSessionUrl,
        redirectUri: signedOutRedirectUri,
        open: WebBrowser.openAuthSessionAsync,
      });
    })().finally(() => {
      signingOut.current = null;
    });
    signingOut.current = run;
    return run;
  }, [client, end]);

  const deleteAccount = useCallback(async () => {
    const before = sessionRef.current;
    // One page at a time, also after a second tap.
    if (!before || deleting.current) return;
    deleting.current = true;
    await WebBrowser.openAuthSessionAsync(
      `${before.serverUrl}/account/delete`,
      null,
      authSessionOptions(Platform.OS),
    ).finally(() => {
      deleting.current = false;
    });
    // The person closes the page, so its result does not tell what happened there. A
    // request in the meantime may have ended the session, so its last token is used.
    const { serverUrl, accessToken } = sessionRef.current ?? endedRef.current ?? before;
    const former = createBowrainClient({
      baseUrl: serverUrl,
      fetch: serverReach.fetch,
      getAccessToken: () => accessToken,
    });
    try {
      await former.me();
    } catch (err) {
      if (isAccountDeleted(err)) await end("signed_out");
    }
  }, [end]);

  const value = useMemo(
    () => ({ ready, session, run, ended, client, signIn, signOut, deleteAccount }),
    [ready, session, run, ended, client, signIn, signOut, deleteAccount],
  );
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthState {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error("useAuth is used outside AuthProvider");
  return ctx;
}

/**
 * The signed-in person's id, or undefined outside a session. Unlike useAuth
 * it answers outside AuthProvider too, for a preference kept per person on a
 * component that a test or a sheet draws alone.
 */
export function useSignedInUserId(): string | undefined {
  return useContext(AuthContext)?.session?.userId;
}
