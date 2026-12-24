// @vitest-environment jsdom
import { expect, it } from "vite-plus/test";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
  useNavigate,
} from "@tanstack/react-router";
import { projectSearch, usePickedSearch } from "./project-scope";

function Shell() {
  const navigate = useNavigate();
  const search = usePickedSearch();
  return (
    <>
      <button onClick={() => void navigate({ to: "/review", search } as never)}>Review</button>
      <Outlet />
    </>
  );
}

it("opens a place on the project just picked, and on the one of an open document", async () => {
  const shell = createRootRoute({ component: Shell });
  const place = (path: string, wait?: (project?: string) => Promise<void> | undefined) =>
    createRoute({
      getParentRoute: () => shell,
      path,
      validateSearch: projectSearch,
      loaderDeps: ({ search }) => search,
      loader: ({ deps }) => wait?.(deps.project),
      component: () => <h1>{path}</h1>,
    });
  // Home stays on screen as it was while the picked project loads.
  const never = new Promise<void>(() => {});
  const document = createRoute({
    getParentRoute: () => shell,
    path: "p/$projectId/s/$stream/at/$",
    component: () => <h1>document</h1>,
  });
  const router = createRouter({
    routeTree: shell.addChildren([
      place("home", (project) => (project === "p2" ? never : undefined)),
      place("review"),
      document,
    ]),
    defaultPendingMs: 60_000,
    history: createMemoryHistory({ initialEntries: ["/home?project=p1"] }),
  });
  render(<RouterProvider router={router as never} />);
  await screen.findByRole("heading", { name: "home" });

  const pick = (project?: string) =>
    act(async () => void router.navigate({ to: "/home", search: { project } } as never));
  const review = async (address: string) => {
    fireEvent.click(screen.getByRole("button", { name: "Review" }));
    await waitFor(() => expect(router.state.location.href).toBe(address));
  };
  await pick("p2");
  await review("/review?project=p2");

  await act(() => router.navigate({ to: "/p/p3/s/spring/at/guide.md" } as never));
  await screen.findByRole("heading", { name: "document" });
  await review("/review?project=p3&stream=spring");
});
