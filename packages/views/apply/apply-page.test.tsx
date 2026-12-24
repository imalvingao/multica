import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderWithI18n } from "../test/i18n";

const api = vi.hoisted(() => ({
  getMine: vi.fn(),
  createApplication: vi.fn(),
  updateApplication: vi.fn(),
  sendVerification: vi.fn(),
  verifyCode: vi.fn(),
  submit: vi.fn(),
}));

const auth = vi.hoisted(() => ({ user: { id: "u1" } as { id: string } | null }));

vi.mock("../navigation/context", () => ({
  useNavigation: () => ({ push: vi.fn(), replace: vi.fn() }),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector?: (s: unknown) => unknown) => {
    const state = { user: auth.user, isLoading: false };
    return selector ? selector(state) : state;
  },
}));

vi.mock("@multica/core/tenant/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/tenant/api")>()),
  onboardingApi: api,
}));

import { ApplyPage } from "./apply-page";
import { configStore } from "@multica/core/config";

const BASE_APP = {
  id: "app1",
  status: "pending_verification",
  company_name: "Acme Co",
  contact_name: "Ada",
  contact_email: "ada@acme.test",
  contact_phone: "+15550001111",
  note: null,
  email_verified: false,
  phone_verified: false,
  review_note: null,
  submitted_at: null,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <ApplyPage />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  auth.user = { id: "u1" };
  configStore.setState({
    tenantConfig: {
      ...configStore.getState().tenantConfig,
      tenant_mode: "tenant",
      onboarding_enabled: true,
    },
  });
  api.getMine.mockResolvedValue(BASE_APP);
  api.sendVerification.mockResolvedValue({
    mode: "log",
    channel: "email",
    next_send_at: "2099-01-01T00:00:00Z",
  });
  api.submit.mockImplementation(async () => {
    const app = { ...BASE_APP, status: "pending_review", email_verified: true, phone_verified: true };
    api.getMine.mockResolvedValue(app);
    return app;
  });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("ApplyPage", () => {
  it("requires sign-in before showing the wizard", () => {
    auth.user = null;
    renderPage();
    expect(screen.getByText("Sign in to submit and track your application.")).toBeInTheDocument();
    expect(screen.queryByLabelText("Company name")).not.toBeInTheDocument();
  });

  it("verifies both channels before continuing to review and submitting", async () => {
    let emailVerified = false;
    let phoneVerified = false;
    api.verifyCode.mockImplementation(
      async (_id: string, channel: "email" | "phone") => {
        if (channel === "email") emailVerified = true;
        else phoneVerified = true;
        return { ...BASE_APP, email_verified: emailVerified, phone_verified: phoneVerified };
      },
    );
    renderPage();
    expect(await screen.findByText("Verify email and phone")).toBeInTheDocument();
    expect(screen.getByText("Verify both your email and phone to continue.")).toBeInTheDocument();

    const sendButtons = screen.getAllByRole("button", { name: "Send code" });
    expect(sendButtons).toHaveLength(2);
    fireEvent.click(sendButtons[0]!);
    fireEvent.click(sendButtons[1]!);
    await waitFor(() => {
      expect(api.sendVerification).toHaveBeenCalledWith("app1", "email");
      expect(api.sendVerification).toHaveBeenCalledWith("app1", "phone");
    });

    fireEvent.change(screen.getByLabelText("6-digit code", { selector: "#verify-code-email" }), {
      target: { value: "123456" },
    });
    fireEvent.change(screen.getByLabelText("6-digit code", { selector: "#verify-code-phone" }), {
      target: { value: "654321" },
    });
    const verifyButtons = screen.getAllByRole("button", { name: "Verify" });
    fireEvent.click(verifyButtons[0]!);
    await waitFor(() => {
      expect(api.verifyCode).toHaveBeenCalledWith("app1", "email", "123456");
    });
    await waitFor(() => {
      expect(screen.getAllByRole("button", { name: "Verify" })).toHaveLength(1);
    });
    fireEvent.click(screen.getAllByRole("button", { name: "Verify" })[0]!);
    await waitFor(() => {
      expect(api.verifyCode).toHaveBeenCalledWith("app1", "phone", "654321");
    });

    const continueButton = await screen.findByRole("button", { name: "Continue" });
    await waitFor(() => expect(continueButton).not.toBeDisabled());
    fireEvent.click(continueButton);
    expect(await screen.findByText("Review and submit")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Submit application" }));
    await waitFor(() => expect(api.submit).toHaveBeenCalledWith("app1"));
    expect(await screen.findByText("Your application is waiting for platform administrator review.")).toBeInTheDocument();
  });

  it("shows the rejection reason and lets the applicant resubmit", async () => {
    api.getMine.mockResolvedValue({
      ...BASE_APP,
      status: "rejected",
      review_note: "Company registration number is missing",
      email_verified: true,
      phone_verified: true,
    });
    renderPage();
    expect(await screen.findByText("Company registration number is missing")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Edit and resubmit" }));
    expect(await screen.findByLabelText("Company name")).toBeInTheDocument();
    expect(screen.getByLabelText("Company name")).toHaveValue("Acme Co");
  });

  it("blocks self-service onboarding in migration verification mode", async () => {
    configStore.getState().setConfigStatus("ready");
    configStore.setState({ tenantConfig: { ...configStore.getState().tenantConfig, onboarding_enabled: false, tenant_mode: "dual" } });
    renderPage();
    expect((await screen.findAllByText(/migration verification mode/i)).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/not available in migration verification mode/i).length).toBeGreaterThan(0);
    expect(screen.queryByLabelText("Company name")).not.toBeInTheDocument();
  });

  it("hides self-service onboarding in legacy mode and when the server disables it", async () => {
    configStore.setState({
      tenantConfig: { ...configStore.getState().tenantConfig, onboarding_enabled: true, tenant_mode: "legacy" },
    });
    const { unmount } = renderPage();
    expect(await screen.findByText(/not available/i)).toBeInTheDocument();
    expect(screen.queryByLabelText("Company name")).not.toBeInTheDocument();
    unmount();

    configStore.setState({
      tenantConfig: { ...configStore.getState().tenantConfig, onboarding_enabled: false, tenant_mode: "tenant" },
    });
    renderPage();
    expect(await screen.findByText(/not available/i)).toBeInTheDocument();
    expect(screen.queryByLabelText("Company name")).not.toBeInTheDocument();
  });
});
