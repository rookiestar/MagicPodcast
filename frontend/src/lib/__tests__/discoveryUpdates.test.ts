import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { notifyDiscoveryChange, subscribeDiscoveryChanges } from "../discoveryUpdates";

class Tab {
  static open = new Set<Tab>();
  onmessage?: (message: unknown) => void;
  constructor() {
    Tab.open.add(this);
  }
  postMessage(message: unknown) {
    expect(message).toBe("changed");
    for (const tab of Tab.open) {
      if (tab !== this) tab.onmessage?.(message);
    }
  }
  close() {
    Tab.open.delete(this);
  }
}

describe("recent updates from another tab", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("BroadcastChannel", Tab);
    vi.spyOn(document, "hidden", "get").mockReturnValue(false);
  });
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    vi.useRealTimers();
    Tab.open.clear();
  });

  it("publishes a local save to other readers without echoing to its sender", () => {
    const local = vi.fn();
    const other = vi.fn();
    const sender: { current: BroadcastChannel | undefined } = { current: undefined };
    const leaveLocal = subscribeDiscoveryChanges(local, sender);
    const leaveOther = subscribeDiscoveryChanges(other);
    notifyDiscoveryChange(sender.current);
    vi.advanceTimersByTime(110);
    expect(local).not.toHaveBeenCalled();
    expect(other).toHaveBeenCalledTimes(1);
    notifyDiscoveryChange();
    vi.advanceTimersByTime(110);
    expect(local).toHaveBeenCalledTimes(1);
    const closed = sender.current;
    leaveLocal();
    Object.assign(closed!, { postMessage: () => { throw new DOMException("closed", "InvalidStateError"); } });
    expect(() => notifyDiscoveryChange(closed)).not.toThrow();
    vi.advanceTimersByTime(110);
    expect(other).toHaveBeenCalledTimes(3);
    leaveOther();
    expect(sender.current).toBeUndefined();
  });

  it("coalesces a burst and cancels pending reads when leaving the view", () => {
    const refresh = vi.fn();
    const leave = subscribeDiscoveryChanges(refresh);
    for (let i = 0; i < 8; i++) notifyDiscoveryChange();
    expect(Tab.open.size).toBe(1);
    vi.advanceTimersByTime(101);
    expect(refresh).toHaveBeenCalledTimes(1);
    notifyDiscoveryChange();
    leave();
    expect(Tab.open.size).toBe(0);
    vi.advanceTimersByTime(200);
    expect(refresh).toHaveBeenCalledTimes(1);
  });

  it("waits for the hidden reader and consumes a pending update only once", () => {
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    const refresh = vi.fn();
    const leave = subscribeDiscoveryChanges(refresh);
    notifyDiscoveryChange();
    notifyDiscoveryChange();
    vi.advanceTimersByTime(500);
    expect(refresh).not.toHaveBeenCalled();
    hidden.mockReturnValue(false);
    document.dispatchEvent(new Event("visibilitychange"));
    document.dispatchEvent(new Event("visibilitychange"));
    expect(refresh).toHaveBeenCalledTimes(1);
    leave();
  });

  it("rechecks on return if the browser denies the channel", () => {
    vi.stubGlobal("BroadcastChannel", class {
      constructor() { throw new Error("disabled"); }
    });
    const refresh = vi.fn();
    const leave = subscribeDiscoveryChanges(refresh);
    expect(() => notifyDiscoveryChange()).not.toThrow();
    document.dispatchEvent(new Event("visibilitychange"));
    vi.advanceTimersByTime(110);
    expect(refresh).toHaveBeenCalledTimes(1);
    leave();
    document.dispatchEvent(new Event("visibilitychange"));
    vi.advanceTimersByTime(110);
    expect(refresh).toHaveBeenCalledTimes(1);
  });
});
