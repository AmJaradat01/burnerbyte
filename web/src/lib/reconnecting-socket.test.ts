import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import {
  createReconnectingSocket,
  backoffDelay,
  isTerminalCloseCode,
  CLOSE_AUTH_REVOKED,
  CLOSE_FORBIDDEN,
  CLOSE_NOT_FOUND,
  CLOSE_GONE,
} from "./reconnecting-socket";
import { ApiError } from "./api";
import { MockWebSocket } from "@/test/mock-websocket";

const flush = async () => {
  for (let i = 0; i < 5; i++) await Promise.resolve();
};

function setup(over: Partial<Parameters<typeof createReconnectingSocket>[0]> = {}) {
  const statuses: string[] = [];
  const messages: unknown[] = [];
  const onGiveUp = vi.fn();
  const onHandshakeFailure = vi.fn();
  let n = 0;
  const getUrl = vi.fn(async () => `ws://test/${++n}`);
  const onAuthRevoked = vi.fn(async () => "valid" as const);
  const socket = createReconnectingSocket({
    onAuthRevoked,
    getUrl,
    onMessage: (d) => messages.push(d),
    onStatus: (s) => statuses.push(s),
    onGiveUp,
    onHandshakeFailure,
    createSocket: (url) => new MockWebSocket(url) as unknown as WebSocket,
    random: () => 1, // deterministic: the full backoff step
    baseDelayMs: 1000,
    maxDelayMs: 8000,
    ...over,
  });
  return { socket, statuses, messages, onGiveUp, onHandshakeFailure, getUrl, onAuthRevoked };
}

describe("backoffDelay", () => {
  it("grows exponentially and is capped", () => {
    const full = () => 1;
    expect([0, 1, 2, 3, 4, 10].map((a) => backoffDelay(a, 1000, 8000, full))).toEqual([1000, 2000, 4000, 8000, 8000, 8000]);
  });
  it("jitters within [50%, 100%] of the step", () => {
    expect(backoffDelay(2, 1000, 30000, () => 0)).toBe(2000);
    expect(backoffDelay(2, 1000, 30000, () => 0.5)).toBe(3000);
  });
});

describe("isTerminalCloseCode", () => {
  it("treats policy and application codes as terminal", () => {
    expect(isTerminalCloseCode(1008)).toBe(true);
    expect(isTerminalCloseCode(4001)).toBe(true);
    expect(isTerminalCloseCode(4404)).toBe(true);
    expect(isTerminalCloseCode(1006)).toBe(false);
    expect(isTerminalCloseCode(1001)).toBe(false);
    expect(isTerminalCloseCode(1011)).toBe(false);
  });
});

