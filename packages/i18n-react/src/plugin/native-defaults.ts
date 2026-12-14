/**
 * React Native's components, mapped to the HTML element whose translatability
 * rules they follow.
 *
 * React Native draws text only inside `<Text>`, and a `<Text>` nested in
 * another is a run of the same paragraph, which is what `span` means to the
 * walker: a block of its own at the top, a paired code inside a sentence.
 * Every view that holds other components is a container. A `<TextInput>` is
 * an `input`, so its `placeholder` is extracted; a `<Button>` is a `button`,
 * whose `title` is extracted on any element.
 *
 * The map applies to names imported from `react-native` only, through the same
 * import-keyed resolution as a library manifest, so a local component that
 * happens to be called `Text` keeps whatever the project maps it to. The
 * extractor and the transform both resolve it, so their keys agree without a
 * `componentMap` entry in either.
 */
import type { AutoManifest } from "./manifests.ts";

export const reactNativeManifest: AutoManifest = {
  components: {
    Text: "span",
    TextInput: "input",
    Button: "button",
    Image: "img",
    ImageBackground: "div",
    View: "div",
    ScrollView: "div",
    SafeAreaView: "div",
    KeyboardAvoidingView: "div",
    Modal: "dialog",
    Pressable: "div",
    TouchableOpacity: "div",
    TouchableHighlight: "div",
    TouchableWithoutFeedback: "div",
    FlatList: "div",
    SectionList: "div",
    VirtualizedList: "div",
    Switch: "input",
    ActivityIndicator: "progress",
  },
};

/** Manifests the package carries for libraries that ship none of their own. */
export const builtinManifests: Record<string, AutoManifest> = {
  "react-native": reactNativeManifest,
};
