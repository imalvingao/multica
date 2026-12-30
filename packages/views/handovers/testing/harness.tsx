import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";

export function makeNavigationAdapter(
  pathname = "/acme/handovers",
): NavigationAdapter {
  return {
    pathname,
    searchParams: new URLSearchParams(),
    hash: "",
    push: () => {},
    replace: () => {},
    back: () => {},
    getShareableUrl: (path) => `https://app.test${path}`,
  };
}

export function renderWithProviders(
  ui: ReactElement,
  options: {
    pathname?: string;
    queryClient?: QueryClient;
    navigation?: NavigationAdapter;
  } = {},
) {
  const client =
    options.queryClient ??
    new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    });
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <NavigationProvider
        value={options.navigation ?? makeNavigationAdapter(options.pathname)}
      >
        {ui}
      </NavigationProvider>
    </QueryClientProvider>,
  );
}
