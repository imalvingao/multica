// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { HandoverStatusBadge, ReceiverStatusBadge } from "./status-badge";

describe("handover status badges", () => {
  it("renders every known handover status with its data attribute", () => {
    const { rerender } = renderWithI18n(<HandoverStatusBadge status="pending" />);
    expect(screen.getByText("Pending")).toHaveAttribute("data-status", "pending");
    rerender(<HandoverStatusBadge status="partially_accepted" />);
    expect(screen.getByText("Partially accepted")).toHaveAttribute("data-status", "partially_accepted");
    rerender(<HandoverStatusBadge status="accepted" />);
    expect(screen.getByText("Accepted")).toBeInTheDocument();
    rerender(<HandoverStatusBadge status="rejected" />);
    expect(screen.getByText("Rejected")).toBeInTheDocument();
    rerender(<HandoverStatusBadge status="revoked" />);
    expect(screen.getByText("Revoked")).toBeInTheDocument();
  });

  it("falls back to a neutral label for unknown statuses", () => {
    renderWithI18n(<HandoverStatusBadge status="mystery" />);
    expect(screen.getByText("Unknown status")).toHaveAttribute("data-status", "unknown");
  });

  it("renders receiver decision statuses including unknown", () => {
    const { rerender } = renderWithI18n(<ReceiverStatusBadge status="pending" />);
    expect(screen.getByText("Pending")).toHaveAttribute("data-slot", "receiver-status-badge");
    rerender(<ReceiverStatusBadge status="accepted" />);
    expect(screen.getByText("Accepted")).toBeInTheDocument();
    rerender(<ReceiverStatusBadge status="rejected" />);
    expect(screen.getByText("Rejected")).toBeInTheDocument();
    rerender(<ReceiverStatusBadge status="revoked" />);
    expect(screen.getByText("Revoked")).toBeInTheDocument();
    rerender(<ReceiverStatusBadge status="weird" />);
    expect(screen.getByText("Unknown")).toHaveAttribute("data-status", "unknown");
  });
});
