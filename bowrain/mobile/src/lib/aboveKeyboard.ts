// A form in a list, with its buttons above the keyboard. The list scrolls to
// the field that takes the keyboard, and the buttons below the field would stay
// under the keys. The list gives its forms a way to scroll it, and a form uses
// that as soon as the keyboard is up.
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  type ComponentRef,
  type RefObject,
} from "react";
import {
  Keyboard,
  type FlatList,
  type NativeScrollEvent,
  type NativeSyntheticEvent,
  type View,
} from "react-native";
import { useSafeAreaInsets } from "react-native-safe-area-context";

/** The room between the form and the keyboard. */
const ROOM = 12;

/** The height of the header above a list that was scrolled. */
const HEADER = 56;

const ScrollBy = createContext<((by: number) => void) | undefined>(undefined);

/** Around a list with forms: `value` is what `useScrollBy` returns for it. */
export const FormsList = ScrollBy.Provider;

/** The list's own part: its ref, its scroll handler and the way to scroll it. */
export function useScrollBy<Row>() {
  const list = useRef<FlatList<Row>>(null);
  const at = useRef(0);
  const own = useRef({
    list,
    onScroll: (e: NativeSyntheticEvent<NativeScrollEvent>) => {
      at.current = e.nativeEvent.contentOffset.y;
    },
    scrollBy: (by: number) =>
      list.current?.scrollToOffset({ offset: at.current + by, animated: true }),
  });
  return own.current;
}

interface Form {
  top: number;
  bottom: number;
}

/** The room for a form: from the header to the keyboard. */
interface Room {
  header: number;
  keyboard: number;
}

/**
 * How far to scroll to show a form that opens. Its end goes above the keyboard,
 * and its top below the header. A form longer than the room shows its top,
 * where its first field is. A large text size makes a form that long, and it
 * can open above the screen, because the card gets shorter around it.
 */
export function toShow({ top, bottom }: Form, { header, keyboard }: Room): number {
  const covered = bottom + ROOM - keyboard;
  const fits = bottom + ROOM - top <= keyboard - header;
  if (!fits || top < header) return top - header;
  return Math.max(0, covered);
}

/**
 * How far to scroll when a form that is open grows, so that its end stays above
 * the keyboard. A form longer than the room stays where it is once its top is
 * at the header: the person is in one of its fields.
 */
export function toFollow({ top, bottom }: Form, { header, keyboard }: Room): number {
  return Math.max(0, Math.min(bottom + ROOM - keyboard, top - header));
}

/**
 * Scrolls the list so that `form` is in view above the keyboard when it opens.
 * The result is the form's `onLayout`, which scrolls the list again when the
 * person adds a field while the keyboard is up.
 */
export function useAboveKeyboard(
  form: RefObject<ComponentRef<typeof View> | null>,
  open: boolean,
): () => void {
  const scrollBy = useContext(ScrollBy);
  const header = useSafeAreaInsets().top + HEADER;
  const lift = useCallback(
    (distance: typeof toShow) => {
      const keyboard = Keyboard.metrics()?.screenY;
      if (!open || !scrollBy || keyboard === undefined) return;
      form.current?.measureInWindow((_x, top, _width, height) => {
        const by = distance({ top, bottom: top + height }, { keyboard, header });
        if (by !== 0) scrollBy(by);
      });
    },
    [open, scrollBy, header, form],
  );
  useEffect(() => {
    if (!open) return;
    const shown = Keyboard.addListener("keyboardDidShow", () => {
      shown.remove();
      lift(toShow);
    });
    return () => shown.remove();
  }, [open, lift]);
  return useCallback(() => lift(toFollow), [lift]);
}
