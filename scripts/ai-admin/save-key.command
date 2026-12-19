#!/bin/zsh -f
set -eu
umask 077
dir="$HOME/.config/magicpodcast"
mkdir -p "$dir"
target="$dir/grant-api-key"
if [[ -e "$target" || -L "$target" ]]; then
  print '已有密钥，未覆盖。'
  exit 1
fi
read -rs 'secret?请粘贴专用项目密钥并按回车（输入不可见）：'
print
# 接受项目密钥（sk-proj-）与服务账号密钥（sk-svcacct-），其余 sk- 形态拒绝。
if [[ "$secret" != sk-proj-?* && "$secret" != sk-svcacct-?* ]] ||
   [[ "$secret" == *[^a-zA-Z0-9_-]* ]] || [[ ${#secret} -lt 30 ]]; then
  print '格式不符（需 sk-proj- 或 sk-svcacct- 开头的项目/服务账号密钥），未保存。'
  exit 1
fi
tmp=$(mktemp "$dir/.key.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
builtin print -r -- "$secret" > "$tmp"
unset secret
ln "$tmp" "$target"
print '已保存，未发送请求，也未启动试点。'
