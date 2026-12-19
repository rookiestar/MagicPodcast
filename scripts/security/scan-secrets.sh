#!/bin/bash
# scan-secrets.sh — MagicPodcast 密钥扫描（无第三方依赖，仅 bash/grep/sed/shasum）。
# 输出全部脱敏：只显示格式前缀、长度与指纹（sha256 前 8 位），从不打印密钥本体。
#
# 用法:
#   scan-secrets.sh --staged          扫描暂存区将进入提交的新增内容（pre-commit 钩子用）
#   scan-secrets.sh --tree [子目录]   扫描工作区 git 跟踪 + 未忽略文件（CI 与本地核查用）
#   scan-secrets.sh --paths 文件...   扫描指定文件
#
# 退出码: 0=干净（或命中全部被豁免）, 1=发现疑似密钥, 2=用法错误
# 紧急绕过: MAGICPODCAST_SKIP_SECRET_SCAN=1（须在提交说明写明原因）
#
# 兼容 macOS 自带 bash 3.2：不用关联数组，不在管道 while 里维护计数器。
set -u

BYPASS_VAR="MAGICPODCAST_SKIP_SECRET_SCAN"
if [ "${!BYPASS_VAR:-}" = "1" ]; then
  echo "scan-secrets: 已被 $BYPASS_VAR=1 跳过（仅限紧急情况）" >&2
  exit 0
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PATTERNS_FILE="$SCRIPT_DIR/patterns.txt"
ALLOWLIST_FILE="$SCRIPT_DIR/allowlist.txt"

if [ ! -f "$PATTERNS_FILE" ]; then
  echo "scan-secrets: 缺少特征库 $PATTERNS_FILE" >&2
  exit 2
fi

REPO_ROOT="$(git rev-parse --show-toplevel 2>/dev/null)" || REPO_ROOT=""

TAB="$(printf '\t')"
COMBINED=""
while IFS="$TAB" read -r label regex; do
  [ -z "${label:-}" ] && continue
  case "$label" in \#*) continue ;; esac
  [ -z "${regex:-}" ] && continue
  if [ -n "$COMBINED" ]; then
    COMBINED="$COMBINED|$regex"
  else
    COMBINED="$regex"
  fi
done < "$PATTERNS_FILE"

if [ -z "$COMBINED" ]; then
  echo "scan-secrets: 特征库为空" >&2
  exit 2
fi

TMP_RAW="$(mktemp "${TMPDIR:-/tmp}/mp-secrets.XXXXXXXX")"
trap 'rm -f "$TMP_RAW" "$TMP_RAW.matches"' EXIT
: > "$TMP_RAW.matches"

strip_boundary() { # 去掉 regex 边界哨兵（首位非密钥字符）；结果写入 STRIPPED
  STRIPPED="$1"
  case "${STRIPPED:0:1}" in
    [A-Za-z0-9_-]) : ;;
    '') : ;;
    *) STRIPPED="${STRIPPED:1}" ;;
  esac
}

core_of() { # 归一化：剥边界哨兵 + 剥 sk- 之前的头部（如 VAR=）；结果写入 CORE（sk- 起始）
  strip_boundary "$1"
  local head
  case "$STRIPPED" in
    *sk-*)
      head="${STRIPPED%%sk-*}"
      CORE="sk-${STRIPPED#*sk-}"
      HEAD="$head"
      ;;
    *)
      CORE="$STRIPPED"
      HEAD=""
      ;;
  esac
}

classify() { # $1=match → 输出 label
  core_of "$1"
  case "$CORE" in
    sk-proj-*)      echo "openai-project" ;;
    sk-svcacct-*)   echo "openai-service" ;;
    sk-None-*)      echo "openai-service" ;;
    T3BlbkFJ*)      echo "openai-marker" ;;
    github_pat_*)   echo "github-fine-grained" ;;
    ghp_*|gho_*|ghu_*|ghs_*|ghr_*) echo "github-token" ;;
    sk-*)           echo "generic-sk" ;;
    *API_KEY*)      echo "key-assignment" ;;
    *)              echo "unknown" ;;
  esac
}

redact() { # $1=match → "格式前缀[REDACTED len=N fp=XXXXXXXX]"；指纹只对密钥本体（sk- 起始）计算
  core_of "$1"
  local core="$CORE" prefix fp
  if [ "$core" = "sk-" ] && [ -n "$HEAD" ]; then
    # 赋值形式只捕获到 sk- 头部（真实值未随特征完整出现），按掩码形态展示
    printf '%ssk-…[REDACTED masked-form]' "$HEAD"
    return
  fi
  local len=${#core}
  fp="$(printf '%s' "$core" | shasum -a 256 2>/dev/null | cut -c1-8)"
  case "$core" in
    sk-proj-*)    prefix="$HEAD"sk-proj- ;;
    sk-svcacct-*) prefix="$HEAD"sk-svcacct- ;;
    sk-None-*)    prefix="$HEAD"sk-None- ;;
    sk-*)         prefix="$HEAD"sk- ;;
    github_pat_*) prefix="github_pat_" ;;
    ghp_*|gho_*|ghu_*|ghs_*|ghr_*) prefix="${core%%_*}_" ;;
    T3BlbkFJ*)    prefix="T3BlbkFJ" ;;
    *)            prefix="<unknown-format>" ;;
  esac
  printf '%s[REDACTED len=%d fp=%s]' "$prefix" "$len" "$fp"
}

