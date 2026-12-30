// The UI locale last rendered through `useT()`. Plain formatting helpers that
// are called during React render (which cannot call hooks themselves) read it
// so their dates follow the UI language instead of the browser's. Components
// re-render on language changes through `useT()`, so the value stays current.
let activeLocale: string | undefined;

export function rememberLocale(locale: string | undefined): void {
  if (locale) activeLocale = locale;
}

export function getActiveLocale(): string {
  return activeLocale ?? "en";
}
