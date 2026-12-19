package processing

// 实测时长与节目标注的偏短判定（#670 / 风险 R3 的上传前分级）。
//
// 阈值来自评审建议（未校准前仅作建议值）：
//   A 组：实测比标注短至少 20%，且差值至少 60 秒；
//   B 组：实测不足标注一半，且差值至少 10 秒。
// 两组任一命中即「可疑」。订阅源无标注（≤0）时不判定——未知值不按零处理，
// 此时仅有文件级检查（空文件/截断传输/解码失败），不承诺完整覆盖。

// AudioDurationSuspiciousCode 标记「实测明显偏短，需要复核」。
const AudioDurationSuspiciousCode = "audio_duration_suspicious"

// AudioDurationUnresolvedCode 两次获取均明显偏短且无独立证据时终止本次运行。
const AudioDurationUnresolvedCode = "audio_duration_unresolved"

// DurationCheckMode 处置模式。
const (
	DurationCheckOff  = "off"
	DurationCheckLog  = "log"
	DurationCheckBlock = "block"
)

// 逐字稿时间轴与实测时长的核对（#673）。
//
// 取整容差：测量值向上取整到秒（(ms+999)/1000，最大 1s 舍入误差）+ AAC
// 尾帧容器裁剪（约一帧），取 3 秒为经样本确认的容差。末段「开始时间」
// 不等于讲话结束时间：距片尾较远只触发检查记录（log-only），禁止凭差距
// 直接拒稿或补写；音乐/静音片尾由 16388 类样本对照核实。

// TranscriptTimelineOutOfRangeCode 时间戳超出实测音频范围（硬边界）。
const TranscriptTimelineOutOfRangeCode = "transcript_timeline_out_of_range"

// TranscriptTimelineToleranceSeconds 时间轴核对取整容差。
const TranscriptTimelineToleranceSeconds = int64(3)

// transcriptTimelineRangeVerdict 时间轴范围核对结论。
type transcriptTimelineRangeVerdict struct {
	OutOfRange      bool
	MaxStartSeconds int64
	// TailGapSeconds 末段起点距片尾的距离（仅供参考记录，不构成拒绝）。
	TailGapSeconds int64
}

// evaluateTimelineRange 纯函数：maxMS 为段最大起始毫秒；durationSeconds 为
// 实测音频秒数；toleranceSeconds 为取整容差。
func evaluateTimelineRange(maxStartMS, durationSeconds, toleranceSeconds int64) transcriptTimelineRangeVerdict {
	verdict := transcriptTimelineRangeVerdict{
		MaxStartSeconds: (maxStartMS + 999) / 1000,
	}
	verdict.TailGapSeconds = durationSeconds - verdict.MaxStartSeconds
	if verdict.TailGapSeconds < 0 {
		verdict.TailGapSeconds = 0
	}
	if verdict.MaxStartSeconds > durationSeconds+toleranceSeconds {
		verdict.OutOfRange = true
	}
	return verdict
}

// durationVerdict 是一次偏短判定的结论。
type durationVerdict struct {
	Suspicious   bool
	ShortRatio   float64 // （标注-实测）/标注，标注有效时
	DiffSeconds  int64
	Reason       string
	HasReference bool // 标注是否可用
}

// evaluateDurationSuspicion 纯函数：无 IO，阈值边界可穷举测试。
func evaluateDurationSuspicion(measuredSeconds, declaredSeconds int64) durationVerdict {
	verdict := durationVerdict{}
	if declaredSeconds <= 0 {
		verdict.HasReference = false
		return verdict
	}
	verdict.HasReference = true
	verdict.DiffSeconds = declaredSeconds - measuredSeconds
	verdict.ShortRatio = float64(verdict.DiffSeconds) / float64(declaredSeconds)
	switch {
	case verdict.ShortRatio >= 0.20 && verdict.DiffSeconds >= 60:
		verdict.Suspicious = true
		verdict.Reason = "实测时长比节目标注短至少两成且差值超过一分钟"
	case measuredSeconds*2 < declaredSeconds && verdict.DiffSeconds >= 10:
		verdict.Suspicious = true
		verdict.Reason = "实测时长不足节目标注的一半且差值明显"
	}
	return verdict
}
