"use client";

import type React from "react";
import { useMemo } from "react";
import {
  Bell,
  Blocks,
  Building2,
  CreditCard,
  Download,
  FolderGit2,
  HardDrive,
  Keyboard,
  MessagesSquare,
  Mic,
  Palette,
  Plug,
  Server,
  Settings,
  SlidersHorizontal,
  Tags,
  Terminal,
  User,
  Users,
  Workflow,
  Zap,
} from "@multica/ui/icons";
import { useFeatureEnabled } from "@multica/core/config";
import {
  BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG,
  PLUGINS_V1_FLAG,
} from "@multica/core/feature-flags";
import { useCurrentWorkspace } from "@multica/core/paths";
import {
  getSecretScanningExtension,
  useSecretScanningSettingsLabel,
} from "../../extensions";
import { useT } from "../../i18n";
import { isDesktopShell } from "../../platform/local-directory";
import { localVoiceAPI } from "../../platform/local-voice";
import { useModelApiAccess, type ModelApiAccess } from "./model-api-access";

export type SettingsScopeKey =
  | "personal"
  | "workspace"
  | "enterprise"
  | "integrations"
  | "device";

export type DesktopSettingsTabValue = "daemon" | "storage" | "updates";

export interface SettingsTabMeta {
  value: string;
  label: string;
  icon: React.ComponentType<{ className?: string }>;
  wide?: boolean;
  /** Owners and admins manage it; members see a read-only page. */
  adminOnly?: boolean;
}

export interface DesktopDeviceSettingsTabMeta extends SettingsTabMeta {
  value: DesktopSettingsTabValue;
}

export interface SettingsSubgroupMeta {
  key: string;
  label?: string;
  entries: SettingsTabMeta[];
}

export interface SettingsScopeGroupMeta {
  key: SettingsScopeKey;
  label: string;
  /** Nav heading of the unlabeled first subgroup, when it differs from `label`. */
  navLabel?: string;
  subgroups: SettingsSubgroupMeta[];
}

export interface VisibleSettingsTab extends SettingsTabMeta {
  scopeKey: SettingsScopeKey;
  /** Scope label for SettingsPage paths (uses workspace name for workspace scope). */
  scopeLabel: string;
  /** Short scope heading ("Personal" / "Workspace" / "This device"). */
  scopeNavLabel: string;
  /**
   * Content depends on the workspace role/member read: hidden while loading
   * and replaced by a retryable error when the read fails.
   */
  roleGated?: boolean;
}

export type SetupSearchTabMeta = Pick<
  VisibleSettingsTab,
  "label" | "icon" | "scopeLabel" | "scopeNavLabel"
>;

/**
 * Search-only metadata for the Setup ("初始化") keyword. Setup is no longer a
 * separate destination; results carrying these keywords open Settings.
 */
export function setupSearchTabMeta(label: string): SetupSearchTabMeta {
  return {
    label,
    icon: SlidersHorizontal,
    scopeLabel: label,
    scopeNavLabel: label,
  };
}

export interface UseVisibleSettingsTabsOptions {
  /** Exclude workspace settings (guests only have personal and device settings). */
  isGuest: boolean;
  /**
   * Explicit device tabs supplied by the host (e.g. `SettingsPage`). When
   * omitted, desktop shells automatically include the built-in device tabs.
   */
  extraDeviceTabs?: readonly SettingsTabMeta[];
}

/**
 * Metadata for the desktop-only device settings tabs. Shared between
 * `DesktopSettingsRoute` (which attaches each tab's panel) and `⌘K` search
 * (which runs before the lazy settings route has loaded).
 */
export function useDesktopDeviceSettingsTabs(): DesktopDeviceSettingsTabMeta[] {
  const { t } = useT("settings");
  return useMemo(
    () => [
      {
        value: "daemon",
        label: t(($) => $.desktop.daemon.title),
        icon: Terminal,
      },
      {
        value: "storage",
        label: t(($) => $.desktop.storage.title),
        icon: HardDrive,
      },
      {
        value: "updates",
        label: t(($) => $.desktop.tabs.updates),
        icon: Download,
      },
    ],
    [t],
  );
}

