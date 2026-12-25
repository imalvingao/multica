// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const ctx = vi.hoisted(() => {
  const state = {
    version: "0.17.3.01",
    rejectAutoUpdater: true,
    autoUpdaterAccesses: 0,
    autoDownload: false,
    autoInstallOnAppQuit: false,
    channel: undefined as string | undefined,
    allowDowngrade: false,
  };
  const updater = {
    get autoDownload() {
      return state.autoDownload;
    },
    set autoDownload(value: boolean) {
      state.autoDownload = value;
    },
    get autoInstallOnAppQuit() {
      return state.autoInstallOnAppQuit;
    },
    set autoInstallOnAppQuit(value: boolean) {
      state.autoInstallOnAppQuit = value;
    },
    get channel() {
      return state.channel;
    },
    set channel(value: string | undefined) {
      state.channel = value;
      state.allowDowngrade = true;
    },
    get allowDowngrade() {
      return state.allowDowngrade;
    },
    set allowDowngrade(value: boolean) {
      state.allowDowngrade = value;
    },
  };
  return { state, updater };
});

vi.mock("electron-updater", () => ({
  get autoUpdater() {
    ctx.state.autoUpdaterAccesses += 1;
    if (ctx.state.rejectAutoUpdater) {
      // Matches the throw from electron-updater's AppUpdater constructor when
      // app.getVersion() is not valid semver.
      throw new Error(
        `App version is not a valid semver version: "${ctx.state.version}"`,
      );
    }
    return ctx.updater;
  },
}));

vi.mock("electron", () => ({
  app: {
    getVersion: vi.fn(() => ctx.state.version),
    getPath: vi.fn(() => ""),
    on: vi.fn(),
    quit: vi.fn(),
  },
  BrowserWindow: class BrowserWindow {},
  ipcMain: { handle: vi.fn() },
}));

describe("updater module load", () => {
  beforeEach(() => {
    ctx.state.version = "0.17.3.01";
    ctx.state.rejectAutoUpdater = true;
    ctx.state.autoUpdaterAccesses = 0;
    ctx.state.autoDownload = false;
    ctx.state.autoInstallOnAppQuit = false;
    ctx.state.channel = undefined;
    ctx.state.allowDowngrade = false;
    vi.unstubAllGlobals();
    vi.resetModules();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("does not construct autoUpdater when a self-hosted four-part version is running", async () => {
    await expect(import("./updater")).resolves.toBeDefined();
    expect(ctx.state.autoUpdaterAccesses).toBe(0);

    const { setupAutoUpdater } = await import("./updater");
    const controller = setupAutoUpdater(() => []);
    await expect(controller.checkForUpdates()).resolves.toMatchObject({
      ok: false,
      reason: "unavailable",
    });
    expect(controller.getDownloadState()).toEqual({ status: "idle" });
    expect(ctx.state.autoUpdaterAccesses).toBe(0);
  });

  it("keeps configuring the updater for official semver versions", async () => {
    ctx.state.version = "0.17.3";
    ctx.state.rejectAutoUpdater = false;
    vi.stubGlobal("process", { ...process, platform: "win32", arch: "arm64" });

    await import("./updater");

    expect(ctx.state.autoUpdaterAccesses).toBeGreaterThan(0);
    expect(ctx.state.autoDownload).toBe(true);
    expect(ctx.state.autoInstallOnAppQuit).toBe(true);
    expect(ctx.state.channel).toBe("latest-arm64");
    expect(ctx.state.allowDowngrade).toBe(false);
  });
});
