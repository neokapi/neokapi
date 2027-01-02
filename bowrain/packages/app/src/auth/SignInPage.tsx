import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ApiError,
  Button,
  ErrorNotice,
  Input,
  Label,
  parseAppError,
  useApi,
  type SignInDone,
  type SignInFlow,
  type SignInStatus,
} from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { KeyRound, Loader2 } from "lucide-react";
import { SignInFrame, SignInLoading } from "./SignInFrame";
import { safeNext } from "../routes/safe-return";
import { decodeRequestOptions, encodeAssertion, isWebAuthnSupported } from "./webauthn";

/** Opens the identity provider's own page on a server without this page. */
const LOGIN = "/api/v1/auth/login";

/** When the page looks whether the code has left the server. */
const SENT_CHECK_MS = 5000;

const open = (url: string) => window.location.assign(url);

/** Takes a server's answer: the next step, or the address to go to. */
type Answer = (answer: SignInStatus | SignInDone) => void;

/** Passes an answer on when the page can open its address, and is an error otherwise. */
function checked<T extends SignInStatus | SignInDone>(answer: T): T {
  if ("next" in answer && !safeNext(answer.next)) {
    throw new Error(t("The address to return to is not valid. Start the sign-in again."));
  }
  return answer;
}

/**
 * Sign-up and sign-in on one page: the address, then the code that was mailed to it. The
 * server answers in one way for every address, so the page never shows whether one has an
 * account. `state` is the one from the page's address, for the sign-in of an app or a
 * terminal.
 */
export function SignInPage({
  state = "",
  leave = open,
}: {
  state?: string;
  leave?: (url: string) => void;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const key = ["sign-in", state];
  const { data: status, error } = useQuery({
    queryKey: key,
    queryFn: () => api.getSignIn(state),
    retry: false,
    staleTime: 0,
  });
  const [done, setDone] = useState<SignInDone>();
  const [otherAddress, setOtherAddress] = useState(false);
  const [ended, setEnded] = useState<Error>();
  const [mailed, setMailed] = useState(false);
  const step = status?.step;
  useEffect(() => {
    if (step === "code") setMailed(true);
  }, [step]);

  const isOff = codeOf(error) === "sign_in_page_off";
  useEffect(() => {
    if (isOff) leave(LOGIN);
  }, [isOff, leave]);

  const answer: Answer = (next) => {
    if ("next" in next) {
      setDone(next);
      leave(next.next);
      return;
    }
    setOtherAddress(false);
    queryClient.setQueryData(key, next);
  };
  const startAgain = () => {
    setEnded(undefined);
    setMailed(false);
    void queryClient.resetQueries({ queryKey: key });
  };

  // The server keeps a sign-in for some minutes. Without it, a page that had asked for the
  // code is back at the address, and the code is of no use.
  const forgotten = mailed && step === "email" && !status?.code_not_sent && !otherAddress;
  const over = !!ended || forgotten || codeOf(error) === "sign_in_ended";
  if (done) return <SignedIn done={done} />;
  if (over) {
    const wrongCodes = codeOf(ended) === "too_many_wrong_codes";
    return <Ended wrongCodes={wrongCodes} state={state} onStartAgain={startAgain} />;
  }
  if (isOff || (!status && !error)) return <SignInLoading />;
  if (!status) {
    return (
      <SignInFrame title={t("Sign in or sign up")}>
        <ErrorNotice error={error} onRetry={startAgain} />
      </SignInFrame>
    );
  }
  if (status.step === "code" && !otherAddress) {
    return (
      <CodeStep
        // A second code has a field of its own.
        key={String(!!status.second_code)}
        status={status}
        state={state}
        onAnswer={answer}
        onEnded={setEnded}
        onOtherAddress={() => setOtherAddress(true)}
      />
    );
  }
  return <EmailStep status={status} state={state} onAnswer={answer} onEnded={setEnded} />;
}

interface StepProps {
  status: SignInStatus;
  state: string;
  onAnswer: Answer;
  onEnded: (error: Error) => void;
}

function EmailStep({ status, state, onAnswer, onEnded }: StepProps) {
  const api = useApi();
  const id = useId();
  const form = useRef<HTMLFormElement>(null);
  const [email, setEmail] = useState(status.email ?? "");
  const [passkeyUnused, setPasskeyUnused] = useState(false);
  const onError = (error: Error) => {
    if (isOver(error)) onEnded(error);
  };

  const send = useMutation({
    mutationFn: () => api.signInWithEmail(email.trim(), state),
    onSuccess: onAnswer,
    onError,
  });
  const passkey = useMutation({
    mutationFn: async () => {
      const options = decodeRequestOptions(await api.startPasskeySignIn(email.trim(), state));
      const credential = await navigator.credentials
        .get({ publicKey: options })
        // The browser reports a cancelled sign-in and a device without a passkey in one way.
        .catch(() => null);
      if (!credential) return null;
      return checked(
        await api.finishPasskeySignIn(encodeAssertion(credential as PublicKeyCredential), state),
      );
    },
    onSuccess: (answer) => (answer ? onAnswer(answer) : setPasskeyUnused(true)),
    onError,
  });
  const busy = send.isPending || passkey.isPending;
  const start = (way: typeof send | typeof passkey) => {
    if (busy || !form.current?.reportValidity()) return;
    send.reset();
    passkey.reset();
    setPasskeyUnused(false);
    way.mutate();
  };
  const error = send.error ?? passkey.error;
  const notSent = !!status.code_not_sent && !busy && !error && !passkeyUnused;

  return (
    <SignInFrame title={titleOf(status.flow)}>
      <TerminalCode code={status.user_code} />
      <form
        ref={form}
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault();
          start(send);
        }}
      >
        <div className="space-y-1.5">
          <Label htmlFor={id}>{t("Email address")}</Label>
          <Input
            id={id}
            type="email"
            name="email"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            autoComplete="email"
            autoCapitalize="none"
            spellCheck={false}
            autoFocus
            required
            readOnly={busy}
            aria-describedby={`${id}-help`}
          />
          <p id={`${id}-help`} className="text-xs text-muted-foreground">
            {t("We send a code to this address.")}
          </p>
        </div>
        {error && !isOver(error) && <Problem error={error} />}
        {notSent && (
          <ErrorNotice
            error={null}
            title={t("The code could not be sent")}
            hint={t("Check the address, then try again.")}
            variant="inline"
          />
        )}
        {passkeyUnused && (
          <p role="status" className="text-sm">
            {t("No passkey was used. Continue with a code instead.")}
          </p>
        )}
        <div className="space-y-2">
          <Button type="submit" className="w-full" disabled={busy}>
            {send.isPending && <Loader2 className="animate-spin" aria-hidden />}
            {t("Continue")}
          </Button>
          {status.passkeys && isWebAuthnSupported() && (
            <Button
              type="button"
              variant="outline"
              className="w-full"
              disabled={busy}
              onClick={() => start(passkey)}
            >
              {passkey.isPending ? (
                <Loader2 className="animate-spin" aria-hidden />
              ) : (
                <KeyRound aria-hidden />
              )}
              {t("Sign in with a passkey")}
            </Button>
          )}
        </div>
        <p className="text-center text-xs">
          <a
            href={`/api/v1/auth/signin/password?state=${encodeURIComponent(state)}`}
            className="text-muted-foreground underline underline-offset-4 hover:text-foreground"
          >
            {t("Sign in with a password")}
          </a>
        </p>
      </form>
    </SignInFrame>
  );
}

