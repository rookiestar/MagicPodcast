// 节目历史同步任务状态（与后端 podcast_history_sync_tasks 契约一致）
export type PodcastHistorySyncStatus =
  | "pending"
  | "queued"
  | "running"
  | "completed"
  | "partial"
  | "failed";

// 节目历史同步任务（完整契约，任务查询端点返回）
export interface PodcastHistorySyncTask {
  id: number;
  podcast_id: number;
  trigger: "workflow" | "manual";
  status: PodcastHistorySyncStatus;
  attempts: number;
  next_retry_at?: string | null;
  total_known?: number | null;
  processed_count: number;
  created_count: number;
  updated_count: number;
  failed_count: number;
  error_message?: string;
  source_note?: string;
  started_at?: string | null;
  finished_at?: string | null;
  created_at?: string;
  updated_at?: string;
}

// 嵌入节目响应的历史同步状态摘要
export interface PodcastHistorySyncSummary {
  next_retry_at?: string | null;
  task_id: number;
  status: PodcastHistorySyncStatus;
  trigger: "workflow" | "manual";
  processed_count: number;
  total_known?: number | null;
  created_count: number;
  updated_count: number;
  failed_count: number;
  error_message?: string;
  source_note?: string;
  started_at?: string | null;
  finished_at?: string | null;
}

// Podcast 类型定义
export interface Podcast {
  id: number;
  xyz_id: string;
  title: string;
  description: string;
  author: string;
  cover_url: string;
  custom_cover_url?: string; // 自定义封面URL（优先使用，不会被同步覆盖）
  feed_url?: string;
  episode_count: number;
  newest_episode_date: string | null;
  created_at: string;
  added_date?: string;
  is_subscribed: boolean;
  is_dead: boolean;
  external_episode_count?: number; // 源站总集数快照，0/缺省=未知
  my_rate?: number;
  notes?: string;
  data_source?: string;
  history_sync?: PodcastHistorySyncSummary | null;

  // 🆕 PodcastIndex 新增字段（可选）
  link?: string; // 播客网站链接
  newest_enclosure_url?: string; // 最新单集音频URL
  newest_enclosure_duration?: number; // 最新单集时长（秒）
  last_update?: string; // Feed最后更新时间
  oldest_episode_date?: string; // 最旧单集发布日期
  popularity_score?: number; // 受欢迎程度 (0-10)
  priority?: number; // 抓取优先级 (0-10, -1=暂停)
  update_frequency?: number; // 更新频率 (0-10)

  tags?: Tag[];
}

// API 响应类型
export interface ApiResponse<T> {
  success: boolean;
  data?: T;
  error?: {
    code: string;
    message: string;
  };
}

// Episode 类型定义
export interface Episode {
  queue_state?: import("./consumption").ConsumptionQueue | null;
  id: number;
  guid: string;
  podcast_id: number;
  episode_no: string;
  title: string;
  medium_url: string;
  show_notes: string;
  has_show_notes?: boolean;
  published_date: string;
  duration: number; // 音频时长（秒）
  link: string; // 单集网页链接
  image_url: string; // 单集封面图URL
  enclosure_type: string; // 音频MIME类型
  enclosure_length: number; // 音频文件大小（字节）
  my_rate: number;
  notes: string;
  video_availability?: "unknown" | "unavailable" | "available";
}

// Tag 类型定义
export interface Tag {
  id: number;
  name: string;
  color: string;
  podcast_count?: number;
}

// 搜索相关类型定义
export interface MatchedField {
  field: string;
  score: number;
  snippet: string;
}

export interface PodcastSearchResult {
  id: number;
  title: string;
  author: string;
  description: string;
  cover_url: string;
  custom_cover_url?: string;
  episode_count: number;
  newest_episode_date: string;
  relevance_score: number;
  matched_fields?: MatchedField[]; // 改为可选
  tags?: Tag[];
}

export interface EpisodeSearchResult {
  id: number;
  podcast_id: number;
  podcast_title: string;
  podcast_cover_url: string;
  title: string;
  show_notes: string;
  published_date: string | null;
  duration: number;
  relevance_score: number;
  matched_fields?: MatchedField[]; // 改为可选
}

