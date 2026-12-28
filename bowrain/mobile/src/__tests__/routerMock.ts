// expo-router for a screen's test, with the route's parameters held in memory:
// a screen that changes its part with router.setParams draws the new one.
//
//   jest.mock("expo-router", () => require("./routerMock").expoRouter);
import { useSyncExternalStore } from "react";

type Params = Record<string, string | undefined>;

let params: Params = {};
let focused = true;
const listeners = new Set<() => void>();
const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => listeners.delete(l);
};
const emit = () => listeners.forEach((l) => l());

/** The route a test starts at, on view unless it says otherwise. */
export function startAt(next: Params = {}, onView = true): void {
  params = next;
  focused = onView;
  emit();
}

const router = {
  push: jest.fn(),
  replace: jest.fn(),
  back: jest.fn(),
  navigate: jest.fn(),
  dismissTo: jest.fn(),
  setParams: jest.fn((next: Params) => startAt({ ...params, ...next }, focused)),
};

export const expoRouter = {
  router,
  useRouter: () => router,
  useNavigation: () => router,
  useRoute: () => ({ key: "the-screen" }),
  Stack: { Screen: () => null },
  Redirect: () => null,
  useLocalSearchParams: () => useSyncExternalStore(subscribe, () => params),
  useIsFocused: () => useSyncExternalStore(subscribe, () => focused),
  useFocusEffect: () => undefined,
};
