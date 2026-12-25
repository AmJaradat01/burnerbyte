"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";
import { SettingsLoading } from "@/components/settings/settings-loading";

/**
 * /settings/storage forwards old links to the storage section, keeping any
 * other query parameters. 1.30.0 used it as the page an identity provider
 * sends the platform owner back to after confirming a storage change; the
 * re-authentication now returns to /settings?section=storage directly, and
 * the server rewrites a 1.30.0 request for this path to that form, so a
 * re-authentication outcome (?reauth=ok or ?reauth_error=…) arriving here
 * is still passed on for the section to read.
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
