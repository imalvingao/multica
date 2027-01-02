"use client";

import { useEffect } from "react";
import { paths } from "@multica/core/paths";
import { useNavigation } from "../navigation";

/**
 * Legacy tenant `<tenantId>/init` links redirect into tenant Settings' Model
 * API tab, keeping unrelated query parameters and the fragment.
 */
export function tenantInitRedirectHref(
  tenantId: string,
  searchParams: URLSearchParams,
  hash = "",
) {
  const params = new URLSearchParams(searchParams);
  params.set("tab", "model-api");
  return `${paths.tenantSettings(tenantId)}?${params.toString()}${hash}`;
}

export function TenantInitPage({ tenantId }: { tenantId: string }) {
  const navigation = useNavigation();
  const target = tenantInitRedirectHref(
    tenantId,
    navigation.searchParams,
    navigation.hash ?? "",
  );
  const { replace } = navigation;
  useEffect(() => {
    replace(target);
  }, [replace, target]);
  return null;
}
