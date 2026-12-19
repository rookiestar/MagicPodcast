import type { EpisodePeoplePayload } from "@/types/episodeCopilot";

export const empty: EpisodePeoplePayload = {
  episode_id: 7,
  source_version: "artifact-8",
  revision: 0,
  index_ready: false,
  people: [],
  attributions: [],
};
export const proposal: EpisodePeoplePayload = {
  ...empty,
  revision: 1,
  draft: {
    id: 1,
    revision: 1,
    source_version: "artifact-8",
    outdated: false,
    matches: [
      {
        key: "host",
        display_name: "小林",
        role: "host",
        speaker_label: "Speaker 1",
        orders: [1, 2],
        selected: true,
        uncertain: false,
      },
    ],
  },
};
