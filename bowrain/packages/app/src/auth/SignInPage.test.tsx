import { createMemoryHistory } from "@tanstack/react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  ApiProvider,
  apiErrorFromResponse,
  type ApiAdapter,
  type SignInDone,
  type SignInStatus,
} from "@neokapi/ui";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { BowrainApp } from "../BowrainApp";
import { sampleApi } from "../stories/sample-workspace";
import { SignInPage } from "./SignInPage";

const ADDRESS = "ada@example.com";

const at = (more: Partial<SignInStatus> = {}): SignInStatus => ({
  step: "email",
  flow: "web",
  resend_in_seconds: 0,
  passkeys: true,
  ...more,
});
const atCode = (more: Partial<SignInStatus> = {}) => at({ step: "code", email: ADDRESS, ...more });
const problem = (code: string, details?: Record<string, unknown>) =>
  apiErrorFromResponse(
    400,
    JSON.stringify({ error: code, message: "From the server.", ...details }),
  );

/** The page with its server, and where it sends the browser. */
function open(api: Partial<ApiAdapter>, state?: string) {
  const leave = vi.fn();
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <ApiProvider adapter={sampleApi({ getSignIn: async () => at(), ...api })}>
        <SignInPage state={state} leave={leave} />
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { leave };
}

/** A browser with passkeys. `get` is what it does when the page asks for one. */
function withPasskeys(get: () => Promise<unknown>) {
  vi.stubGlobal("PublicKeyCredential", class {});
  const credentials = { create: vi.fn(), get: vi.fn(get) };
  vi.stubGlobal("navigator", Object.create(navigator, { credentials: { value: credentials } }));
  return credentials;
}

const button = (name: string | RegExp) => screen.getByRole("button", { name });
const press = (name: string | RegExp) => userEvent.click(button(name));
const typeCode = async (code = "123456") => {
  await userEvent.type(await screen.findByLabelText("Code"), code);
  await press("Continue");
};

/** Addresses that no app on this device has. */
const FOREIGN = [
  "javascript://localhost/%0aalert(1)",
  "javascript:alert(1)",
  "https://evil.example/",
  "http://localhost@evil.example/",
];
const opensNothing = async (leave: () => void) => {
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "The address to return to is not valid",
  );
  expect(screen.queryByRole("link", { name: "Open Bowrain" })).toBeNull();
  expect(leave).not.toHaveBeenCalled();
};

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the address", () => {
  it("is sent to the server, and the code is next", async () => {
    const signInWithEmail = vi.fn(async () => atCode({ resend_in_seconds: 30 }));
    open({ signInWithEmail });
    await userEvent.type(await screen.findByLabelText("Email address"), ` ${ADDRESS} `);
    await press("Continue");
    expect(signInWithEmail).toHaveBeenCalledExactlyOnceWith(ADDRESS, "");

    const code = await screen.findByLabelText("Code");
    expect(code).toHaveAttribute("autocomplete", "one-time-code");
    expect(code).toHaveAttribute("inputmode", "numeric");
    expect(code).toHaveFocus();
    expect(screen.getByText(`We sent it to ${ADDRESS}.`)).toBeVisible();
  });

  it.each(["", "ada"])("%j stays in the browser", async (address) => {
    const signInWithEmail = vi.fn();
    open({ signInWithEmail });
    const field = await screen.findByLabelText("Email address");
    if (address) await userEvent.type(field, address);
    await press("Continue");
    expect(signInWithEmail).not.toHaveBeenCalled();
  });

  it("goes with the state of an app or a terminal", async () => {
    const getSignIn = vi.fn(async () => at({ flow: "device", user_code: "ABCD-EFGH" }));
    const signInWithEmail = vi.fn(async () => atCode({ flow: "device", user_code: "ABCD-EFGH" }));
    open({ getSignIn, signInWithEmail }, "s1");
    expect(await screen.findByText("ABCD-EFGH")).toBeVisible();
    expect(screen.getByText(/^Check that your terminal shows the same code/)).toBeVisible();
    expect(getSignIn).toHaveBeenCalledWith("s1");
    expect(screen.getByRole("link", { name: "Sign in with a password" })).toHaveAttribute(
      "href",
      "/api/v1/auth/signin/password?state=s1",
    );
    await userEvent.type(screen.getByLabelText("Email address"), ADDRESS);
    await press("Continue");
    expect(signInWithEmail).toHaveBeenCalledExactlyOnceWith(ADDRESS, "s1");
    await screen.findByLabelText("Code");
    expect(screen.getByText("ABCD-EFGH")).toBeVisible();
  });

  it("shows when the next code can be sent after too many", async () => {
    open({
      signInWithEmail: async () => {
        throw problem("too_many_codes", { retry_after_seconds: 1500 });
      },
    });
    await userEvent.type(await screen.findByLabelText("Email address"), ADDRESS);
    await press("Continue");
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "There were too many codes · Try again in 25 minutes.",
    );
    expect(button("Continue")).toBeEnabled();
  });
});

