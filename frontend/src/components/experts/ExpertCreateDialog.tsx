"use client";

// 建档对话框（#766 #768）：用户必须选定具体出场（单集 + 已确认人物）。
// 预览逐行给出单集信息、发言样本、已有档案与冲突；无有效归属时引导去逐字稿核对。

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { IconX } from "@tabler/icons-react";
import {
  expertApi,
  type AppearanceSeed,
  type ExpertSeedPreview,
  type IdentityResult,
} from "@/lib/api/expert";
import { getApiErrorMessage } from "@/lib/api/errorHandler";
import { episodeCopilotApi } from "@/lib/api/episodeCopilot";
import { episodeIDFromHref } from "@/lib/navigation";

export type ReviewSeed = AppearanceSeed & { source_version?: string };

interface ExpertCreateDialogProps {
  fullPage?: boolean;
  isOpen: boolean;
  onClose: () => void;
  /** 预置的出场（从单集「人物与发言」进入时携带）。 */
  initialSeeds?: ReviewSeed[];
  onRemoveSeed?: (episodeID: number, personID: number) => void;
  onRemoveReference?: () => void;
  onDeferredChange?: (revision: string, pending: boolean, row: ExpertSeedPreview) => void;
  targetID?: number;
  /** 建档入口标注。 */
  entry?: "single_episode" | "expert_list";
  /** 建档成功后的跳转；不传则停留在当前页并提示。 */
  redirectToDetail?: boolean;
  /** 建档成功回调（跳转与关闭之前）。 */
  onCreated?: (expertID: number) => void;
  /** 覆盖背板层级（人物面板等高层弹层内打开时传更高值）。 */
  zIndex?: number;
}

type PreviewState = {
  loading: boolean;
  previews: ExpertSeedPreview[];
  error: string | null;
};

function reasonLabel(reason: string | undefined): string {
  switch (reason) {
    case "rejected":
      return "已人工排除，请在原档案的追踪记录中撤销排除";
    case "person_pending":
      return "该人物尚未确认归属，请先到逐字稿「人物与发言」核对";
    case "not_participant":
      return "该单集没有这位已确认人物";
    case "excluded":
      return "该人物在此单集已被排除";
    case "episode_missing":
      return "单集不存在或已删除";
    case "person_facts_unavailable":
      return "人物事实暂不可用，稍后重试";
    default:
      return "该出场暂不能直接建档";
  }
}

