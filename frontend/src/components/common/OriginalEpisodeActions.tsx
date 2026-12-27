import { IconDeviceMobile, IconExternalLink } from "@tabler/icons-react";
import {
  originalEpisodeAccessText,
  originalEpisodeWebLabel,
  type OriginalEpisodeAccess,
} from "@/lib/originalEpisodeOpen";

const actionClass = "editorial-quiet-action editorial-quiet-action--icon";
const appLabel = "在小宇宙 App 中打开";

interface OriginalEpisodeActionsProps {
  access: OriginalEpisodeAccess;
  onOpen?: () => void;
}

export function OriginalEpisodeActions({
  access,
  onOpen,
}: OriginalEpisodeActionsProps) {
  if (access.state !== "openable") {
    return (
      <span className="type-label" data-original-access={access.state}>
        {originalEpisodeAccessText(access)}
      </span>
    );
  }

  const webLabel = originalEpisodeWebLabel(access);
  return (
    <div
      className="original-episode-actions"
      role="group"
      aria-label="打开原节目"
    >
      <a
        href={access.openUrl}
        target="_blank"
        rel="noopener noreferrer"
        className={actionClass}
        aria-label={webLabel}
        title={webLabel}
        onClick={onOpen}
        onAuxClick={(event) => {
          if (event.button === 1) onOpen?.();
        }}
      >
        <IconExternalLink size={19} stroke={1.8} aria-hidden="true" />
      </a>
      {access.appUrl && (
        <a
          href={access.appUrl}
          className={actionClass}
          aria-label={appLabel}
          title={appLabel}
          onClick={onOpen}
        >
          <IconDeviceMobile size={19} stroke={1.8} aria-hidden="true" />
        </a>
      )}
    </div>
  );
}
