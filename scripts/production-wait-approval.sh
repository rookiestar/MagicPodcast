#!/bin/bash
# Read-only. The operator still checks the target SHA and approves separately.
set -euo pipefail
run="${1:?Usage: production-wait-approval.sh RUN_ID}"
[[ "$run" =~ ^[0-9]+$ ]] || exit 2
endpoint="repos/{owner}/{repo}/actions/runs/$run"
for ((i=0; i<90; i++)); do
  state="$(gh api "$endpoint" --jq 'select(.path == ".github/workflows/production-deploy.yml" and .head_branch == "main") | .status')"
  case "$state" in
    waiting)
      pending="$(gh api "$endpoint/pending_deployments")"
      if jq -e 'any(.[]; .environment.name == "production")' <<<"$pending" >/dev/null; then
        jq '.[] | select(.environment.name == "production") | {environment: .environment.id, current_user_can_approve}' <<<"$pending"
        exit 0
      fi ;;
    completed|"") echo "Not a pending main deployment: $run" >&2; exit 1 ;;
  esac
  sleep 10
done
echo "Approval not observed for $run" >&2
exit 1
