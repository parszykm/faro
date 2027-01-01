import { act, renderHook } from "@testing-library/react";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  vi,
  type MockInstance,
} from "vitest";
import { FakeEventSource } from "../test/fakeEventSource";
import {
  CONNECT_TIMEOUT_MS,
  WATCHDOG_MS,
  useVenueStream,
} from "./useVenueStream";

const PROBE = "/api/v1/bar/queue";
// Longer than any single backoff delay (4 s cap), shorter than a connect
// timeout, so it covers exactly one retry.
const RETRY_MS = 4_100;

function queue(serverTime = new Date().toISOString()) {
  return {
    server_time: serverTime,
    escalation_threshold_seconds: 300,
    calls: [],
  };
}

describe("useVenueStream", () => {
  const onUnauthorized = vi.fn();
  let fetchMock: MockInstance<typeof fetch>;

  beforeEach(() => {
    vi.useFakeTimers();
    onUnauthorized.mockReset();
    fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(async () => new Response("{}", { status: 503 }));
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  function start(enabled = true) {
    return renderHook(() =>
      useVenueStream({
        streamUrl: "/stream",
        probeUrl: PROBE,
        enabled,
        onUnauthorized,
      }),
    );
  }

  const advance = (ms: number) =>
    act(() => vi.advanceTimersByTimeAsync(ms));
  const opened = () => FakeEventSource.instances.length;
  const emit = (type: string, data: unknown) =>
    act(() => FakeEventSource.latest().emit(type, data));
  const fail = () => act(() => FakeEventSource.latest().fail());

  it("goes live on the first queue and tracks the server clock on every event", () => {
    const { result } = start();
    expect(result.current).toMatchObject({ status: "connecting", snapshot: null });

    const ahead = (ms: number) => new Date(Date.now() + ms).toISOString();
    const first = queue(ahead(90_000));
    emit("queue", first);
    expect(result.current).toEqual({
      status: "live",
      snapshot: first,
      serverOffsetMs: 90_000,
    });

    emit("ping", { server_time: ahead(91_000) });
    expect(result.current.serverOffsetMs).toBe(91_000);
    expect(result.current.snapshot).toEqual(first);
  });

  it("opens nothing while disabled and closes on unmount", async () => {
    const disabled = start(false);
    expect(opened()).toBe(0);
    disabled.unmount();

    const { unmount } = start();
    unmount();
    expect(FakeEventSource.latest().closed).toBe(true);
    await advance(WATCHDOG_MS * 2);
    expect(opened()).toBe(1);
  });

  it("backs off between failed attempts, up to 4 s, and recovers", async () => {
    vi.spyOn(Math, "random").mockReturnValue(0);
    const { result } = start();
    for (const delay of [500, 1000, 2000, 3000, 3000]) {
      const before = opened();
      fail();
      expect(result.current.status).toBe("reconnecting");
      expect(FakeEventSource.latest().closed).toBe(true);
      await advance(delay - 1);
      expect(opened()).toBe(before);
      await advance(1);
      expect(opened()).toBe(before + 1);
    }
    emit("queue", queue());
    expect(result.current.status).toBe("live");

    // The delay starts over after a live stream.
    const before = opened();
    fail();
    await advance(500);
    expect(opened()).toBe(before + 1);
  });

  it("gives up on an attempt that stays silent for 5 s", async () => {
    const { result } = start();
    await advance(CONNECT_TIMEOUT_MS - 1);
    expect(result.current.status).toBe("connecting");
    await advance(1);
    expect(result.current.status).toBe("reconnecting");
    expect(FakeEventSource.latest().closed).toBe(true);
    await advance(RETRY_MS);
    expect(opened()).toBe(2);
  });

  it("reopens a stream that is silent for more than 45 s", async () => {
    start();
    emit("queue", queue());
    await advance(WATCHDOG_MS - 5_000);
    emit("ping", { server_time: new Date().toISOString() });
    await advance(WATCHDOG_MS - 1_000);
    expect(opened()).toBe(1);
    await advance(3_000);
    expect(opened()).toBe(2);
    expect(FakeEventSource.instances[0].closed).toBe(true);
  });

  it("reconnects at once when the page becomes visible or the network returns", () => {
    const { result } = start();
    const snapshot = queue();
    emit("queue", snapshot);

    act(() => {
      document.dispatchEvent(new Event("visibilitychange"));
    });
    expect(opened()).toBe(2);
    // The last known queue stays on screen.
    expect(result.current).toMatchObject({ status: "reconnecting", snapshot });

    act(() => {
      window.dispatchEvent(new Event("online"));
    });
    expect(opened()).toBe(3);
    expect(FakeEventSource.instances.map((s) => s.closed)).toEqual([
      true,
      true,
      false,
    ]);
  });

  it("ignores events from a replaced connection", () => {
    const { result } = start();
    const old = FakeEventSource.latest();
    act(() => {
      window.dispatchEvent(new Event("online"));
    });
    act(() => old.emit("queue", queue()));
    act(() => old.fail());
    expect(result.current.snapshot).toBeNull();
    expect(opened()).toBe(2);
  });

  it("reports a revoked session as soon as a live stream ends", async () => {
    fetchMock.mockResolvedValue(new Response("{}", { status: 401 }));
    start();
    emit("queue", queue());
    fail();
    await advance(0);
    expect(fetchMock).toHaveBeenCalledWith(PROBE, expect.anything());
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
  });

  it("checks the session after two failed attempts, not after the first", async () => {
    fetchMock.mockResolvedValue(new Response("{}", { status: 401 }));
    start();
    fail();
    await advance(RETRY_MS);
    expect(fetchMock).not.toHaveBeenCalled();
    fail();
    await advance(0);
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
  });

  it("keeps reconnecting while the server or the network is down", async () => {
    const { result } = start();
    emit("queue", queue());
    for (const failure of ["503", "network", "503"]) {
      if (failure === "network") {
        fetchMock.mockRejectedValueOnce(new TypeError("Failed to fetch"));
      }
      fail();
      await advance(RETRY_MS);
    }
    expect(fetchMock.mock.calls.length).toBeGreaterThanOrEqual(2);
    expect(onUnauthorized).not.toHaveBeenCalled();
    expect(result.current.status).toBe("reconnecting");
  });
});
