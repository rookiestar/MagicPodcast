"use client";

import { formatPlaybackTime } from "@/lib/episodeDisplay";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent,
} from "react";
import {
  IconChevronDown,
  IconPlayerPause,
  IconPlayerPlay,
  IconRefresh,
} from "@tabler/icons-react";
import { type EpisodeRoute, episodeHref, updateQuery } from "@/lib/navigation";
import type { MinutesChapter, TranscriptSegment } from "@/types/processing";
import { useTranscriptPeople } from "./TranscriptPeople";
import styles from "./InboxPage.module.css";
import { useMenuPopover } from "./useMenuPopover";

interface TranscriptAudioPlayerProps {
  routeState?: EpisodeRoute;
  readOnlyPeople?: boolean;
 episodeId?: number;
  artifactSetId: number;
  segments: TranscriptSegment[];
  mediaAvailable: boolean;
  audioDurationSeconds?: number;
  playbackRate: TranscriptPlaybackRate;
  onPlaybackRateChange: (rate: TranscriptPlaybackRate) => void;
  initialSeekMs?: number | null;
  chapters?: MinutesChapter[];
}

// The transcript is the primary content, so no audio body is requested until
// the first play intent. `idle` keeps an armed-free player that shows the
// server-provided duration; `preparing` covers the bounded first-load window.
type MediaState =
  | "idle"
  | "preparing"
  | "ready"
  | "waiting"
  | "error"
  | "unavailable";

type PreparationPhase = "inactive" | "active" | "stopped";

const PREPARE_TIMEOUT_MS = 30_000;

export const TRANSCRIPT_PLAYBACK_RATES = [0.75, 1, 1.25, 1.5, 2] as const;
export type TranscriptPlaybackRate = (typeof TRANSCRIPT_PLAYBACK_RATES)[number];
export const DEFAULT_TRANSCRIPT_PLAYBACK_RATE: TranscriptPlaybackRate = 1;

const transcriptScrollKeys = new Set([
  "ArrowDown",
  "ArrowUp",
  "End",
  "Home",
  "PageDown",
  "PageUp",
  " ",
]);

// Speaker colors only aid scanning; the speaker name stays the authoritative
// identity. Tones map to the first-appearance order of the normalized speaker
// labels in the current transcript and cycle once the palette runs out.
const SPEAKER_TONE_COUNT = 4;

function buildSpeakerTones(segments: TranscriptSegment[], readingSpeaker: (segment: TranscriptSegment) => string) {
  const tones = new Map<string, number>();
  for (const segment of segments) {
    const label = readingSpeaker(segment);
    if (!tones.has(label)) {
      // A split may insert a new group before existing ones. Keep the
      // established anonymous number's color even when that happens.
      const number = segment.reading_speaker && /^Speaker ([1-9]\d*)$/.exec(label);
      const index = number ? Number(number[1]) - 1 : tones.size;
      tones.set(label, index % SPEAKER_TONE_COUNT);
    }
  }
  return tones;
}

function formatPlaybackRateLabel(rate: TranscriptPlaybackRate) {
  return `${rate}×`;
}

function applyPlaybackRate(
  audio: HTMLAudioElement,
  rate: TranscriptPlaybackRate,
) {
  audio.defaultPlaybackRate = rate;
  audio.playbackRate = rate;
}

function formatChapterTime(startMs: number) {
  return formatPlaybackTime(Math.max(startMs, 0) / 1000);
}

function currentSegmentAt(
  segments: TranscriptSegment[],
  currentTimeSeconds: number,
) {
  let low = 0;
  let high = segments.length - 1;
  let match = -1;
  while (low <= high) {
    const middle = Math.floor((low + high) / 2);
    if (segments[middle].start_ms / 1000 <= currentTimeSeconds) {
      match = middle;
      low = middle + 1;
    } else {
      high = middle - 1;
    }
  }
  return match;
}

