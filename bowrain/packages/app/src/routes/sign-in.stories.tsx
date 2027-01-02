import type { Meta, StoryObj } from "@storybook/react-vite";
import { apiErrorFromResponse, type ApiAdapter, type SignInStatus } from "@neokapi/ui";
import { userEvent, within } from "storybook/test";
import { AppPage, drawPage } from "../stories/AppPage";

const meta: Meta<typeof AppPage> = {
  title: "Pages/Sign in",
  component: AppPage,
  render: drawPage,
  parameters: { layout: "fullscreen" },
};
export default meta;
type Story = StoryObj<typeof AppPage>;

const at = (more: Partial<SignInStatus>): Partial<ApiAdapter> => ({
  getSignIn: async () => ({
    step: "email",
    flow: "web",
    resend_in_seconds: 0,
    passkeys: true,
    ...more,
  }),
});

const atCode: Partial<SignInStatus> = { step: "code", email: "dana@example.com" };

/** A request that the server turns down. */
const turnedDown =
  (status: number, code: string, details?: Record<string, unknown>) => async () => {
    throw apiErrorFromResponse(status, JSON.stringify({ error: code, ...details }));
  };

/** Enters a code, as a person does. */
const enterCode: Story["play"] = async ({ canvasElement }) => {
  const page = within(canvasElement);
  await userEvent.type(await page.findByLabelText("Code"), "123456");
  await userEvent.click(page.getByRole("button", { name: "Continue" }));
};

const enterAddress: Story["play"] = async ({ canvasElement }) => {
  const page = within(canvasElement);
  await userEvent.type(await page.findByLabelText("Email address"), "dana@example.com");
  await userEvent.click(page.getByRole("button", { name: "Continue" }));
};

export const Address: Story = { args: { path: "/signin", api: at({}) } };

export const AddressWithoutPasskeys: Story = {
  args: { path: "/signin", api: at({ passkeys: false }) },
};

export const AddressForTheApp: Story = {
  args: { path: "/signin?state=s1", api: at({ flow: "desktop" }) },
};

export const AddressForATerminal: Story = {
  args: { path: "/signin?state=s1", api: at({ flow: "device", user_code: "ABCD-EFGH" }) },
};

/** The code is on its way, and the button shows it. */
export const Sending: Story = {
  args: { path: "/signin", api: { ...at({}), signInWithEmail: () => new Promise(() => {}) } },
  play: enterAddress,
};

export const CodeNotSent: Story = {
  args: { path: "/signin", api: at({ email: "dana@example.com", code_not_sent: true }) },
};

export const TooManyCodes: Story = {
  args: {
    path: "/signin",
    api: {
      ...at({}),
      signInWithEmail: turnedDown(429, "too_many_codes", { retry_after_seconds: 1500 }),
    },
  },
  play: enterAddress,
};

export const Code: Story = {
  args: { path: "/signin", api: at({ ...atCode, resend_in_seconds: 24 }) },
};

export const CodeAgain: Story = { args: { path: "/signin", api: at(atCode) } };

export const SecondCode: Story = {
  args: { path: "/signin", api: at({ ...atCode, second_code: true }) },
};

export const WrongCode: Story = {
  args: {
    path: "/signin",
    api: { ...at(atCode), signInWithCode: turnedDown(422, "wrong_code") },
  },
  play: enterCode,
};

export const ExpiredCode: Story = {
  args: {
    path: "/signin",
    api: { ...at(atCode), signInWithCode: turnedDown(422, "code_expired") },
  },
  play: enterCode,
};

export const TooManyTries: Story = {
  args: {
    path: "/signin",
    api: { ...at(atCode), signInWithCode: turnedDown(429, "too_many_tries") },
  },
  play: enterCode,
};

export const TooManyWrongCodes: Story = {
  args: {
    path: "/signin",
    api: { ...at(atCode), signInWithCode: turnedDown(409, "too_many_wrong_codes") },
  },
  play: enterCode,
};

export const Ended: Story = {
  args: {
    path: "/signin?state=s1",
    api: { getSignIn: turnedDown(409, "sign_in_ended") },
  },
};

/** The app has opened by itself, or the button opens it. */
export const SignedInToTheApp: Story = {
  args: {
    path: "/signin?state=s1",
    api: {
      ...at({ ...atCode, flow: "desktop" }),
      signInWithCode: async () => ({ next: "bowrain://auth/callback", flow: "desktop" }),
    },
  },
  play: enterCode,
};

export const PasskeyOffer: Story = { args: { path: "/signin/passkey?next=%2Fwelcome" } };
