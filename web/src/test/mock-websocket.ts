/** A controllable stand-in for the browser WebSocket used by socket tests. */
export class MockWebSocket {
  static instances: MockWebSocket[] = [];
  static reset() {
    MockWebSocket.instances = [];
  }
  static get last(): MockWebSocket {
    return MockWebSocket.instances[MockWebSocket.instances.length - 1];
  }

  url: string;
  readyState = 0;
  onopen: ((e: Event) => void) | null = null;
  onmessage: ((e: MessageEvent) => void) | null = null;
  onclose: ((e: CloseEvent) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  closeCalls: Array<{ code?: number; reason?: string }> = [];

  constructor(url: string) {
    this.url = url;
    MockWebSocket.instances.push(this);
  }

  /** Called by the code under test. Does not fire onclose by itself, like a
   *  real socket whose close handshake has not finished yet. */
  close(code?: number, reason?: string) {
    this.closeCalls.push({ code, reason });
    this.readyState = 2;
  }

  // ── test drivers ──
  serverOpen() {
    this.readyState = 1;
    this.onopen?.(new Event("open"));
  }
  serverMessage(data: string) {
    this.onmessage?.({ data } as MessageEvent);
  }
  serverClose(code = 1006, reason = "") {
    this.readyState = 3;
    this.onclose?.({ code, reason, wasClean: code === 1000 } as CloseEvent);
  }
}
