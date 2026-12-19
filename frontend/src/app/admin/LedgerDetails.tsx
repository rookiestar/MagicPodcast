"use client";

import styles from "./page.module.css";
import { date, usd, type Snapshot } from "./model";

// 账目明细：区分项目上限、试点累计占用、已结算/在途/待核账，
// 并标明手填未经官方核验、到期与最近校准时间。
export default function LedgerDetails({
  grant,
  blocked,
  expired,
}: {
  grant: Snapshot | null;
  blocked: boolean;
  expired: boolean;
}) {
  return (
    <dl className={styles.ledger}>
      <div>
        <dt>到期时间</dt>
        <dd>{grant ? date(grant.Expires) : "—"}</dd>
      </div>
      <div>
        <dt>上次成功校准</dt>
        <dd>{grant ? date(grant.Observed) : "—"}</dd>
      </div>
      <div>
        <dt>数据来源</dt>
        <dd>
          {grant
            ? grant.Manual
              ? "手动填写 · 未经官方核验"
              : grant.Derived
                ? "官方赠额 · 发放减已用"
                : "官方赠额 · 单笔剩余"
            : "—"}
        </dd>
      </div>
      {grant && (
        <>
          <div>
            <dt>本期项目上限</dt>
            <dd>{usd(grant.Ceiling)}</dd>
          </div>
          {!expired && (
            <>
              <div>
                <dt>已结算 / 在途 / 待核账</dt>
                <dd>
                  {[grant.Settled, grant.Held, grant.Pending].map(usd).join(" / ")}
                </dd>
              </div>
              <div>
                <dt>试点累计占用</dt>
                <dd>{usd(grant.PilotUsed)} / $3.00</dd>
              </div>
            </>
          )}
        </>
      )}
    </dl>
  );
}
