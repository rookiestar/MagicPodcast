// The message invalidates a view. The receiving tab reads its own filtered
// page from the server, without sharing episode IDs or private state.
const topic = "discovery-consumption-changed";

function openChannel() {
  if (typeof window === "undefined" || !window.BroadcastChannel) return;
  try {
    return new window.BroadcastChannel(topic);
  } catch {
    // Browsers may deny cross-tab communication in restricted contexts.
    return;
  }
}

// BroadcastChannel excludes the sending channel, including when the
// sender also subscribes. Other tabs (and other views) still receive it.
export function notifyDiscoveryChange(sender?: BroadcastChannel) {
  if (sender) {
    sender.postMessage("changed");
    return;
  }
  const channel = openChannel();
  if (!channel) return;
  try {
    channel.postMessage("changed");
  } finally {
    channel.close();
  }
}

export function subscribeDiscoveryChanges(
  refresh: () => void,
  sender?: { current: BroadcastChannel | undefined },
) {
  const channel = openChannel();
  if (sender) sender.current = channel;
  let timer: number | undefined;
  let dirty = false;
  const flush = () => {
    if (!dirty || document.hidden) return;
    dirty = false;
    refresh();
  };
  const schedule = () => {
    dirty = true;
    window.clearTimeout(timer);
    if (!document.hidden) timer = window.setTimeout(flush, 100);
  };
  const resume = (event: PageTransitionEvent) => {
    if (event.persisted) schedule();
  };
  if (channel) channel.onmessage = schedule;
  document.addEventListener("visibilitychange", channel ? flush : schedule);
  window.addEventListener("pageshow", resume);
  return () => {
    window.clearTimeout(timer);
    if (sender) sender.current = undefined;
    channel?.close();
    document.removeEventListener("visibilitychange", channel ? flush : schedule);
    window.removeEventListener("pageshow", resume);
  };
}
