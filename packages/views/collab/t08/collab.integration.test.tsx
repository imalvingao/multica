import type { ReactNode } from "react";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { toast } from "sonner";
import { ApiClient } from "@multica/core/api/client";
import { CollabClient, workspaceScope } from "@multica/core/collab/t08";
import type { MemberRole, MemberWithUser } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { CollabApiProvider } from "./api-context";
import { EpicDetailPage } from "./components/epic-detail-page";
import { EpicsPage } from "./components/epics-page";

// Runs against a live collab v1 backend when COLLAB_E2E_URL is set. The
// reproducible fixture is `bash scripts/collab-e2e/run.sh`, which builds the
// harness, starts disposable PostgreSQL + harness containers, runs this file,
// and prints a sanitized DB snapshot summary. The harness exposes
// /__test/config, /__test/stories and /__test/snapshot for fixture IDs and DB
// assertions. Skipped in normal test runs.
const E2E_URL = process.env.COLLAB_E2E_URL?.replace(/\/$/, "") ?? "";

interface E2EConfig {
  tenant_id: string;
  workspace_id: string;
  user_id: string;
  requirement_id: string;
  baseline_id: string;
}

interface Snapshot {
  epics: Array<{ id: string; title: string; state: string; rev: number; archived: boolean }>;
  solutions: Array<{
    id: string;
    epic_id: string;
    no: string;
    active: boolean;
    rev: number;
    archived: boolean;
    activated: boolean;
  }>;
  stories: Array<{ id: string; solution_refs: unknown }>;
  attachments: number;
}

const mocks = vi.hoisted(() => ({
  members: [] as MemberWithUser[],
  wsId: "ws-e2e",
  tenantId: "",
}));

const USER_ID = "user-1";

vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1" } };
  const hook = (select: (s: typeof state) => unknown) => select(state);
  return {
    useAuthStore: Object.assign(hook, { getState: () => state }),
  };
});

vi.mock("@multica/core/hooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/hooks")>()),
  useWorkspaceId: () => mocks.wsId,
}));

vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({
    queryKey: ["members", mocks.wsId],
    queryFn: async () => mocks.members,
  }),
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspacePaths: () => actual.paths.workspace("acme"),
    useCurrentWorkspace: () => ({
      id: mocks.wsId,
      tenant_id: mocks.tenantId || null,
    }),
  };
});

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

function setRole(role: MemberRole | null) {
  mocks.members = role
    ? [
        {
          id: "m-1",
          workspace_id: mocks.wsId,
          user_id: USER_ID,
          role,
          created_at: "2026-01-01T00:00:00Z",
          name: "Ada Lovelace",
          email: "ada@example.com",
          avatar_url: null,
        },
      ]
    : [];
}

function renderPage(ui: ReactNode, client: CollabClient) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/collab/epics",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <CollabApiProvider client={client}>
        <NavigationProvider value={adapter}>{ui}</NavigationProvider>
      </CollabApiProvider>
    </QueryClientProvider>,
  );
}

async function fetchConfig(): Promise<E2EConfig> {
  const res = await fetch(`${E2E_URL}/__test/config`);
  expect(res.ok).toBe(true);
  return (await res.json()) as E2EConfig;
}

async function fetchSnapshot(): Promise<Snapshot> {
  const res = await fetch(`${E2E_URL}/__test/snapshot`);
  expect(res.ok).toBe(true);
  return (await res.json()) as Snapshot;
}

async function seedStory(input: {
  epic: string;
  title: string;
  solution_refs: string[];
}): Promise<{ id: string; rev: number }> {
  const res = await fetch(`${E2E_URL}/__test/stories`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(input),
  });
  expect(res.status).toBe(200);
  return (await res.json()) as { id: string; rev: number };
}

