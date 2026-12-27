#!/usr/bin/env bash
# 复现同一测试进程中的顺序依赖和并发问题。
set -euo pipefail

seed=${1:-834}
rounds=${2:-3}
scope=${3:-all}
if [[ ! $seed =~ ^[1-9][0-9]{0,8}$ || ! $rounds =~ ^[1-9][0-9]?$ ]]; then
  echo "用法: $0 [正整数种子，最多九位] [轮数 1-99] [all|isolation|race]" >&2
  exit 2
fi
case "$scope" in
  all|isolation|race) ;;
  *) echo "未知检查范围，请选择 all、isolation 或 race" >&2; exit 2 ;;
esac

cd "$(dirname "$0")/../backend"
run_suite() {
  local suite=$1
  shift
  echo "复现命令  bash scripts/check-backend-stability.sh $seed $rounds $suite"
  go test -shuffle="$seed" -count="$rounds" "$@" | awk '
    { print }
    /\[no tests to run\]/ { missing = 1 }
    END { if (missing) exit 1 }
  '
}

if [[ $scope != race ]]; then
  # 仅向子进程提供已知的非敏感对照值，用例内部仍验证显式覆盖和凭据拒绝。
  (
    export MAGICPODCAST_SERVER_HOST=192.0.2.1
    export MAGICPODCAST_SERVER_PORT=18081
    export MAGICPODCAST_DATABASE_DEBUG=true
    export MAGICPODCAST_LLM_API_KEY=fixture-only
    run_suite isolation -run '^Test(MemoryDatabaseIsolation|MemoryDatabaseCleanup|RestoreNestedConfiguration|Load.*|AssertManagedProfileSafeRejectsCredentialAndIntegrationOverrides|WaitForStartAfterExecutionEnded|DailySyncWindowUsesCursorOverlapAndClamp|EpisodeWriteFailureKeepsCursorAndRetriesWithoutDuplicates|HistorySyncManagerDefersWhileWorkflowSyncHoldsSlot|HistorySyncManagerResumesRunningTaskAfterRestart|PatrolRunsAtStartupWithNoEnabledSchedules|ClaimActiveJobAllowsExactlyOneConcurrentWinner|SettleInterruptedJobsCancelsLeftoverRunning)$' \
      ./internal/testdb ./internal/testconfig ./internal/config ./internal/codexruntime \
      ./internal/sync ./internal/scheduler ./internal/workflow
  )
fi

if [[ $scope != isolation ]]; then
  run_suite race -race -run '^Test(HistorySyncManagerDefersWhileWorkflowSyncHoldsSlot|StartManualHistoryTaskConcurrentClicksCreateSingleTask|Scheduler_Reload_ConcurrentAccess|PatrolRunsAtStartupWithNoEnabledSchedules|CoordinatorCoalescesConcurrentRequestsAndHonorsRefreshInterval|SoftRateRechecksTierAfterLeavingSingleQueue|ClaimActiveJobAllowsExactlyOneConcurrentWinner|ExecutionTracker_ConcurrentAccess)$' \
    ./internal/sync ./internal/scheduler ./internal/feed ./internal/workflow
fi
