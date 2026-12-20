"use client";

import { useEffect, useRef, useState } from "react";
import { useAuthStore } from "@/stores/auth-store";
import { WS_BASE, getWsTicket } from "@/lib/api";
import { createReconnectingSocket, type SocketStatus } from "@/lib/reconnecting-socket";

export type { SocketStatus };

export interface InboxSocketOptions {
  /** Set false for an inbox known to be expired or deleted: no connection
   *  is attempted (and an open one is closed). Defaults to true. */
  enabled?: boolean;
  /** The handshake was refused — the inbox may have been deleted or have
   *  expired. The caller should re-check it over the API. */
  onConnectFailed?: () => void;
}

export function useInboxSocket(
  inboxId: string | undefined,
  onEmail: (email: unknown) => void,
  options: InboxSocketOptions = {}
): SocketStatus {
  const { enabled = true } = options;
  const onEmailRef = useRef(onEmail);
  const onConnectFailedRef = useRef(options.onConnectFailed);
  // Keyed on the id: a profile update replaces the user object and must not
  // tear down and re-open the socket.
  const userId = useAuthStore((s) => s.user?.id);
  const [status, setStatus] = useState<SocketStatus>("disconnected");

  // Always use the latest callbacks without causing reconnects.
  useEffect(() => {
    onEmailRef.current = onEmail;
    onConnectFailedRef.current = options.onConnectFailed;
  });

  useEffect(() => {
    if (!inboxId || !userId || !enabled) return;

    const socket = createReconnectingSocket({
      getUrl: async () =>
        `${WS_BASE}/inboxes/${encodeURIComponent(inboxId)}?ticket=${encodeURIComponent(await getWsTicket())}`,
      onMessage: (data) => onEmailRef.current(data),
      onStatus: setStatus,
      onHandshakeFailure: () => onConnectFailedRef.current?.(),
    });

    return () => {
      socket.close();
      setStatus("disconnected");
    };
  }, [inboxId, userId, enabled]);

  return status;
}