describe("the code", () => {
  it("signs the person in and opens the next address", async () => {
    const signInWithCode = vi.fn(async (): Promise<SignInDone> => ({ next: "/acme", flow: "web" }));
    const { leave } = open({ getSignIn: async () => atCode(), signInWithCode });
    await typeCode("123 456");
    expect(signInWithCode).toHaveBeenCalledExactlyOnceWith("123 456", "");
    await waitFor(() => expect(leave).toHaveBeenCalledExactlyOnceWith("/acme"));
    expect(screen.queryByLabelText("Code")).toBeNull();
  });

  it.each([
    ["wrong_code", "That is not the code from the email · Check the newest email from us."],
    ["code_expired", "The code is no longer valid · Send a new one."],
    ["too_many_tries", "There were too many tries · Try again later."],
    ["code_not_sent", "The code could not be sent · Check the address, then try again."],
  ])("shows %s, and the person can go on", async (code, text) => {
    const { leave } = open({
      getSignIn: async () => atCode(),
      signInWithCode: async () => {
        throw problem(code);
      },
    });
    await typeCode();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(text);
    expect(alert).not.toHaveTextContent("From the server.");
    expect(screen.queryByRole("button", { name: "Details" })).toBeNull();
    expect(screen.getByLabelText("Code")).toHaveFocus();
    expect(button("Continue")).toBeEnabled();
    expect(button("Send a new code")).toBeEnabled();
    expect(leave).not.toHaveBeenCalled();
  });

  it("is over after too many wrong ones, and a new sign-in starts at the address", async () => {
    let status = atCode();
    open({
      getSignIn: async () => status,
      signInWithCode: async () => {
        status = at();
        throw problem("too_many_wrong_codes");
      },
    });
    await typeCode();
    expect(await screen.findByText("There were too many wrong codes")).toBeVisible();
    expect(screen.queryByLabelText("Code")).toBeNull();
    await press("Start again");
    expect(await screen.findByLabelText("Email address")).toHaveValue("");
  });

  it("is followed by a second one when the server asks for it", async () => {
    open({
      getSignIn: async () => atCode(),
      signInWithCode: async () => atCode({ second_code: true, resend_in_seconds: 30 }),
    });
    await typeCode();
    expect(await screen.findByText("Enter the second code")).toBeVisible();
    expect(screen.getByLabelText("Code")).toHaveValue("");
  });

  it("can be sent again after a while", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const signInWithEmail = vi.fn(async () => atCode({ resend_in_seconds: 30 }));
    open({
      getSignIn: async () => atCode({ resend_in_seconds: 3 }),
      signInWithEmail,
    });
    await userEvent.type(await screen.findByLabelText("Code"), "12");
    expect(button(/^Send a new code in [123] s$/u)).toBeDisabled();
    await act(() => vi.advanceTimersByTimeAsync(3100));
    await press("Send a new code");
    expect(signInWithEmail).toHaveBeenCalledExactlyOnceWith(ADDRESS, "");
    expect(
      await screen.findByRole("button", { name: /^Send a new code in \d+ s$/u }),
    ).toBeDisabled();
    expect(screen.getByLabelText("Code")).toHaveValue("");
  });

  it("can go to another address", async () => {
    open({ getSignIn: async () => atCode() });
    await screen.findByLabelText("Code");
    await press("Use another address");
    expect(screen.getByLabelText("Email address")).toHaveValue(ADDRESS);
  });

  it("that did not leave the server brings the address back", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let status = atCode();
    open({ getSignIn: async () => status });
    await screen.findByLabelText("Code");
    status = at({ email: ADDRESS, code_not_sent: true });
    await act(() => vi.advanceTimersByTimeAsync(5100));
    expect(await screen.findByLabelText("Email address")).toHaveValue(ADDRESS);
    expect(screen.getByRole("alert")).toHaveTextContent("The code could not be sent");
  });
});

