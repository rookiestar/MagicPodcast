"use client";

import styles from "./page.module.css";
import {
  checks,
  optionName,
  options,
  usd,
  type Snapshot,
} from "./model";

// 试点授权：与校准完全分开。五项条件逐项确认 + 双通道实测档位。
// 先标准后 Fast（撤销标准连带清除对应 Fast）；后台仅标准；本期启用后不可追加。
// 费用未决（Pending/Held）时禁用启用按钮。
export default function PilotApproval({
  confirmed,
  selected,
  busy,
  stopping,
  editing,
  grant,
  blocked,
  stopped,
  pilot,
  configured,
  expired,
  onConfirm,
  onSelect,
  onApprove,
}: {
  confirmed: Record<string, boolean>;
  selected: string[];
  busy: "read" | "approve" | "calibrate" | null;
  stopping: boolean;
  editing: boolean;
  grant: Snapshot | null;
  blocked: boolean;
  stopped: boolean;
  pilot: boolean;
  configured: boolean;
  expired: boolean;
  onConfirm: (next: Record<string, boolean>) => void;
  onSelect: (next: string[]) => void;
  onApprove: () => void;
}) {
  const eligible =
    !!grant &&
    !pilot &&
    !stopped &&
    !blocked &&
    !expired &&
    configured &&
    grant.Available > 0 &&
    grant.PilotUsed < 3000000;
  if (!eligible) return null;
  const undecided = !!grant && (grant.Pending > 0 || grant.Held > 0);
  const allConfirmed = Object.keys(checks).every((k) => confirmed[k]);
  return (
    <section className={styles.approval} aria-label="启用本期试点">
      <h4 className={styles.approvalTitle}>启用本期试点</h4>
      <p>
        请逐项确认。系统无法自动核实官方账户设置。仅勾选已经通过 API
        和订阅实测的组合；未勾选的档位保留旧方案。本期启用后不可追加。
      </p>
      <ul className={styles.checkList}>
        {Object.entries(checks).map(([id, label]) => (
          <li key={id}>
            <label className={styles.checkRow}>
              <input
                type="checkbox"
                checked={!!confirmed[id]}
                disabled={!!busy || stopping}
                onChange={(e) =>
                  onConfirm({ ...confirmed, [id]: e.target.checked })
                }
              />
              <span>{label}</span>
            </label>
          </li>
        ))}
      </ul>
      <h5 className={styles.approvalSub}>已通过双通道验证的档位</h5>
      <p>
        先选标准，再选 Fast；撤销标准会连带清除对应 Fast。后台任务仅使用标准速度。
      </p>
      <ul className={styles.profileList}>
        {options.map((id) => (
          <li key={id}>
            <label className={styles.checkRow}>
              <input
                type="checkbox"
                checked={selected.includes(id)}
                disabled={
                  !!busy ||
                  stopping ||
                  (id.endsWith("-fast") &&
                    !selected.includes(id.slice(0, -5)))
                }
                onChange={(e) =>
                  onSelect(
                    e.target.checked
                      ? [...selected, id]
                      : selected.filter(
                          (v) => v !== id && v !== id + "-fast",
                        ),
                  )
                }
              />
              <span>{optionName(id)}</span>
            </label>
          </li>
        ))}
      </ul>
      {undecided && (
        <p className={styles.warnLine}>
          存在待核账或在途费用（待核账 {usd(grant.Pending)} / 在途{" "}
          {usd(grant.Held)}）。费用未决期间无法启用试点，请先核账。
        </p>
      )}
      <button
        className="editorial-btn editorial-btn--primary"
        type="button"
        disabled={
          !selected.length ||
          !!busy ||
          stopping ||
          editing ||
          undecided ||
          !allConfirmed
        }
        onClick={(e) => {
          if (e.isTrusted) onApprove();
        }}
      >
        {busy === "approve" ? "正在核对…" : "启用 $3 试点"}
      </button>
      {!allConfirmed && (
        <small className={styles.surfaceNote}>
          勾选全部五项条件并至少选择一个档位后才能启用。
        </small>
      )}
    </section>
  );
}
