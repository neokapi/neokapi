// The form of a card in a list stays above the keyboard: its buttons end over
// the keys when the keyboard comes up, and when the form grows.
import { act, render } from "@testing-library/react-native";
import { useRef, type ComponentRef } from "react";
import { Keyboard, View } from "react-native";

import { FormsList, toFollow, toShow, useAboveKeyboard } from "../lib/aboveKeyboard";

jest.mock("react-native-safe-area-context", () => ({
  useSafeAreaInsets: () => ({ top: 20, bottom: 0, left: 0, right: 0 }),
}));

const SMALLEST = { keyboard: 407, header: 76 };

describe("toShow", () => {
  it("scrolls by what the keyboard covers, and the room above it", () => {
    expect(toShow({ top: 300, bottom: 500 }, SMALLEST)).toBe(500 + 12 - 407);
  });

  it("leaves a form alone that is in view", () => {
    expect(toShow({ top: 100, bottom: 395 }, SMALLEST)).toBe(0);
  });

  it("brings back a form that opens above the screen", () => {
    expect(toShow({ top: -140, bottom: 60 }, SMALLEST)).toBe(-140 - 76);
  });

  it("shows the first field of a form longer than the room", () => {
    expect(toShow({ top: 200, bottom: 900 }, SMALLEST)).toBe(200 - 76);
    expect(toShow({ top: -540, bottom: 60 }, SMALLEST)).toBe(-540 - 76);
  });
});

describe("toFollow", () => {
  it("scrolls by what the form grew under the keyboard", () => {
    expect(toFollow({ top: 200, bottom: 440 }, SMALLEST)).toBe(440 + 12 - 407);
  });

  it("does not take a long form back to its top", () => {
    expect(toFollow({ top: -100, bottom: 600 }, SMALLEST)).toBe(0);
  });
});

describe("useAboveKeyboard", () => {
  let onShow: (() => void) | undefined;
  const remove = jest.fn();

  function Form({ open, bottom }: { open: boolean; bottom: number }) {
    const form = useRef<ComponentRef<typeof View>>(null);
    const lift = useAboveKeyboard(form, open);
    return (
      <View
        ref={(node) => {
          form.current = node;
          if (node)
            node.measureInWindow = (read: (...at: number[]) => void) =>
              read(0, 200, 300, bottom - 200);
        }}
        testID="form"
        onLayout={lift}
      />
    );
  }

  const show = (open: boolean, bottom: number, scrollBy: (by: number) => void) => (
    <FormsList value={scrollBy}>
      <Form open={open} bottom={bottom} />
    </FormsList>
  );

  beforeEach(() => {
    onShow = undefined;
    remove.mockClear();
    jest.spyOn(Keyboard, "addListener").mockImplementation((_name, listener) => {
      onShow = () => (listener as (e: unknown) => void)({});
      return { remove } as unknown as ReturnType<typeof Keyboard.addListener>;
    });
    jest
      .spyOn(Keyboard, "metrics")
      .mockReturnValue({ screenX: 0, screenY: 407, width: 375, height: 260 });
  });
  afterEach(() => jest.restoreAllMocks());

  it("scrolls when the keyboard comes up over an open form", async () => {
    const scrollBy = jest.fn();
    await render(show(true, 500, scrollBy));
    await act(async () => onShow?.());
    expect(scrollBy).toHaveBeenLastCalledWith(105);
  });

  it("scrolls again when the form grows while the keyboard is up", async () => {
    const scrollBy = jest.fn();
    const view = await render(show(true, 500, scrollBy));
    await view.rerender(show(true, 540, scrollBy));
    await act(async () => view.getByTestId("form").props.onLayout());
    expect(scrollBy).toHaveBeenLastCalledWith(124);
  });

  it("does nothing for a form that is closed", async () => {
    const scrollBy = jest.fn();
    const view = await render(show(false, 500, scrollBy));
    expect(onShow).toBeUndefined();
    await act(async () => view.getByTestId("form").props.onLayout());
    expect(scrollBy).not.toHaveBeenCalled();
  });
});
