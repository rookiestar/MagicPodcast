'use client'

import ReportCoverage, { isOlderPublication } from "@/components/reports/ReportCoverage";
import { useState, useEffect, useCallback, useRef, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { acquireDocumentScrollLock } from '@/lib/documentScrollLock'
import { IconAlertTriangle, IconDownload, IconRefresh, IconX } from '@tabler/icons-react'
import { api } from '@/lib/api/client'
import { workflowApi } from '@/lib/api'
import { requestTypedConfirmation } from '@/lib/confirmation'
import { toast } from '@/lib/toast'
import EditorialTitle from '@/components/layout/EditorialTitle'
import ReportReadingContent from '@/components/reports/ReportReadingContent'
import ReportStatsLine from '@/components/reports/ReportStatsLine'
import { stripReportSystemMetadata, type ReportStats } from '@/lib/reportStats'

interface ReportModalProps {
  isOpen: boolean
  onClose: () => void
  jobId: number
  jobStatus: string
  returnFocusRef?: RefObject<HTMLButtonElement>
}

interface Report {
  structured_episodes?: {episode_id: number; episode_title: string}[]
  coverage?: import("@/components/reports/ReportCoverage").Coverage;
  id: number
  job_id: number
  title: string
  content: string
  summary: string
  episodes_count: number
  podcasts_count: number
  generated_at: string
  format: string
  file_size: number
  llm_summary?: string
  llm_model_used?: string
  llm_tokens_used?: number
  llm_error?: string
  report_stats?: ReportStats
}

export default function ReportModal({ isOpen, onClose, jobId, jobStatus, returnFocusRef }: ReportModalProps) {
  const requestSequence = useRef(0)
  const closeRef = useRef<HTMLButtonElement>(null)
  const [report, setReport] = useState<Report | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [regenerating, setRegenerating] = useState(false)

  const fetchReport = useCallback(async () => {
    const sequence=++requestSequence.current
    try {
      setLoading(true)
      setError(null)
      const response = await api.get<{ success: boolean; data: Report }>(`/api/v1/jobs/${jobId}/report`)
      if(requestSequence.current===sequence) setReport(response.data.data)
    } catch (err) {
      if(requestSequence.current!==sequence) return
      const status=(err as {response?:{status?:number}})?.response?.status
      const errorMsg = status===404 ? "该执行的报告不存在。" : "报告读取失败，请重试。"
      setError(errorMsg)
      console.error('Failed to fetch report:', err)
    } finally {
      if(requestSequence.current===sequence) setLoading(false)
    }
  }, [jobId])

  useEffect(() => {
    if (isOpen && jobId) { setReport(null); void fetchReport() }
    const sequence=requestSequence
    return ()=>{sequence.current++}
  }, [fetchReport, isOpen, jobId])
  const trackUpdates = Boolean(report?.coverage)
  useEffect(() => {
    if (!isOpen || !jobId || !trackUpdates) return
    const refresh = async () => {
      if (document.hidden) return
      const sequence = ++requestSequence.current
      try {
        const { data } = await api.get<{ success: boolean; data: Report }>(`/api/v1/jobs/${jobId}/report`)
        if (sequence !== requestSequence.current || !data.success || data.data.job_id !== jobId) return
        setReport(previous => {
          if (previous?.id !== data.data.id || isOlderPublication(data.data.coverage, previous.coverage)) return previous
          return data.data
        })
      } catch {
        // A background failure must leave the readable version in place.
      }
    }
    const timer = window.setInterval(refresh, 30000)
    document.addEventListener("visibilitychange", refresh)
    return () => {
      window.clearInterval(timer)
      document.removeEventListener("visibilitychange", refresh)
    }
  }, [isOpen, jobId, trackUpdates])

  useEffect(() => {
    if (!isOpen) return
    const unlock = acquireDocumentScrollLock({ lockDocumentElement: true })
    // Direct links and touch activation can open without a focused trigger.
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null
    const trigger = returnFocusRef?.current
    closeRef.current?.focus({ preventScroll: true })
    return () => {
      unlock()
      const target = trigger?.isConnected ? trigger : previous
      target?.focus({ preventScroll: true })
    }
  }, [isOpen, returnFocusRef])

  // Retrying removes its focused button; restore keyboard access after loading.
  useEffect(() => {
    if (isOpen && !loading && document.activeElement === document.body) {
      closeRef.current?.focus()
    }
  }, [isOpen, loading])

  const regenerateLLMSummary = async () => {
    if (!report || regenerating) return

    const confirmationText = requestTypedConfirmation({
      action: "重新生成 LLM 摘要",
      impact: `会重新处理报告“${report.title}”并覆盖当前摘要，可能产生 LLM 费用。`,
      phrase: `REGENERATE LLM ${jobId}`,
    });
    if (!confirmationText) return

    try {
      setRegenerating(true)
      const nextReport = await workflowApi.regenerateLLMSummary(jobId, confirmationText)
      setReport(nextReport)
      toast.success('AI摘要重新生成成功！')
    } catch (err) {
      const errorMsg = err instanceof Error ? err.message : 'Unknown error'
      toast.error(`重新生成失败: ${errorMsg}`)
      console.error('Failed to regenerate LLM summary:', err)
    } finally {
      setRegenerating(false)
    }
  }

  if (!isOpen || typeof document === "undefined") return null

  return createPortal(
    <div className="report-modal wf-editorial fixed inset-0 z-[60] flex items-center justify-center p-0 sm:p-4 bg-black/50">
      <div
        className="bg-white dark:bg-slate-800 rounded-none sm:rounded-lg shadow-xl w-full sm:max-w-4xl self-stretch sm:self-auto max-h-[calc(100dvh-1rem)] sm:max-h-[90vh] overflow-hidden flex flex-col m-0 sm:m-2"
        role="dialog"
        onKeyDown={(event)=>{
          if(event.key==="Escape"){event.preventDefault();event.stopPropagation();onClose()}
          if(event.key==="Tab"){
            const controls=Array.from(event.currentTarget.querySelectorAll<HTMLElement>('button:not([disabled]),a[href]')).filter(e=>e.getClientRects().length)
            const first=controls[0],last=controls.at(-1)
            if(event.shiftKey&&document.activeElement===first){event.preventDefault();last?.focus()}
            else if(!event.shiftKey&&document.activeElement===last){event.preventDefault();first?.focus()}
          }
        }}
        aria-modal="true"
        aria-labelledby="report-modal-title"
      >
        {/* Header */}
        <div className="report-modal-header flex items-center justify-between border-b border-slate-200 dark:border-slate-700">
          <div className="report-modal-heading">
            <div className="report-modal-title-row">
              <span className="editorial-modal-kicker">工作流报告</span>
              <EditorialTitle as="h2" id="report-modal-title" className="text-xl font-semibold text-slate-900 dark:text-slate-50">
                执行报告
              </EditorialTitle>
            </div>
            {report && (
              <>
                <p className="report-modal-generated-at">
                  {new Date(report.generated_at).toLocaleString('zh-CN')}
                </p>
                {!["pending","uncertain","review","failed"].includes(report.coverage?.summary ?? "") && (
                  <ReportStatsLine stats={report.report_stats} />
                )}
              <ReportCoverage value={report.coverage} />
              </>
            )}
          </div>
          <button
            ref={closeRef} onClick={onClose}
            className="editorial-modal-close"
            aria-label="关闭"
          >
            <IconX aria-hidden="true" stroke={1.8} />
          </button>
        </div>

        {/* Content */}
        <div className="flex-1 overflow-y-auto p-6">
          {loading ? (
            <div className="flex items-center justify-center py-12">
              <div className="text-center">
                <div className="inline-block animate-spin rounded-full h-8 w-8 border-b-2 border-blue-600 mb-3"></div>
                <p className="text-sm text-slate-600 dark:text-slate-400">
                  {jobStatus === 'running' ? '任务执行中，报告生成中...' : '加载报告中...'}
                </p>
              </div>
            </div>
          ) : error ? (
            <div className="bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-800 rounded-lg p-6">
              <div className="flex items-start gap-3">
                <IconAlertTriangle className="w-5 h-5 text-red-600 dark:text-red-400 mt-0.5" aria-hidden="true" stroke={1.8} />
                <div className="flex-1">
                  <h3 className="text-red-800 dark:text-red-200 font-semibold mb-1">报告加载失败</h3>
                  <p className="text-sm text-red-600 dark:text-red-400 mb-2">{error}</p>
                  <p className="text-xs text-red-500 dark:text-red-500">
                    可能原因：报告尚未生成、任务执行中，或报告生成失败
                  </p>
                  <button
                    onClick={fetchReport}
                    className="mt-3 px-3 py-1.5 bg-red-600 hover:bg-red-700 text-white text-sm rounded-md transition-colors"
                  >
                    重试
                  </button>
                </div>
              </div>
            </div>
          ) : report ? (
            <>
              {report.llm_error &&
                report.coverage?.summary !== "uncertain" && report.coverage?.summary !== "pending" &&
                report.report_stats?.ai_status !== "disabled" &&
                report.report_stats?.ai_status !== "not_needed" && (
                <div className="mb-4 bg-amber-50 dark:bg-amber-900/20 border border-amber-200 dark:border-amber-800 rounded-lg p-4">
                  <div className="flex items-start gap-3">
                    <IconAlertTriangle className="w-5 h-5 text-amber-600 dark:text-amber-400 flex-shrink-0 mt-0.5" aria-hidden="true" stroke={1.8} />
                    <div className="flex-1">
                      <h4 className="text-amber-800 dark:text-amber-200 font-semibold mb-1">
                        {report.report_stats?.ai_status === "incomplete"
                          ? "AI摘要不完整"
                          : report.report_stats?.ai_status === "generated"
                            ? "重新生成失败，已保留原摘要"
                            : "AI摘要未生成"}
                      </h4>
                      <p className="text-sm text-amber-700 dark:text-amber-300 font-mono">{report.llm_error}</p>
                      <p className="text-xs text-amber-600 dark:text-amber-400 mt-1">
                        单集详情仍可阅读。
                      </p>
                      <button
                        onClick={regenerateLLMSummary}
                        disabled={regenerating}
                        className={`mt-3 px-4 py-2 bg-white dark:bg-slate-700 border border-slate-300 dark:border-slate-600 disabled:opacity-50 disabled:cursor-not-allowed text-slate-700 dark:text-slate-300 text-sm rounded transition-all flex items-center gap-2 ${
                          regenerating
                            ? ""
                            : "hover:bg-slate-50 dark:hover:bg-slate-800"
                        }`}
                      >
                        {regenerating ? (
                          <>
                            <div className="inline-block animate-spin rounded-full h-4 w-4 border-b-2 border-slate-400"></div>
                            <span>重新生成中...</span>
                          </>
                        ) : (
                          <>
                            <IconRefresh className="w-4 h-4 text-slate-500" aria-hidden="true" stroke={1.8} />
                            <span>重新生成摘要</span>
                          </>
                        )}
                      </button>
                    </div>
                  </div>
                </div>
              )}
              {report.coverage && report.structured_episodes?.length ? (
                <details className="mb-4 text-sm">
                  <summary className="cursor-pointer">查看收录的 {report.structured_episodes.length} 集</summary>
                  <ul>{report.structured_episodes.map((ep) => (
                    <li key={ep.episode_id} className="py-1"><a className="underline" href={`/episodes/${ep.episode_id}`}>{ep.episode_title}</a></li>
                  ))}</ul>
                </details>
              ) : null}
              <ReportReadingContent key={report.id} id={report.id} content={stripReportSystemMetadata(report.content)} />
            </>
          ) : null}
        </div>

        {/* Footer */}
        <div className="report-modal-footer flex items-center justify-between p-4 border-t border-slate-200 dark:border-slate-700 bg-slate-50 dark:bg-slate-900">
          {report && (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-slate-600 dark:text-slate-400">
              <span className="font-medium">{(report.file_size / 1024).toFixed(1)} KB</span>
            </div>
          )}
          <div className="flex gap-2">
            {report && (
              <button
                onClick={() => {
                  const blob = new Blob([report.content], { type: 'text/markdown' })
                  const url = URL.createObjectURL(blob)
                  const a = document.createElement('a')
                  a.href = url
                  a.download = `report-${report.job_id}-${new Date(report.generated_at).toISOString().slice(0, 10)}.md`
                  document.body.appendChild(a)
                  a.click()
                  document.body.removeChild(a)
                  URL.revokeObjectURL(url)
                }}
                className="editorial-btn editorial-btn--primary"
              >
                <IconDownload className="w-4 h-4" aria-hidden="true" stroke={1.8} />
                下载 Markdown
              </button>
            )}
            <button
              onClick={onClose}
              className="px-4 py-2 bg-white dark:bg-slate-700 hover:bg-slate-50 dark:hover:bg-slate-600 text-slate-700 dark:text-slate-300 border border-slate-300 dark:border-slate-600 rounded-lg text-sm font-medium transition-colors"
            >
              关闭
            </button>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
