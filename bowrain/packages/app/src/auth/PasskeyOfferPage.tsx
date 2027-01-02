import { useEffect } from "react";
import { useMutation } from "@tanstack/react-query";
import { Button, ErrorNotice, useApi } from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { Loader2 } from "lucide-react";
import { SignInFrame, SignInLoading } from "./SignInFrame";
import { createPasskey, isElevationRequired, isWebAuthnSupported } from "./webauthn";

const open = (url: string) => window.location.assign(url);

/**
 * Offers a passkey once, after the sign-up. Everybody goes on to `next`: with a passkey,
 * without one, and at once in a browser that has no passkeys.
 */
export function PasskeyOfferPage({
  next,
  leave = open,
}: {
  next: string;
  leave?: (url: string) => void;
}) {
  const api = useApi();
  const supported = isWebAuthnSupported();
  useEffect(() => {
    if (!supported) leave(next);
  }, [supported, leave, next]);

  const add = useMutation({
    mutationFn: () => createPasskey(api),
    onSuccess: (added) => added && leave(next),
  });
  if (!supported) return <SignInLoading />;

  // The server adds a passkey for a few minutes after the sign-in only.
  const tooLate = isElevationRequired(add.error);
  return (
    <SignInFrame
      title={t("Add a passkey")}
      description={t("Sign in with your fingerprint, face or screen lock next time.")}
    >
      {tooLate ? (
        <p role="status" className="text-sm">
          {t("You can add a passkey later, in your account settings.")}
        </p>
      ) : (
        add.error && <ErrorNotice error={add.error} variant="inline" />
      )}
      <div className="space-y-2">
        {tooLate ? (
          <Button className="w-full" onClick={() => leave(next)}>
            {t("Continue")}
          </Button>
        ) : (
          <>
            <Button className="w-full" disabled={add.isPending} onClick={() => add.mutate()}>
              {add.isPending && <Loader2 className="animate-spin" aria-hidden />}
              {t("Add a passkey")}
            </Button>
            <Button
              variant="ghost"
              className="w-full"
              disabled={add.isPending}
              onClick={() => leave(next)}
            >
              {t("Not now")}
            </Button>
          </>
        )}
      </div>
    </SignInFrame>
  );
}
