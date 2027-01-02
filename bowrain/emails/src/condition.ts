/** The Go template tokens around a part of an email that only some of the readers get. */
export interface Condition {
  start: string;
  end: string;
}