/**
 * Single source of truth for the settings tabs visible to the current user
 * under active feature flags, extensions, role, and platform. Consumed by both
 * `SettingsPage` and `⌘K` so their visibility rules can never diverge.
 *
 * Groups are always ordered: Personal -> Workspace -> Enterprise ->
 * Integrations & access -> This device.
 */
export function useVisibleSettingsTabs({
  isGuest,
  extraDeviceTabs,
}: UseVisibleSettingsTabsOptions): {
  groups: SettingsScopeGroupMeta[];
  tabs: VisibleSettingsTab[];
  tabByValue: ReadonlyMap<string, VisibleSettingsTab>;
  /** Metadata for the enterprise model API entry, even while hidden. */
  modelApiTab: VisibleSettingsTab;
  modelApiAccess: ModelApiAccess;
} {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const workspaceName = workspace?.name ?? t(($) => $.page.workspace_fallback);
  const pluginsEnabled = useFeatureEnabled(PLUGINS_V1_FLAG, false);
  const billingEnabled = useFeatureEnabled(
    BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG,
    false,
  );
  const voiceInputAvailable = localVoiceAPI() !== undefined;
  const secretScanning = getSecretScanningExtension()?.settings;
  const secretScanningLabel = useSecretScanningSettingsLabel();
  const desktopDeviceTabs = useDesktopDeviceSettingsTabs();
  const desktopShell = isDesktopShell();
  const modelApiAccess = useModelApiAccess();

  return useMemo(() => {
    const hostDeviceTabs =
      extraDeviceTabs !== undefined
        ? extraDeviceTabs
        : desktopShell
          ? desktopDeviceTabs
          : [];
    const entry = (
      value: string,
      label: string,
      icon: SettingsTabMeta["icon"],
      options: { wide?: boolean; adminOnly?: boolean } = {},
    ): SettingsTabMeta => ({ value, label, icon, ...options });

    // Place local voice input alongside Desktop's other device-bound tabs
    // (after Daemon when present, otherwise at the start of This device).
    const deviceEntries: SettingsTabMeta[] = [];
    const voiceEntry = voiceInputAvailable
      ? entry("voice-input", t(($) => $.page.tabs.voice_input), Mic)
      : null;
    let voiceInserted = false;
    for (const tab of hostDeviceTabs) {
      deviceEntries.push(tab);
      if (voiceEntry && tab.value === "daemon") {
        deviceEntries.push(voiceEntry);
        voiceInserted = true;
      }
    }
    if (voiceEntry && !voiceInserted) {
      deviceEntries.unshift(voiceEntry);
    }

    const workspaceLabel = t(($) => $.page.groups.workspace);
    const enterpriseLabel = t(($) => $.page.groups.enterprise);
    const integrationsLabel = t(($) => $.page.groups.integrations);
    const deviceLabel = t(($) => $.page.groups.device);

    const personalGroup: SettingsScopeGroupMeta = {
      key: "personal",
      label: t(($) => $.page.groups.personal),
      subgroups: [
        {
          key: "personal",
          entries: [
            entry("profile", t(($) => $.page.tabs.profile), User),
            entry(
              "preferences",
              t(($) => $.page.tabs.preferences),
              SlidersHorizontal,
            ),
            entry("appearance", t(($) => $.page.tabs.appearance), Palette),
            entry("notifications", t(($) => $.page.tabs.notifications), Bell),
            entry("shortcuts", t(($) => $.page.tabs.shortcuts), Keyboard),
          ],
        },
      ],
    };

    const workspaceGroup: SettingsScopeGroupMeta = {
      key: "workspace",
      label: workspaceName,
      navLabel: workspaceLabel,
      subgroups: [
        {
          key: "workspace",
          entries: [
            entry("workspace", t(($) => $.page.tabs.general), Settings, {
              adminOnly: true,
            }),
            entry("members", t(($) => $.page.tabs.members), Users, {
              adminOnly: true,
              wide: true,
            }),
            ...(secretScanning
              ? [
                  entry(
                    secretScanning.value,
                    secretScanningLabel,
                    secretScanning.icon,
                    { adminOnly: true },
                  ),
                ]
              : []),
            ...(billingEnabled
              ? [
                  entry("billing", t(($) => $.page.tabs.billing), CreditCard, {
                    wide: true,
                  }),
                ]
              : []),
          ],
        },
        {
          key: "issues",
          label: t(($) => $.page.groups.issues),
          entries: [
            entry("workflows", t(($) => $.page.tabs.workflows), Workflow, {
              wide: true,
            }),
            entry("taxonomy", t(($) => $.page.tabs.taxonomy), Tags, {
              wide: true,
            }),
            entry("quick-actions", t(($) => $.page.tabs.quick_actions), Zap, {
              wide: true,
            }),
          ],
        },
      ],
    };

    const modelApiTab: VisibleSettingsTab = {
      ...entry("model-api", t(($) => $.page.tabs.model_api), Building2, {
        wide: true,
      }),
      scopeKey: "enterprise",
      scopeLabel: enterpriseLabel,
      scopeNavLabel: enterpriseLabel,
    };
    const enterpriseGroup: SettingsScopeGroupMeta | null = modelApiAccess.canViewAny
      ? {
          key: "enterprise",
          label: enterpriseLabel,
          subgroups: [{ key: "enterprise", entries: [modelApiTab] }],
        }
      : null;

    // Workspace-scoped entries stay hidden from guests; Developer access is
    // personal and remains available to them.
    const integrationEntries: SettingsTabMeta[] = [];
    if (!isGuest) {
      integrationEntries.push(
        entry("code", t(($) => $.page.tabs.code), FolderGit2, {
          adminOnly: true,
        }),
        entry("channels", t(($) => $.page.tabs.channels), MessagesSquare),
        entry("mcp", t(($) => $.page.tabs.mcp), Server, {
          adminOnly: true,
        }),
      );
      if (pluginsEnabled) {
        integrationEntries.push(
          entry("plugins", t(($) => $.page.tabs.plugins), Blocks, {
            adminOnly: true,
          }),
        );
      }
    }
    integrationEntries.push(entry("access", t(($) => $.page.tabs.access), Plug));
    const integrationsGroup: SettingsScopeGroupMeta = {
      key: "integrations",
      label: integrationsLabel,
      subgroups: [{ key: "integrations", entries: integrationEntries }],
    };

    const deviceGroup: SettingsScopeGroupMeta | null =
      deviceEntries.length > 0
        ? {
            key: "device",
            label: deviceLabel,
            subgroups: [{ key: "device", entries: deviceEntries }],
          }
        : null;

    const scopeGroups: SettingsScopeGroupMeta[] = [
      personalGroup,
      ...(isGuest ? [] : [workspaceGroup]),
      ...(enterpriseGroup ? [enterpriseGroup] : []),
      integrationsGroup,
      ...(deviceGroup ? [deviceGroup] : []),
    ];

    const tabs: VisibleSettingsTab[] = [];
    const tabByValue = new Map<string, VisibleSettingsTab>();
    const WORKSPACE_INTEGRATION_TABS = new Set(["code", "channels", "mcp", "plugins"]);
    for (const group of scopeGroups) {
      const scopeLabel = group.label;
      const scopeNavLabel = group.navLabel ?? group.label;
      for (const subgroup of group.subgroups) {
        for (const item of subgroup.entries) {
          const roleGated =
            (group.key === "workspace" && item.value !== "taxonomy") ||
            WORKSPACE_INTEGRATION_TABS.has(item.value);
          const tab: VisibleSettingsTab = {
            ...item,
            scopeKey: group.key,
            scopeLabel,
            scopeNavLabel,
            ...(roleGated ? { roleGated: true } : {}),
          };
          tabs.push(tab);
          tabByValue.set(tab.value, tab);
        }
      }
    }

    return {
      groups: scopeGroups,
      tabs,
      tabByValue,
      modelApiTab,
      modelApiAccess,
    };
  }, [
    billingEnabled,
    desktopDeviceTabs,
    desktopShell,
    extraDeviceTabs,
    isGuest,
    modelApiAccess,
    pluginsEnabled,
    secretScanning,
    secretScanningLabel,
    t,
    voiceInputAvailable,
    workspaceName,
  ]);
}
