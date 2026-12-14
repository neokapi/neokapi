// The W3C translate attribute on React Native's Text. The @neokapi/i18n-react
// extractor and transform read it as they do on an HTML element:
// translate="no" marks text that comes from the server (a term, a block, a
// collection's name) rather than from the app's catalog. React Native ignores
// a prop its native view does not declare.
import "react-native";

declare module "react-native" {
  interface TextProps {
    translate?: "yes" | "no";
  }
}
