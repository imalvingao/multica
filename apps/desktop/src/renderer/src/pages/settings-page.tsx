import { useMemo, type ReactNode } from "react";
import {
  InitPage,
  SettingsPage,
  useDesktopDeviceSettingsTabs,
  type DesktopSettingsTabValue,
  type ExtraSettingsTab,
} from "@multica/views/settings";
import { DaemonSettingsTab } from "../components/daemon-settings-tab";
import { StorageSettingsTab } from "../components/storage-settings-tab";
import { UpdatesSettingsTab } from "../components/updates-settings-tab";

const DESKTOP_TAB_CONTENT: Record<DesktopSettingsTabValue, ReactNode> = {
  daemon: <DaemonSettingsTab />,
  storage: <StorageSettingsTab />,
  updates: <UpdatesSettingsTab />,
};

/**
 * Wraps `SettingsPage` and attaches desktop tab panels to the shared device
 * tab metadata so `SettingsPage` and `⌘K` stay in lockstep. Lives in its own
 * module so the route table can load it lazily together with the settings views.
 */
function useDesktopExtraDeviceTabs(): ExtraSettingsTab[] {
  const deviceTabs = useDesktopDeviceSettingsTabs();
  return useMemo<ExtraSettingsTab[]>(
    () =>
      deviceTabs.map((tab) => ({
        ...tab,
        content: DESKTOP_TAB_CONTENT[tab.value],
      })),
    [deviceTabs],
  );
}

export function DesktopSettingsRoute() {
  const extraDeviceTabs = useDesktopExtraDeviceTabs();
  return <SettingsPage extraDeviceTabs={extraDeviceTabs} />;
}

export function DesktopInitRoute() {
  const extraDeviceTabs = useDesktopExtraDeviceTabs();
  return <InitPage extraDeviceTabs={extraDeviceTabs} />;
}
