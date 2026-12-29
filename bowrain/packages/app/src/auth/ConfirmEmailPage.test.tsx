import { ApiError, ApiProvider, type ApiAdapter } from "@neokapi/ui";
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

const fails = (status: number, code: string) => () =>
  Promise.reject(new ApiError({ status, code, message: code, bodyText: code }));

it("explains that nothing has changed when the sign-in service did not take the address", async () => {
  page(fails(502, "email_not_changed"));
  expect(await screen.findByText("Your email address has not changed")).toBeInTheDocument();
  expect(screen.getByText("Go on signing in with your old address.")).toBeInTheDocument();
});

it("shows what is wrong with the link", async () => {
  page(fails(400, "token has expired"));
  expect(await screen.findByText("Couldn't confirm your new address")).toBeInTheDocument();
  expect(document.body).toHaveTextContent(/token has expired/i);
  expect(document.body).not.toHaveTextContent("has not changed");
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
