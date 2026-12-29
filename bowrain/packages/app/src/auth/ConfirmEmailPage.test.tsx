import { apiErrorFromResponse, ApiProvider, type ApiAdapter } from "@neokapi/ui";
import { render, screen } from "@testing-library/react";
import { expect, it } from "vite-plus/test";
import { ConfirmEmailPage } from "./ConfirmEmailPage";

function page(confirmEmailChange: ApiAdapter["confirmEmailChange"], token = "a-token") {
  render(
    <ApiProvider adapter={{ confirmEmailChange } as ApiAdapter}>
      <ConfirmEmailPage token={token} />
    </ApiProvider>,
  );
}

const fails = (status: number, error: string) => () =>
  Promise.reject(apiErrorFromResponse(status, JSON.stringify({ error })));

it("explains what to do when the sign-in service did not take the address", async () => {
  page(fails(502, "email_not_changed"));
  expect(await screen.findByText("Couldn't confirm your new address")).toBeInTheDocument();
  expect(screen.getByText("The sign-in service did not take the new address")).toBeVisible();
  expect(screen.getByText("Go on signing in with your old address.")).toBeInTheDocument();
});

it("shows what is wrong with the link", async () => {
  page(fails(400, "email_link_ended"));
  expect(await screen.findByText("Couldn't confirm your new address")).toBeInTheDocument();
  expect(screen.getByText("The link is no longer valid")).toBeVisible();
  expect(document.body).not.toHaveTextContent(/session|sign in/i);
});

it("needs the link", async () => {
  page(fails(500, "not asked"), "");
  expect(await screen.findByText("Couldn't confirm your new address")).toBeInTheDocument();
  expect(document.body).toHaveTextContent("Open the link from your email.");
});

it("shows the new address", async () => {
  page(async () => ({ status: "email updated", new_email: "new@example.com" }));
  expect(await screen.findByText("new@example.com")).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "Sign in" })).toBeInTheDocument();
});
