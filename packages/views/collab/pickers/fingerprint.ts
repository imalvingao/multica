/**
 * Stable content fingerprint for local picker data sources. Query keys for
 * custom `load`/`resolve` pickers include this so a same-size directory swap
 * (renamed member, replaced baseline, revoked access) invalidates both the
 * candidate page and cached id resolutions instead of reusing stale options.
 */
function stableValue(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(stableValue);
  if (value && typeof value === "object") {
    const record = value as Record<string, unknown>;
    const out: Record<string, unknown> = {};
    for (const key of Object.keys(record).sort()) {
      const item = record[key];
      if (item === undefined || typeof item === "function") continue;
      out[key] = stableValue(item);
    }
    return out;
  }
  if (typeof value === "bigint") return value.toString();
  return value;
}

export function pickerSourceFingerprint(label: string, value: unknown): string {
  return `${label}:${JSON.stringify(stableValue(value)) ?? "null"}`;
}
