// The change loop: sending a surface's change sets and settling the refusals
// a person answers (a translation that moved, a rule that refused the wording).

export { useChangeSender } from "./useChangeSender";
export type {
  ChangeAction,
  ChangeContext,
  ChangeSender,
  ChangeSenderOptions,
  PendingGate,
  PendingStale,
  SendOptions,
  SendOutcome,
} from "./useChangeSender";
export { StalePrompt } from "./StalePrompt";
export type { StalePromptProps, StaleTranslation } from "./StalePrompt";
export { GatePrompt } from "./GatePrompt";
export type { GatePromptProps, GateTranslation } from "./GatePrompt";