interface SearchPagination {
  page: number;
  page_size: number;
  total: number;
  total_pages: number;
}

export interface SearchData {
  podcasts: PodcastSearchResult[];
  episodes: EpisodeSearchResult[];
  pagination: {
    podcasts: SearchPagination;
    episodes: SearchPagination;
  };
}

// Workflow 相关类型定义
export type WorkflowScopeType =
  | "specific_podcasts"
  | "all_subscribed"
  | "custom_sources";

// 工作流排序类型
export type WorkflowSortByType = "updated" | "execution";

type JobStatus =
  | "pending"
  | "running"
  | "finalizing"
  | "completed"
  | "partial"
  | "failed"
  | "cancelled";

type ExecutionStatus =
  | "pending"
  | "running"
  | "success"
  | "failed"
  | "skipped";

export interface ScopeConfig {
  podcast_ids?: number[]; // 指定节目的ID列表
  custom_urls?: string[]; // 自定义RSS源URL列表
}

export interface RulesConfig {
  time_range?: number; // 时间范围（天），0表示不限制，-1表示"自上次更新"
  time_range_mode?: string; // "days" | "since_last_update" | "all_time"
  min_duration?: number; // 最小时长（秒），0表示不限制
  max_results?: number; // 最大结果数，0表示不限制
  keywords?: string; // 关键词过滤（逗号分隔）
  exclude_words?: string; // 排除词（逗号分隔）

  // LLM智能摘要配置
  llm_enabled?: boolean; // 是否启用LLM摘要
  llm_max_episodes?: number; // 单次摘要最大单集数（默认20）
  llm_model?: string; // 模型名称（可选，覆盖默认配置）
  llm_temperature?: number; // 温度参数（0.0-1.0，默认0.7）
  llm_max_tokens?: number; // 最大生成token数；留空使用服务端LLM配置
  llm_user_prompt?: string; // 用户提示词模板（可选，留空使用默认）
}

export type HomepageReportType = "daily" | "weekly" | "custom";

export interface ReportEpisode {
  episode_id: number;
  order: number;
  podcast_id: number;
  podcast_title: string;
  podcast_cover_url?: string;
  episode_title: string;
  episode_no?: string;
  duration?: number;
  published_date?: string;
  image_url?: string;
  link?: string;
  excerpt?: string;
}

export interface Report {
  coverage?: import("@/components/reports/ReportCoverage").Coverage;
  id: number;
  job_id: number;
  title: string;
  content: string;
  summary: string;
  episodes_count: number;
  podcasts_count: number;
  matched_count: number; // 新增：匹配的单集数
  time_range_start: string; // 新增：时间范围起始
  time_range_end: string; // 新增：时间范围结束
  time_range_mode: string; // 新增：触发模式（daily | manual）
  generated_at: string;
  format: string;
  file_size: number;
  publish_to_homepage?: boolean;
  report_type?: string;
  workflow_name?: string;
  structured_episodes?: ReportEpisode[];

  // LLM相关字段
  llm_summary?: string; // LLM生成的摘要
  llm_model_used?: string; // 使用的模型名称
  llm_tokens_used?: number; // 使用的token数量
  llm_error?: string; // LLM错误信息（如果生成失败）
  report_stats?: import("@/lib/reportStats").ReportStats;
}

/** 列表页「最近七次执行」条的单条摘要（#698，view=summary 附带，新→旧）。 */
export interface WorkflowRecentRun {
  id: number;
  status: JobStatus;
  created_at: string;
  triggered_by: string;
  error_count: number;
}

export interface Workflow {
  id: number;
  name: string;
  description: string;
  schedule: string; // cron表达式
  scope_type: WorkflowScopeType;
  scope_config: ScopeConfig;
  rules_config: RulesConfig;
  is_enabled: boolean;
  publish_to_homepage?: boolean;
  report_type?: string;
  created_at: string;
  updated_at: string;
  last_job?: Job;
  stats?: WorkflowStats;
  /** 最近至多 7 次执行摘要（新→旧）；无记录时缺省，读取失败时缺省并伴随列表级 recent_runs_error。 */
  recent_runs?: WorkflowRecentRun[];
}

