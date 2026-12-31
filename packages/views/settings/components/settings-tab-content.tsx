"use client";

import React from "react";
import { getSecretScanningExtension } from "../../extensions";
import { AccountTab } from "./account-tab";
import { PreferencesTab } from "./preferences-tab";
import { AppearanceTab } from "./appearance-tab";
import { DeveloperAccessTab } from "./developer-access-tab";
import { WorkspaceTab } from "./workspace-tab";
import { MembersTab } from "./members-tab";
import { CodeTab } from "./code-tab";
import { ChannelsTab } from "./channels-tab";
import { NotificationsTab } from "./notifications-tab";
import { TaxonomyTab } from "./taxonomy-tab";
import { WorkflowsTab } from "../../workflows/workflows-tab";
import { QuickActionsTab } from "./quick-actions-tab";
import { KeyboardShortcutsTab } from "./keyboard-shortcuts-tab";
import { VoiceInputTab } from "./voice-input-tab";
import { PluginsTab } from "./plugins-tab";
import { McpTab } from "./mcp-tab";
import { BillingTab } from "./billing-tab";
import { ModelApiTab } from "./model-api-tab";

export interface ExtraSettingsTab {
  value: string;
  label: string;
  icon: React.ComponentType<{ className?: string }>;
  content: React.ReactNode;
}

export const EMPTY_EXTRA_DEVICE_TABS: ExtraSettingsTab[] = [];

/**
 * Shared tab panel renderer for daily Settings and the Setup page. Both pages
 * reuse the same panels so moved tabs keep identical behavior.
 */
export function renderSettingsTabContent(
  tabValue: string,
  extraDeviceTabs: readonly ExtraSettingsTab[] = EMPTY_EXTRA_DEVICE_TABS,
): React.ReactNode {
  switch (tabValue) {
    case "profile":
      return <AccountTab />;
    case "preferences":
      return <PreferencesTab />;
    case "appearance":
      return <AppearanceTab />;
    case "notifications":
      return <NotificationsTab />;
    case "shortcuts":
      return <KeyboardShortcutsTab />;
    case "access":
      return <DeveloperAccessTab />;
    case "voice-input":
      return <VoiceInputTab />;
    case "workspace":
      return <WorkspaceTab />;
    case "members":
      return <MembersTab />;
    case "billing":
      return <BillingTab />;
    case "workflows":
      return <WorkflowsTab />;
    case "taxonomy":
      return <TaxonomyTab />;
    case "quick-actions":
      return <QuickActionsTab />;
    case "code":
      return <CodeTab />;
    case "channels":
      return <ChannelsTab />;
    case "mcp":
      return <McpTab />;
    case "plugins":
      return <PluginsTab />;
    case "model-api":
      return <ModelApiTab />;
    default: {
      const secretScanning = getSecretScanningExtension()?.settings;
      if (secretScanning && tabValue === secretScanning.value) {
        return <secretScanning.Content />;
      }
      return extraDeviceTabs.find((tab) => tab.value === tabValue)?.content ?? null;
    }
  }
}
