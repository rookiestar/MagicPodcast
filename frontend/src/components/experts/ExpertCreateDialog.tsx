"use client";

// 建档对话框（#766 #768）：用户必须选定具体出场（单集 + 已确认人物）。
// 预览逐行给出单集信息、发言样本、已有档案与冲突；无有效归属时引导去逐字稿核对。

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { IconX } from "@tabler/icons-react";
import { expertApi, type AppearanceSeed, type ExpertSeedPreview } from "@/lib/api/expert";
import { getApiErrorMessage } from "@/lib/api/errorHandler";
import { episodeCopilotApi } from "@/lib/api/episodeCopilot";
import { episodeIDFromHref } from "@/lib/navigation";

interface ExpertCreateDialogProps {
  isOpen: boolean;
  onClose: () => void;
  /** 预置的出场（从单集「人物与发言」进入时携带）。 */
  initialSeeds?: AppearanceSeed[];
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
  isOpen,
  onClose,
  initialSeeds,
  entry = "single_episode",
  redirectToDetail = true,
  onCreated,
  zIndex,
}: ExpertCreateDialogProps) {
  const router = useRouter();
  const [seeds, setSeeds] = useState<AppearanceSeed[]>(initialSeeds ?? []);
  const [episodeInput, setEpisodeInput] = useState("");
  const [episodePeople, setEpisodePeople] = useState<Array<{ id: number; display_name: string; status: string; confirmed_speech: number }>>([]);
  const [episodeError, setEpisodeError] = useState<string | null>(null);
  const [episodeLoading, setEpisodeLoading] = useState(false);
  const [preview, setPreview] = useState<PreviewState>({ loading: false, previews: [], error: null });
  const [displayName, setDisplayName] = useState("");
  const [affiliation, setAffiliation] = useState("");
  const [aliasesInput, setAliasesInput] = useState("");
  const [note, setNote] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [linkMode, setLinkMode] = useState(false);
  const [existingExperts, setExistingExperts] = useState<Array<{ id: number; display_name: string; affiliation?: string }>>([]);
  const [linkTarget, setLinkTarget] = useState<number | null>(null);
  const dialogRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!isOpen) return;
    setSeeds(initialSeeds ?? []);
    setEpisodePeople([]);
    setEpisodeError(null);
    setEpisodeInput("");
    setPreview({ loading: false, previews: [], error: null });
    setDisplayName(initialSeeds && initialSeeds.length > 0 ? "" : "");
    setAffiliation("");
    setAliasesInput("");
    setNote("");
    setSubmitError(null);
    setLinkMode(false);
    setLinkTarget(null);
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    dialogRef.current?.querySelector<HTMLInputElement>("input, button")?.focus();
    return () => previous?.focus();
  }, [isOpen, initialSeeds]);

  // 已有档案列表：支持「关联到已有档案」（同人不同称呼）。
  useEffect(() => {
    if (!isOpen) return;
    let cancelled = false;
    expertApi
      .list({ limit: 200 })
      .then((data) => {
        if (!cancelled) setExistingExperts(data.items);
      })
      .catch(() => {
        /* 列表失败不阻塞建档 */
      });
    return () => {
      cancelled = true;
    };
  }, [isOpen]);

  const okSeeds = useMemo(
    () => preview.previews.filter((row) => row.ok),
    [preview.previews],
  );

  const loadPreview = useCallback(async (current: AppearanceSeed[]) => {
    if (current.length === 0) {
      setPreview({ loading: false, previews: [], error: null });
      return;
    }
    setPreview((state) => ({ ...state, loading: true, error: null }));
    try {
      const data = await expertApi.previewSeeds(current);
      setPreview({ loading: false, previews: data.previews, error: null });
    } catch (error) {
      setPreview({ loading: false, previews: [], error: getApiErrorMessage(error) });
    }
  }, []);

  useEffect(() => {
    if (!isOpen) return;
    void loadPreview(seeds);
  }, [isOpen, seeds, loadPreview]);

  // 默认展示名：第一行可建档的人物名。
  useEffect(() => {
    if (!isOpen || displayName) return;
    const first = okSeeds[0];
    if (first?.person_name) setDisplayName(first.person_name);
  }, [isOpen, okSeeds, displayName]);

  const addEpisodePeople = useCallback(async () => {
    const trimmed = episodeInput.trim();
    if (!trimmed) return;
    const episodeID = episodeIDFromHref(trimmed) ?? Number(trimmed);
    if (!episodeID || episodeID <= 0) {
      setEpisodeError("请输入单集链接或单集 ID");
      return;
    }
    setEpisodeLoading(true);
    setEpisodeError(null);
    try {
      const scope = await episodeCopilotApi.getPeople(episodeID);
      const candidates = (scope.people ?? [])
        .filter((person) => person.status === "confirmed")
        .map((person) => ({
          id: person.id,
          display_name: person.display_name,
          status: person.status,
          confirmed_speech: person.confirmed_speech_count ?? 0,
        }));
      if (candidates.length === 0) {
        setEpisodeError("该单集还没有已确认的人物，请先在逐字稿「人物与发言」核对");
      }
      setEpisodePeople(candidates);
    } catch (error) {
      setEpisodeError(getApiErrorMessage(error));
    } finally {
      setEpisodeLoading(false);
    }
  }, [episodeInput]);

  const addSeed = useCallback((episodeID: number, personID: number) => {
    setSeeds((current) => {
      if (current.some((seed) => seed.episode_id === episodeID && seed.person_id === personID)) {
        return current;
      }
      return [...current, { episode_id: episodeID, person_id: personID }];
    });
  }, []);

  const removeSeed = useCallback((episodeID: number, personID: number) => {
    setSeeds((current) =>
      current.filter((seed) => !(seed.episode_id === episodeID && seed.person_id === personID)),
    );
  }, []);

  const linkSubmit = useCallback(async () => {
    const creatable = seeds.filter((seed) =>
      preview.previews.some(
        (row) => row.ok && row.episode_id === seed.episode_id && row.person_id === seed.person_id,
      ),
    );
    if (!linkTarget || creatable.length === 0) {
      setSubmitError("请选择目标档案并至少保留一个可关联的出场");
      return;
    }
    setSubmitting(true);
    setSubmitError(null);
    try {
      const detail = await expertApi.addAppearances(linkTarget, creatable);
      onCreated?.(detail.id);
      if (redirectToDetail) {
        router.push(`/experts/${detail.id}`);
      }
      onClose();
    } catch (error) {
      setSubmitError(getApiErrorMessage(error));
    } finally {
      setSubmitting(false);
    }
  }, [seeds, preview.previews, linkTarget, redirectToDetail, router, onClose, onCreated]);

  const submit = useCallback(async () => {
    const creatable = seeds.filter((seed) =>
      preview.previews.some(
        (row) => row.ok && row.episode_id === seed.episode_id && row.person_id === seed.person_id,
      ),
    );
    if (creatable.length === 0) {
      setSubmitError("请至少选择一个有有效归属的出场");
      return;
    }
    if (!displayName.trim()) {
      setSubmitError("请填写展示名");
      return;
    }
    setSubmitting(true);
    setSubmitError(null);
    try {
      const detail = await expertApi.create({
        display_name: displayName.trim(),
        affiliation: affiliation.trim(),
        disambiguation_note: note.trim(),
        aliases: aliasesInput
          .split(/[，,、\s]+/)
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
      setSubmitError(getApiErrorMessage(error));
    } finally {
      setSubmitting(false);
    }
  }, [seeds, preview.previews, displayName, affiliation, note, aliasesInput, entry, redirectToDetail, router, onClose, onCreated]);

  if (!isOpen) return null;

  const blocked = preview.previews.filter((row) => !row.ok);

  return (
    <div
      className="editorial-modal-backdrop fixed inset-0 z-[60] flex items-center justify-center p-4"
      style={zIndex ? { zIndex } : undefined}
    >
      <div
        className="editorial-modal shadow-2xl w-full max-w-xl overflow-hidden flex flex-col expert-create-dialog"
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="expert-create-title"
        onKeyDown={(event) => {
          if (event.key === "Escape") {
            event.preventDefault();
            event.stopPropagation();
            onClose();
            return;
          }
          if (event.key === "Tab") {
            const controls = Array.from(
              event.currentTarget.querySelectorAll<HTMLElement>(
                'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex="0"]',
              ),
            ).filter((element) => element.getClientRects().length);
            const first = controls[0];
            const last = controls.at(-1);
            if (event.shiftKey && document.activeElement === first) {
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
            <span className="editorial-modal-kicker">专家库</span>
            <small id="expert-create-title">建立专家档案</small>
          </div>
          <button
            type="button"
            className="editorial-modal-close"
            aria-label="关闭"
            onClick={onClose}
          >
            <IconX aria-hidden="true" stroke={1.8} />
          </button>
        </div>

        <div className="expert-create-body">
          <p className="expert-create-hint">
            选择这位人物实际出场的单集。只有已确认归属的人物可建档；重复提交同一出场会打开已有档案，不会重复建档。
          </p>

          {seeds.length > 0 && (
            <section className="expert-create-section" aria-label="已选出场">
              <h3 className="expert-create-section-title">所选出场</h3>
              {preview.loading && <p className="expert-create-status">正在核对出场…</p>}
              {preview.error && <p role="alert" className="expert-create-error">{preview.error}</p>}
              <ul className="expert-seed-list">
                {preview.previews.map((row) => {
                  const key = `${row.episode_id}:${row.person_id}`;
                  return (
                    <li key={key} className={`expert-seed-row${row.ok ? "" : " is-blocked"}`}>
                      <div className="expert-seed-main">
                        <span className="expert-seed-episode">
                          {row.podcast_title || "未知节目"} · {row.episode_title || "未知单集"}
                        </span>
                        <span className="expert-seed-person">
                          {row.person_name || `人物 ${row.person_id}`}
                          {row.published_at ? ` · ${row.published_at}` : ""}
                        </span>
                        {row.ok ? (
                          row.samples && row.samples.length > 0 ? (
                            <blockquote className="expert-seed-sample">
                              「{row.samples[0].text.slice(0, 60)}
                              {row.samples[0].text.length > 60 ? "…" : ""}」
                            </blockquote>
                          ) : (
                            <span className="expert-seed-nospeech">该人物在本集暂无已确认发言，可建档后继续核对</span>
                          )
                        ) : (
                          <span className="expert-seed-reason">{reasonLabel(row.reason)}</span>
                        )}
                        {row.holder && (
                          <span className="expert-seed-holder">
                            已由档案「{row.holder.display_name}」关联
                          </span>
                        )}
                      </div>
                      <button
                        type="button"
                        className="editorial-quiet-action editorial-quiet-action--icon"
                        aria-label="移除该出场"
                        onClick={() => removeSeed(row.episode_id, row.person_id)}
                      >
                        <IconX aria-hidden="true" stroke={1.8} />
                      </button>
                    </li>
                  );
                })}
              </ul>
              {blocked.length > 0 && (
                <p className="expert-create-guide">
                  {blocked.length} 个出场需要先核对；只有「人物与发言」中已确认的归属可以建档。
                </p>
              )}
            </section>
          )}

          {entry === "expert_list" && (
            <section className="expert-create-section" aria-label="添加出场">
              <h3 className="expert-create-section-title">从单集添加出场</h3>
              <div className="expert-create-addrow">
                <input
                  type="text"
                  value={episodeInput}
                  onChange={(event) => setEpisodeInput(event.target.value)}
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
              {episodeError && <p role="alert" className="expert-create-error">{episodeError}</p>}
              {episodePeople.length > 0 && (
                <div className="expert-person-picker" role="group" aria-label="选择人物">
                  {episodePeople.map((person) => (
                    <button
                      key={person.id}
                      type="button"
                      className="expert-person-option"
                      onClick={() => {
                        const episodeID = episodeIDFromHref(episodeInput.trim()) ?? Number(episodeInput.trim());
                        if (episodeID) addSeed(episodeID, person.id);
                      }}
                    >
                      {person.display_name}
                      <span className="expert-person-count">{person.confirmed_speech} 段发言</span>
                    </button>
                  ))}
                </div>
              )}
            </section>
          )}

          <section className="expert-create-section" aria-label="档案资料">
            <h3 className="expert-create-section-title">档案资料</h3>
            <div className="expert-create-fields">
              <label className="expert-create-field">
                <span>展示名</span>
                <input
                  type="text"
                  value={displayName}
                  onChange={(event) => setDisplayName(event.target.value)}
                  maxLength={200}
                  className="expert-create-input"
                />
              </label>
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
                  value={aliasesInput}
                  onChange={(event) => setAliasesInput(event.target.value)}
                  className="expert-create-input"
                />
              </label>
              <label className="expert-create-field">
                <span>消歧说明</span>
                <textarea
                  value={note}
                  onChange={(event) => setNote(event.target.value)}
                  rows={2}
                  className="expert-create-input"
                />
              </label>
            </div>
          </section>

          {existingExperts.length > 0 && (
            <section className="expert-create-section" aria-label="关联已有档案">
              <div className="expert-radio-row" role="radiogroup" aria-label="建档方式">
                <label>
                  <input
                    type="radio"
                    name="expert-link-mode"
                    checked={!linkMode}
                    onChange={() => setLinkMode(false)}
                  />
                  新建档案
                </label>
                <label>
                  <input
                    type="radio"
                    name="expert-link-mode"
                    checked={linkMode}
                    onChange={() => setLinkMode(true)}
                  />
                  关联到已有档案（同人不同称呼）
                </label>
              </div>
              {linkMode && (
                <label className="expert-create-field">
                  <span>目标档案</span>
                  <select
                    value={linkTarget ?? ""}
                    onChange={(event) => setLinkTarget(event.target.value ? Number(event.target.value) : null)}
                    className="expert-create-input"
                  >
                    <option value="">选择档案…</option>
                    {existingExperts.map((expert) => (
                      <option key={expert.id} value={expert.id}>
                        {expert.display_name}
                        {expert.affiliation ? `（${expert.affiliation}）` : ""}
                      </option>
                    ))}
                  </select>
                </label>
              )}
            </section>
          )}

          {submitError && <p role="alert" className="expert-create-error">{submitError}</p>}
        </div>

        <div className="editorial-modal-footer">
          <button type="button" className="editorial-btn editorial-btn--ghost" onClick={onClose}>
            取消
          </button>
          {linkMode ? (
            <button
              type="button"
              className="editorial-btn editorial-btn--primary"
              onClick={() => void linkSubmit()}
              disabled={submitting || okSeeds.length === 0 || !linkTarget}
            >
              {submitting ? "关联中…" : `关联出场（${okSeeds.length} 个）`}
            </button>
          ) : (
            <button
              type="button"
              className="editorial-btn editorial-btn--primary"
              onClick={() => void submit()}
              disabled={submitting || okSeeds.length === 0 || !displayName.trim()}
            >
              {submitting ? "建立中…" : `建立档案（${okSeeds.length} 个出场）`}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
