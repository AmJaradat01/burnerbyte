"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";
import { SettingsLoading } from "@/components/settings/settings-loading";

/**
 * /settings/storage is where an identity provider sends the platform owner
 * back after confirming a storage change (an allowed SSO re-authentication
 * return path). It forwards to the storage section, keeping the outcome
 * (?reauth=ok or ?reauth_error=…) for the section to read.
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
