import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import {
  discardAllPendingSaves,
  hasPendingSaves,
  recordPendingEdit,
  setPendingSavesUser,
} from "../pendingSaves";
import { watchInput } from "../reload";
import { lazyRoute } from "./lazy-route";

// The error texts for a route script or stylesheet that is not on the server any
// more. Safari's text has no address in it.
const CHROME = "Failed to fetch dynamically imported module: http://localhost/assets/late-1.js";
const FIREFOX = "error loading dynamically imported module: http://localhost/assets/late-1.js";
const SAFARI = "Importing a module script failed.";
const STYLESHEET = "Unable to preload CSS for /assets/late-1.css";

const NOTICE = "This page could not be loaded";

const reload = vi.fn();
const reportError = vi.fn();
const realLocation = window.location;
let stopWatching = () => {};

/** Puts the first script of a build on the page, as its index.html does. */
function build(name: string) {
  document.head.innerHTML = `<script type="module" src="/assets/index-${name}.js"></script>`;
}

function FirstPage() {
  return (
    <>
      <p>First page</p>
      <input aria-label="Search" />
    </>
  );
}

/**
 * Opens the app on its first page, types a text in the named field, and goes
 * to a route whose code loads late.
 */
async function goTo(load: () => Promise<{ Late: () => React.JSX.Element }>, field = "") {
  const root = createRootRoute({
    component: () => (
      <>
        <input aria-label="Workspace name" />
        <Outlet />
      </>
    ),
  });
  const routes = [
    createRoute({ getParentRoute: () => root, path: "/", component: FirstPage }),
    createRoute({ getParentRoute: () => root, path: "/late", component: lazyRoute(load, "Late") }),
  ];
  const router = createRouter({
    routeTree: root.addChildren(routes),
    history: createMemoryHistory({ initialEntries: ["/"] }),
    defaultErrorComponent: ({ error }) => <p>{(error as Error).message}</p>,
  });
  const page = render(<RouterProvider router={router as never} />);
  await screen.findByText("First page");
  if (field) fireEvent.input(screen.getByLabelText(field), { target: { value: "Acme" } });
  await router.navigate({ to: "/late" as never });
  return page;
}

const missing = (text: string) => () => Promise.reject(new TypeError(text));

beforeEach(() => {
  sessionStorage.clear();
  build("one");
  vi.stubGlobal("reportError", reportError);
  Object.defineProperty(window, "location", {
    configurable: true,
    value: { origin: realLocation.origin, href: realLocation.href, reload },
  });
  stopWatching = watchInput();
});

afterEach(() => {
  stopWatching();
  discardAllPendingSaves();
  setPendingSavesUser(null);
  Object.defineProperty(window, "location", { configurable: true, value: realLocation });
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  reload.mockReset();
  reportError.mockReset();
  document.head.innerHTML = "";
});

describe("a route whose code is on the server", () => {
  it("shows its page", async () => {
    await goTo(() => Promise.resolve({ Late: () => <p>Late page</p> }));
    expect(await screen.findByText("Late page")).toBeInTheDocument();
    expect(reload).not.toHaveBeenCalled();
  });
});

describe("a route whose code is not on the server any more", () => {
  it.each([
    ["Chrome", CHROME],
    ["Firefox", FIREFOX],
    ["Safari", SAFARI],
    ["a stylesheet", STYLESHEET],
  ])("reloads the page: %s", async (_, text) => {
    await goTo(missing(text));
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
    expect(screen.queryByText(text)).not.toBeInTheDocument();
  });

  it("reloads the page once for a build, and then shows a notice", async () => {
    const first = await goTo(missing(SAFARI));
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
    expect(reportError).not.toHaveBeenCalled();
    first.unmount();

    // The page came back with the same build, and another file is missing.
    await goTo(missing(CHROME));
    expect(await screen.findByText(NOTICE)).toBeInTheDocument();
    expect(reload).toHaveBeenCalledTimes(1);
    expect(reportError).toHaveBeenCalledTimes(1);
  });

  it("reloads again after the next deployment, with the same text", async () => {
    for (const [i, name] of ["one", "two", "three"].entries()) {
      build(name);
      const page = await goTo(missing(SAFARI));
      await waitFor(() => expect(reload).toHaveBeenCalledTimes(i + 1));
      page.unmount();
    }
  });

  it("does not go back and forth between two builds", async () => {
    for (const name of ["one", "two", "one", "two"]) {
      build(name);
      (await goTo(missing(SAFARI))).unmount();
    }
    expect(reload).toHaveBeenCalledTimes(2);
  });

  it("stays on the page while the browser is offline", async () => {
    vi.spyOn(navigator, "onLine", "get").mockReturnValue(false);
    await goTo(missing(CHROME));
    expect(await screen.findByText(NOTICE)).toBeInTheDocument();
    expect(reload).not.toHaveBeenCalled();
  });

  it("stays on the page when the reload cannot be recorded", async () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("storage is off");
    });
    await goTo(missing(CHROME));
    expect(await screen.findByText(NOTICE)).toBeInTheDocument();
    expect(reload).not.toHaveBeenCalled();
  });
});

describe("a route whose code is missing while a person has unsaved input", () => {
  function edit(send: () => Promise<void>) {
    setPendingSavesUser("u1");
    recordPendingEdit({ key: "flow", label: "Flow", scope: "p1", send });
  }

  it("sends an unsaved edit before it reloads the page", async () => {
    let sent = () => {};
    edit(() => new Promise((resolve) => (sent = resolve)));
    await goTo(missing(CHROME));
    await waitFor(() => expect(screen.queryByText("First page")).not.toBeInTheDocument());
    expect(reload).not.toHaveBeenCalled();
    sent();
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
    expect(hasPendingSaves()).toBe(false);
  });

  it("keeps an edit that was not saved, and shows a dialog before it is discarded", async () => {
    edit(() => Promise.reject(new Error("503")));
    await goTo(missing(CHROME));
    expect(await screen.findByText(NOTICE)).toBeInTheDocument();
    expect(reload).not.toHaveBeenCalled();
    expect(hasPendingSaves()).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    fireEvent.click(await screen.findByRole("button", { name: "Reload" }));
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("reloads the page when the field was on the page the person left", async () => {
    await goTo(missing(CHROME), "Search");
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
  });

  it("keeps the text of a field that stays on the page", async () => {
    await goTo(missing(CHROME), "Workspace name");
    expect(await screen.findByText(NOTICE)).toBeInTheDocument();
    expect(reload).not.toHaveBeenCalled();
    expect(screen.getByLabelText("Workspace name")).toHaveValue("Acme");

    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
  });
});