function CodeStep({
  status,
  state,
  onAnswer,
  onEnded,
  onOtherAddress,
}: StepProps & { onOtherAddress: () => void }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const id = useId();
  const email = status.email ?? "";
  const [code, setCode] = useState("");
  const field = useRef<HTMLInputElement>(null);
  const wait = useCountdown(status);
  const onError = (error: Error) => {
    if (isOver(error)) onEnded(error);
  };

  const check = useMutation({
    mutationFn: async () => checked(await api.signInWithCode(code, state)),
    onSuccess: onAnswer,
    onError: (error) => {
      onError(error);
      // The next try replaces the code.
      field.current?.focus();
      field.current?.select();
    },
  });
  const resend = useMutation({
    mutationFn: () => api.signInWithEmail(email, state),
    onSuccess: (answer) => {
      setCode("");
      check.reset();
      onAnswer(answer);
    },
    onError,
  });

  // The server sends the code after it has answered. When that fails, the sign-in is back
  // at the address, and the page shows it.
  const sent = resend.data;
  useEffect(() => {
    const look = setTimeout(
      () => void queryClient.invalidateQueries({ queryKey: ["sign-in", state] }),
      SENT_CHECK_MS,
    );
    return () => clearTimeout(look);
  }, [queryClient, state, sent]);

  const busy = check.isPending || resend.isPending;
  const error = check.error ?? resend.error;
  return (
    <SignInFrame
      title={status.second_code ? t("Enter the second code") : t("Enter the code")}
      description={
        status.second_code
          ? t("To keep your account safe, we sent one more code to {email}.", { email })
          : t("We sent it to {email}.", { email })
      }
    >
      <TerminalCode code={status.user_code} />
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault();
          if (busy || !code.trim()) return;
          resend.reset();
          check.mutate();
        }}
      >
        <div className="space-y-1.5">
          <Label htmlFor={id}>{t("Code")}</Label>
          <Input
            ref={field}
            id={id}
            name="code"
            value={code}
            onChange={(e) => setCode(e.target.value)}
            inputMode="numeric"
            autoComplete="one-time-code"
            className="font-mono tracking-widest"
            autoFocus
            required
            readOnly={busy}
            aria-invalid={codeOf(check.error) === "wrong_code" || undefined}
          />
        </div>
        {error && !isOver(error) && <Problem error={error} />}
        <Button type="submit" className="w-full" disabled={busy || !code.trim()}>
          {check.isPending && <Loader2 className="animate-spin" aria-hidden />}
          {t("Continue")}
        </Button>
        <div className="flex flex-wrap justify-between gap-2">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy || wait > 0}
            onClick={() => {
              check.reset();
              resend.mutate();
            }}
          >
            {resend.isPending && <Loader2 className="animate-spin" aria-hidden />}
            {wait > 0
              ? t("Send a new code in {seconds} s", { seconds: wait })
              : t("Send a new code")}
          </Button>
          <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={onOtherAddress}>
            {t("Use another address")}
          </Button>
        </div>
      </form>
    </SignInFrame>
  );
}