describe("createReconnectingSocket", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    MockWebSocket.reset();
  });
  afterEach(() => vi.useRealTimers());

  it("connects, delivers parsed messages and ignores malformed ones", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const t = setup();
    await flush();
    MockWebSocket.last.serverOpen();
    MockWebSocket.last.serverMessage('{"type":"email.received"}');
    MockWebSocket.last.serverMessage("not json");
    expect(t.messages).toEqual([{ type: "email.received" }]);
    expect(t.statuses).toEqual(["connecting", "connected"]);
    expect(warn).toHaveBeenCalled();
    warn.mockRestore();
    t.socket.close();
  });

  it("reconnects with exponential backoff after drops, resetting after a successful open", async () => {
    const t = setup();
    await flush();
    MockWebSocket.last.serverOpen();
    MockWebSocket.last.serverClose(1006);
    expect(MockWebSocket.instances).toHaveLength(1);

    await vi.advanceTimersByTimeAsync(999);
    expect(MockWebSocket.instances).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(1);
    await flush();
    expect(MockWebSocket.instances).toHaveLength(2);

    // Second drop while connected again: backoff restarted at the base.
    MockWebSocket.last.serverOpen();
    MockWebSocket.last.serverClose(1001);
    await vi.advanceTimersByTimeAsync(1000);
    await flush();
    expect(MockWebSocket.instances).toHaveLength(3);

    // Drops without ever opening keep growing: 2s then 4s.
    MockWebSocket.last.serverClose(1006);
    await vi.advanceTimersByTimeAsync(1999);
    expect(MockWebSocket.instances).toHaveLength(3);
    await vi.advanceTimersByTimeAsync(1);
    await flush();
    expect(MockWebSocket.instances).toHaveLength(4);
    t.socket.close();
  });

  it("never runs two connections at once (no leak on reconnect)", async () => {
    const t = setup();
    await flush();
    const first = MockWebSocket.last;
    first.serverOpen();
    first.serverClose(1006);
    await vi.advanceTimersByTimeAsync(1000);
    await flush();
    const second = MockWebSocket.last;
    expect(second).not.toBe(first);

    // A late, duplicate close from the replaced socket must not schedule
    // another reconnect loop or touch the live one.
    first.serverClose(1006);
    await vi.advanceTimersByTimeAsync(60_000);
    await flush();
    expect(MockWebSocket.instances).toHaveLength(2);
    expect(second.closeCalls).toHaveLength(0);
    t.socket.close();
  });

  it("stops on a terminal close code", async () => {
    const t = setup();
    await flush();
    MockWebSocket.last.serverOpen();
    MockWebSocket.last.serverClose(4404, "inbox not found");
    await vi.advanceTimersByTimeAsync(60_000);
    expect(MockWebSocket.instances).toHaveLength(1);
    expect(t.onGiveUp).toHaveBeenCalledWith("inbox not found");
    expect(t.statuses.at(-1)).toBe("closed");
  });

  it("gives up after repeated refused handshakes and reports each one", async () => {
    const t = setup({ maxHandshakeFailures: 3 });
    for (let i = 0; i < 3; i++) {
      await flush();
      MockWebSocket.last.serverClose(1006); // never opened: HTTP 404/410 at upgrade
      await vi.advanceTimersByTimeAsync(10_000);
    }
    await vi.advanceTimersByTimeAsync(60_000);
    expect(MockWebSocket.instances).toHaveLength(3);
    expect(t.onHandshakeFailure).toHaveBeenCalledTimes(3);
    expect(t.onGiveUp).toHaveBeenCalledWith("connection refused repeatedly");
  });

  it("stops when the ticket request is refused with a 4xx, retries on 5xx", async () => {
    const forbidden = vi.fn(async (): Promise<string> => { throw new ApiError("forbidden", 403); });
    const refused = setup({ getUrl: forbidden });
    await flush();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(forbidden).toHaveBeenCalledTimes(1);
    expect(refused.onGiveUp).toHaveBeenCalledWith("forbidden");

    const unavailable = vi.fn(async (): Promise<string> => { throw new ApiError("unavailable", 503); });
    const flaky = setup({ getUrl: unavailable });
    await flush();
    await vi.advanceTimersByTimeAsync(1000);
    await flush();
    expect(unavailable).toHaveBeenCalledTimes(2);
    flaky.socket.close();
  });

  it("close() cancels pending reconnects and closes the open socket", async () => {
    const t = setup();
    await flush();
    const ws = MockWebSocket.last;
    ws.serverOpen();
    t.socket.close();
    expect(ws.closeCalls).toEqual([{ code: 1000, reason: "client closed" }]);
    ws.serverClose(1000);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(MockWebSocket.instances).toHaveLength(1);
  });

  it("close() during the ticket fetch never opens a socket", async () => {
    let resolve!: (u: string) => void;
    const t = setup({ getUrl: () => new Promise<string>((r) => (resolve = r)) });
    t.socket.close();
    resolve("ws://late");
    await flush();
    expect(MockWebSocket.instances).toHaveLength(0);
  });

  it("waits for the network instead of retrying while offline", async () => {
    const onLine = vi.spyOn(navigator, "onLine", "get").mockReturnValue(false);
    const t = setup();
    await flush();
    MockWebSocket.last.serverOpen();
    MockWebSocket.last.serverClose(1006);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(MockWebSocket.instances).toHaveLength(1);

    onLine.mockReturnValue(true);
    window.dispatchEvent(new Event("online"));
    await flush();
    expect(MockWebSocket.instances).toHaveLength(2);
    onLine.mockRestore();
    t.socket.close();
  });

  describe("access withdrawn by the server", () => {
    it.each([
      [CLOSE_FORBIDDEN, "admin access required"],
      [CLOSE_NOT_FOUND, "inbox not found"],
      [CLOSE_GONE, "inbox expired"],
    ])("treats %i as final without a session check", async (code, reason) => {
      const t = setup();
      await flush();
      MockWebSocket.last.serverOpen();
      MockWebSocket.last.serverClose(code, reason);
      await vi.advanceTimersByTimeAsync(120_000);
      expect(MockWebSocket.instances).toHaveLength(1);
      expect(t.onAuthRevoked).not.toHaveBeenCalled();
      expect(t.onGiveUp).toHaveBeenCalledWith(reason);
      expect(t.statuses.at(-1)).toBe("closed");
    });

    it("on 4401 runs the session check and stops when it signs the user out", async () => {
      const onAuthRevoked = vi.fn(async () => "signed-out" as const);
      const t = setup({ onAuthRevoked });
      await flush();
      MockWebSocket.last.serverOpen();
      MockWebSocket.last.serverClose(CLOSE_AUTH_REVOKED, "session revoked");
      await flush();
      expect(onAuthRevoked).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(120_000);
      expect(MockWebSocket.instances).toHaveLength(1);
      expect(t.onGiveUp).toHaveBeenCalledWith("session revoked");
    });

    it("on 4401 reconnects at once when the session is still valid", async () => {
      const t = setup();
      await flush();
      MockWebSocket.last.serverOpen();
      MockWebSocket.last.serverClose(CLOSE_AUTH_REVOKED, "token invalidated by password change");
      await flush();
      expect(t.onAuthRevoked).toHaveBeenCalledTimes(1);
      expect(MockWebSocket.instances).toHaveLength(2); // no backoff wait
      expect(t.getUrl).toHaveBeenCalledTimes(2); // a fresh ticket
      expect(t.onGiveUp).not.toHaveBeenCalled();
      t.socket.close();
    });

    it("on 4401 waits with backoff when the server cannot confirm the session", async () => {
      const onAuthRevoked = vi.fn(async () => "unavailable" as const);
      const t = setup({ onAuthRevoked });
      await flush();
      MockWebSocket.last.serverOpen();
      MockWebSocket.last.serverClose(CLOSE_AUTH_REVOKED);
      await flush();
      expect(MockWebSocket.instances).toHaveLength(1);
      await vi.advanceTimersByTimeAsync(1000);
      expect(MockWebSocket.instances).toHaveLength(2);
      t.socket.close();
    });

    it("does not loop when the server keeps refusing a session the API accepts", async () => {
      const t = setup();
      for (let i = 0; i < 5; i++) {
        await flush();
        MockWebSocket.last.serverOpen();
        MockWebSocket.last.serverClose(CLOSE_AUTH_REVOKED, "session ended");
      }
      await flush();
      await vi.advanceTimersByTimeAsync(120_000);
      expect(t.onAuthRevoked).toHaveBeenCalledTimes(2);
      expect(MockWebSocket.instances).toHaveLength(3);
      expect(t.onGiveUp).toHaveBeenCalledWith("session ended");
    });

    it("a socket that ran for a while gets a fresh retry budget", async () => {
      const t = setup();
      for (let i = 0; i < 4; i++) {
        await flush();
        MockWebSocket.last.serverOpen();
        await vi.advanceTimersByTimeAsync(61_000);
        MockWebSocket.last.serverClose(CLOSE_AUTH_REVOKED);
      }
      await flush();
      expect(t.onAuthRevoked).toHaveBeenCalledTimes(4);
      expect(t.onGiveUp).not.toHaveBeenCalled();
      t.socket.close();
    });
  });
});
