// @vitest-environment jsdom
import { useLayoutEffect, useState } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vite-plus/test";
import { DecideView, QuestionPane } from "../DecideView";
import { DecisionBar, type DecisionAction } from "../DecisionBar";
import { ReviewView } from "../ReviewView";
import { queueKey } from "../queue";
import {
  DECIDE_VIEW,
  NAME_DECISION,
  QUEUE_COUNTS,
  QUEUE_ENTRIES,
  readKapiMart,
} from "../stories/fixtures";

/**
 * Presses a key once what stands before it is in the document, and before the
 * browser paints it: nobody can press a key on it sooner.
 */
function PressOnceDrawn({ press }: { press: string }) {
  useLayoutEffect(() => {
    document.body.dispatchEvent(
      new KeyboardEvent("keydown", { key: press, bubbles: true, cancelable: true }),
    );
  }, [press]);
  return null;
}

describe("a key pressed as soon as its page is drawn", () => {
  it("answers a question of the review queue", () => {
    const onAnswer = vi.fn();
    render(
      <>
        <QuestionPane decision={NAME_DECISION} passage={readKapiMart} onAnswer={onAnswer} />
        <PressOnceDrawn press="r" />
      </>,
    );
    expect(onAnswer).toHaveBeenCalledTimes(1);
    expect(onAnswer.mock.calls[0][0]).toBe("drop");
  });

  it("picks an option of a question of the review queue", () => {
    render(
      <>
        <QuestionPane decision={NAME_DECISION} passage={readKapiMart} onAnswer={vi.fn()} />
        <PressOnceDrawn press="2" />
      </>,
    );
    expect(screen.getAllByRole("radio")[1]).toBeChecked();
  });

  it("answers on Decide", () => {
    const onAnswer = vi.fn().mockResolvedValue(undefined);
    render(
      <>
        <DecideView
          view={DECIDE_VIEW}
          passage={readKapiMart}
          onAnswer={onAnswer}
          navigate={vi.fn()}
        />
        <PressOnceDrawn press="n" />
      </>,
    );
    expect(onAnswer).toHaveBeenCalledTimes(1);
    expect(onAnswer.mock.calls[0][1]).toBe("drop");
  });

  it("moves through the review queue", () => {
    const onSelect = vi.fn();
    render(
      <>
        <ReviewView
          entries={QUEUE_ENTRIES}
          counts={QUEUE_COUNTS}
          filter={{}}
          onFilter={vi.fn()}
          onShowAll={vi.fn()}
          selected={queueKey(QUEUE_ENTRIES[0])}
          onSelect={onSelect}
          detail={<p>the change</p>}
        />
        <PressOnceDrawn press="j" />
      </>,
    );
    expect(onSelect).toHaveBeenCalledExactlyOnceWith(queueKey(QUEUE_ENTRIES[1]));
  });
});

/**
 * Starts a press now, and returns what brings it to the window. A browser can
 * draw a page between a row's listener and the window's, in the middle of one
 * press. A test cannot, so the press starts first and arrives after. jsdom
 * stamps an event with another clock than a browser.
 */
function startPress(key: string): () => void {
  const press = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true });
  Object.defineProperty(press, "timeStamp", { value: performance.now() });
  return () => void document.body.dispatchEvent(press);
}

describe("the key that draws the next thing", () => {
  const acts = (over: Partial<Record<"a" | "r", () => void>>): DecisionAction[] => [
    { id: "approve", label: "Approve", role: "confirm", shortcut: "a", onAct: over.a ?? vi.fn() },
    { id: "reject", label: "Reject", role: "refuse", shortcut: "r", onAct: over.r ?? vi.fn() },
  ];

  it("is not written into the field it opens", async () => {
    function Page() {
      const [rejecting, setRejecting] = useState(false);
      return (
        <>
          <DecisionBar title="A text" actions={acts({ r: () => setRejecting(true) })} />
          {rejecting && <textarea aria-label="Why" autoFocus />}
        </>
      );
    }
    render(<Page />);
    await userEvent.keyboard("r");
    const why = screen.getByRole("textbox", { name: "Why" });
    expect(why).toHaveFocus();
    expect(why).toHaveValue("");
    await userEvent.keyboard("rare");
    expect(why).toHaveValue("rare");
  });

  /** A list whose row opens an item to decide, by a click and by Enter. */
  function List({ onApprove }: { onApprove: () => void }) {
    const [open, setOpen] = useState(false);
    return (
      <>
        <button onClick={() => setOpen(true)}>Billing</button>
        {open && <DecisionBar title="A text" actions={acts({ a: onApprove })} />}
      </>
    );
  }

  it("does not decide what Enter on a row opens", async () => {
    const onApprove = vi.fn();
    render(<List onApprove={onApprove} />);
    await userEvent.tab();
    await userEvent.keyboard("{Enter}");
    expect(screen.getByRole("button", { name: /Approve/ })).toBeInTheDocument();
    expect(onApprove).not.toHaveBeenCalled();
    await userEvent.keyboard("a");
    expect(onApprove).toHaveBeenCalledTimes(1);
  });

  it("does not decide what the same press drew", () => {
    const onApprove = vi.fn();
    const arrive = startPress("a");
    render(<DecisionBar title="A text" actions={acts({ a: onApprove })} />);
    act(arrive);
    expect(onApprove).not.toHaveBeenCalled();
    fireEvent.keyDown(document.body, { key: "a" });
    expect(onApprove).toHaveBeenCalledTimes(1);
  });

  it("does not answer the question it drew on Decide, and answers one while it is held", () => {
    const onAnswer = vi.fn().mockResolvedValue(undefined);
    const arrive = startPress("k");
    render(
      <DecideView
        view={DECIDE_VIEW}
        passage={readKapiMart}
        onAnswer={onAnswer}
        navigate={vi.fn()}
      />,
    );
    act(arrive);
    expect(onAnswer).not.toHaveBeenCalled();
    fireEvent.keyDown(document.body, { key: "k" });
    fireEvent.keyDown(document.body, { key: "k", repeat: true });
    fireEvent.keyDown(document.body, { key: "k", repeat: true });
    expect(onAnswer).toHaveBeenCalledTimes(1);
  });

  it("decides nothing while it is held", () => {
    const onApprove = vi.fn();
    render(<List onApprove={onApprove} />);
    const row = screen.getByRole("button", { name: "Billing" });
    fireEvent.click(row);
    fireEvent.keyDown(row, { key: "a", repeat: true });
    expect(screen.getByRole("button", { name: /Approve/ })).toBeInTheDocument();
    expect(onApprove).not.toHaveBeenCalled();
  });
});
