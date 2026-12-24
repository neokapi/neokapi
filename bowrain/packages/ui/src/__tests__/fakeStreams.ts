import { act } from "@testing-library/react";
import { vi } from "vite-plus/test";

/** One request for an event stream, which the test answers by hand. */
export class FakeStream {
  readonly url: string;
  readonly signal: AbortSignal;
  readonly response: Promise<Response>;
  private respond!: (response: Response) => void;
  private lose!: (error: Error) => void;
  private body!: ReadableStreamDefaultController<Uint8Array>;

  constructor(url: string, signal: AbortSignal) {
    this.url = url;
    this.signal = signal;
    this.response = new Promise((resolve, reject) => {
      this.respond = resolve;
      this.lose = reject;
    });
  }

  /** The reader closed the stream. */
  get closed(): boolean {
    return this.signal.aborted;
  }

  /** The server accepts the stream. */
  open = () =>
    settled(() => {
      const body = new ReadableStream<Uint8Array>({ start: (c) => void (this.body = c) });
      this.respond(new Response(body, { status: 200 }));
    });

  /** The server answers with a status and no stream. */
  answer = (status: number) =>
    settled(() => this.respond(new Response(status === 204 ? null : "{}", { status })));

  /** The request does not reach the server. */
  unreachable = () => settled(() => this.lose(new TypeError("Failed to fetch")));

  /** The server sends an event. */
  emit = (event: string, data: unknown) =>
    this.send(
      `event: ${event}\ndata: ${typeof data === "string" ? data : JSON.stringify(data)}\n\n`,
    );

  send = (text: string) => settled(() => this.body.enqueue(new TextEncoder().encode(text)));

  /** The connection ends. */
  end = () => settled(() => this.body.close());
}

/** Lets the promises between the fetch and the hook run. */
async function settled(change: () => void): Promise<void> {
  await act(async () => {
    change();
    for (let i = 0; i < 20; i++) await Promise.resolve();
  });
}

/** Stands in for fetch and collects the streams a hook opens. `vi.unstubAllGlobals` restores it. */
export function fakeStreams(): FakeStream[] {
  const streams: FakeStream[] = [];
  vi.stubGlobal("fetch", (url: string, init: { signal: AbortSignal }) => {
    const stream = new FakeStream(url, init.signal);
    streams.push(stream);
    return stream.response;
  });
  return streams;
}
