"use client";

import { useEffect, useMemo } from "react";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { useNavigation } from "../../navigation";
import { legacyInitRedirectHref } from "./settings-navigation";
import type { ExtraSettingsTab } from "./settings-tab-content";
import { useVisibleSettingsTabs } from "./use-settings-tabs";

export interface InitPageProps {
  /** Accepted for desktop route compatibility; device tabs live in Settings now. */
  extraDeviceTabs?: ExtraSettingsTab[];
}

/**
 * Compatibility entry for the retired Setup (`/init`) route. Every old link
 * and bookmark redirects into Settings with its tab/section and query string
 * intact; missing or invisible tabs land on the first migrated Setup tab in
 * Settings (Code for members/admins, Developer access for guests) instead of
 * the personal Profile tab. The page itself renders nothing.
 */
export function InitPage({ extraDeviceTabs }: InitPageProps = {}) {
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  const workspace = useCurrentWorkspace();
  const { role, isLoading: roleLoading } = useCurrentMember(workspace?.id ?? "");
  const { tabByValue } = useVisibleSettingsTabs({
    isGuest: role === "guest",
    extraDeviceTabs,
  });
  const visibleTabs = useMemo(() => new Set(tabByValue.keys()), [tabByValue]);
  // Wait for the member read before choosing the landing tab: while it loads
  // a guest would otherwise be treated as a member and sent to `code`.
  const target = roleLoading
    ? null
    : legacyInitRedirectHref(
        paths.settings(),
        navigation.searchParams,
        navigation.hash ?? "",
        visibleTabs,
      );
  const { replace } = navigation;
  useEffect(() => {
    if (target) replace(target);
  }, [replace, target]);
  return null;
}
