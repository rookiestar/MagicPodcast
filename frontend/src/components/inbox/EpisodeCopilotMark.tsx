export default function EpisodeCopilotMark({ size = 24 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
      <path
        d="M4.4 12.1 8.1 5.9A3.8 3.8 0 0 1 11.4 4h4.7a3.8 3.8 0 0 1 3.2 5.9l-.9 1.4h-4l1.9-3.1a.6.6 0 0 0-.5-.9h-4.4a.6.6 0 0 0-.5.3l-3.8 6.3Z"
        fill="var(--orange-dark)"
      />
      <path
        d="m19.6 11.9-3.7 6.2a3.8 3.8 0 0 1-3.3 1.9H7.9a3.8 3.8 0 0 1-3.2-5.9l.9-1.4h4l-1.9 3.1a.6.6 0 0 0 .5.9h4.4a.6.6 0 0 0 .5-.3l3.8-6.3Z"
        fill="var(--ink-soft)"
      />
    </svg>
  );
}