function revealScrollDelta(
  container: HTMLElement,
  target: HTMLElement,
  stickyBlocker: HTMLElement | null,
  keepVisible: boolean,
) {
  const containerRect = container.getBoundingClientRect();
  const targetRect = target.getBoundingClientRect();
  // The sticky player can sit below another sticky control (the mobile detail
  // tabs), so its actual bottom edge—not the scroll owner's top—is the first
  // visible pixel for transcript content.
  let visibleTop = containerRect.top;
  if (stickyBlocker) {
    const blockerRect = stickyBlocker.getBoundingClientRect();
    if (
      blockerRect.bottom > containerRect.top &&
      blockerRect.top < containerRect.bottom
    ) {
      visibleTop = Math.max(visibleTop, blockerRect.bottom);
    }
  }
  const intersects = targetRect.top < containerRect.bottom && targetRect.bottom > visibleTop;
  const tallerThanViewport = targetRect.bottom - targetRect.top > containerRect.bottom - visibleTop;
  const revealPadding = 8;
  if (intersects && (keepVisible || tallerThanViewport)) return 0;
  if (tallerThanViewport) return targetRect.top - visibleTop - revealPadding;
  if (targetRect.top < visibleTop) {
    return targetRect.top - visibleTop - revealPadding;
  }
  if (targetRect.bottom > containerRect.bottom) {
    return targetRect.bottom - containerRect.bottom + revealPadding;
  }
  return 0;
}

function positionReference(artifactSetId: number, fragment?: number | null, time?: number | null) {
  return `${artifactSetId}:${fragment ?? ""}:${time ?? ""}`;
}

interface PositionOptions {
  resumeFollow?: boolean;
  segmentIndex?: number;
  reveal?: "if-hidden" | "never";
}

function normalizedAudioDuration(value: number | undefined) {
  return typeof value === "number" && Number.isFinite(value) && value > 0
    ? value
    : 0;
}

function boundedPlaybackPosition(seconds: number, duration: number | null) {
  const position = Number.isFinite(seconds) ? Math.max(seconds, 0) : 0;
  return duration !== null && duration > 0
    ? Math.min(position, duration)
    : position;
}

function detachAudioElement(audio: HTMLAudioElement | null) {
  if (!audio?.hasAttribute("src")) return;
  audio.pause();
  audio.removeAttribute("src");
  audio.load();
}

// The transcript renders without an internal scroller: Focus Detail's content
// area is the single scroll owner. Resolve it from the DOM so auto-follow and
// the manual-scroll pause bind to the container that actually scrolls; the
// transcript element stays the fallback when no scrollable ancestor exists.
function findTranscriptScrollOwner(
  start: HTMLElement | null,
): HTMLElement | null {
  let node = start?.parentElement ?? null;
  while (node) {
    const overflowY =
      node.style.overflowY || window.getComputedStyle(node).overflowY;
    if (overflowY === "auto" || overflowY === "scroll") return node;
    node = node.parentElement;
  }
  return null;
}