is_allowed() { # $1=path $2=match → 命中豁免表时输出原因并返回 0
  local path="$1" m="$2" pathre prefix
  [ -f "$ALLOWLIST_FILE" ] || return 1
  core_of "$m"
  while IFS="$TAB" read -r pathre prefix; do
    [ -z "${pathre:-}" ] && continue
    case "$pathre" in \#*) continue ;; esac
    if printf '%s' "$path" | grep -qE -- "$pathre"; then
      if [ -z "${prefix:-}" ]; then
        echo "path=/$pathre/ prefix=<any>"
        return 0
      fi
      case "$CORE" in
        "$prefix"*)
          echo "path=/$pathre/ prefix=$prefix"
          return 0
          ;;
      esac
    fi
  done < "$ALLOWLIST_FILE"
  return 1
}

findings=0
allowed=0
seen_hits=""

record() { # $1=path $2=line $3=match
  local path="$1" line="$2" m="$3" label reason key
  key="$path:$line"
  case "$seen_hits" in
    *"|${key}|"*) return ;;
  esac
  seen_hits="$seen_hits|$key|"
  label="$(classify "$m")"
  if reason="$(is_allowed "$path" "$m")"; then
    allowed=$((allowed + 1))
    echo "[ALLOW] $path:$line $label $(redact "$m") (豁免: $reason)"
    return
  fi
  findings=$((findings + 1))
  echo "[FIND] $path:$line $label $(redact "$m")"
}

emit_matches() { # 读 TMP_RAW.matches（统一 file:line:match 格式），逐条脱敏记录
  local row path lineno match
  while IFS= read -r row; do
    [ -z "$row" ] && continue
    path="${row%%:*}"
    row="${row#*:}"
    lineno="${row%%:*}"
    match="${row#*:}"
    record "$path" "$lineno" "$match"
  done < "$TMP_RAW.matches"
}

mode="${1:-}"
case "$mode" in
  --staged)
    [ -n "$REPO_ROOT" ] || { echo "scan-secrets: --staged 需在 git 仓库内运行" >&2; exit 2; }
    cd "$REPO_ROOT" || exit 2
    while IFS= read -rd '' f; do
      [ -n "$f" ] || continue
      git show ":$f" 2>/dev/null | grep -nEo -- "$COMBINED" > "$TMP_RAW" 2>/dev/null || true
      [ -s "$TMP_RAW" ] || continue
      awk -v p="$f" '{ print p ":" $0 }' "$TMP_RAW" >> "$TMP_RAW.matches"
    done < <(git diff --cached --name-only --diff-filter=ACMR -z 2>/dev/null)
    emit_matches
    ;;
  --tree)
    [ -n "$REPO_ROOT" ] || { echo "scan-secrets: --tree 需在 git 仓库内运行" >&2; exit 2; }
    cd "$REPO_ROOT" || exit 2
    base="${2:-}"
    if [ -n "$base" ]; then
      git ls-files -z --cached --others --exclude-standard -- "$base" > "$TMP_RAW"
    else
      git ls-files -z --cached --others --exclude-standard > "$TMP_RAW"
    fi
    if [ -s "$TMP_RAW" ]; then
      xargs -0 grep -nHoIE -- "$COMBINED" < "$TMP_RAW" >> "$TMP_RAW.matches" 2>/dev/null || true
    fi
    emit_matches
    ;;
  --paths)
    shift
    [ "$#" -ge 1 ] || { echo "scan-secrets: --paths 需要至少一个文件" >&2; exit 2; }
    for f in "$@"; do
      [ -f "$f" ] || continue
      grep -nEoI -- "$COMBINED" "$f" > "$TMP_RAW" 2>/dev/null || true
      [ -s "$TMP_RAW" ] || continue
      awk -v p="$f" '{ print p ":" $0 }' "$TMP_RAW" >> "$TMP_RAW.matches"
    done
    emit_matches
    ;;
  *)
    echo "用法: $0 {--staged|--tree [子目录]|--paths 文件...}" >&2
    exit 2
    ;;
esac

echo "scan-secrets: 发现疑似密钥 $findings 处；豁免 $allowed 处（输出已脱敏）。"
if [ "$findings" -gt 0 ]; then
  echo "scan-secrets: 禁止提交。请改用环境变量或 ~/.config/magicpodcast/ 密钥文件（见 docs/security/api-key-management.md）。" >&2
  exit 1
fi
exit 0
