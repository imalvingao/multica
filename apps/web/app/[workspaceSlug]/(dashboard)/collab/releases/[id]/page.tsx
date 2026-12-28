"use client";

import { use } from "react";
import { ReleaseDetailPage } from "@multica/views/collab/t07";

export default function Page({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  return <ReleaseDetailPage id={id} />;
}