export default function TranscriptAudioPlayer({
 episodeId,
  artifactSetId,
  segments,
  mediaAvailable,
  audioDurationSeconds,
  playbackRate,
  onPlaybackRateChange,
  initialSeekMs,
  routeState,
  readOnlyPeople,
  chapters = [],
}: TranscriptAudioPlayerProps) {
  const audioRef = useRef<HTMLAudioElement>(null);
  // React detaches `audioRef` before unmount effects run; keep the last
  // mounted element so the unmount cleanup can still detach an in-flight
  // audio source.
  const lastAudioRef = useRef<HTMLAudioElement | null>(null);
  const playerRef = useRef<HTMLDivElement>(null);
  const transcriptRef = useRef<HTMLDivElement>(null);
  const segmentRefs = useRef(new Map<number, HTMLElement>());
  const locatedReference = useRef("");
  const followEnabledRef = useRef(true);
  const programmaticScrollRef = useRef(false);
  const programmaticScrollFrame = useRef<number | null>(null);
  const currentTimeRef = useRef(0);
  const currentSegmentIndexRef = useRef(-1);
  const actualDurationRef = useRef<number | null>(null);
  // An explicit first-play intent may resume transcript following once media
  // truly starts. A later manual scroll clears the intent before `playing`.
  const pendingFollowResumeRef = useRef(false);
  // The pending position to apply once the armed audio source exposes
  // metadata, so a pre-play seek or chapter choice survives lazy loading.
  const pendingSeekRef = useRef<number | null>(null);
  const preparePhaseRef = useRef<PreparationPhase>("inactive");
  const prepareTimeoutRef = useRef<number | null>(null);
  const [mediaState, setMediaState] = useState<MediaState>(
    mediaAvailable ? "idle" : "unavailable",
  );
  const [prepareTimedOut, setPrepareTimedOut] = useState(false);
  const [isPlaying, setIsPlaying] = useState(false);
  const [duration, setDuration] = useState(() =>
    normalizedAudioDuration(audioDurationSeconds),
  );
  const [currentTime, setCurrentTime] = useState(0);
  const [currentSegmentIndex, setCurrentSegmentIndex] = useState(-1);

  const clearPrepareTimeout = useCallback(() => {
    if (prepareTimeoutRef.current !== null) {
      window.clearTimeout(prepareTimeoutRef.current);
      prepareTimeoutRef.current = null;
    }
  }, []);

  const finishPreparation = useCallback(() => {
    clearPrepareTimeout();
    preparePhaseRef.current = "inactive";
  }, [clearPrepareTimeout]);

  // Detaches the audio source so the browser aborts an in-flight media
  // request; `load()` is required for the removal to take effect.
  const detachAudioSource = useCallback(() => {
    detachAudioElement(audioRef.current);
  }, []);

  const setAudioElementRef = useCallback(
    (node: HTMLAudioElement | null) => {
      const previous = lastAudioRef.current;
      if (previous && previous !== node) {
        preparePhaseRef.current = "stopped";
        clearPrepareTimeout();
        detachAudioElement(previous);
      }
      audioRef.current = node;
      lastAudioRef.current = node;
    },
    [clearPrepareTimeout],
  );

  const revealSegmentIfNeeded = useCallback(
    (segmentIndex: number, keepVisible = false) => {
      if (!followEnabledRef.current || segmentIndex < 0) return;
      const target = segmentRefs.current.get(segments[segmentIndex].order);
      const owner = findTranscriptScrollOwner(transcriptRef.current);
      const container = owner ?? transcriptRef.current;
      if (!container || !target) return;
      const scrollDelta = revealScrollDelta(
        container,
        target,
        playerRef.current,
        keepVisible,
      );
      if (scrollDelta === 0) return;
      programmaticScrollRef.current = true;
      if (owner) {
        owner.scrollTop += scrollDelta;
      } else if (typeof target.scrollIntoView === "function") {
        target.scrollIntoView({ block: "nearest", behavior: "auto" });
      }
      if (programmaticScrollFrame.current !== null) {
        window.cancelAnimationFrame(programmaticScrollFrame.current);
      }
      programmaticScrollFrame.current = window.requestAnimationFrame(() => {
        programmaticScrollRef.current = false;
        programmaticScrollFrame.current = null;
      });
    },
    [segments],
  );

  const updatePosition = useCallback(
    (seconds: number, { resumeFollow, segmentIndex, reveal }: PositionOptions = {}) => {
      const nextTime = Number.isFinite(seconds) ? Math.max(0, seconds) : 0;
      const previousIndex = currentSegmentIndexRef.current;
      const matchingIndex = currentSegmentAt(segments, nextTime);
      // Keep an explicit selection when two fragments share a start time.
      // Media updates advance the highlight once playback leaves that group.
      const nextIndex = segmentIndex ?? (
        matchingIndex >= 0 && segments[previousIndex]?.start_ms === segments[matchingIndex].start_ms
          ? previousIndex
          : matchingIndex
      );
      currentTimeRef.current = nextTime;
      currentSegmentIndexRef.current = nextIndex;
      if (resumeFollow) followEnabledRef.current = true;
      setCurrentTime(nextTime);
      setCurrentSegmentIndex(nextIndex);
      if (reveal !== "never" && (resumeFollow || nextIndex !== previousIndex)) {
        revealSegmentIfNeeded(nextIndex, reveal === "if-hidden");
      }
    },
    [revealSegmentIfNeeded, segments],
  );

  // Position-only navigation: updates the pending playback position without
  // arming the audio source or triggering any download.
  const seekTo = useCallback(
    (seconds: number, options?: PositionOptions) => {
      const bounded = boundedPlaybackPosition(
        seconds,
        actualDurationRef.current,
      );
      const audio = audioRef.current;
      const preparingWithoutMetadata =
        preparePhaseRef.current === "active" &&
        actualDurationRef.current === null;
      if (audio?.hasAttribute("src") && !preparingWithoutMetadata) {
        audio.currentTime = bounded;
      }
      if (preparePhaseRef.current === "active") {
        pendingSeekRef.current = preparingWithoutMetadata ? bounded : null;
      }
      pendingFollowResumeRef.current = false;
      updatePosition(bounded, { ...options, resumeFollow: true });
    },
    [updatePosition],
  );

  const handlePrepareTimeout = useCallback(() => {
    prepareTimeoutRef.current = null;
    if (preparePhaseRef.current !== "active") return;
    preparePhaseRef.current = "stopped";
    detachAudioSource();
    pendingSeekRef.current = null;
    pendingFollowResumeRef.current = false;
    setIsPlaying(false);
    setPrepareTimedOut(true);
    setMediaState("error");
  }, [detachAudioSource]);

  // First play intent (or an explicit retry): arms the managed audio source
  // once and starts playback from the pending position. Duplicate intents are
  // merged by the `preparing` guard in startPlayback.
  const prepareAndPlay = useCallback(
    (fromSeconds: number) => {
      const audio = audioRef.current;
      if (!audio || !mediaAvailable) return;
      const bounded = boundedPlaybackPosition(
        fromSeconds,
        actualDurationRef.current,
      );
      clearPrepareTimeout();
      preparePhaseRef.current = "active";
      pendingSeekRef.current = bounded;
      pendingFollowResumeRef.current = true;
      setPrepareTimedOut(false);
      setIsPlaying(false);
      setMediaState("preparing");
      audio.src = `/api/v1/artifact-sets/${artifactSetId}/audio`;
      audio.load();
      prepareTimeoutRef.current = window.setTimeout(
        handlePrepareTimeout,
        PREPARE_TIMEOUT_MS,
      );
      audio.play().catch(() => {
        // A late rejection after the timeout abort must not replace the
        // timeout state; only an active preparation reports a failure.
        if (preparePhaseRef.current !== "active") return;
        finishPreparation();
        pendingFollowResumeRef.current = false;
        setIsPlaying(false);
        setPrepareTimedOut(false);
        setMediaState("error");
      });
    },
    [
      artifactSetId,
      clearPrepareTimeout,
      finishPreparation,
      handlePrepareTimeout,
      mediaAvailable,
    ],
  );

  const startPlayback = useCallback(
    (fromSeconds: number | null) => {
      const audio = audioRef.current;
      if (
        !audio ||
        !mediaAvailable ||
        mediaState === "error" ||
        mediaState === "unavailable"
      ) {
        // Without usable media the navigation contract stays position-only.
        if (fromSeconds !== null) {
          seekTo(fromSeconds);
        }
        return;
      }
      // An in-flight first preparation already owns the single media request;
      // repeated intents merge into it while navigation stays live.
      if (mediaState === "preparing") {
        seekTo(fromSeconds ?? currentTimeRef.current);
        return;
      }
      const target = fromSeconds ?? currentTimeRef.current;
      if (mediaState === "idle") {
        updatePosition(target);
        prepareAndPlay(target);
        return;
      }
      seekTo(target);
      audio.play().catch(() => {
        setIsPlaying(false);
        setMediaState("error");
      });
    },
    [
      mediaAvailable,
      mediaState,
      prepareAndPlay,
      seekTo,
      updatePosition,
    ],
  );

  const visibleChapters = chapters.filter(
    (chapter) => chapter.title.trim() || chapter.summary?.trim(),
  );

  const handleChapterSelect = useCallback(
    (startMs: number) => {
      startPlayback(Math.max(startMs, 0) / 1000);
    },
    [startPlayback],
  );

  // Switching episodes or availability (for example audio recovery) discards
  // any in-flight preparation so an old request can never autoplay.
  useEffect(() => {
    clearPrepareTimeout();
    preparePhaseRef.current = "inactive";
    pendingSeekRef.current = null;
    actualDurationRef.current = null;
    pendingFollowResumeRef.current = false;
    detachAudioSource();
    setMediaState(mediaAvailable ? "idle" : "unavailable");
    setPrepareTimedOut(false);
    setIsPlaying(false);
    setDuration(normalizedAudioDuration(audioDurationSeconds));
  }, [
    artifactSetId,
    audioDurationSeconds,
    clearPrepareTimeout,
    detachAudioSource,
    mediaAvailable,
  ]);

  useEffect(() => {
    const initialSeconds =
      typeof initialSeekMs === "number" && Number.isFinite(initialSeekMs)
        ? Math.max(initialSeekMs, 0) / 1000
        : 0;
    locatedReference.current = "";
    currentTimeRef.current = initialSeconds;
    currentSegmentIndexRef.current = -1;
    followEnabledRef.current = true;
    // Source changes reset playback; same-source data refreshes can preserve
    // the current time and selection.
  }, [artifactSetId, initialSeekMs]);

  useEffect(() => {
    updatePosition(currentTimeRef.current, { reveal: "never" });
  }, [artifactSetId, initialSeekMs, updatePosition]);

  useEffect(() => {
    if (typeof initialSeekMs === "number" && Number.isFinite(initialSeekMs)) {
      seekTo(Math.max(initialSeekMs, 0) / 1000);
    }
  }, [artifactSetId, initialSeekMs, seekTo]);

  useEffect(() => {
    const audio = audioRef.current;
    if (!audio) return;
    applyPlaybackRate(audio, playbackRate);
  }, [artifactSetId, mediaAvailable, playbackRate]);

  useEffect(
    () => () => {
      if (programmaticScrollFrame.current !== null) {
        window.cancelAnimationFrame(programmaticScrollFrame.current);
      }
      if (prepareTimeoutRef.current !== null) {
        window.clearTimeout(prepareTimeoutRef.current);
        prepareTimeoutRef.current = null;
      }
      preparePhaseRef.current = "stopped";
      detachAudioElement(lastAudioRef.current);
      lastAudioRef.current = null;
    },
    [],
  );

  const handlePlayPause = useCallback(() => {
    const audio = audioRef.current;
    if (!audio) return;
    if (mediaState === "preparing") {
      return;
    }
    if (!audio.paused) {
      audio.pause();
      return;
    }
    startPlayback(null);
  }, [mediaState, startPlayback]);

  const handleRetry = useCallback(() => {
    // One new request that keeps the transcript, chosen rate, and pending
    // playback position.
    prepareAndPlay(currentTimeRef.current);
  }, [prepareAndPlay]);

  const {
    open: rateMenuOpen,
    menuId: rateMenuId,
    triggerRef: rateMenuTriggerRef,
    menuRef: rateMenuMenuRef,
    closeMenu: closeRateMenu,
    toggleMenu: toggleRateMenu,
    handleMenuKeyDown: handleRateMenuKeyDown,
  } = useMenuPopover();

  // Rates apply to the live media element immediately, so an ongoing playback
  // keeps its position and state; the panel-level rate state survives sub-tab
  // switches and resets when another episode opens.
  const handleRateSelect = useCallback(
    (nextRate: TranscriptPlaybackRate) => {
      const audio = audioRef.current;
      if (audio) applyPlaybackRate(audio, nextRate);
      onPlaybackRateChange(nextRate);
      closeRateMenu();
    },
    [closeRateMenu, onPlaybackRateChange],
  );

  const handleSliderKeyDown = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      let target: number | null = null;
      switch (event.key) {
        case "ArrowLeft":
        case "ArrowDown":
          target = currentTime - 5;
          break;
        case "ArrowRight":
        case "ArrowUp":
          target = currentTime + 5;
          break;
        case "PageDown":
          target = currentTime - 30;
          break;
        case "PageUp":
          target = currentTime + 30;
          break;
        case "Home":
          target = 0;
          break;
        case "End":
          target = duration;
          break;
      }
      if (target === null) return;
      event.preventDefault();
      seekTo(target);
    },
    [currentTime, duration, seekTo],
  );

  const pauseFollowing = useCallback(() => {
    if (!programmaticScrollRef.current) {
      pendingFollowResumeRef.current = false;
      followEnabledRef.current = false;
    }
  }, []);

  // Scrolling happens on the Focus Detail content area now, so the
  // manual-scroll pause contract follows it there. Gestures over the
  // transcript itself still pause through the region handlers below.
  useEffect(() => {
    const owner = findTranscriptScrollOwner(transcriptRef.current);
    if (!owner) return;
    const handleOwnerScroll = () => pauseFollowing();
    owner.addEventListener("scroll", handleOwnerScroll, { passive: true });
    return () => {
      owner.removeEventListener("scroll", handleOwnerScroll);
    };
  }, [pauseFollowing]);

  const mediaStatus =
    mediaState === "preparing"
      ? "正在准备播放"
      : mediaState === "waiting"
        ? "音频缓冲中…"
        : mediaState === "error"
          ? prepareTimedOut
            ? "音频准备超时，请重试。"
            : "音频加载失败，逐字稿仍可阅读。"
          : mediaState === "unavailable"
            ? "音频不可用，逐字稿仍可阅读。"
            : "";

  const requestedIndex = routeState?.fragment
    ? segments.findIndex((segment) => segment.order === routeState.fragment)
    : -1;
  const missingFragment = Boolean(routeState?.fragment && requestedIndex < 0);
  const routeTime = routeState?.time ?? null;
  const invalidTime = Boolean(routeState?.timeInvalid || (routeTime !== null && (duration <= 0 || routeTime > duration)));
  const seekKey = positionReference(artifactSetId, routeState?.fragment, routeTime);
  useEffect(() => {
    if (missingFragment || invalidTime || locatedReference.current === seekKey) return;
    locatedReference.current = seekKey;
    if (requestedIndex >= 0) {
      seekTo(segments[requestedIndex].start_ms / 1000, { segmentIndex: requestedIndex });
    } else if (routeTime !== null) {
      seekTo(routeTime);
    }
  }, [requestedIndex, routeTime, missingFragment, invalidTime, seekKey, seekTo, segments]);

  const locate = (order: number, fromTranscript = false) => {
    const segmentIndex = segments.findIndex((segment) => segment.order === order);
    if (segmentIndex < 0) return;
    if (routeState) {
      // This click handles the seek. Suppress its URL echo, while allowing
      // back/forward and links to a different fragment to navigate normally.
      const previous = locatedReference.current;
      locatedReference.current = positionReference(artifactSetId, order);
      if (!updateQuery({
        tab: "transcript",
        artifact: "transcript",
        source: `artifact-${artifactSetId}`,
        fragment: String(order),
        t: null,
      })) {
        locatedReference.current = previous;
        return;
      }
    }
    seekTo(segments[segmentIndex].start_ms / 1000, {
      segmentIndex,
      reveal: fromTranscript ? "if-hidden" : undefined,
    });
  };
  const people = useTranscriptPeople(episodeId, artifactSetId, segments, locate, routeState, readOnlyPeople);
  const { readingSpeaker } = people;
  const speakerTones = useMemo(() => buildSpeakerTones(segments, readingSpeaker), [segments, readingSpeaker]);

  return (
    <div className={styles.transcriptExperience}>
      {missingFragment && <p role="alert">原引用不可定位：该版本没有请求的片段。<button onClick={() => updateQuery({ source: null, fragment: null, t: null })}>打开当前版本</button></p>}
      {invalidTime && <p role="alert">请求的音频时刻无效或当前无法确认音频时长。</p>}
      <div
        ref={playerRef}
        className={styles.transcriptPlayer}
        aria-label="逐字稿音频播放器"
      >
        {mediaAvailable && (
          // No `src` here: the managed audio body is requested only when the
          // first play intent arms the source in prepareAndPlay.
          <audio
            key={artifactSetId}
            ref={setAudioElementRef}
            className={styles.audioElement}
            aria-hidden="true"
            onLoadedMetadata={(event) => {
              applyPlaybackRate(event.currentTarget, playbackRate);
              const nextDuration = event.currentTarget.duration;
              if (Number.isFinite(nextDuration) && nextDuration > 0) {
                actualDurationRef.current = nextDuration;
                setDuration(nextDuration);
              }
              const pending = pendingSeekRef.current;
              if (pending !== null) {
                pendingSeekRef.current = null;
                const bounded = boundedPlaybackPosition(
                  pending,
                  actualDurationRef.current,
                );
                event.currentTarget.currentTime = bounded;
                updatePosition(bounded);
              } else {
                updatePosition(event.currentTarget.currentTime);
              }
            }}
            onDurationChange={(event) => {
              if (
                Number.isFinite(event.currentTarget.duration) &&
                event.currentTarget.duration > 0
              ) {
                actualDurationRef.current = event.currentTarget.duration;
                setDuration(event.currentTarget.duration);
              }
            }}
            onCanPlay={() => {
              if (preparePhaseRef.current === "stopped") return;
              finishPreparation();
              setMediaState("ready");
            }}
            onWaiting={() => {
              if (preparePhaseRef.current === "active") return;
              setMediaState("waiting");
            }}
            onStalled={() => {
              if (preparePhaseRef.current === "active") return;
              setMediaState("waiting");
            }}
            onError={() => {
              if (preparePhaseRef.current === "stopped") return;
              finishPreparation();
              pendingFollowResumeRef.current = false;
              setIsPlaying(false);
              setPrepareTimedOut(false);
              setMediaState("error");
            }}
            onPlaying={(event) => {
              if (preparePhaseRef.current === "stopped") return;
              const resumeFollow = pendingFollowResumeRef.current;
              pendingFollowResumeRef.current = false;
              finishPreparation();
              setIsPlaying(true);
              setMediaState("ready");
              updatePosition(event.currentTarget.currentTime, { resumeFollow });
            }}
            onPause={() => {
              if (preparePhaseRef.current === "stopped") return;
              setIsPlaying(false);
            }}
            onEnded={(event) => {
              setIsPlaying(false);
              updatePosition(event.currentTarget.currentTime);
            }}
            onTimeUpdate={(event) => {
              if (preparePhaseRef.current === "active") return;
              updatePosition(event.currentTarget.currentTime);
            }}
          />
        )}

        <button
          type="button"
          className={styles.transcriptPlayButton}
          aria-label={isPlaying ? "暂停音频" : "播放音频"}
          disabled={
            !mediaAvailable ||
            mediaState === "preparing" ||
            mediaState === "error"
          }
          onClick={handlePlayPause}
        >
          {isPlaying ? (
            <IconPlayerPause size={18} stroke={1.8} aria-hidden="true" />
          ) : (
            <IconPlayerPlay size={18} stroke={1.8} aria-hidden="true" />
          )}
        </button>

        <label
          className={styles.transcriptProgress}
          style={{ "--played": `${duration > 0 ? Math.min(100, currentTime / duration * 100) : 0}%` } as CSSProperties}
        >
          <span className={styles.srOnly}>音频进度</span>
          <input
            type="range"
            min="0"
            max={duration > 0 ? duration : 0}
            step="0.1"
            value={duration > 0 ? Math.min(currentTime, duration) : 0}
            disabled={
              !mediaAvailable || duration <= 0 || mediaState === "error"
            }
            aria-label="音频进度"
            aria-valuetext={`${formatPlaybackTime(
              currentTime,
            )} / ${formatPlaybackTime(duration, duration <= 0)}`}
            onChange={(event) => seekTo(Number(event.currentTarget.value))}
            onKeyDown={handleSliderKeyDown}
            onPointerUp={() => { if (routeState) updateQuery({ source: `artifact-${artifactSetId}`, fragment: null, t: String(Math.round(currentTimeRef.current * 1000) / 1000) }); }}
            onKeyUp={(event) => { if (routeState && ["ArrowLeft", "ArrowRight", "Home", "End", "ArrowUp", "ArrowDown"].includes(event.key)) updateQuery({ source: `artifact-${artifactSetId}`, fragment: null, t: String(Math.round(currentTimeRef.current * 1000) / 1000) }); }}
          />
        </label>

        <span className={styles.transcriptTime} aria-live="off">
          {formatPlaybackTime(currentTime)} /{" "}
          {formatPlaybackTime(duration, duration <= 0)}
        </span>

        <div className={styles.transcriptPlaybackRate}>
          <button
            ref={rateMenuTriggerRef}
            type="button"
            className={styles.transcriptRateButton}
            aria-label={`播放倍速，当前 ${formatPlaybackRateLabel(
              playbackRate,
            )}`}
            aria-haspopup="menu"
            aria-expanded={rateMenuOpen}
            aria-controls={rateMenuOpen ? rateMenuId : undefined}
            disabled={!mediaAvailable || mediaState === "error"}
            onClick={toggleRateMenu}
          >
            <span className={styles.transcriptRateLabel}>倍速</span>
            {formatPlaybackRateLabel(playbackRate)}
            <IconChevronDown size={13} stroke={2} aria-hidden="true" />
          </button>
          {rateMenuOpen && (
            <div
              ref={rateMenuMenuRef}
              id={rateMenuId}
              className={styles.transcriptRateMenu}
              role="menu"
              aria-orientation="horizontal"
              aria-label="选择播放倍速"
              onKeyDown={handleRateMenuKeyDown}
            >
              {TRANSCRIPT_PLAYBACK_RATES.map((rate) => {
                const selected = rate === playbackRate;
                return (
                  <button
                    key={rate}
                    type="button"
                    role="menuitemradio"
                    aria-checked={selected}
                    disabled={!mediaAvailable || mediaState === "error"}
                    onClick={() => handleRateSelect(rate)}
                  >
                    {formatPlaybackRateLabel(rate)}
                  </button>
                );
              })}
            </div>
          )}
        </div>

        {mediaState === "error" && (
          <button
            type="button"
            className={styles.transcriptRetryButton}
            onClick={handleRetry}
          >
            <IconRefresh size={15} stroke={1.8} aria-hidden="true" />
            重试
          </button>
        )}

        {mediaStatus ? (
          <span
            className={styles.transcriptMediaStatus}
            data-transient={mediaState === "preparing" || mediaState === "waiting"}
            role="status"
          >
            {mediaStatus}
          </span>
        ) : null}
      </div>

      {visibleChapters.length > 0 && (
        <details className={styles.transcriptChapters}>
          <summary>章节 {visibleChapters.length}</summary>
          <ol className={styles.minutesChapterList}>
            {visibleChapters.map((chapter) => (
              <li key={`${chapter.order}-${chapter.start_ms}`}>
                <button
                  type="button"
                  className={styles.minutesChapter}
                  onClick={() => handleChapterSelect(chapter.start_ms)}
                >
                  <span className={styles.minutesChapterTime}>
                    {formatChapterTime(chapter.start_ms)}
                  </span>
                  <span className={styles.minutesChapterBody}>
                    <strong>{chapter.title || "未命名章节"}</strong>
                    {chapter.summary?.trim() ? (
                      <span>{chapter.summary}</span>
                    ) : null}
                  </span>
                </button>
              </li>
            ))}
          </ol>
        </details>
      )}

      {people.toolbar}
      <div>
      <div
        ref={transcriptRef}
        className={styles.transcriptSegments}
        role="region"
        aria-label="同步逐字稿"
        tabIndex={0}
        onWheel={pauseFollowing}
        onTouchMove={pauseFollowing}
        onKeyDown={(event) => {
          if (
            event.target === event.currentTarget &&
            transcriptScrollKeys.has(event.key)
          ) {
            pauseFollowing();
          }
        }}
      >
        <ol>
          {segments.map((segment, index) => {
            const isCurrent = currentSegmentIndex === index;
            const timestamp = formatPlaybackTime(segment.start_ms / 1000);
            return (
              <li key={`${segment.order}-${segment.start_ms}`}>
                <article
                  ref={(node) => {
                    if (node) segmentRefs.current.set(segment.order, node);
                    else segmentRefs.current.delete(segment.order);
                  }}
                  className={styles.transcriptSegment}
                  data-fragment-order={segment.order}
                  data-speaker-tone={speakerTones.get(readingSpeaker(segment))}
                  aria-current={isCurrent ? "true" : undefined}
                >
                  <span className={styles.transcriptSegmentHeader}>
                    {people.speakerLabel(segment)}
                    {routeState && episodeId ? (
                      <a
                        href={episodeHref(episodeId, {
                          tab: "transcript",
                          artifact: "transcript",
                          source: `artifact-${artifactSetId}`,
                          fragment: String(segment.order),
                        })}
                        aria-label={`定位片段 ${segment.order}`}
                        onClick={(event) => {
                          if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
                          event.preventDefault();
                          locate(segment.order, true);
                        }}
                      >
                        <time dateTime={`PT${segment.start_ms / 1000}S`}>{timestamp}</time>
                      </a>
                    ) : <time dateTime={`PT${segment.start_ms / 1000}S`}>{timestamp}</time>}
                    {segment.needs_review && <span className={styles.minutesAiNotice}>原话待核对</span>}
                    <span
                      className={styles.transcriptCurrentMarker}
                      data-current={isCurrent}
                      aria-hidden={!isCurrent}
                    >
                      {isCurrent ? (isPlaying ? "正在播放" : "当前段落") : null}
                    </span>
                  </span>
                  {mediaAvailable ? <button type="button" className={styles.transcriptTextButton}
                    data-fragment-order={segment.order}
                    aria-label={`${timestamp} ${people.nameFor(segment)}：${segment.text}`}
                    aria-current={isCurrent ? "true" : undefined}
                    onClick={() => locate(segment.order, true)}>
                    <span className={styles.transcriptSegmentText}>{segment.text}</span>
                  </button> : <span className={styles.transcriptSegmentText}>{segment.text}</span>}
                </article>
              </li>
            );
          })}
        </ol>
      </div>
      {people.panel}
      </div>
      {people.editor}
    </div>
  );
}
