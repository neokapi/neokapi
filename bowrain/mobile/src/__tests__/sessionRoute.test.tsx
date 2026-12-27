// A session the server ends while the app is open leads to the sign-in
// screen, over the app's own root layout and router. The screens of a session
// are gone by then, so without a way on the person would see an empty page.
import { act, waitFor } from "@testing-library/react-native";
import { onlineManager } from "@tanstack/react-query";
import * as SecureStore from "expo-secure-store";
import Storage from "expo-sqlite/kv-store";
import { router, Slot } from "expo-router";
import { renderRouter, screen, type RenderRouterResult } from "expo-router/testing-library";
import type { ReactNode } from "react";
import { Text } from "react-native";

import * as rootLayout from "../app/_layout";
import Index from "../app/index";
import SignIn from "../app/sign-in";
import { useAuth } from "../lib/auth";

const SERVER = "http://server";

// The package resolves a React of its own here, which Metro does not. Its
// provider only remounts the screens for another language.
jest.mock("@neokapi/i18n-react/runtime", () => ({
  ...jest.requireActual("@neokapi/i18n-react/runtime"),
  NeokapiProvider: ({ children }: { children: ReactNode }) => children,
}));

// The stylesheet is compiled by Metro.
jest.mock("../global.css", () => ({}));

jest.mock("expo-web-browser", () => ({
  maybeCompleteAuthSession: () => undefined,
  openAuthSessionAsync: async () => ({ type: "cancel" }),
  openBrowserAsync: async () => ({ type: "cancel" }),
}));

// The app's own client, without the day-long collection timers that would keep
// the test process alive.
jest.mock("../lib/queryClient", () => ({
  ...jest.requireActual("../lib/queryClient"),
  createQueryClient: () => {
    const c = jest.requireActual("../lib/queryClient").createQueryClient();
    const { queries, mutations } = c.getDefaultOptions();
    c.setDefaultOptions({
      queries: { ...queries, gcTime: Infinity },
      mutations: { ...mutations, gcTime: Infinity },
    });
    return c;
  },
}));

let auth: ReturnType<typeof useAuth>;
function page(name: string) {
  return function Page() {
    auth = useAuth();
    return <Text>{`the ${name} page`}</Text>;
  };
}

const routes = {
  _layout: rootLayout,
  index: Index,
  "sign-in": SignIn,
  "(tabs)/_layout": () => <Slot />,
  "(tabs)/(home)/workspaces": page("home"),
  "[ws]/[project]/[locale]": page("deck"),
  ...Object.fromEntries(
    [
      "[ws]/[project]/reviewed",
      "[ws]/[project]/page",
      "[ws]/[project]/document",
      "[ws]/[project]/plan",
      "[ws]/[project]/languages",
      "review-languages",
      "[ws]/[project]/coordinates",
      "[ws]/[project]/context",
      "pick",
      "[ws]/[project]/pin",
      "[ws]/[project]/why",
      "server",
    ].map((name) => [name, page(name)]),
  ),
};

/** The answer to a renewal of the session. */
let refresh: () => Response;
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });
const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 20))));
/** A read the server refuses, which leads to a renewal of the session. */
const read = () => act(async () => void (await auth.client.me().catch(() => undefined)));

const realFetch = globalThis.fetch;
beforeEach(async () => {
  for (const key of Storage.getAllKeysSync()) Storage.removeItemSync(key);
  await SecureStore.setItemAsync(
    "bowrain.session",
    JSON.stringify({
      serverUrl: SERVER,
      accessToken: "old",
      refreshToken: "r1",
      userId: "u-anna",
      email: "anna@example.com",
    }),
  );
  refresh = () => json(401, { error: "the refresh token is not valid" });
  globalThis.fetch = (async (url: string) =>
    String(url).includes("/auth/refresh")
      ? refresh()
      : json(401, { error: "expired" })) as typeof globalThis.fetch;
});
afterEach(() => {
  globalThis.fetch = realFetch;
  onlineManager.setOnline(true);
});

/** The route on view: the router's own read, which the type of `screen` leaves out. */
const pathname = () => (screen as unknown as RenderRouterResult).getPathname();

async function openOnHome() {
  await renderRouter(routes, { initialUrl: "/" });
  // The router's test renderer holds the clock, and a renewal needs it.
  jest.useRealTimers();
  await waitFor(() => expect(screen.getByText("the home page")).toBeTruthy());
}

it("opens the sign-in screen when the session ends on Home", async () => {
  await openOnHome();
  await read();
  await settle();
  expect(pathname()).toBe("/sign-in");
  expect(screen.getByTestId("sign-in")).toBeTruthy();
});

it("opens the sign-in screen when the session ends in a deck", async () => {
  await openOnHome();
  await act(async () => router.push("/ws/p/nb"));
  await waitFor(() => expect(screen.getByText("the deck page")).toBeTruthy());
  await read();
  await settle();
  expect(pathname()).toBe("/sign-in");
  expect(screen.queryByText("the deck page")).toBeNull();
});

it("stays on Home when the server fails to renew the session", async () => {
  await openOnHome();
  refresh = () => json(503, { error: "try later" });
  await read();
  await settle();
  expect(auth.ended).toBeNull();
  expect(screen.getByText("the home page")).toBeTruthy();
});

it("opens the sign-in screen when a link opens the app signed out", async () => {
  await SecureStore.deleteItemAsync("bowrain.session");
  await renderRouter(routes, { initialUrl: "/ws/p/nb" });
  jest.useRealTimers();
  await settle();
  expect(pathname()).toBe("/sign-in");
  expect(screen.getByTestId("sign-in")).toBeTruthy();
});
