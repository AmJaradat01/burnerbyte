"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";
import { SettingsLoading } from "@/components/settings/settings-loading";

/**
 * /settings/storage forwards old links (bookmarks, emails) to the storage
 * section, keeping any other query parameters. It is no longer a page an
 * identity provider returns to: SSO re-authentication comes back to
 * /settings?section=storage, and since 1.31.0 the server refuses
 * /settings/storage as a return path.
 */
export default function StorageSettingsRedirect() {
  const router = useRouter();
  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    params.set("section", "storage");
    router.replace(`/settings?${params.toString()}`);
  }, [router]);
  return <SettingsLoading />;
}
