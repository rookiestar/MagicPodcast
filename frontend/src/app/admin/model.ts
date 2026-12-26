// OpenAI 赠额页共享类型、文案与格式化助手。
// 仅本页使用；金额为微美元（百万分之一美元），时间戳为 Unix 毫秒。

export const names = {
  identity: "人物识别",
  synthesis: "长节目提炼",
  episode: "单集助手",
  persona: "跨集人物问答",
} as const;

export type EntryName = keyof typeof names;

export const profiles: Record<string, string> = {
  quick: "快速",
  balanced: "均衡",
  deep: "深度",
  identity: "人物识别",
  synthesis: "长节目提炼",
};

export const options = Object.keys(profiles).flatMap((id) =>
  ["identity", "synthesis"].includes(id) ? [id] : [id, id + "-fast"],
);

export const optionName = (id: string) =>
  (profiles[id.replace(/-fast$/, "")] ?? "未知档位") +
  (id.endsWith("-fast") ? " Fast" : " 标准");

export type Speed = {
  Entry: EntryName;
  Profile: string;
  Channel: string;
  Fast: boolean;
  Actual: string;
  Attempts: number;
};
export type EntryRow = {
  Entry: EntryName;
  Restricted: boolean;
  API: number;
  Subscription: number;
  Switched: number;
  Cost: number;
  Pending: number;
};
// #712 T2：按功能聚合的真实 API token 消耗（服务端从已结算回执汇总）。
export type UsageState = "none" | "full" | "partial" | "missing";
export type UsageRow = {
  Entry: EntryName;
  Tokens: number;
  State: UsageState;
};
// 页面展示顺序与方案 A 原型一致：单集助手、长节目提炼、人物识别、跨集人物问答。
export const usageOrder: EntryName[] = [
  "episode",
  "synthesis",
  "identity",
  "persona",
];
// 各功能可用的档位：quick/balanced/deep 供单集助手与跨集问答，
// identity/synthesis 为对应功能的专用档位（服务端路由同款映射）。
export const entryProfiles: Record<EntryName, string[]> = {
  episode: ["quick", "balanced", "deep"],
  persona: ["quick", "balanced", "deep"],
  identity: ["identity"],
  synthesis: ["synthesis"],
};
export const thousands = (value: number) => value.toLocaleString("en-US");
export type Snapshot = {
  Observed: number;
  Expires: number;
  Remaining: number;
  Initial: number;
  BudgetPercent: number;
  Ceiling: number;
  Available: number;
  Pending: number;
  Held: number;
  Settled: number;
  PilotUsed: number;
  Derived: boolean;
  Manual: boolean;
  Warning: boolean;
  Frozen: boolean;
  Expired: boolean;
  Stale: boolean;
};

export const defaultPercent = "99";
export const validPercent = (value: string) => /^(100|[1-9]?[0-9])$/.test(value);

export const date = (ms: number) =>
  new Date(ms).toLocaleString("zh-CN", {
    hour12: false,
    timeZoneName: "short",
  });

// 额度总览的两段式读数：大号日期 + 小号时间（设备本地时区）。
const pad = (value: number) => String(value).padStart(2, "0");
export const dayLabel = (ms: number) => {
  const d = new Date(ms);
  return `${d.getFullYear()}/${pad(d.getMonth() + 1)}/${pad(d.getDate())}`;
};
export const timeLabel = (ms: number) => {
  const d = new Date(ms);
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
};
// 短戳（如「12/19 09:30」）用于「……更新」这类次要信息。
export const stampLabel = (ms: number) =>
  `${dayLabel(ms).slice(5)} ${timeLabel(ms)}`;

export const timeZoneLabel = () => {
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const offset = -new Date().getTimezoneOffset() / 60;
  const sign = offset >= 0 ? "+" : "−";
  const hours = Math.abs(offset);
  const gh = Math.floor(hours);
  const gm = Math.round((hours - gh) * 60);
  return `${zone}（GMT${sign}${gm ? `${gh}:${String(gm).padStart(2, "0")}` : gh}）`;
};

export const shortZone = (ms: number) =>
  Intl.DateTimeFormat().resolvedOptions().timeZone === "Asia/Shanghai"
    ? "北京时间"
    : new Intl.DateTimeFormat("zh-CN", { timeZoneName: "shortOffset" })
        .formatToParts(ms).find((part) => part.type === "timeZoneName")?.value ?? timeZoneLabel();

const currency = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
  maximumFractionDigits: 6,
});
export const usd = (value: number) => currency.format(value / 1e6);

export const listCost = (value: number) =>
  value > 0 && value < 10000 ? usd(value) : usd(Math.round(value / 10000) * 10000);

export const checks = {
  Exclusive: "已核对赠额组织和专用项目，赠额没有其他使用方",
  NoPaid: "已关闭自动充值，无购买余额或其他付费结算途径",
  Limits: "已核对项目与密钥的强制限额，确认与本期预算匹配（仅提醒无效）",
  PlanOnly: "Codex 仅使用订阅额度，未开启额外付费",
  AcceptRisk: "接受限额生效延迟可能产生的额外费用，允许上述入口使用 API",
};

export const errors: Record<string, string> = {
  confirmation: "请逐项核对试点条件。",
  not_ready: "未能启用，请刷新账本并核对密钥、预算及停用状态。",
  unconfigured: "服务器尚未配置管理口令或项目归属。",
  forbidden: "管理口令无效，请使用 MagicPodcast 的专用管理口令。",
  invalid: "请检查美元余额和到期时间，余额最多保留六位小数。",
  unverified: "本期内不能增加余额或更改到期时间。原账目已保留。",
  ledger: "账本暂时不可用，请检查数据库状态。",
  busy: "已有管理员正在校准，请稍后查看项目账本。",
};

export const amountValid = (amount: string) =>
  /^(0|[1-9][0-9]{0,7})(\.[0-9]{1,6})?$/.test(amount);