describe("a passkey", () => {
  const challenge = {
    challenge: "AAEC",
    rpId: "example.com",
    userVerification: "required" as const,
    timeout: 1000,
  };
  const bytes = (...b: number[]) => new Uint8Array(b).buffer;
  const assertion = {
    id: "AwQ",
    rawId: bytes(3, 4),
    type: "public-key",
    authenticatorAttachment: "platform",
    getClientExtensionResults: () => ({}),
    response: {
      clientDataJSON: bytes(5),
      authenticatorData: bytes(6),
      signature: bytes(7),
      userHandle: null,
    },
  };

  it.each(FOREIGN)("opens nothing when the answer is %s", async (next) => {
    withPasskeys(async () => assertion);
    const { leave } = open({
      getSignIn: async () => at({ flow: "desktop" }),
      startPasskeySignIn: async () => challenge,
      finishPasskeySignIn: async () => ({ next, flow: "desktop" }),
    });
    await userEvent.type(await screen.findByLabelText("Email address"), ADDRESS);
    await press("Sign in with a passkey");
    await opensNothing(leave);
  });

  it("signs the person in", async () => {
    const credentials = withPasskeys(async () => assertion);
    const startPasskeySignIn = vi.fn(async () => challenge);
    const finishPasskeySignIn = vi.fn(async (): Promise<SignInDone> => ({
      next: "/",
      flow: "web",
    }));
    const { leave } = open({ startPasskeySignIn, finishPasskeySignIn });
    await userEvent.type(await screen.findByLabelText("Email address"), ADDRESS);
    await press("Sign in with a passkey");
    await waitFor(() => expect(leave).toHaveBeenCalledExactlyOnceWith("/"));
    expect(startPasskeySignIn).toHaveBeenCalledExactlyOnceWith(ADDRESS, "");
    expect(credentials.get).toHaveBeenCalledExactlyOnceWith({
      publicKey: { ...challenge, challenge: bytes(0, 1, 2) },
    });
    expect(finishPasskeySignIn).toHaveBeenCalledExactlyOnceWith(
      {
        id: "AwQ",
        rawId: "AwQ",
        type: "public-key",
        authenticatorAttachment: "platform",
        clientExtensionResults: {},
        response: { clientDataJSON: "BQ", authenticatorData: "Bg", signature: "Bw" },
      },
      "",
    );
  });

  it("needs the address first", async () => {
    withPasskeys(async () => assertion);
    const startPasskeySignIn = vi.fn();
    open({ startPasskeySignIn });
    await screen.findByLabelText("Email address");
    await press("Sign in with a passkey");
    expect(startPasskeySignIn).not.toHaveBeenCalled();
  });

  it("that the person cancels leaves the code", async () => {
    withPasskeys(() => Promise.reject(new DOMException("cancelled", "NotAllowedError")));
    const finishPasskeySignIn = vi.fn();
    open({
      startPasskeySignIn: async () => challenge,
      finishPasskeySignIn,
      signInWithEmail: async () => atCode(),
    });
    await userEvent.type(await screen.findByLabelText("Email address"), ADDRESS);
    await press("Sign in with a passkey");
    expect(await screen.findByRole("status")).toHaveTextContent("No passkey was used.");
    expect(finishPasskeySignIn).not.toHaveBeenCalled();
    await press("Continue");
    expect(await screen.findByLabelText("Code")).toBeVisible();
  });

  it("that the server turns down leaves the code", async () => {
    withPasskeys(async () => assertion);
    open({
      startPasskeySignIn: async () => challenge,
      finishPasskeySignIn: async () => {
        throw problem("passkey_rejected");
      },
    });
    await userEvent.type(await screen.findByLabelText("Email address"), ADDRESS);
    await press("Sign in with a passkey");
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "The passkey did not work · Get a code by email instead.",
    );
    expect(button("Continue")).toBeEnabled();
  });

  it.each([
    ["a browser without passkeys", false, true],
    ["a server without passkeys", true, false],
  ])("is not offered on %s", async (_, inBrowser, onServer) => {
    if (inBrowser) withPasskeys(async () => null);
    open({ getSignIn: async () => at({ passkeys: onServer }) });
    await screen.findByLabelText("Email address");
    expect(screen.queryByRole("button", { name: "Sign in with a passkey" })).toBeNull();
  });
});

