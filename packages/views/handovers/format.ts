import { getActiveLocale } from "../i18n/locale-state";
export function formatHandoverTime(value: string | null | undefined): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  try {
    return new Intl.DateTimeFormat(getActiveLocale(), {
      dateStyle: "medium",
      timeStyle: "short",
    }).format(date);
  } catch {
    return value;
  }
}

export function shortHandoverId(id: string): string {
  return id.length > 8 ? `${id.slice(0, 8)}...` : id;
}
