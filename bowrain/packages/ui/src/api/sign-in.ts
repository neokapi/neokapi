/** What starts a sign-in: the web app, the desktop or phone app, or a terminal. */
export type SignInFlow = "web" | "desktop" | "device";

/** Where a sign-in on the server's own page stands. */
export interface SignInStatus {
  /** "email" asks for the address, "code" for the code that was mailed to it. */
  step: "email" | "code";
  flow: SignInFlow;
  email?: string;
  /** The code that the terminal shows, for the person to compare. */
  user_code?: string;
  /** The server could not send the last code, so it asks for the address again. */
  code_not_sent?: boolean;
  /** How long to wait before a new code can be sent. */
  resend_in_seconds: number;
  /** A second code was mailed after a right one. */
  second_code?: boolean;
  /** The server can sign people in with a passkey. */
  passkeys: boolean;
}

/** A finished sign-in, and the address that the browser opens next. */
export interface SignInDone {
  next: string;
  flow: SignInFlow;
}

/** PublicKeyCredentialRequestOptions with its binary field in base64url. */
export interface PasskeyRequest {
  challenge: string;
  rpId: string;
  userVerification: UserVerificationRequirement;
  timeout: number;
}

/**
 * The sign-in on the server's own page. `state` is the one from the page's address,
 * which a sign-in for an app or a terminal has. It is empty for the web app.
 */
export interface SignInApi {
  getSignIn(state: string): Promise<SignInStatus>;
  /** Mails a code to the address, whether or not it has an account. */
  signInWithEmail(email: string, state: string): Promise<SignInStatus>;
  signInWithCode(code: string, state: string): Promise<SignInStatus | SignInDone>;
  startPasskeySignIn(email: string, state: string): Promise<PasskeyRequest>;
  finishPasskeySignIn(credential: unknown, state: string): Promise<SignInStatus | SignInDone>;
}
