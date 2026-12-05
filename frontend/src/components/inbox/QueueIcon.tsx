import {
  IconBookmarkPlus,
  IconCircleCheck,
  IconClock,
  IconTargetArrow,
} from "@tabler/icons-react";
import type { ConsumptionQueue } from "@/types/consumption";

export default function QueueIcon({
  queue,
  size = 18,
}: {
  queue: ConsumptionQueue;
  size?: number;
}) {
  const props = { size, stroke: 1.8, "aria-hidden": true } as const;
  switch (queue) {
    case "inbox":
      return <IconBookmarkPlus {...props} />;
    case "focus":
      return <IconTargetArrow {...props} />;
    case "someday":
      return <IconClock {...props} />;
    case "done":
      return <IconCircleCheck {...props} />;
  }
}
