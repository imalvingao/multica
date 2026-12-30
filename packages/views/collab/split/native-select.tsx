"use client";

import * as React from "react";
import { cn } from "@multica/ui/lib/utils";

const NATIVE_SELECT_CLASS =
  "h-8 w-full min-w-0 rounded-input border border-input bg-transparent px-2.5 py-1 text-title-sm outline-none transition-colors hover:border-ring/70 focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:bg-input/50 disabled:opacity-50 aria-invalid:border-destructive md:text-body dark:bg-input/30";

/** Native select keeps long agent lists and keyboard use predictable in panels. */
export function NativeSelect({
  className,
  ...props
}: React.ComponentProps<"select">) {
  return <select {...props} className={cn(NATIVE_SELECT_CLASS, className)} />;
}
