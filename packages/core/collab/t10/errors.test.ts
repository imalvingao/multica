// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/errors";
import {
  COLLAB_ERROR_KEYS,
  collabErrorInfo,
  collabErrorKey,
  collabFieldError,
  isCollabConflict,
  isCollabDenied,
  isCollabInvalidField,
  isCollabNotFound,
  isCollabRetryable,
} from "./errors";
import { COLLAB_ERROR_CODES } from "./types";

describe("collab error mapping", () => {
  it("maps every contract error code to an i18n key", () => {
    for (const code of COLLAB_ERROR_CODES) {
      expect(COLLAB_ERROR_KEYS[code]).toBe(`errors.${code}`);
    }
  });

  it("extracts envelope fields from an ApiError body", () => {
    const error = new ApiError(
      "conflict",
      409,
      "Conflict",
      {
        code: "REV_CONFLICT",
        message: "revision changed",
        field: "rev",
        trace_id: "trace-9",
        retryable: false,
      },
    );
    expect(collabErrorInfo(error)).toEqual({
      code: "REV_CONFLICT",
      message: "revision changed",
      field: "rev",
      traceId: "trace-9",
      retryable: false,
      status: 409,
    });
    expect(isCollabConflict(error)).toBe(true);
    expect(isCollabRetryable(error)).toBe(false);
    expect(isCollabNotFound(error)).toBe(false);
  });

  it("maps INVALID_FIELD to normalized field-level targets", () => {
    const invalidField = (field: string) =>
      new ApiError("invalid", 400, "Bad Request", {
        code: "INVALID_FIELD",
        message: "invalid field",
        field,
        trace_id: "trace-10",
        retryable: false,
      });
    const receivers = invalidField("receivers");
    expect(isCollabInvalidField(receivers, "receivers")).toBe(true);
    expect(isCollabInvalidField(receivers, "comment")).toBe(false);
    expect(collabFieldError(receivers)).toEqual({
      field: "receivers",
      key: "validation.receiver_out_of_scope",
    });
    expect(collabFieldError(invalidField("comment"))).toEqual({
      field: "comment",
      key: "validation.invalid",
    });
    expect(collabFieldError(invalidField("fields.priority"))).toEqual({
      field: "priority",
      key: "validation.invalid",
    });
    expect(collabFieldError(invalidField("values.budget"))).toEqual({
      field: "budget",
      key: "validation.invalid",
    });
    expect(collabFieldError(invalidField("title"))).toEqual({
      field: "title",
      key: "validation.invalid",
    });
    expect(collabFieldError(invalidField("mystery"))).toEqual({
      field: "mystery",
      key: "validation.invalid",
    });
    expect(
      collabFieldError(invalidField("fields.")),
    ).toBeUndefined();
    expect(
      collabFieldError(
        new ApiError("denied", 403, "Forbidden", {
          code: "DENIED",
          field: "receivers",
        }),
      ),
    ).toBeUndefined();
  });

  it("falls back to retryability by status/code and non-Api errors", () => {
    expect(
      collabErrorInfo(new ApiError("busy", 503, "Service Unavailable", { code: "SYNC_UNAVAILABLE" })),
    ).toMatchObject({ code: "SYNC_UNAVAILABLE", retryable: true, status: 503 });
    expect(
      collabErrorInfo(new ApiError("slow down", 429, "Too Many Requests", {})),
    ).toMatchObject({ retryable: true, status: 429 });
    expect(
      collabErrorInfo(new ApiError("gone", 404, "Not Found", { code: "NOT_FOUND" })),
    ).toMatchObject({ code: "NOT_FOUND", retryable: false, status: 404 });
    expect(collabErrorInfo(new Error("offline"))).toMatchObject({
      message: "offline",
      retryable: false,
    });
    expect(collabErrorInfo("weird")).toMatchObject({ retryable: false });
  });

  it("recognizes not found and denied codes", () => {
    expect(
      isCollabNotFound(new ApiError("x", 404, "Not Found", { code: "NOT_FOUND" })),
    ).toBe(true);
    expect(isCollabNotFound(new ApiError("404 page not found", 404, "Not Found", "404 page not found"))).toBe(
      true,
    );
    expect(
      isCollabDenied(new ApiError("x", 403, "Forbidden", { code: "DENIED" })),
    ).toBe(true);
    expect(
      isCollabDenied(new ApiError("x", 403, "Forbidden", { code: "HUMAN_REQUIRED" })),
    ).toBe(true);
    expect(
      isCollabDenied(new ApiError("x", 403, "Forbidden", { code: "ROLE_FORBIDDEN" })),
    ).toBe(false);
  });

  it("maps duplicate title validation errors to the dedicated prompt", () => {
    expect(collabErrorKey("INVALID_FIELD", "title", "Title already exists")).toBe(
      "errors.duplicateTitle",
    );
    expect(collabErrorKey("INVALID_FIELD", "title", "标题已存在")).toBe(
      "errors.duplicateTitle",
    );
    expect(collabErrorKey("INVALID_FIELD", "title", "Title is required")).toBe(
      "errors.INVALID_FIELD",
    );
    expect(collabErrorKey("INVALID_FIELD", "owner", "duplicate")).toBe(
      "errors.INVALID_FIELD",
    );
    expect(collabErrorKey("GATE_PENDING")).toBe("errors.GATE_PENDING");
    expect(collabErrorKey("UNKNOWN_CODE")).toBeUndefined();
    expect(collabErrorKey(undefined)).toBeUndefined();
  });
});
