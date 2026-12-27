import { useState } from "react";
import { useUnsavedNavigation } from "@/lib/navigation";
import { podcastApi } from "@/lib/api";
import { getErrorMessage, getNoteSaveError } from "@/lib/errorMessage";
import {
  getPodcastNotesOptimisticPayload,
  getPodcastTagChanges,
  getPodcastTagsOptimisticPayload,
} from "@/lib/podcastMetadataEditingState";
import { toast } from "@/lib/toast";
import type { Tag } from "@/types";
import { useExclusiveAsyncAction } from "./useExclusiveAsyncAction";

type MutateFn = (
  data?: unknown,
  shouldRevalidate?: boolean,
) => Promise<unknown>;

interface UsePodcastMetadataEditingOptions {
  podcastId: number;
  tags: Tag[];
  swrNotes: string | undefined;
  mutateTags: MutateFn;
  mutateNotes: MutateFn;
}

export { getPodcastTagChanges as getTagChanges };

export function usePodcastMetadataEditing({
  podcastId,
  tags,
  swrNotes,
  mutateTags,
  mutateNotes,
}: UsePodcastMetadataEditingOptions) {
  const [draft, setDraft] = useState<{ original: string; value: string }>();
  const [notesSaveError, setNotesSaveError] = useState("");
  const isEditingNotes = draft !== undefined;
  const originalNotes = draft?.original;
  const notes = draft?.value ?? swrNotes ?? "";
  const setNotes = (value: string) => {
    setDraft((current) => current && { ...current, value });
  };
  const setIsEditingNotes = (editing: boolean) => {
    if (editing && isEditingNotes) return;
    if (editing) {
      if (swrNotes === undefined) return;
      setDraft({ original: swrNotes, value: swrNotes });
    } else {
      setDraft(undefined);
    }
    setNotesSaveError("");
  };
  const [isSavingNotes, setIsSavingNotes] = useState(false);
  const [isUpdatingTags, setIsUpdatingTags] = useState(false);
  const runTagsUpdate = useExclusiveAsyncAction({ isBlocked: false });
  const runNotesSave = useExclusiveAsyncAction({ isBlocked: false });

  useUnsavedNavigation(isEditingNotes && notes !== originalNotes, (href) => new URL(href, "http://navigation.local").pathname === `/podcasts/${podcastId}`);

  const handleTagsChange = async (newTags: Tag[]) => {
    await runTagsUpdate(async () => {
      setIsUpdatingTags(true);

      const { toAdd, toRemove } = getPodcastTagChanges(tags, newTags);

      mutateTags(getPodcastTagsOptimisticPayload(newTags), false);

      try {
        for (const tag of toAdd) {
          await podcastApi.addTag(podcastId, tag.id);
        }

        for (const tag of toRemove) {
          await podcastApi.removeTag(podcastId, tag.id);
        }

        mutateTags();
      } catch (err) {
        toast.error(`标签更新失败: ${getErrorMessage(err)}`);
        console.error("Failed to update tags:", err);
        mutateTags();
      } finally {
        setIsUpdatingTags(false);
      }
    });
  };

  const handleNotesSave = async () => {
    if (originalNotes === undefined) return;
    await runNotesSave(async () => {
      setNotesSaveError("");
      setIsSavingNotes(true);
      try {
        await podcastApi.updateNotes(podcastId, notes, originalNotes);
        await mutateNotes(getPodcastNotesOptimisticPayload(podcastId, notes), false);
        setIsEditingNotes(false);
      } catch (err) {
        setNotesSaveError(`保存失败，草稿已保留。${getNoteSaveError(err)}`);
        void mutateNotes();
      } finally {
        setIsSavingNotes(false);
      }
    });
  };

  const cancelNotesEdit = () => {
    if (isSavingNotes) return;

    setIsEditingNotes(false);
  };

  return {
    notes,
    setNotes,
    isEditingNotes,
    setIsEditingNotes,
    isSavingNotes,
    notesSaveError,
    isUpdatingTags,
    handleTagsChange,
    handleNotesSave,
    cancelNotesEdit,
  };
}
