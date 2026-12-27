import { DEFAULT_ITERATION_DAYS } from "./types";

const ISO_DATE_TIME_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d{1,9})?)?(Z|[+-]\d{2}:\d{2})$/;

export function isIsoDateTime(value: string | null | undefined): boolean {
  if (!value || !ISO_DATE_TIME_RE.test(value)) return false;
  return Number.isFinite(Date.parse(value));
}

/** Default iteration end: start + 3 weeks (contract `DefaultIterationWeeks`). */
export function defaultIterationEnd(startAt: string): string | null {
  const start = Date.parse(startAt);
  if (!Number.isFinite(start)) return null;
  return new Date(start + DEFAULT_ITERATION_DAYS * 24 * 60 * 60 * 1000).toISOString();
}

/** RFC 3339 → value for an `<input type="datetime-local">` in local time. */
export function toDatetimeLocal(iso: string | null | undefined): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (!Number.isFinite(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** `<input type="datetime-local">` local value → RFC 3339 UTC string. */
export function fromDatetimeLocal(value: string | null | undefined): string | null {
  if (!value) return null;
  const d = new Date(value);
  if (!Number.isFinite(d.getTime())) return null;
  return d.toISOString();
}

/** Whole-day count between two RFC 3339 timestamps, or null if invalid. */
export function durationDays(startAt: string, endAt: string): number | null {
  const start = Date.parse(startAt);
  const end = Date.parse(endAt);
  if (!Number.isFinite(start) || !Number.isFinite(end)) return null;
  return Math.round((end - start) / (24 * 60 * 60 * 1000));
}
