// The four places of the app, then Settings: their names, order and tabs. The
// web app, Kapi Desktop and the phone app show the same names in the same
// order.
//
// These are functions, not constants, because t() looks a label up when it is
// called: a constant would keep the language the module was loaded in.

import type { ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Brain,
  Clock,
  Compass,
  CreditCard,
  FileText,
  Globe,
  Home,
  Info,
  KeyRound,
  ListChecks,
  Lock,
  Plug,
  Settings,
  Shield,
  SlidersHorizontal,
  Sparkles,
  Trash2,
  Users,
} from "./icons";

export type Place = "home" | "review" | "content" | "context" | "settings";

export interface PlaceTabItem {
  id: string;
  label: string;
  /** The page covers the whole workspace, whichever project is picked. */
  shared?: boolean;
}

export interface PlaceItem {
  id: Place;
  label: string;
  icon: ReactNode;
  /** The pages of the place. Settings lists its pages in settingsSections. */
  tabs: PlaceTabItem[];
}

export const places = (): PlaceItem[] => [
  {
    id: "home",
    label: t("Home"),
    icon: <Home />,
    tabs: [
      { id: "overview", label: t("Overview") },
      { id: "activity", label: t("Activity") },
      { id: "tasks", label: t("Tasks") },
      { id: "runs", label: t("Runs") },
    ],
  },
  {
    id: "review",
    label: t("Review"),
    icon: <ListChecks />,
    tabs: [
      { id: "translations", label: t("Translations") },
      { id: "suggestions", label: t("Suggestions") },
      { id: "changes", label: t("Changes"), shared: true },
      { id: "voice-rules", label: t("Voice rules"), shared: true },
    ],
  },
  {
    id: "content",
    label: t("Content"),
    icon: <FileText />,
    tabs: [
      { id: "documents", label: t("Documents") },
      { id: "languages", label: t("Languages") },
    ],
  },
  {
    id: "context",
    label: t("Context"),
    icon: <Compass />,
    tabs: [
      { id: "explorer", label: t("Explore") },
      { id: "terms", label: t("Terms"), shared: true },
      { id: "rules", label: t("Rules") },
      { id: "voice", label: t("Voice"), shared: true },
      { id: "memory", label: t("Content memory"), shared: true },
    ],
  },
  { id: "settings", label: t("Settings"), icon: <Settings />, tabs: [] },
];

/** One place by its id. */
export const placeItem = (id: Place): PlaceItem => places().find((p) => p.id === id)!;

export interface SettingsItem {
  id: string;
  label: string;
  icon: ReactNode;
}

export interface SettingsSection {
  /** Whose settings these are: every project's, or those of the one picked. */
  scope: "workspace" | "project";
  items: SettingsItem[];
}

/** The pages of Settings, the workspace's and then the project's. */
export const settingsSections = (): SettingsSection[] => [
  {
    scope: "workspace",
    items: [
      { id: "general", label: t("General"), icon: <Settings /> },
      { id: "languages", label: t("Languages"), icon: <Globe /> },
      { id: "members", label: t("Members"), icon: <Users /> },
      { id: "roles", label: t("Roles"), icon: <Shield /> },
      { id: "governance", label: t("Governance"), icon: <Lock /> },
      { id: "providers", label: t("Providers"), icon: <Brain /> },
      { id: "tokens", label: t("API Tokens"), icon: <KeyRound /> },
      { id: "auditlog", label: t("Audit Log"), icon: <Clock /> },
      { id: "bin", label: t("Recycle Bin"), icon: <Trash2 /> },
      { id: "billing", label: t("Billing"), icon: <CreditCard /> },
      { id: "system", label: t("System Info"), icon: <Info /> },
    ],
  },
  {
    scope: "project",
    items: [
      { id: "project", label: t("Project settings"), icon: <SlidersHorizontal /> },
      { id: "automations", label: t("Automations"), icon: <Sparkles /> },
      { id: "connectors", label: t("Connectors"), icon: <Plug /> },
    ],
  },
];
