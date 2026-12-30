import { createMemoryHistory } from "@tanstack/react-router";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vite-plus/test";
import { BowrainApp } from "../BowrainApp";
import * as passage from "../passage-link";
import { sampleApi } from "../stories/sample-workspace";

afterEach(() => vi.restoreAllMocks());

it.each([
  ["/account/session-ended?return=%2Facme%2Fuser-settings", "/acme/user-settings"],
  ["/account/session-ended", "/"],
])("%s signs the person in and goes back to %s", async (address, back) => {
  const signIn = vi.spyOn(passage, "signIn").mockImplementation(() => {});
  render(
    <BowrainApp
      api={sampleApi({ getCurrentUser: async () => null })}
      history={createMemoryHistory({ initialEntries: [address] })}
    />,
  );
  expect(await screen.findByText("Your session has ended")).toBeVisible();
  await userEvent.click(screen.getByRole("button", { name: "Sign in" }));
  expect(signIn).toHaveBeenCalledExactlyOnceWith(back);
});
