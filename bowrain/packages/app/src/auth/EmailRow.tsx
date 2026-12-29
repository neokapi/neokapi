import { useId, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Alert,
  AlertDescription,
  ApiError,
  Button,
  ErrorNotice,
  Input,
  Label,
  SettingLine,
  useApi,
  type EmailChange,
} from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { currentUserQueryOptions } from "../queries";
import { usePlatform } from "../platform";
import { useOutcome, useShownAgain } from "./fresh-sign-in";

const CHANGE = ["email-change"];

/** Why no email went to the new address, as the server returns it after the sign-in. */
function problemText(problem: string, email: string): string {
  switch (problem) {
    case "not_confirmed":
      return t("Your address has not changed. Sign in to confirm.");
    case "another_person":
      return t("Your address has not changed. Sign in as {email}.", { email });
    case "taken":
      return t("Another account has that address.");
    case "too_many":
      return t("There were too many tries. Try again later.");
    default:
      return t("We couldn't send the email. Try again.");
  }
}

/**
 * The address the person signs in with, and its change: they enter the new address, sign
 * in once more, and then enter the code or open the link that the new address got.
 */
export function EmailRow({
  leave = (url) => window.location.assign(url),
}: {
  /** Opens the address of the fresh sign-in. */
  leave?: (url: string) => void;
}) {
  const api = useApi();
  const platform = usePlatform();
  const { data: user } = useQuery(currentUserQueryOptions(api));
  const { data: change } = useQuery({
    queryKey: CHANGE,
    queryFn: () => api.getEmailChange(),
    // An older server has no change to report, and the row shows the address only.
    retry: false,
    staleTime: 0,
  });
  const [editing, setEditing] = useState(false);
  const [changedTo, setChangedTo] = useState<string>();
  const [ended, setEnded] = useState<Error>();
  const problem = useOutcome("email_change");

  if (!user) return null;

  // The fresh sign-in needs a browser, and so does everything after it.
  const inBrowser = platform.kind !== "desktop";
  const pending = inBrowser ? change?.pending : undefined;
  const begin = async () => {
    if (inBrowser) {
      setChangedTo(undefined);
      setEnded(undefined);
      setEditing(true);
      return;
    }
    const base = await platform.webBaseUrl?.();
    if (base) platform.openExternal(base.replace(/\/+$/, "") + "/settings");
  };

  return (
    <SettingLine
      label="Email"
      value={<span className="break-all">{user.email}</span>}
      action={
        change?.available &&
        !editing &&
        !pending && (
          <Button
            variant="outline"
            size="sm"
            aria-label={t("Change email")}
            onClick={() => void begin()}
          >
            {t("Change")}
          </Button>
        )
      }
    >
      {problem && !editing && !pending && (
        <Alert variant="destructive">
          <AlertDescription>{problemText(problem, user.email)}</AlertDescription>
        </Alert>
      )}
      {changedTo && (
        <Alert>
          <AlertDescription>
            {t("Sign in with {email} from now on.", { email: changedTo })}
          </AlertDescription>
        </Alert>
      )}
      {ended && !editing && !pending && <NotChanged error={ended} />}
      {pending ? (
        <Waiting pending={pending} onChanged={setChangedTo} onEnded={setEnded} />
      ) : (
        editing && <NewAddress leave={leave} onClose={() => setEditing(false)} />
      )}
    </SettingLine>
  );
}

function NotChanged({ error }: { error: Error }) {
  return <ErrorNotice title={t("Your address has not changed")} error={error} variant="inline" />;
}

function NewAddress({ leave, onClose }: { leave: (url: string) => void; onClose: () => void }) {
  const api = useApi();
  const id = useId();
  const [email, setEmail] = useState("");
  const start = useMutation({
    mutationFn: () => api.requestEmailChange(email.trim(), window.location.pathname),
    onSuccess: ({ sign_in_url }) => leave(sign_in_url),
  });
  useShownAgain(start.reset);
  const busy = start.isPending || start.isSuccess;
  return (
    <Step
      onSubmit={() => start.mutate()}
      submit={t("Continue")}
      ready={!!email.trim() && !busy}
      onCancel={onClose}
      busy={busy}
    >
      <Label htmlFor={id}>{t("New email")}</Label>
      <Input
        id={id}
        type="email"
        value={email}
        onChange={(e) => setEmail(e.target.value)}
        autoComplete="email"
        autoFocus
        required
        disabled={busy}
      />
      <p className="text-xs text-muted-foreground">{t("Next, you sign in once more.")}</p>
      {start.error && <NotChanged error={start.error} />}
    </Step>
  );
}

function Waiting({
  pending: { new_email: email, proof },
  onChanged,
  onEnded,
}: {
  pending: NonNullable<EmailChange["pending"]>;
  onChanged: (email: string) => void;
  /** The code is no longer valid, or somebody else has the address now. */
  onEnded: (error: Error) => void;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const id = useId();
  const [code, setCode] = useState("");
  const read = () => queryClient.invalidateQueries({ queryKey: CHANGE });
  const confirm = useMutation({
    mutationFn: () => api.confirmEmailCode(code.trim()),
    onSuccess: async (changed) => {
      // Empty when Bowrain gets the new address at the next sign-in, which comes now.
      if (changed.new_email) onChanged(changed.new_email);
      await queryClient.invalidateQueries({ queryKey: ["currentUser"] });
      await read();
    },
    onError: (error) => {
      if (!(error instanceof ApiError) || error.status !== 409) return;
      onEnded(error);
      return read();
    },
  });
  const cancel = useMutation({ mutationFn: () => api.cancelEmailChange(), onSuccess: read });
  const busy = confirm.isPending || cancel.isPending;
  const failed = confirm.error ?? cancel.error;
  const problem = failed && <NotChanged error={failed} />;
  if (proof === "link") {
    return (
      <Step onCancel={() => cancel.mutate()} busy={busy}>
        <p className="text-sm">{t("Open the link we sent to {email}.", { email })}</p>
        {problem}
      </Step>
    );
  }
  return (
    <Step
      onSubmit={() => confirm.mutate()}
      submit={t("Confirm")}
      ready={!!code.trim() && !busy}
      onCancel={() => cancel.mutate()}
      busy={busy}
    >
      <Label htmlFor={id}>{t("Code we sent to {email}", { email })}</Label>
      <Input
        id={id}
        className="max-w-40"
        value={code}
        onChange={(e) => setCode(e.target.value)}
        inputMode="numeric"
        autoComplete="one-time-code"
        autoFocus
        required
        disabled={busy}
      />
      {problem}
    </Step>
  );
}

/** One step of the change, with its buttons. A step without `submit` waits for a link. */
function Step({
  children,
  submit,
  ready,
  busy,
  onSubmit,
  onCancel,
}: {
  children: ReactNode;
  submit?: string;
  ready?: boolean;
  busy: boolean;
  onSubmit?: () => void;
  onCancel: () => void;
}) {
  return (
    <form
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault();
        if (ready) onSubmit?.();
      }}
    >
      <div className="space-y-1.5">{children}</div>
      <div className="flex gap-2">
        {submit && (
          <Button type="submit" size="sm" disabled={!ready}>
            {submit}
          </Button>
        )}
        <Button
          type="button"
          size="sm"
          variant={submit ? "ghost" : "outline"}
          onClick={onCancel}
          disabled={busy}
        >
          {t("Cancel")}
        </Button>
      </div>
    </form>
  );
}
