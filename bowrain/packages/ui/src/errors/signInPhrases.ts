import { t } from "@neokapi/i18n-react/runtime";

interface SignInPhrase {
  title: string;
  hint: string;
  complete: true;
}

const phrase = (title: string, hint: string): SignInPhrase => ({ title, hint, complete: true });

/** When to try again after a limit, from the seconds that the server returns. */
function later({ retry_after_seconds: seconds }: Record<string, unknown>): string {
  if (typeof seconds !== "number" || seconds > 5400) return t("Try again later.");
  const minutes = Math.ceil(seconds / 60);
  return minutes <= 1
    ? t("Try again in a minute.")
    : t("Try again in {minutes} minutes.", { minutes });
}

/** What went wrong in a sign-in on the server's own page, by the code of the error. */
export const signInPhrases: Record<string, (obj: Record<string, unknown>) => SignInPhrase> = {
  "invalid email address": () =>
    phrase(t("That is not an email address"), t("Check it, then try again.")),
  sign_in_ended: () => phrase(t("This sign-in has ended"), t("Start it again.")),
  wrong_code: () =>
    phrase(t("That is not the code from the email"), t("Check the newest email from us.")),
  code_expired: () => phrase(t("The code is no longer valid"), t("Send a new one.")),
  too_many_wrong_codes: () =>
    phrase(t("There were too many wrong codes"), t("Start the sign-in again.")),
  too_many_codes: (obj) => phrase(t("There were too many codes"), later(obj)),
  too_many_tries: (obj) => phrase(t("There were too many tries"), later(obj)),
  code_not_sent: () =>
    phrase(t("The code could not be sent"), t("Check the address, then try again.")),
  passkey_rejected: () => phrase(t("The passkey did not work"), t("Get a code by email instead.")),
};