interface WorkflowStats {
  total_jobs: number;
  total_episodes: number;
  podcast_count: number;
  last_execution?: string;
  next_execution?: string;
}

export interface Job {
  coverage?: import("@/components/reports/ReportCoverage").Coverage;
  timing?: Partial<Record<"fetch" | "store" | "report" | "summary" | "mail", number>> & {
    mail_status?: "unconfirmed" | "accepted" | "rejected" | "not_sent";
  };
  id: number;
  workflow_id: number;
  status: JobStatus;
  start_time?: string;
  end_time?: string;
  podcasts_processed: number;
  episodes_found: number;
  episodes_created: number;
  episodes_matched: number;
  error_count: number;
  triggered_by: string; // 'cron' | 'manual'
  created_at: string;
  duration?: number; // 执行时长（毫秒）
  compensation_of_job_id?: number;
  compensated_by_job_id?: number;
  can_compensate?: boolean;
  executions?: JobExecution[];
  feed_attempts?: FeedAttempt[];
  root_cause_summary?: RootCauseSummary;
  batch_remaining_ms?: number;

  // LLM相关字段
  llm_summary?: string; // LLM生成的摘要
  llm_model_used?: string; // 使用的模型名称
  llm_tokens_used?: number; // 使用的token数量
  llm_error?: string; // LLM错误信息（如果生成失败）
}

interface FeedAttempt {
  id: number;
  job_id: number;
  podcast_id?: number;
  attempt_no: number;
  source_type: string;
  attempted_at: string;
  http_status?: number | null;
  error_category: string;
  error_category_label: string;
  failure_phase?: string;
  connect_ms?: number;
  first_byte_ms?: number;
  queue_ms?: number;
  spacing_ms?: number;
  request_ms?: number;
  retry_wait_ms?: number;
  retry_decision?: string;
  identity_verification: string;
  target_domain: string;
  source_url: string;
  is_final_result: boolean;
  derived_policy: boolean;
}

interface RootCauseSummary {
	total_feeds: number;
	attempted_feeds: number;
	unattempted_feeds: number;
	primary_successes: number;
  alternative_successes: number;
  final_successes: number;
  final_failures: number;
  upstream_root_causes: Record<string, number>;
  derived_policy_actions: Record<string, number>;
  user_labels: Record<string, string>;
}

interface JobExecution {
  id: number;
  job_id: number;
  podcast_id?: number;
  podcast_title?: string;
  podcast_feed_url?: string;
  status: ExecutionStatus;
  episodes_found: number;
  episodes_created: number;
  episodes_matched: number;
  error_message?: string;
  log_info?: string;
  processing_time: number; // 毫秒
  created_at: string;
  feed_http_status?: number | null;
  feed_error_category: string;
  feed_target_domain: string;
  feed_response_time_ms: number;
  feed_retry_after?: string;
  feed_etag?: string;
  feed_last_modified?: string;
  feed_cache_control?: string;
  feed_expires?: string;
  feed_age?: string;
  feed_response_bytes: number;
  feed_source_type: string;
  feed_source_url: string;
  feed_identity_verification: string;
  feed_cache_status: string;
  feed_freshness: string;
  feed_egress_id: string;
  feed_snapshot_retrieved_at?: string;
  feed_circuit_state: string;
}

export interface WorkflowRequest {
  name: string;
  description?: string;
  schedule: string;
  scope_type: WorkflowScopeType;
  scope_config: ScopeConfig;
  rules_config: RulesConfig;
  is_enabled: boolean;
  publish_to_homepage?: boolean;
  report_type?: string;
  confirmation_text?: string;
}

export interface WorkflowsResponse {
  workflows: Workflow[];
  pagination: {
    page: number;
    page_size: number;
    total: number;
    total_pages: number;
  };
  /** 批量读取最近执行失败时为 true：列表仍可用，bars 区局部展示错误并重试（#698）。 */
  recent_runs_error?: boolean;
}

export interface JobsResponse {
  jobs: Job[];
  pagination: {
    page: number;
    page_size: number;
    total: number;
    total_pages: number;
  };
}