describe.skipIf(!E2E_URL)("Collab real backend integration (T-08b)", () => {
  let config: E2EConfig;
  let http: ApiClient;
  let client: CollabClient;

  const originalFetch = globalThis.fetch;
  afterAll(() => {
    globalThis.fetch = originalFetch;
  });

  beforeAll(async () => {
    // jsdom's FormData/File are not the Node fetch realm's classes, so Node's
    // fetch cannot serialize them into multipart. Serialize the FormData the
    // app builds into a real multipart body here; the app's FormData fields,
    // Request headers, URL and response parsing all still go through the real
    // ApiClient / CollabClient path.
    const serializeFormData = async (form: FormData) => {
      const boundary = `----collab-e2e-${Date.now().toString(16)}`;
      const chunks: Uint8Array[] = [];
      const encoder = new TextEncoder();
      for (const [name, value] of form.entries()) {
        if (typeof value === "string") {
          chunks.push(
            encoder.encode(
              `--${boundary}\r\nContent-Disposition: form-data; name="${name}"\r\n\r\n${value}\r\n`,
            ),
          );
        } else {
          chunks.push(
            encoder.encode(
              `--${boundary}\r\nContent-Disposition: form-data; name="${name}"; filename="${value.name}"\r\nContent-Type: ${value.type || "application/octet-stream"}\r\n\r\n`,
            ),
          );
          chunks.push(new Uint8Array(await value.arrayBuffer()));
          chunks.push(encoder.encode("\r\n"));
        }
      }
      chunks.push(encoder.encode(`--${boundary}--\r\n`));
      return { body: Buffer.concat(chunks), contentType: `multipart/form-data; boundary=${boundary}` };
    };
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      let requestInit = init;
      const body = init?.body;
      if (body && typeof FormData !== "undefined" && body instanceof FormData) {
        const { body: serialized, contentType } = await serializeFormData(body);
        const headers = new Headers(init?.headers);
        headers.set("Content-Type", contentType);
        requestInit = { ...init, body: serialized as unknown as BodyInit, headers };
      }
      return originalFetch(input, requestInit);
    }) as typeof fetch;
    config = await fetchConfig();
    mocks.wsId = config.workspace_id;
    mocks.tenantId = config.tenant_id;
    http = new ApiClient(E2E_URL);
    http.setToken("e2e-token");
    http.setTenantId(config.tenant_id);
    client = new CollabClient(http);
  });

  beforeEach(() => {
    setRole("admin");
    vi.mocked(toast.success).mockReset();
    vi.mocked(toast.error).mockReset();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it(
    "creates an epic, uploads and activates versions, tracks stale references, downloads, and enforces archive rules",
    async () => {
      const user = userEvent.setup();
      const attachmentsBefore = (await fetchSnapshot()).attachments;

      // The real backend exposes the seeded confirmed workspace baseline.
      const baselines = await client.listBaselines({
        scope_kind: "workspace",
        workspace_id: config.workspace_id,
      });
      expect(baselines.items).toEqual(
        expect.arrayContaining([
          expect.objectContaining({
            id: config.baseline_id,
            confirmed: true,
            requirementId: config.requirement_id,
            requirementTitle: "史诗与方案版本管理需求",
          }),
        ]),
      );
      const baselineNo =
        baselines.items.find((item) => item.id === config.baseline_id)?.no ??
        config.baseline_id.slice(0, 8);

      // 1. Create an epic from the baseline through the list page UI.
      const title = `E2E 史诗 ${Date.now()}`;
      const listView = renderPage(<EpicsPage />, client);
      await screen.findByRole("button", { name: "New epic" });
      await waitFor(() =>
        expect(screen.getAllByRole("button", { name: "New epic" })[0]!).toBeEnabled(),
      );
      await user.click(screen.getAllByRole("button", { name: "New epic" })[0]!);

      const createDialog = await screen.findByRole("dialog");
      await user.type(within(createDialog).getByLabelText("Title"), title);
      await user.click(
        within(createDialog).getByRole("combobox", { name: "Requirement baseline" }),
      );
      const baselineOption = await screen.findByRole("option", {
        name: /1 · 史诗与方案版本管理需求/,
      });
      await user.click(baselineOption);
      await waitFor(() =>
        expect(
          within(createDialog).getByRole("combobox", { name: "Requirement baseline" }),
        ).toHaveTextContent(/史诗与方案版本管理需求/),
      );
      vi.mocked(toast.success).mockClear();
      await user.click(within(createDialog).getByRole("button", { name: "Create" }));
      await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Epic created"));

      const list = await screen.findByRole("list", { name: "Epics" });
      expect(await within(list).findByText(title)).toBeInTheDocument();
      const createdItem = screen.getByText(title).closest("li")!;
      expect(within(createdItem).getByText(/史诗与方案版本管理需求/)).toBeInTheDocument();
      expect(await within(createdItem).findByText(`Baseline: ${baselineNo}`)).toBeInTheDocument();
      listView.unmount();

      const epicList = await client.listEpics({
        scope_kind: "workspace",
        workspace_id: config.workspace_id,
      });
      const epic = epicList.items.find((e) => e.title === title);
      expect(epic).toBeTruthy();
      expect(epic?.requirementId).toBe(config.requirement_id);

      // 2. Open the epic detail page and switch to the solution versions tab.
      renderPage(<EpicDetailPage epicId={epic!.id} />, client);
      expect(await screen.findByRole("heading", { name: title })).toBeInTheDocument();
      expect(screen.getByText("史诗与方案版本管理需求")).toBeInTheDocument();
      expect(screen.getByText("Baseline")).toBeInTheDocument();
      expect(await screen.findByText(baselineNo)).toBeInTheDocument();
      await user.click(screen.getByRole("tab", { name: "Solution versions" }));
      expect(await screen.findByText("No solution versions yet")).toBeInTheDocument();

      const uploadVersion = async (
        no: string,
        tag: string,
        reason: string,
        file?: File,
      ) => {
        const uploadButton = await screen.findByRole("button", { name: "Upload version" });
        await waitFor(() => expect(uploadButton).toBeEnabled());
        await user.click(uploadButton);
        const dialog = await screen.findByRole("dialog");
        if (file) {
          await user.upload(within(dialog).getByLabelText("Attachment"), file);
        }
        await user.type(within(dialog).getByLabelText("Version number"), no);
        await user.type(within(dialog).getByLabelText("Tag"), tag);
        await user.type(within(dialog).getByLabelText("Change note"), reason);
        vi.mocked(toast.success).mockClear();
        await user.click(within(dialog).getByRole("button", { name: "Upload" }));
        await waitFor(() =>
          expect(toast.success).toHaveBeenCalledWith("Solution version uploaded"),
        );
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        expect(await screen.findByText(`Version ${no}`)).toBeInTheDocument();
      };

      const activateVersion = async (no: string, reason: string) => {
        const card = screen.getByText(`Version ${no}`).closest("li")!;
        const button = within(card).getByRole("button", { name: "Set current" });
        await waitFor(() => expect(button).toBeEnabled());
        await user.click(button);
        const dialog = await screen.findByRole("dialog");
        await user.type(within(dialog).getByLabelText("Reason"), reason);
        vi.mocked(toast.success).mockClear();
        await user.click(within(dialog).getByRole("button", { name: "Set current" }));
        await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Current version updated"));
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      };

      // 3. Upload two versions with real attachments (flat multipart fields).
      await uploadVersion(
        "v1",
        "draft",
        "首版方案",
        new File(["%PDF-1.4 e2e v1"], "e2e-v1.pdf", { type: "application/pdf" }),
      );
      await uploadVersion(
        "v2",
        "final",
        "评审修订",
        new File(["%PDF-1.4 e2e v2"], "e2e-v2.pdf", { type: "application/pdf" }),
      );
      expect(screen.getByText(/e2e-v1\.pdf/)).toBeInTheDocument();
      expect(screen.getByText(/e2e-v2\.pdf/)).toBeInTheDocument();

      // The technical group entry opens the dialog with type=tech already
      // selected, and submitting without changing it creates a tech version.
      const techSection = screen.getByRole("region", { name: "Technical solution" });
      await user.click(
        within(techSection).getByRole("button", { name: "Upload Technical solution" }),
      );
      const techDialog = await screen.findByRole("dialog");
      expect(within(techDialog).getByLabelText("Type")).toHaveValue("tech");
      await user.type(within(techDialog).getByLabelText("Version number"), "t1");
      await user.type(within(techDialog).getByLabelText("Tag"), "final");
      await user.type(within(techDialog).getByLabelText("Change note"), "技术首版");
      vi.mocked(toast.success).mockClear();
      await user.click(within(techDialog).getByRole("button", { name: "Upload" }));
      await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Solution version uploaded"));
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      const techAfterUpload = screen.getByRole("region", { name: "Technical solution" });
      expect(await within(techAfterUpload).findByText("Version t1")).toBeInTheDocument();
      const techSolutions = await client.listSolutions({
        scope_kind: "workspace",
        workspace_id: config.workspace_id,
        epic: epic!.id,
        type: "tech",
      });
      expect(techSolutions.items.find((s) => s.no === "t1")).toMatchObject({
        type: "tech",
        active: false,
      });

      const solutions = await client.listSolutions({
        scope_kind: "workspace",
        workspace_id: config.workspace_id,
        epic: epic!.id,
      });
      const v1 = solutions.items.find((s) => s.no === "v1")!;
      const v2 = solutions.items.find((s) => s.no === "v2")!;
      expect(v1).toMatchObject({
        fileName: "e2e-v1.pdf",
        fileContentType: "application/pdf",
        active: false,
        state: "inactive",
      });
      expect(v1.fileId).toBeTruthy();
      expect(v1.fileSize).toBeGreaterThan(0);
      expect(v2.fileId).toBeTruthy();

      // 4. Activate v1, attach a real story reference, then switch to v2.
      await activateVersion("v1", "启用首版");
      await waitFor(() =>
        expect(
          within(screen.getByText("Version v1").closest("li")!).getByText("Current"),
        ).toBeInTheDocument(),
      );
      const story1 = await seedStory({
        epic: epic!.id,
        title: "E2E 用户故事",
        solution_refs: [v1.id],
      });
      await activateVersion("v2", "切换终版");
      await waitFor(() =>
        expect(
          within(screen.getByText("Version v2").closest("li")!).getByText("Current"),
        ).toBeInTheDocument(),
      );
      await waitFor(() => {
        const v1Card = screen.getByText("Version v1").closest("li")!;
        expect(
          within(v1Card).getByText("This version is referenced but no longer current"),
        ).toBeInTheDocument();
      });

      // Overview reflects the stale story and its non-current solution reference.
      await user.click(screen.getByRole("tab", { name: "Overview" }));
      expect(await screen.findByText("E2E 用户故事")).toBeInTheDocument();
      await waitFor(() =>
        expect(screen.getByText("Product solution v1 (not current)")).toBeInTheDocument(),
      );
      expect(
        screen.getByText("This story references a solution version that is no longer current"),
      ).toBeInTheDocument();
      expect(screen.getByText("References to non-current versions: 2")).toBeInTheDocument();

      // 5. Download the attachment through the real API client.
      await user.click(screen.getByRole("tab", { name: "Solution versions" }));
      await screen.findByText("Version v1");
      const downloadSpy = vi.spyOn(client, "downloadAttachment");
      const createObjectURL = vi.fn(() => "blob:mock-url");
      const revokeObjectURL = vi.fn();
      const urlRecord = URL as unknown as Record<string, unknown>;
      const hadCreate = Object.prototype.hasOwnProperty.call(URL, "createObjectURL");
      const hadRevoke = Object.prototype.hasOwnProperty.call(URL, "revokeObjectURL");
      const savedCreate = urlRecord.createObjectURL;
      const savedRevoke = urlRecord.revokeObjectURL;
      urlRecord.createObjectURL = createObjectURL;
      urlRecord.revokeObjectURL = revokeObjectURL;
      const clickSpy = vi
        .spyOn(HTMLAnchorElement.prototype, "click")
        .mockImplementation(() => {});
      try {
        const v1Card = screen.getByText("Version v1").closest("li")!;
        await user.click(within(v1Card).getByRole("button", { name: "Download" }));
        await waitFor(() => expect(downloadSpy).toHaveBeenCalledWith(v1.fileId));
        const blob = (await downloadSpy.mock.results[0]!.value) as Blob;
        expect(await blob.text()).toBe("%PDF-1.4 e2e v1");
        expect(createObjectURL).toHaveBeenCalled();
        expect(clickSpy).toHaveBeenCalled();
        expect(revokeObjectURL).toHaveBeenCalled();
      } finally {
        if (hadCreate) urlRecord.createObjectURL = savedCreate;
        else delete urlRecord.createObjectURL;
        if (hadRevoke) urlRecord.revokeObjectURL = savedRevoke;
        else delete urlRecord.revokeObjectURL;
      }

      // 6. Active and previously activated versions cannot be archived (UI + API).
      const v1Card = screen.getByText("Version v1").closest("li")!;
      const v2Card = screen.getByText("Version v2").closest("li")!;
      expect(within(v1Card).queryByRole("button", { name: "Archive" })).not.toBeInTheDocument();
      expect(within(v2Card).queryByRole("button", { name: "Archive" })).not.toBeInTheDocument();
      const v1Fresh = await client.getSolution(v1.id);
      const v2Fresh = await client.getSolution(v2.id);
      expect(v1Fresh).toBeTruthy();
      expect(v2Fresh).toBeTruthy();
      await expect(
        client.archiveSolution(v1Fresh!.id, v1Fresh!.rev),
      ).rejects.toMatchObject({ info: { code: "INVALID_EDGE", status: 422 } });
      await expect(
        client.archiveSolution(v2Fresh!.id, v2Fresh!.rev),
      ).rejects.toMatchObject({ info: { code: "INVALID_EDGE", status: 422 } });

      // 7. A referenced draft is rejected by the real archive endpoint.
      await uploadVersion("v3", "draft", "被引用草稿");
      const solutions3 = await client.listSolutions({
        scope_kind: "workspace",
        workspace_id: config.workspace_id,
        epic: epic!.id,
      });
      const v3 = solutions3.items.find((s) => s.no === "v3")!;
      const story2 = await seedStory({
        epic: epic!.id,
        title: "E2E 引用草稿故事",
        solution_refs: [v3.id],
      });
      const v3Card = screen.getByText("Version v3").closest("li")!;
      const v3Archive = within(v3Card).getByRole("button", { name: "Archive" });
      await waitFor(() => expect(v3Archive).toBeEnabled());
      await user.click(v3Archive);
      let dialog = await screen.findByRole("dialog");
      vi.mocked(toast.success).mockClear();
      await user.click(within(dialog).getByRole("button", { name: "Archive" }));
      expect(
        await within(dialog).findByText("Only unreferenced draft versions can be archived."),
      ).toBeInTheDocument();
      expect(toast.success).not.toHaveBeenCalled();
      await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

      // 8. An unreferenced draft archives successfully and leaves the list.
      await uploadVersion("v4", "draft", "可归档草稿");
      const v4Card = screen.getByText("Version v4").closest("li")!;
      const v4Archive = within(v4Card).getByRole("button", { name: "Archive" });
      await waitFor(() => expect(v4Archive).toBeEnabled());
      await user.click(v4Archive);
      dialog = await screen.findByRole("dialog");
      vi.mocked(toast.success).mockClear();
      await user.click(within(dialog).getByRole("button", { name: "Archive" }));
      await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Version archived"));
      await waitFor(() => expect(screen.queryByText("Version v4")).not.toBeInTheDocument());

      // 9. Verify persisted database state through the harness snapshot.
      const snapshot = await fetchSnapshot();
      expect(snapshot.epics.find((e) => e.id === epic!.id)).toMatchObject({
        title,
        state: "draft",
        archived: false,
      });
      const epicSolutions = snapshot.solutions.filter((s) => s.epic_id === epic!.id);
      const byNo = Object.fromEntries(epicSolutions.map((s) => [s.no, s]));
      expect(byNo.v1).toMatchObject({ active: false, archived: false, activated: true });
      expect(byNo.v2).toMatchObject({ active: true, archived: false, activated: true });
      expect(byNo.v3).toMatchObject({ active: false, archived: false, activated: false });
      expect(byNo.v4).toMatchObject({ active: false, archived: true, activated: false });
      expect(snapshot.attachments).toBe(attachmentsBefore + 2);
      const storyRows = snapshot.stories.filter(
        (s) => s.id === story1.id || s.id === story2.id,
      );
      expect(storyRows).toHaveLength(2);
      expect(
        JSON.stringify(storyRows.find((s) => s.id === story1.id)?.solution_refs),
      ).toContain(v1.id);
      expect(
        JSON.stringify(storyRows.find((s) => s.id === story2.id)?.solution_refs),
      ).toContain(v3.id);
    },
    60_000,
  );

  it(
    "shows the baseline and blocks uploads when opening an archived epic detail directly",
    async () => {
      const user = userEvent.setup();
      const title = `E2E 归档史诗 ${Date.now()}`;
      const created = await client.createEpic({
        scope: workspaceScope(config.workspace_id, config.tenant_id),
        title,
        baseline: config.baseline_id,
      });
      await client.archiveEpic(created.id, created.rev);
      const archived = await client.getEpic(created.id);
      expect(archived.archivedAt).toBeTruthy();
      // The server keeps the raw lifecycle state and marks archiving with archived_at.
      expect(archived.state).toBe("draft");
      const snapshotBefore = await fetchSnapshot();

      const baselines = await client.listBaselines({
        scope_kind: "workspace",
        workspace_id: config.workspace_id,
      });
      const baselineNo =
        baselines.items.find((item) => item.id === config.baseline_id)?.no ??
        config.baseline_id.slice(0, 8);
      const view = renderPage(<EpicDetailPage epicId={created.id} />, client);
      expect(await screen.findByRole("heading", { name: title })).toBeInTheDocument();
      expect(screen.getByText("Archived")).toBeInTheDocument();
      expect(await screen.findByText(baselineNo)).toBeInTheDocument();
      await user.click(screen.getByRole("tab", { name: "Solution versions" }));
      const upload = await screen.findByRole("button", { name: "Upload version" });
      expect(upload).toBeDisabled();
      expect(
        screen.getByText("This epic is archived, so new solution versions can't be uploaded."),
      ).toBeInTheDocument();
      await user.click(upload);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

      const snapshotAfter = await fetchSnapshot();
      expect(snapshotAfter.solutions).toEqual(snapshotBefore.solutions);
      expect(snapshotAfter.epics.find((e) => e.id === created.id)).toMatchObject({
        archived: true,
      });
      view.unmount();
    },
    60_000,
  );
});
