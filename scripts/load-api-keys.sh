#!/bin/bash
# load-api-keys.sh — 供 start.sh source，在后端进程启动前注入 LLM API Key。
#
# 生产路径:  ~/.config/magicpodcast/llm-api-key        → MAGICPODCAST_LLM_API_KEY
# 隔离/开发:  MAGICPODCAST_API_KEY_FILE=<路径> 覆盖文件位置（开发/隔离栈用独立密钥）
# 生产只读固定文件；开发/隔离保留显式环境变量优先级。
# （后端按未配置处理，调用时才报认证错误，不影响启动）。
#
# 文件要求（与 backend/internal/airouting 对赠额密钥的校验一致）:
#   普通文件、非符号链接、权限 0400/0600、不超过 4096 字节、去除首尾空白后非空且无内部空白。
magicpodcast_load_api_key() {
  local file="${MAGICPODCAST_API_KEY_FILE:-${HOME:-}/.config/magicpodcast/llm-api-key}"
  local perms size key owner metadata

  if [ "${MAGICPODCAST_DATA_PROFILE:-}" = production ]; then
    unset MAGICPODCAST_LLM_API_KEY MAGICPODCAST_API_KEY_FILE
    [ -n "${HOME:-}" ] || return 0
    file="$HOME/.config/magicpodcast/llm-api-key"
  elif [ -n "${MAGICPODCAST_LLM_API_KEY:-}" ]; then
    return 0
  fi
  if [ -z "$file" ] || [ ! -f "$file" ] || [ -L "$file" ]; then
    return 0
  fi
  if [ "$(uname -s)" = Darwin ]; then
    metadata="$(stat -f '%u %Lp %z' "$file" 2>/dev/null)" || return 0
  else
    metadata="$(stat -c '%u %a %s' "$file" 2>/dev/null)" || return 0
  fi
  read -r owner perms size <<< "$metadata"
  if [ "${MAGICPODCAST_DATA_PROFILE:-}" = production ] && [ "$owner" != "$(id -u)" ]; then
    return 0
  fi
  case "$perms" in
    400|600) : ;;
    *)
      echo "load-api-keys: 拒绝加载 $file（权限 $perms 过宽，要求 0400/0600）" >&2
      return 0
      ;;
  esac
  if [ "$size" -le 0 ] || [ "$size" -gt 4096 ]; then
    echo "load-api-keys: 拒绝加载 $file（大小 $size 字节，要求 1..4096）" >&2
    return 0
  fi
  key="$(< "$file")"
  case "$key" in
    *[[:space:]]*)
      echo "load-api-keys: 拒绝加载 $file（内容含内部空白）" >&2
      return 0
      ;;
  esac
  if [ -z "$key" ]; then
    return 0
  fi
  export MAGICPODCAST_LLM_API_KEY="$key"
  echo "load-api-keys: 已从 $file 注入 MAGICPODCAST_LLM_API_KEY（值不回显）"
  return 0
}

magicpodcast_load_api_key
