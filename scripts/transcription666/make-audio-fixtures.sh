#!/usr/bin/env bash
# 转写健壮性专项（#666-#677）音频夹具生成器。
#
# 生成确定性音频母带与截短变体，用于隔离验证（scripts/transcription666/）。
# 正向音频在运行时生成（仓库不提交大二进制）；负向小夹具已提交在 testdata/audio/。
# 用法：make-audio-fixtures.sh <输出目录>
set -euo pipefail

OUT="${1:?用法: make-audio-fixtures.sh <输出目录>}"
FFPROBE="${FFPROBE:-$(command -v ffprobe || true)}"
FFMPEG="${FFMPEG:-$(command -v ffmpeg || true)}"
[ -x "$FFMPEG" ] && [ -x "$FFPROBE" ] || { echo "需要 ffmpeg/ffprobe（转写管线自身依赖）" >&2; exit 1; }
mkdir -p "$OUT"

gen_mp3() { # <输出> <秒> <频率>
  "$FFMPEG" -y -loglevel error -f lavfi -i "sine=frequency=$3:duration=$2:sample_rate=22050" \
    -ac 1 -b:a 64k -ar 22050 "$OUT/$1"
}
gen_m4a() { # <输出> <秒> <频率>
  "$FFMPEG" -y -loglevel error -f lavfi -i "sine=frequency=$3:duration=$2:sample_rate=44100" \
    -ac 1 -b:a 64k -movflags +faststart "$OUT/$1"
}

# R3 母带：30.024 秒 MP3（评审原始夹具规格），字节截短到 32% 仍可解码（约 9.6 秒）。
gen_mp3 base-30.024s.mp3 30.024 440
head -c 77119 "$OUT/base-30.024s.mp3" > "$OUT/truncated-9.6s.mp3"
# M4A 变体：字节截短的 faststart M4A 同样可解码（moov 在前）。
gen_m4a normal-10s.m4a 10 440
gen_m4a normal-m4a.m4a 30.024 440
head -c 30000 "$OUT/normal-m4a.m4a" > "$OUT/truncated-m4a.m4a"

# 时长边界组：声明时长与实测时长的受控差值（R3/#670 判定校准）。
gen_mp3 decl-600s-act-480s.mp3 480 330   # 短 20% 且差 120s ≥ 60s：A 组触发
gen_mp3 decl-600s-act-481s.mp3 481 347   # 短 19.83%：A 组不触发，B 组不触发（未过半）
gen_mp3 decl-100s-act-50s.mp3 50 392     # 恰好一半：两组均不触发（边界对照）
gen_mp3 decl-100s-act-49.5s.mp3 49.5 415 # 不足一半且差 ≥10s：B 组触发
gen_mp3 long-half-act-1200s.mp3 1200 262 # 长集截半：声明 2400s 时 A 组触发
gen_mp3 ad-variant-29.9s.mp3 29.9 500    # 广告差对照：30.024s 声明下差 0.12s，不触发
"$FFMPEG" -y -loglevel error -f lavfi -i "sine=frequency=330:duration=30.024:sample_rate=44100" \
  -ac 1 -q:a 7 "$OUT/vbr-normal.mp3"     # 可变码率对照：实测与声明一致

# R1 误标夹具：M4A 字节挂 .mp3 文件名（内容与后缀冲突的下载级样本）。
cp "$OUT/normal-10s.m4a" "$OUT/mp3-named-m4a.mp3"

# #674 长集夹具：22320 秒（6.2 小时），跨越 6 小时分段上限 → 应切 2 段。
# 生成耗时与体积（约 170MB）都只在运行时发生，不入库。
if [ "${MAKE_LONG_FIXTURES:-0}" = "1" ]; then
  "$FFMPEG" -y -loglevel error -f lavfi -i "sine=frequency=300:duration=22320:sample_rate=22050" \
    -ac 1 -b:a 64k -ar 22050 "$OUT/long-6.2h.mp3"
fi

# 清单：文件名 → ffprobe 实测秒数（生成环境相关，仅记录生成当次的实测值）。
( cd "$OUT"
  for f in *.mp3 *.m4a; do
    [ -e "$f" ] || continue
    # 负向夹具（空文件/网页等）探测会失败：记录 unknown 而不是中断生成。
    d="$("$FFPROBE" -v error -show_entries format=duration -of csv=p=0 "$f" 2>/dev/null || echo unknown)"
    s="$("$FFPROBE" -v error -show_entries stream=codec_name,codec_type -of csv=p=0 "$f" 2>/dev/null | tr '\n' ';')"
    printf '%s\t%s\t%s\n' "$f" "$d" "$s"
  done ) > "$OUT/manifest.probe.tsv"

echo "夹具生成完成：$OUT"