describe("the page", () => {
  it("leaves for the provider's own page on a server without it", async () => {
    const { leave } = open({
      getSignIn: async () => {
        throw problem("sign_in_page_off");
      },
    });
    await waitFor(() => expect(leave).toHaveBeenCalledExactlyOnceWith("/api/v1/auth/login"));
  });

  it("shows that the sign-in is over when the server no longer has it", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let status = atCode();
    open({ getSignIn: async () => status });
    await screen.findByLabelText("Code");
    status = at();
    await act(() => vi.advanceTimersByTimeAsync(5100));
    expect(await screen.findByText("This sign-in has ended")).toBeVisible();
    await userEvent.click(button("Start again"));
    expect(await screen.findByLabelText("Email address")).toHaveValue("");
  });

  it("shows that the sign-in of an app is over, which starts again there", async () => {
    open(
      {
        getSignIn: async () => {
          throw problem("sign_in_ended");
        },
      },
      "s1",
    );
    expect(await screen.findByText("This sign-in has ended")).toBeVisible();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("opens the app, and has a button for it", async () => {
    const next = "bowrain://auth?code=c";
    const { leave } = open(
      {
        getSignIn: async () => atCode({ flow: "desktop" }),
        signInWithCode: async () => ({ next, flow: "desktop" }),
      },
      "s1",
    );
    await typeCode();
    expect(await screen.findByRole("link", { name: "Open Bowrain" })).toHaveAttribute("href", next);
    expect(leave).toHaveBeenCalledExactlyOnceWith(next);
  });

  it.each(FOREIGN)("opens nothing when the answer to a code is %s", async (next) => {
    const { leave } = open({
      getSignIn: async () => atCode({ flow: "desktop" }),
      signInWithCode: async () => ({ next, flow: "desktop" }),
    });
    await typeCode();
    await opensNothing(leave);
  });

  it("is at /signin, and reads the state from its address", async () => {
    const getSignIn = vi.fn(async () => at());
    render(
      <BowrainApp
        api={sampleApi({ getCurrentUser: async () => null, getSignIn })}
        history={createMemoryHistory({ initialEntries: ["/signin?state=s0123"] })}
      />,
    );
    expect(await screen.findByLabelText("Email address")).toBeVisible();
    expect(getSignIn).toHaveBeenCalledWith("s0123");
  });
});
