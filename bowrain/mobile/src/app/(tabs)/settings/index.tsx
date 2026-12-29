// The account screen, as a grouped list: who is signed in, the account page
// on the server, the server itself, the app's appearance, what build and
// update is running, and signing out. A wide window has the account on the left
// and the app on the right.
import { serverHost } from "@neokapi/bowrain-client";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { router } from "expo-router";
import * as WebBrowser from "expo-web-browser";
import { useState } from "react";
import { Alert, ScrollView, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { Avatar } from "../../../components/feed/Avatar";
import { Cell, Section } from "../../../components/Grouped";
import { useWide } from "../../../components/Pane";
import { appInfo, type AppInfo } from "../../../lib/appInfo";
import { appearanceLabel } from "../../../lib/labels";
import { APPEARANCES, setAppearance, useAppearance } from "../../../lib/appearance";
import { useAuth } from "../../../lib/auth";
import { useProfile } from "../../../lib/profile";
import { discardedBySignOut } from "../../../lib/signOut";
import {
  bundledDictionaries,
  languageChoices,
  languageName,
  offersLanguages,
  setLanguage,
  SOURCE_LOCALE,
  useChosenLanguage,
} from "../../../lib/translations";

const APPEARANCE_ICONS = { system: "contrast", light: "sunny", dark: "moon" } as const;

function ProfileHeader() {
  const profile = useProfile();
  return (
    <View testID="account-profile" accessible className="items-center gap-1 px-6 pt-2 pb-2">
      <Avatar actor={{ id: profile.key, kind: "person" }} name={profile.name} size={84} />
      <Text className="text-foreground mt-3 text-center text-2xl font-semibold">
        {profile.name}
      </Text>
      {profile.email && profile.email !== profile.name ? (
        <Text className="text-muted-foreground text-center text-base">{profile.email}</Text>
      ) : null}
      <View className="from-prism-1 via-prism-3 to-prism-5 mt-3 h-1 w-14 rounded-full bg-linear-to-r" />
    </View>
  );
}

/**
 * The update the app runs: when it was published and the start of its id,
 * the build's own bundle, or none in development.
 */
function updateLabel(info: AppInfo, uiLanguage: string): string {
  if (!info.updatesEnabled) return t("None in a development build");
  if (!info.updateId) return t("Included in this build");
  const id = info.updateId.slice(0, 8);
  if (!info.updateCreatedAt) return id;
  let when: string;
  try {
    when = new Intl.DateTimeFormat(uiLanguage, { dateStyle: "medium", timeStyle: "short" }).format(
      info.updateCreatedAt,
    );
  } catch {
    when = info.updateCreatedAt.toISOString().slice(0, 16).replace("T", " ");
  }
  return `${when} · ${id}`;
}

/**
 * The app's language, shown in development builds, to members of the dogfood
 * workspace and to a person who chose one there: the device's language,
 * English, the dictionaries this build carries, and the pseudo locales. A
 * language with no dictionary in the build falls back to the device's
 * language.
 */
function LanguageSection() {
  const { client } = useAuth();
  const workspaces = useQuery({
    queryKey: ["workspaces"],
    queryFn: ({ signal }) => client.with({ signal }).workspaces(),
  });
  const chosen = useChosenLanguage();
  const slugs = (workspaces.data ?? []).map((w) => w.slug);
  const choices = languageChoices(offersLanguages(__DEV__, slugs), chosen);
  if (choices.length === 0) return null;
  const bundled = bundledDictionaries();
  return (
    <Section header={t("Language")}>
      <Cell
        testID="language-device"
        title="Device language"
        selected={chosen === null}
        onPress={() => setLanguage(null)}
      />
      {choices.map((code) => (
        <Cell
          key={code}
          testID={`language-${code}`}
          title={languageName(code)}
          value={code === SOURCE_LOCALE || code in bundled ? undefined : t("Not in this build")}
          selected={chosen === code}
          onPress={() => setLanguage(code)}
        />
      ))}
    </Section>
  );
}

export default function Settings() {
  const { session, signOut, deleteAccount } = useAuth();
  const qc = useQueryClient();
  const appearance = useAppearance();
  const profile = useProfile();
  const wide = useWide();
  const column = wide ? "flex-1 gap-7" : "gap-7";

  const [info] = useState(appInfo);
  const { version, build } = info;

  const doSignOut = () => void signOut().then(() => router.replace("/sign-in"));

  const confirmSignOut = () => {
    const discarded = discardedBySignOut(qc);
    if (discarded) {
      Alert.alert(discarded.title, discarded.message, [
        { text: t("Cancel"), style: "cancel" },
        { text: t("Sign out"), style: "destructive", onPress: doSignOut },
      ]);
      return;
    }
    Alert.alert(
      t("Sign out of Bowrain?"),
      session?.email ? t("Signed in as {email}", { email: session.email }) : undefined,
      [
        { text: t("Cancel"), style: "cancel" },
        { text: t("Sign out"), style: "destructive", onPress: doSignOut },
      ],
    );
  };

  // The last rows on a phone; in a wide window they are under the account.
  const leaveRows = (
    <Section>
      <Cell testID="sign-out" title="Sign out" destructive onPress={confirmSignOut} />
      <Cell
        testID="delete-account"
        title="Delete account"
        destructive
        external
        accessibilityHint="Opens the page that deletes your account in the browser"
        onPress={() => void deleteAccount()}
      />
    </Section>
  );

  return (
    <ScrollView
      testID="account-screen"
      className="bg-background flex-1"
      contentInsetAdjustmentBehavior="automatic"
      contentContainerClassName={`pt-2 pb-12 ${wide ? "flex-row items-start" : "gap-7"}`}
    >
      <View testID="settings-account" className={column}>
        <ProfileHeader />

        <Section>
          <Cell
            testID="account-name"
            icon="create"
            tile="green"
            title="Name"
            value={profile.loaded ? (profile.ownName ?? t("Not set")) : undefined}
            chevron
            onPress={() => router.push("/settings/name")}
          />
          <Cell
            testID="account-languages"
            icon="language"
            tile="amber"
            title="Languages you review"
            chevron
            onPress={() => router.push("/review-languages")}
          />
          <Cell
            testID="account"
            icon="person"
            tile="blue"
            title="Manage account"
            external
            accessibilityHint="Opens your account settings in the browser"
            onPress={() =>
              session && void WebBrowser.openBrowserAsync(`${session.serverUrl}/settings`)
            }
          />
          <Cell
            testID="account-server"
            icon="server"
            tile="violet"
            title="Server"
            value={session ? serverHost(session.serverUrl) : undefined}
            chevron
            onPress={() => router.push("/server")}
          />
        </Section>
        {wide ? leaveRows : null}
      </View>

      <View testID="settings-app" className={column}>
        <Section header={t("Appearance")}>
          {APPEARANCES.map((a) => (
            <Cell
              key={a}
              testID={`appearance-${a}`}
              icon={APPEARANCE_ICONS[a]}
              tile={a === "dark" ? "grey" : a === "light" ? "amber" : "green"}
              title={appearanceLabel(a)}
              selected={appearance === a}
              onPress={() => void setAppearance(a)}
            />
          ))}
        </Section>

        <LanguageSection />

        <Section header={t("About")}>
          <Cell
            testID="about-version"
            title="Version"
            value={build ? t("{version} ({build})", { version, build }) : version}
          />
          <Cell testID="about-update" title="Update" value={updateLabel(info, activeLocale())} />
          {info.channel ? <Cell title="Channel" value={info.channel} /> : null}
        </Section>

        {wide ? null : leaveRows}
      </View>
    </ScrollView>
  );
}
