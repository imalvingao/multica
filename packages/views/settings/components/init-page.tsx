"use client";

import { useEffect } from "react";
import { useWorkspacePaths } from "@multica/core/paths";
import { useNavigation } from "../../navigation";
import { legacyInitRedirectHref } from "./settings-navigation";
import type { ExtraSettingsTab } from "./settings-tab-content";

export interface InitPageProps {
  /** Accepted for desktop route compatibility; device tabs live in Settings now. */
  extraDeviceTabs?: ExtraSettingsTab[];
}

/**
 * Compatibility entry for the retired Setup (`/init`) route. Every old link
 * and bookmark redirects into Settings with its tab/section and query string
 * intact; the page itself renders nothing.
 */
export function InitPage(_props: InitPageProps = {}) {
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  const target = legacyInitRedirectHref(
    paths.settings(),
    navigation.searchParams,
    navigation.hash ?? "",
  );
  const { replace } = navigation;
  useEffect(() => {
    replace(target);
  }, [replace, target]);
  return null;
}
