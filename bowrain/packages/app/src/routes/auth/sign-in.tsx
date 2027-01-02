import { useSearch } from "@tanstack/react-router";
import { PasskeyOfferPage } from "../../auth/PasskeyOfferPage";
import { SignInPage } from "../../auth/SignInPage";
import { safeReturnTo } from "../safe-return";

export function SignInRoute() {
  const { state } = useSearch({ strict: false }) as { state?: string };
  return <SignInPage state={state} />;
}

export function PasskeyOfferRoute() {
  const { next } = useSearch({ strict: false }) as { next?: string };
  return <PasskeyOfferPage next={safeReturnTo(next) ?? "/"} />;
}
