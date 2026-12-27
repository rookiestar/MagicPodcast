import { useEffect, useState } from "react";
import { useUnsavedNavigation } from "@/lib/navigation";
import { podcastApi } from "@/lib/api";
import { getErrorMessage, getNoteSaveError } from "@/lib/errorMessage";
import {
  getPodcastNotesAfterCancel,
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
  const [notes, setNotes] = useState("");
  const [originalNotes, setOriginalNotes] = useState<string>();
  const [notesSaveError, setNotesSaveError] = useState("");
  const isEditingNotes = originalNotes !== undefined;
  const setIsEditingNotes = (editing: boolean) => {
    if (editing && swrNotes === undefined) return;
    setNotesSaveError("");
    setOriginalNotes(editing ? swrNotes : undefined);
  };
  const [isSavingNotes, setIsSavingNotes] = useState(false);
  const [isUpdatingTags, setIsUpdatingTags] = useState(false);
  const runTagsUpdate = useExclusiveAsyncAction({ isBlocked: false });
  const runNotesSave = useExclusiveAsyncAction({ isBlocked: false });

  useUnsavedNavigation(isEditingNotes && notes !== originalNotes, (href) => new URL(href, "http://navigation.local").pathname === `/podcasts/${podcastId}`);

  useEffect(() => {
    if (!isEditingNotes && swrNotes !== undefined) {
      setNotes(swrNotes);
    }
  }, [swrNotes, isEditingNotes]);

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
    setNotes(getPodcastNotesAfterCancel(swrNotes));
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