export default function ExpertCreateDialog({
  fullPage = false,
  isOpen,
  onClose,
  initialSeeds,
  onRemoveSeed,
  onRemoveReference,
  onDeferredChange,
  targetID,
  entry = "single_episode",
  redirectToDetail = true,
  onCreated,
  zIndex,
}: ExpertCreateDialogProps) {
  const router = useRouter();
  const [seeds, setSeeds] = useState<ReviewSeed[]>(initialSeeds ?? []);
  const [episodeInput, setEpisodeInput] = useState("");
  const [episodePeople, setEpisodePeople] = useState<
    Array<{
      id: number;
      display_name: string;
      status: string;
      confirmed_speech: number;
    }>
  >([]);
  const [episodeError, setEpisodeError] = useState<string | null>(null);
  const [episodeLoading, setEpisodeLoading] = useState(false);
  const [preview, setPreview] = useState<PreviewState>({
    loading: false,
    previews: [],
    error: null,
  });
  const [nameEdited, setNameEdited] = useState(false);
  const [displayName, setDisplayName] = useState("");
  const [affiliation, setAffiliation] = useState("");
  const [aliasesInput, setAliasesInput] = useState<string | null>(null);
  const [note, setNote] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [linkMode, setLinkMode] = useState(false);
  const [expertQuery, setExpertQuery] = useState("");
  const [expertQueryInput, setExpertQueryInput] = useState("");
  const expertQueryComposing = useRef(false);
  const pickerPaused = useRef(false);
  const expertQueryLastIme = useRef<string | null>(null);
  const [existingExperts, setExistingExperts] = useState<
    Array<{ id: number; display_name: string; affiliation?: string }>
  >([]);
  const [pickerOffset, setPickerOffset] = useState(0);
  const [pickerTotal, setPickerTotal] = useState(0);
  const [loadingTargets, setLoadingTargets] = useState(false);
  const [pickerError, setPickerError] = useState("");
  const [pickerRetry, setPickerRetry] = useState(0);
  const [linkTarget, setLinkTarget] = useState<number | null>(null);
  const previewSequence = useRef(0);
  const peopleSequence = useRef(0);
  const [checks, setChecks] = useState<Record<string, IdentityResult>>({});
  const [deferred, setDeferred] = useState<string[]>([]);
  const [checking, setChecking] = useState("");
  const checkRequest = useRef<AbortController | null>(null);
  const [reviewed, setReviewed] = useState<string[]>([]);
  const [targetError, setTargetError] = useState("");
  const [targetRetry, setTargetRetry] = useState(0);
  const [targetName, setTargetName] = useState("");
  const [confirming, setConfirming] = useState(false);
  const [removing, setRemoving] = useState(false);
  const confirmation = useRef<HTMLDialogElement>(null);
  const dialogRef = useRef<HTMLDivElement>(null);

  const errorRef = useRef<HTMLParagraphElement>(null);
  useEffect(() => {
    if (submitError && !submitting) errorRef.current?.focus();
  }, [submitError, submitting]);

  const [restoreDeferred, setRestoreDeferred] = useState(true);
  const resetReview = useCallback(() => {
    checkRequest.current?.abort();
    checkRequest.current = null;
    setChecking("");
    setChecks({});
    setDeferred([]);
    setReviewed([]);
    setConfirming(false);
    setRemoving(false);
    setSubmitError(null);
  }, []);

  useEffect(() => {
    if (!isOpen) return;
    resetReview();
    setRestoreDeferred(true);
    setTargetName("");
    setSeeds(initialSeeds ?? []);
    setEpisodePeople([]);
    setEpisodeError(null);
    setEpisodeInput("");
    setPreview({ loading: false, previews: [], error: null });
    setNameEdited(false);
    setDisplayName("");
    setAffiliation("");
    setAliasesInput(null);
    setNote(null);
    setSubmitError(null);
    setExpertQuery("");
    setExpertQueryInput("");
    expertQueryComposing.current = false;
    expertQueryLastIme.current = null;
    pickerPaused.current = false;
    setPickerOffset(0);
    setPickerTotal(0);
    setPickerError("");
    setExistingExperts([]);

    setLinkMode(!!targetID);
    setLinkTarget(targetID ?? null);
    const previous =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null;
    dialogRef.current
      ?.querySelector<HTMLInputElement>("input, button")
      ?.focus();
    const previewCounter = previewSequence;
    const peopleCounter = peopleSequence;
    const check = checkRequest;
    return () => {
      check.current?.abort();
      previewCounter.current++;
      peopleCounter.current++;
      previous?.focus();
    };
  }, [isOpen, initialSeeds, targetID, resetReview]);

  function changeExpertQuery(value: string) {
    if (value === expertQuery) {
      if (pickerPaused.current) setPickerRetry((retry) => retry + 1);
      return;
    }
    setExpertQuery(value);
    setPickerTotal(0);
    setPickerOffset(0);
    setLinkTarget(null);
    setRestoreDeferred(false);
    resetReview();
    setExistingExperts([]);
  }

  useEffect(() => {
    if (!isOpen || targetID || !seeds.length) return;
    pickerPaused.current = false;
    let cancelled = false;
    setLoadingTargets(true);
    setPickerError("");
    const timer = setTimeout(
      async () => {
        try {
          if (expertQueryComposing.current) {
            pickerPaused.current = true;
            return;
          }
          const result = await expertApi.list({
            picker: 1,
            limit: 200,
            offset: pickerOffset,
            q: expertQuery.trim() || undefined,
          });
          if (cancelled) return;
          setExistingExperts((values) => {
            const known = new Map(
              (pickerOffset ? values : []).map((row) => [row.id, row]),
            );
            result.items.forEach((row) => known.set(row.id, row));
            return Array.from(known.values());
          });
          setPickerTotal(result.items.length ? result.total : pickerOffset);
        } catch (err) {
          if (!cancelled) setPickerError(getApiErrorMessage(err));
        } finally {
          if (!cancelled) setLoadingTargets(false);
        }
      },
      expertQuery && !pickerOffset ? 250 : 0,
    );
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [isOpen, targetID, expertQuery, seeds.length, pickerOffset, pickerRetry]);

  useEffect(() => {
    if (!targetID || !isOpen) return;
    let cancelled = false;
    setTargetName("");
    setTargetError("");
    expertApi
      .get(targetID)
      .then((detail) => {
        if (cancelled) return;
        if (detail.id !== targetID || !detail.display_name) {
          setTargetError("目标档案已变化，请返回专家库重新选择。");
          return;
        }
        setTargetName(detail.display_name);
      })
      .catch((error) => {
        if (!cancelled)
          setTargetError(
            getApiErrorMessage(error) || "无法读取目标档案，请重试或重新选择。",
          );
      });
    return () => {
      cancelled = true;
    };
  }, [targetID, isOpen, targetRetry]);

  const okSeeds = useMemo(
    () => preview.previews.filter((row) => row.ok),
    [preview.previews],
  );

  const previewTarget = linkMode ? linkTarget : null;
  const loadPreview = useCallback(
    async (current: ReviewSeed[]) => {
      const request = ++previewSequence.current;
      if (current.length === 0) {
        setPreview({ loading: false, previews: [], error: null });
        return;
      }
      setPreview({ previews: [], loading: true, error: null });
      try {
        const requestSeeds = current.map(({ episode_id, person_id, reviewed, pending }) => ({
          episode_id, person_id, reviewed, pending,
        }));
        const data = previewTarget
          ? await expertApi.previewSeeds(requestSeeds, previewTarget)
          : await expertApi.previewSeeds(requestSeeds);
        if (request !== previewSequence.current) return;
        if (
          current.length !== data.previews.length ||
          data.previews.some(
            (row, index) =>
              row.episode_id !== current[index].episode_id ||
              row.person_id !== current[index].person_id ||
              (row.ok && !!current[index].source_version &&
                current[index].source_version !== row.source_version),
          )
        ) {
          setPreview({
            loading: false,
            previews: [],
            error: "出场清单已变化，请重新选择。",
          });
          return;
        }
        // 刷新后只恢复仍匹配当前来源的待办意图。本人确认必须重新操作。
        setDeferred(
          data.previews.flatMap((row, i) =>
            restoreDeferred &&
            row.ok &&
            row.revision &&
            current[i].pending &&
            current[i].reviewed === row.revision
              ? [row.revision]
              : [],
          ),
        );
        setPreview({ loading: false, previews: data.previews, error: null });
      } catch (error) {
        if (request !== previewSequence.current) return;
        setPreview({
          loading: false,
          previews: [],
          error: getApiErrorMessage(error) || "读取出场失败，请重试。",
        });
      }
    },
    [previewTarget, restoreDeferred],
  );

  useEffect(() => {
    if (!isOpen) return;
    resetReview();
    void loadPreview(seeds);
  }, [isOpen, seeds, loadPreview, resetReview]);

  // 默认展示名：第一行可建档的人物名。
  useEffect(() => {
    if (!isOpen || nameEdited) return;
    const first = okSeeds[0];
    if (first?.person_name) setDisplayName(first.person_name);
  }, [isOpen, okSeeds, nameEdited]);

  const addEpisodePeople = useCallback(async () => {
    const trimmed = episodeInput.trim();
    if (!trimmed) return;
    const episodeID = episodeIDFromHref(trimmed) ?? Number(trimmed);
    if (!episodeID || episodeID <= 0) {
      setEpisodeError("请输入单集链接或单集 ID");
      return;
    }
    const request = ++peopleSequence.current;
    setEpisodeLoading(true);
    setEpisodeError(null);
    try {
      const scope = await episodeCopilotApi.getPeople(episodeID);
      if (request !== peopleSequence.current) return;
      const candidates = (scope.people ?? [])
        .filter((person) => person.status === "confirmed")
        .map((person) => ({
          id: person.id,
          display_name: person.display_name,
          status: person.status,
          confirmed_speech: person.confirmed_speech_count ?? 0,
        }));
      if (candidates.length === 0) {
        setEpisodeError(
          "该单集还没有已确认的人物，请先在逐字稿「人物与发言」核对",
        );
      }
      setEpisodePeople(candidates);
    } catch (error) {
      if (request === peopleSequence.current)
        setEpisodeError(getApiErrorMessage(error));
    } finally {
      if (request === peopleSequence.current) setEpisodeLoading(false);
    }
  }, [episodeInput]);

  const addSeed = useCallback((episodeID: number, personID: number) => {
    setSeeds((current) => {
      if (
        current.some(
          (seed) =>
            seed.episode_id === episodeID && seed.person_id === personID,
        )
      ) {
        return current;
      }
      return [...current, { episode_id: episodeID, person_id: personID }];
    });
  }, []);

  const removeSeed = useCallback(
    (episodeID: number, personID: number) => {
      const first = okSeeds[0];
      if (
        !targetID &&
        first?.episode_id === episodeID &&
        first.person_id === personID
      ) {
        resetReview();
        setDisplayName("");
        setNameEdited(false);
        setAffiliation("");
        setAliasesInput(null);
        setNote(null);
        if (onRemoveReference) {
          onRemoveReference();
          return;
        }
      }
      onRemoveSeed?.(episodeID, personID);
      setSeeds((current) =>
        current.filter(
          (seed) =>
            !(seed.episode_id === episodeID && seed.person_id === personID),
        ),
      );
    },
    [targetID, okSeeds, resetReview, onRemoveReference, onRemoveSeed],
  );

  const target = linkMode ? linkTarget : okSeeds[0]?.holder?.id;
  const needsReview = (row: ExpertSeedPreview) =>
    !row.holder && (linkMode || row !== okSeeds[0]);
  const duplicateEpisode =
    new Set(okSeeds.map((row) => row.episode_id)).size !== okSeeds.length;
  const conflicting = okSeeds.some(
    (row) => row.holder && row.holder.id !== target,
  );
  const waiting = okSeeds.filter(
    (row) => needsReview(row) && deferred.includes(row.revision ?? ""),
  );
  const accepted = okSeeds.filter((row) => !waiting.includes(row));
  const approvedCount = accepted.filter((row) => !row.holder).length;
  const ready =
    (!targetID || (linkTarget === targetID && !!targetName)) &&
    !preview.loading &&
    !preview.error &&
    !duplicateEpisode &&
    !conflicting &&
    seeds.length === okSeeds.length &&
    (linkMode
      ? approvedCount > 0 || waiting.length > 0
      : accepted.length > 0) &&
    !checking &&
    accepted.every(
      (row) => !needsReview(row) || reviewed.includes(row.revision ?? ""),
    );
  const reference = accepted[0];
  const verifiedIdentity = reference?.identity_confirmed
    ? reference
    : undefined;
  const noteValue = note ?? verifiedIdentity?.identity_note ?? "";
  const aliasValue =
    aliasesInput ?? verifiedIdentity?.aliases?.join("、") ?? "";
  const creatable = okSeeds.map((row) => ({
    episode_id: row.episode_id,
    person_id: row.person_id,
    reviewed: row.revision,
    pending: waiting.includes(row),
  }));

  async function verify(row: ExpertSeedPreview) {
    if (checkRequest.current || !row.revision) return;
    const request = new AbortController();
    checkRequest.current = request;
    setChecking(row.revision);
    setSubmitError(null);
    try {
      const result = await expertApi.checkSeed(
        creatable[0],
        {
          episode_id: row.episode_id,
          person_id: row.person_id,
          reviewed: row.revision,
        },
        target ?? undefined,
        request.signal,
      );
      if (!request.signal.aborted && result.revision === row.revision) {
        setChecks((current) => ({ ...current, [result.revision]: result }));
        setReviewed((current) =>
          current.filter((id) => id !== result.revision),
        );
      }
    } catch (error) {
      if (!request.signal.aborted) {
        setReviewed((values) =>
          values.filter((value) => value !== row.revision),
        );
        setSubmitError(getApiErrorMessage(error));
      }
    } finally {
      if (checkRequest.current === request) {
        setChecking("");
        checkRequest.current = null;
      }
    }
  }

  const handleSaveFailure = (error: unknown) => {
    const status = (error as { response?: { status?: number } })?.response
      ?.status;
    if (status && status < 500) {
      resetReview();
      void loadPreview(seeds);
      if (targetID && status === 404) {
        setTargetName("");
        setTargetError("目标档案已不可用，请重新选择档案。");
      }
    }
    setSubmitError(
      getApiErrorMessage(error as Parameters<typeof getApiErrorMessage>[0]) ||
        "保存失败，请重试。",
    );
  };

  async function linkSubmit() {
    if (!ready || submitting) return;
    if (!linkTarget || creatable.length === 0) {
      setSubmitError("请选择目标档案并至少保留一个可关联的出场");
      return;
    }
    dialogRef.current?.focus();
    setSubmitting(true);
    setSubmitError(null);
    try {
      const detail = await expertApi.addAppearances(linkTarget, creatable);
      if (detail.id !== linkTarget) {
        resetReview();
        setSubmitError("目标档案已变化，请重新选择档案并核实保存结果。");
        return;
      }
      onCreated?.(detail.id);
      if (redirectToDetail) {
        router.push(`/experts/${detail.id}`);
      }
      onClose();
    } catch (error) {
      handleSaveFailure(error);
    } finally {
      setSubmitting(false);
    }
  }

  async function submit() {
    if (!ready || submitting) return;
    if (creatable.length === 0) {
      setSubmitError("请至少选择一个有有效归属的出场");
      return;
    }
    if (!displayName.trim()) {
      setSubmitError("请填写展示名");
      return;
    }
    dialogRef.current?.focus();
    setSubmitting(true);
    setSubmitError(null);
    try {
      const detail = await expertApi.create({
        display_name: displayName.trim(),
        affiliation: affiliation.trim(),
        disambiguation_note: noteValue.trim(),
        aliases: aliasValue
          .split(/[，,、\n]+/)
          .map((alias) => alias.trim())
          .filter(Boolean),
        appearances: creatable,
        entry,
      });
      onCreated?.(detail.id);
      if (redirectToDetail) {
        router.push(`/experts/${detail.id}`);
      }
      onClose();
    } catch (error) {
      handleSaveFailure(error);
    } finally {
      setSubmitting(false);
    }
  }

  const blocked = preview.previews.filter((row) => !row.ok);
  const canConfirmTogether = accepted.filter(
    (row) =>
      !linkMode &&
      !duplicateEpisode &&
      !conflicting &&
      needsReview(row) &&
      row.person_id === reference?.person_id &&
      !!row.revision &&
      !reviewed.includes(row.revision) &&
      checks[row.revision]?.status === "confirmed" &&
      !!checks[row.revision]?.samples.length,
  );
  const canUse = (row: ExpertSeedPreview) =>
    !needsReview(row) || reviewed.includes(row.revision ?? "");
  const unresolved = accepted.filter((row) => !canUse(row));
  // 将疑点放在前面，逐项勾选或暂留时保持阅读位置，不挪动其他行。
  function reviewOrder(row: ExpertSeedPreview) {
    if (!row.ok || row.holder) return 0;
    const status = checks[row.revision ?? ""]?.status;
    if (status === "conflict" || status === "failed" || status === "waiting")
      return 0;
    if (row.samples?.some((sample) => sample.caution)) return 1;
    return 2;
  }
  useEffect(() => {
    const box = confirmation.current;
    if (!box || !isOpen || (!confirming && !removing)) return;
    const active = document.activeElement;
    if (box.showModal) box.showModal();
    else box.setAttribute("open", "");
    return () => {
      box.close?.();
      if (active instanceof HTMLElement && active.isConnected) active.focus();
    };
  }, [confirming, removing, isOpen]);
  useEffect(() => {
    if (!ready) setConfirming(false);
  }, [ready]);
  if (!isOpen) return null;
  const displayRows = [...preview.previews].sort(
    (a, b) =>
      (fullPage
        ? Number(waiting.includes(a)) - Number(waiting.includes(b))
        : 0) || reviewOrder(a) - reviewOrder(b),
  );

  return (
    <div
      data-review-page={fullPage || undefined}
      className="editorial-modal-backdrop fixed inset-0 z-[60] flex items-center justify-center p-4"
      style={zIndex ? { zIndex } : undefined}
    >
      <div
        tabIndex={-1}
        data-full-review={fullPage || undefined}
        className="editorial-modal shadow-2xl w-full max-w-xl overflow-hidden flex flex-col expert-create-dialog"
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="expert-create-title"
        onKeyDown={(event) => {
          event.stopPropagation();
          if (confirming || removing) return;
          if (submitting) {
            event.preventDefault();
            return;
          }
          if (event.key === "Escape") {
            event.preventDefault();
            onClose();
            return;
          }
          if (event.key === "Tab") {
            const controls = Array.from(
              event.currentTarget.querySelectorAll<HTMLElement>(
                'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), a[href], summary, [tabindex="0"]',
              ),
            ).filter((element) => element.getClientRects().length);
            const first = controls[0];
            const last = controls.at(-1);
            if (
              document.activeElement === dialogRef.current ||
              document.activeElement === errorRef.current
            ) {
              event.preventDefault();
              (event.shiftKey ? last : first)?.focus();
            } else if (event.shiftKey && document.activeElement === first) {
              event.preventDefault();
              last?.focus();
            } else if (!event.shiftKey && document.activeElement === last) {
              event.preventDefault();
              first?.focus();
            }
          }
        }}
      >
        <div className="editorial-modal-header">
          <div className="editorial-modal-heading">
            <h2 className="type-page-title" id="expert-create-title">
              {fullPage
                ? "核对出场"
                : targetID
                  ? "补充单集 · " + targetName
                  : "建立专家档案"}
            </h2>
          </div>
          <button
            type="button"
            className="editorial-modal-close"
            data-tooltip={linkMode ? "关闭补充弹窗" : "关闭建档弹窗"}
            aria-label="关闭"
            disabled={submitting}
            onClick={onClose}
          >
            <IconX aria-hidden="true" stroke={1.8} />
          </button>
        </div>

        <div
          className="expert-create-body"
          aria-busy={submitting}
          ref={(node) => {
            node?.toggleAttribute("inert", submitting);
          }}
        >
          {targetID &&
            !targetName &&
            (targetError ? (
              <p role="alert">
                {targetError}
                <button
                  type="button"
                  className="editorial-quiet-action"
                  onClick={() => {
                    setTargetRetry((n) => n + 1);
                    if (preview.error) void loadPreview(seeds);
                  }}
                >
                  重试读取目标档案
                </button>
                <Link href="/experts" className="editorial-quiet-action">
                  重新选择档案
                </Link>
              </p>
            ) : (
              <p role="status">正在读取目标档案…</p>
            ))}
          {fullPage && okSeeds.length > 0 && (
            <div className="wiki-review-summary">
              <div>
                <h3>{targetName || okSeeds[0]?.person_name}</h3>
                <p>{okSeeds[0]?.identity_note || okSeeds[0]?.podcast_title}</p>
              </div>
              <span>
                收录 {approvedCount - unresolved.length} 集 · 待核对 {waiting.length} 集
                {unresolved.length > 0 && ` · 需判断 ${unresolved.length} 集`}
              </span>
            </div>
          )}
          {okSeeds.length <= 1 && (
            <p className="expert-create-hint">
              核对人物和本人发言，重复提交会打开已有档案。
            </p>
          )}
          {okSeeds.length > 1 && (
            <p className="expert-create-hint" aria-live="polite">
              已选 {okSeeds.length} 集 · 已核对{" "}
              {accepted.length - unresolved.length} 集 · 待核对{" "}
              {unresolved.length} 集 · 暂留 {waiting.length} 集
            </p>
          )}
          {seeds.length > 0 && (
            <section className="expert-create-section" aria-label="已选出场">
              <h3 className="expert-create-section-title">所选出场</h3>
              {preview.loading && (
                <p className="expert-create-status">正在核对出场…</p>
              )}
              {preview.error && (
                <p role="alert" className="expert-create-error">
                  {preview.error}
                  <button
                    type="button"
                    className="editorial-quiet-action"
                    onClick={() => void loadPreview(seeds)}
                  >
                    重新核对
                  </button>
                </p>
              )}
              {canConfirmTogether.length > 1 && (
                <button
                  type="button"
                  className="editorial-quiet-action"
                  disabled={!!checking || !!blocked.length}
                  onClick={() => {
                    setReviewed((values) => [
                      ...values,
                      ...canConfirmTogether.map((row) => row.revision!),
                    ]);
                  }}
                >
                  确认同一人物记录的 {canConfirmTogether.length} 集
                </button>
              )}
              <ul className="expert-seed-list">
                {displayRows.map((row, index, ordered) => {
                  const key = `${row.episode_id}:${row.person_id}`;
                  const check = checks[row.revision ?? ""];
                  const later = waiting.includes(row);
                  const samples =
                    check?.status === "conflict" || check?.samples?.length
                      ? check?.samples
                      : row.samples;
                  return (
                    <li
                      key={key}
                      className={`expert-seed-row${row.ok ? "" : " is-blocked"}`}
                    >
                      <div className="expert-seed-main">
                        {fullPage &&
                          (index === 0 ||
                            later !== waiting.includes(ordered[index - 1])) && (
                            <h4 className="wiki-bucket">
                              {later
                                ? "留待核对 · " + waiting.length
                                : "核对与收录 · " +
                                  (ordered.length - waiting.length)}
                            </h4>
                          )}
                        {fullPage && row.ok && (
                          <small
                            className="wiki-state"
                            data-status={
                              later
                                ? "pending"
                                : canUse(row)
                                  ? "valid"
                                  : "review"
                            }
                          >
                            {later
                              ? "待核对"
                              : row.holder
                                ? "已收录"
                                : canUse(row)
                                  ? "收录"
                                  : row.person_id !== reference?.person_id
                                    ? "身份待核对"
                                    : "请核对发言"}
                          </small>
                        )}
                        <span className="expert-seed-episode">
                          {row.podcast_title || "未知节目"} ·{" "}
                          {row.episode_title || "未知单集"}
                        </span>
                        <span className="expert-seed-person">
                          {row.person_name || `人物 ${row.person_id}`}
                          {row.published_at ? ` · ${row.published_at}` : ""}
                        </span>
                        {row.identity_note && <span>{row.identity_note}</span>}
                        {row.ok &&
                          !linkMode &&
                          row === okSeeds[0] &&
                          okSeeds.length > 1 && <small>参照出场</small>}
                        {row.ok ? (
                          samples?.length ? (
                            samples.map((sample) => (
                              <blockquote
                                key={sample.fragment_order}
                                className="expert-seed-sample"
                              >
                                {sample.speaker && (
                                  <small>{sample.speaker} · </small>
                                )}
                                {sample.text}
                                {sample.caution && <p>{sample.caution}</p>}
                                <a
                                  className="editorial-quiet-action"
                                  href={`/episodes/${row.episode_id}?tab=transcript&artifact=transcript&source=${encodeURIComponent(sample.source_version)}&fragment=${sample.fragment_order}`}
                                >
                                  回看 {Math.floor(sample.start_ms / 60000)}:
                                  {String(
                                    Math.floor(sample.start_ms / 1000) % 60,
                                  ).padStart(2, "0")}{" "}
                                  ↗
                                </a>
                              </blockquote>
                            ))
                          ) : (
                            <span className="expert-seed-nospeech">
                              {check?.status === "conflict"
                                ? "建议片段未通过核验。"
                                : "暂无可靠本人发言，无法提炼观点。"}
                              <a
                                href={`/episodes/${row.episode_id}?tab=transcript&artifact=transcript&panel=people`}
                                className="editorial-quiet-action"
                              >
                                去单集核对人物与发言
                              </a>
                            </span>
                          )
                        ) : (
                          <span className="expert-seed-reason">
                            {reasonLabel(row.reason)}
                          </span>
                        )}
                        {row.ok && needsReview(row) && (
                          <>
                            {check && (
                              <div role="status">
                                <strong>
                                  {check.status === "confirmed"
                                    ? "建议收录"
                                    : check.status === "conflict"
                                      ? "不收录 · 需要逐项核对"
                                      : check.status === "failed"
                                        ? "核验失败"
                                        : check.status === "waiting"
                                          ? "核验未完成"
                                          : "待核对"}
                                </strong>
                                <p>{check.reason}</p>
                                {check.status === "conflict" &&
                                  !!check.samples?.length && (
                                    <a
                                      href={`/episodes/${row.episode_id}?tab=transcript&artifact=transcript&panel=people`}
                                      className="editorial-quiet-action"
                                    >
                                      去单集核对人物与发言
                                    </a>
                                  )}
                                {check.warning && <p>{check.warning}</p>}
                                {check.requests > 0 && (
                                  <small>
                                    本次发起 {check.requests} 次模型核验
                                  </small>
                                )}
                              </div>
                            )}
                            {!check && (!linkMode || linkTarget) && (
                              <button
                                type="button"
                                className="editorial-quiet-action"
                                disabled={!!checking}
                                onClick={() => void verify(row)}
                              >
                                {checking === row.revision
                                  ? "正在核验…"
                                  : "核验身份与发言"}
                              </button>
                            )}
                            {checking === row.revision && (
                              <button
                                type="button"
                                className="editorial-quiet-action"
                                onClick={() => checkRequest.current?.abort()}
                              >
                                取消核验
                              </button>
                            )}
                            {check?.status !== "conflict" && (
                              <label className="expert-identity-check">
                                <input
                                  type="checkbox"
                                  disabled={
                                    later ||
                                    !!checking ||
                                    (linkMode && !linkTarget)
                                  }
                                  checked={reviewed.includes(
                                    row.revision ?? "",
                                  )}
                                  onChange={(event) => {
                                    const checked = event.target.checked;
                                    const revision = row.revision;
                                    if (revision)
                                      setReviewed((values) =>
                                        checked
                                          ? [...values, revision]
                                          : values.filter(
                                              (id) => id !== revision,
                                            ),
                                      );
                                  }}
                                />
                                已核对「{row.person_name}」与
                                {linkMode
                                  ? targetName ||
                                    existingExperts.find(
                                      (e) => e.id === linkTarget,
                                    )?.display_name ||
                                    "目标档案"
                                  : okSeeds[0]?.person_name}
                                是同一人
                              </label>
                            )}
                            <button
                              type="button"
                              className="editorial-quiet-action"
                              disabled={!!checking}
                              onClick={() => {
                                const revision = row.revision;
                                if (!revision) return;
                                setReviewed((values) =>
                                  values.filter((id) => id !== revision),
                                );
                                setDeferred((values) =>
                                  later
                                    ? values.filter((id) => id !== revision)
                                    : [...values, revision],
                                );
                                onDeferredChange?.(revision, !later, row);
                              }}
                            >
                              {later ? "恢复核对" : "留到档案待核对"}
                            </button>
                          </>
                        )}
                        {row.reason === "rejected" && target && (
                          <a
                            className="editorial-quiet-action"
                            href={`/experts/${target}`}
                          >
                            回原档案查看追踪记录
                          </a>
                        )}
                        {row.holder && (
                          <span className="expert-seed-holder">
                            <a href={`/experts/${row.holder.id}`}>
                              已由档案「{row.holder.display_name}
                              」关联，打开档案 ↗
                            </a>
                          </span>
                        )}
                      </div>
                      <button
                        type="button"
                        className="editorial-quiet-action editorial-quiet-action--icon"
                        data-tooltip={`移除${row.episode_title || row.episode_id}的${row.person_name || row.person_id}`}
                        aria-label={`移除${row.episode_title || row.episode_id}的${row.person_name || row.person_id}`}
                        onClick={() =>
                          fullPage &&
                          !targetID &&
                          row === okSeeds[0] &&
                          seeds.length > 1
                            ? setRemoving(true)
                            : removeSeed(row.episode_id, row.person_id)
                        }
                      >
                        <IconX aria-hidden="true" stroke={1.8} />
                      </button>
                    </li>
                  );
                })}
              </ul>
              {blocked.length > 0 && (
                <p className="expert-create-guide">
                  {blocked.length}{" "}
                  个出场需要先核对；只有「人物与发言」中已确认的归属可以建档。
                </p>
              )}
            </section>
          )}

          {entry === "single_episode" &&
            !targetID &&
            okSeeds.length === 1 &&
            !okSeeds[0].holder && (
              <button
                type="button"
                className="editorial-quiet-action"
                onClick={() => {
                  const row = okSeeds[0];
                  onClose();
                  router.push(
                    `/experts/new?episode=${row.episode_id}&person=${row.person_id}`,
                  );
                }}
              >
                再找其他集
              </button>
            )}
          {entry === "expert_list" && !initialSeeds && (
            <section className="expert-create-section" aria-label="添加出场">
              <h3 className="expert-create-section-title">从单集添加出场</h3>
              <div className="expert-create-addrow">
                <input
                  type="text"
                  value={episodeInput}
                  onChange={(event) => {
                    peopleSequence.current++;
                    setEpisodePeople([]);
                    setEpisodeLoading(false);
                    setEpisodeError(null);
                    setEpisodeInput(event.target.value);
                  }}
                  placeholder="粘贴单集链接或输入单集 ID"
                  aria-label="单集链接或 ID"
                  className="expert-create-input"
                />
                <button
                  type="button"
                  className="editorial-btn editorial-btn--ghost"
                  onClick={() => void addEpisodePeople()}
                  disabled={episodeLoading || !episodeInput.trim()}
                >
                  {episodeLoading ? "读取中…" : "读取人物"}
                </button>
              </div>
              {episodeError && (
                <p role="alert" className="expert-create-error">
                  {episodeError}
                </p>
              )}
              {episodePeople.length > 0 && (
                <div
                  className="expert-person-picker"
                  role="group"
                  aria-label="选择人物"
                >
                  {episodePeople.map((person) => (
                    <button
                      key={person.id}
                      type="button"
                      className="expert-person-option"
                      onClick={() => {
                        const episodeID =
                          episodeIDFromHref(episodeInput.trim()) ??
                          Number(episodeInput.trim());
                        if (episodeID) addSeed(episodeID, person.id);
                      }}
                    >
                      {person.display_name}
                      <span className="expert-person-count">
                        {person.confirmed_speech} 段发言
                      </span>
                    </button>
                  ))}
                </div>
              )}
            </section>
          )}

          {duplicateEpisode && (
            <p role="alert">同一集选择了多位发言人，请只保留本人。</p>
          )}
          {conflicting && (
            <p role="alert">出场已归属其他档案，请移除冲突项或切换目标档案。</p>
          )}
          {!!okSeeds.length && !linkMode && (
            <section className="expert-create-section" aria-label="档案资料">
              <div className="expert-create-fields">
                <label className="expert-create-field">
                  <span>展示名</span>
                  <input
                    type="text"
                    value={displayName}
                    onChange={(event) => {
                      setNameEdited(true);
                      setDisplayName(event.target.value);
                    }}
                    maxLength={200}
                    className="expert-create-input"
                  />
                </label>
                <details>
                  <summary>补充资料（可选）</summary>
                  <label className="expert-create-field">
                    <span>机构 / 职务（用于区分同名者）</span>
                    <input
                      type="text"
                      value={affiliation}
                      onChange={(event) => setAffiliation(event.target.value)}
                      maxLength={255}
                      className="expert-create-input"
                    />
                  </label>
                  <label className="expert-create-field">
                    <span>别名（逗号分隔）</span>
                    <input
                      type="text"
                      value={aliasValue}
                      onChange={(event) => setAliasesInput(event.target.value)}
                      className="expert-create-input"
                    />
                  </label>
                  <label className="expert-create-field">
                    <span>帮助区分同名者的备注</span>
                    <textarea
                      value={noteValue}
                      onChange={(event) => setNote(event.target.value)}
                      rows={2}
                      className="expert-create-input"
                    />
                  </label>
                </details>
              </div>
            </section>
          )}

          {!targetID &&
            (okSeeds.length > 0 || linkMode) &&
            (existingExperts.length > 0 || linkMode || !!pickerError) && (
              <section
                className="expert-create-section"
                aria-label="关联已有档案"
              >
                <div
                  className="expert-radio-row"
                  role="radiogroup"
                  aria-label="建档方式"
                >
                  <label>
                    <input
                      type="radio"
                      name="expert-link-mode"
                      checked={!linkMode}
                      onChange={() => {
                        setRestoreDeferred(false);
                        resetReview();
                        setLinkTarget(null);
                        setLinkMode(false);
                      }}
                    />
                    新建档案
                  </label>
                  <label>
                    <input
                      type="radio"
                      name="expert-link-mode"
                      checked={linkMode}
                      onChange={() => {
                        setRestoreDeferred(false);
                        resetReview();
                        setLinkMode(true);
                      }}
                    />
                    关联到已有档案（同人不同称呼）
                  </label>
                </div>
                {linkMode && (
                  <input
                    type="search"
                    aria-label="搜索已有档案"
                    placeholder="姓名、机构或别名"
                    className="expert-create-input"
                    value={expertQueryInput}
                    onCompositionStart={() => {
                      expertQueryComposing.current = true;
                      expertQueryLastIme.current = null;
                    }}
                    onCompositionEnd={(event) => {
                      expertQueryComposing.current = false;
                      const committed = event.currentTarget.value;
                      expertQueryLastIme.current = committed;
                      setExpertQueryInput(committed);
                      changeExpertQuery(committed);
                    }}
                    onChange={(event) => {
                      const value = event.target.value;
                      setExpertQueryInput(value);
                      if (expertQueryComposing.current) return;
                      if (expertQueryLastIme.current !== null && expertQueryLastIme.current === value) {
                        expertQueryLastIme.current = null;
                        return;
                      }
                      expertQueryLastIme.current = null;
                      changeExpertQuery(value);
                    }}
                  />
                )}
                {linkMode && (
                  <label className="expert-create-field">
                    <span>目标档案</span>
                    <select
                      value={linkTarget ?? ""}
                      onChange={(event) => {
                        setRestoreDeferred(false);
                        resetReview();
                        setLinkTarget(
                          event.target.value
                            ? Number(event.target.value)
                            : null,
                        );
                      }}
                      className="expert-create-input"
                    >
                      <option value="">选择档案…</option>
                      {existingExperts.map((expert) => (
                        <option key={expert.id} value={expert.id}>
                          {expert.display_name}
                          {expert.affiliation
                            ? `（${expert.affiliation}）`
                            : ""}
                        </option>
                      ))}
                    </select>
                  </label>
                )}
                {pickerError && (
                  <p role="alert">
                    {pickerError}{" "}
                    <button
                      type="button"
                      className="editorial-quiet-action"
                      onClick={() => setPickerRetry((attempt) => attempt + 1)}
                    >
                      重试加载档案
                    </button>
                  </p>
                )}
                {linkMode &&
                  !pickerError &&
                  existingExperts.length < pickerTotal && (
                    <button
                      type="button"
                      className="editorial-quiet-action"
                      disabled={loadingTargets}
                      onClick={() => setPickerOffset(existingExperts.length)}
                    >
                      {loadingTargets ? "加载中…" : "加载更多档案"}
                    </button>
                  )}
                {linkMode &&
                  !pickerError &&
                  !loadingTargets &&
                  !existingExperts.length && (
                    <p role="status">没有匹配的档案，请换个名字或别名查找。</p>
                  )}
              </section>
            )}
        </div>

        {submitError && (
          <p
            role="alert"
            tabIndex={-1}
            ref={errorRef}
            className="expert-create-error"
          >
            {submitError}
          </p>
        )}
        {(confirming || removing) && (
          <dialog
            ref={confirmation}
            className="wiki-box"
            aria-label={removing ? "移除本人参照" : "确认保存档案"}
            onCancel={() => {
              setConfirming(false);
              setRemoving(false);
            }}
            onKeyDown={(event) => event.stopPropagation()}
          >
            {removing ? (
              <>
                <h3>移除本人参照？</h3>
                <p>保留其他候选。请重新选择本人并核对每一集。</p>
                <div className="wiki-actions">
                  <button
                    className="editorial-quiet-action"
                    onClick={() => setRemoving(false)}
                  >
                    返回
                  </button>
                  <button
                    className="editorial-btn editorial-btn--primary"
                    onClick={() => {
                      setRemoving(false);
                      removeSeed(okSeeds[0].episode_id, okSeeds[0].person_id);
                    }}
                  >
                    移除并重选
                  </button>
                </div>
              </>
            ) : (
              <>
                <h3>
                  {linkMode ? "补充出场" : "建立专家档案"} ·{" "}
                  {linkMode
                    ? targetName ||
                      existingExperts.find((item) => item.id === linkTarget)
                        ?.display_name
                    : displayName}
                </h3>
                <p>
                  收录 {approvedCount} 集 · 待核对 {waiting.length} 集
                </p>
                <ul>
                  {okSeeds
                    .filter((row) => !row.holder)
                    .map((row) => (
                      <li key={row.revision}>
                        {waiting.includes(row) ? "待核对" : "收录"} ·{" "}
                        {row.episode_title}
                      </li>
                    ))}
                </ul>
                {!linkMode && (
                  <label className="expert-create-field">
                    帮助区分同名者的备注（可选）
                    <textarea
                      className="expert-create-input"
                      rows={2}
                      value={noteValue}
                      onChange={(e) => setNote(e.target.value)}
                    />
                  </label>
                )}
                <div className="wiki-actions">
                  <button
                    className="editorial-quiet-action"
                    onClick={() => setConfirming(false)}
                  >
                    返回核对
                  </button>
                  <button
                    className="editorial-btn editorial-btn--primary"
                    disabled={!ready || submitting}
                    onClick={() => {
                      setConfirming(false);
                      void (linkMode ? linkSubmit() : submit());
                    }}
                  >
                    {linkMode ? "确认补充" : "保存档案"}
                  </button>
                </div>
              </>
            )}
          </dialog>
        )}
        <div className="editorial-modal-footer">
          {submitting && (
            <span role="status">
              {linkMode ? "正在补充出场…" : "正在保存档案…"}
            </span>
          )}
          {waiting.length > 0 && (
            <span className="type-secondary" role="status">
              {waiting.length} 集只进待核对
            </span>
          )}
          <button
            type="button"
            className="editorial-btn editorial-btn--ghost"
            disabled={submitting}
            onClick={onClose}
          >
            {fullPage ? "返回选择" : "取消"}
          </button>
          {linkMode ? (
            <button
              type="button"
              className="editorial-btn editorial-btn--primary"
              onClick={() =>
                fullPage ? setConfirming(true) : void linkSubmit()
              }
              disabled={submitting || !ready || !linkTarget}
            >
              {submitting
                ? "关联中…"
                : approvedCount > 0
                  ? `补充 ${approvedCount} 集`
                  : `保留 ${waiting.length} 集到待核对`}
            </button>
          ) : (
            <button
              type="button"
              className="editorial-btn editorial-btn--primary"
              onClick={() => (fullPage ? setConfirming(true) : void submit())}
              disabled={submitting || !ready || !displayName.trim()}
            >
              {submitting ? "建立中…" : `用 ${accepted.length} 集建立档案`}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