/** The seconds until a new code can be sent, counted down from the server's answer. */
function useCountdown(status: SignInStatus): number {
  const [end, setEnd] = useState(() => Date.now() + status.resend_in_seconds * 1000);
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    setEnd(Date.now() + status.resend_in_seconds * 1000);
    setNow(Date.now());
  }, [status]);
  const left = Math.max(0, Math.ceil((end - now) / 1000));
  const waiting = left > 0;
  useEffect(() => {
    if (!waiting) return;
    const tick = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(tick);
  }, [waiting]);
  return left;
}

/** The end of a sign-in. An app opens by itself, or with the button. */
function SignedIn({ done }: { done: SignInDone }) {
  if (done.flow !== "desktop") return <SignInLoading />;
  return (
    <SignInFrame title={t("You are signed in")} description={t("You can close this page.")}>
      <Button className="w-full" asChild>
        <a href={done.next}>{t("Open Bowrain")}</a>
      </Button>
    </SignInFrame>
  );
}

/** A sign-in that is over. One for an app or a terminal starts there, not on this page. */
function Ended({
  wrongCodes,
  state,
  onStartAgain,
}: {
  wrongCodes: boolean;
  state: string;
  onStartAgain: () => void;
}) {
  return (
    <SignInFrame
      title={wrongCodes ? t("There were too many wrong codes") : t("This sign-in has ended")}
      description={
        state
          ? t("Start it again in the app or the terminal.")
          : t("Start again to get a new code.")
      }
    >
      {!state && (
        <Button className="w-full" onClick={onStartAgain}>
          {t("Start again")}
        </Button>
      )}
    </SignInFrame>
  );
}

/** What went wrong. An answer about the address or the code has no technical details. */
function Problem({ error }: { error: Error }) {
  const { title, hint, status } = parseAppError(error);
  return status !== undefined && status < 500 ? (
    <ErrorNotice error={null} title={title} hint={hint} variant="inline" />
  ) : (
    <ErrorNotice error={error} variant="inline" />
  );
}

/**
 * The code that the terminal shows, for the person to compare. Anybody can send a link to
 * the sign-in of their own terminal, and the comparison is what stops that.
 */
function TerminalCode({ code }: { code?: string }) {
  if (!code) return null;
  return (
    <div className="space-y-2 rounded-md bg-muted p-3 text-center">
      <p className="text-sm">
        {t("Check that your terminal shows the same code. If it does not, close this page.")}
      </p>
      <p className="font-mono text-lg tracking-widest">{code}</p>
    </div>
  );
}

function titleOf(flow: SignInFlow): string {
  switch (flow) {
    case "desktop":
      return t("Sign in to the Bowrain app");
    case "device":
      return t("Sign in from your terminal");
    default:
      return t("Sign in or sign up");
  }
}

function codeOf(error: unknown): string | undefined {
  return error instanceof ApiError ? error.code : undefined;
}

/** The pending sign-in is gone from the server, so no step of it can go on. */
function isOver(error: Error): boolean {
  const code = codeOf(error);
  return code === "sign_in_ended" || code === "too_many_wrong_codes";
}
