package processing

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const transcriptTimelineInvalidCode = "transcript_timeline_invalid"

var transcriptSegmentHeaderPattern = regexp.MustCompile(
	`^(.+?)\s+((?:\d{1,3}:)?[0-5]\d:[0-5]\d(?:\.\d{1,9})?)$`,
)

var feishuTranscriptMetadataPattern = regexp.MustCompile(
	`^\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\s+\S+\|(?:\d+h\s+(?:\d+min\s+)?|\d+min\s+)\d+s$`,
)

func normalizeMinutesSummary(raw string) (string, error) {
	summary := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if summary == "" {
		return "", NewAdapterError(
			"summary_empty",
			"Feishu Minutes summary is empty; retry after the Minute finishes processing",
			false,
		)
	}
	if !strings.HasPrefix(summary, "#") {
		summary = "# 纪要\n\n" + summary
	}
	return summary + "\n", nil
}

func normalizeTranscript(
	raw string,
	parseCompat bool,
) (string, []TranscriptSegment, error) {
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if text == "" {
		return "", nil, NewAdapterError(
			"transcript_empty",
			"Feishu transcript is empty; retry after the Minute finishes processing",
			false,
		)
	}
	segments, err := parseTranscriptSegments(text, parseCompat)
	if err != nil {
		message := "Feishu transcript timestamps could not be parsed; inspect the Minute transcript format"
		if parseCompat {
			message = "Feishu transcript 排版无法明确区分（逐字稿时间轴解析失败）；" +
				"可从已有妙记重新同步，排版修正后即可读取，不会重复上传。"
		}
		return "", nil, NewAdapterError(transcriptTimelineInvalidCode, message, false)
	}
	if !strings.HasPrefix(text, "#") {
		text = "# 逐字稿\n\n" + text
	}
	return text + "\n", segments, nil
}

func parseTranscriptSegments(raw string, parseCompat bool) ([]TranscriptSegment, error) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	segments := make([]TranscriptSegment, 0)
	var (
		speaker           string
		startMS           int64
		body              []string
		preamble          []string
		previousLineBlank = true
	)
	flush := func() error {
		if speaker == "" {
			return nil
		}
		text := strings.TrimSpace(strings.Join(body, "\n"))
		if text == "" {
			return fmt.Errorf("transcript segment %d has no text", len(segments)+1)
		}
		if len(segments) > 0 && startMS < segments[len(segments)-1].StartMS {
			return fmt.Errorf("transcript timestamps are not monotonic")
		}
		segments = append(segments, TranscriptSegment{
			Order:   len(segments) + 1,
			Speaker: speaker,
			StartMS: startMS,
			Text:    text,
		})
		return nil
	}

	// matchHeader 统一头部匹配：严格模式只认补零格式；兼容模式先归一已知
	// 变体（单位数时/分），命中后按同一规则处理。
	matchHeader := func(trimmed string) []string {
		if match := transcriptSegmentHeaderPattern.FindStringSubmatch(trimmed); len(match) == 3 {
			return match
		}
		if !parseCompat {
			return nil
		}
		if match := transcriptSegmentHeaderCompatPattern.FindStringSubmatch(trimmed); len(match) == 3 {
			normalized := normalizeClockVariant(match[2])
			return []string{trimmed, strings.TrimSpace(match[1]), normalized}
		}
		return nil
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		match := matchHeader(trimmed)
		if len(match) == 3 && (speaker == "" || previousLineBlank) {
			if speaker == "" && !validTranscriptPreamble(preamble) {
				return nil, fmt.Errorf("transcript preamble is invalid")
			}
			if err := flush(); err != nil {
				return nil, err
			}
			parsedStart, err := parseRelativeTimestampMS(match[2])
			if err != nil {
				return nil, err
			}
			speaker = strings.TrimSpace(match[1])
			if speaker == "" {
				return nil, fmt.Errorf("transcript speaker is empty")
			}
			startMS = parsedStart
			body = body[:0]
			previousLineBlank = false
			continue
		}
		// #672 兼容路径：缺空行但边界明确可读——行形似头部、当前块已有正文、
		// 候选是短名称且与当前不同、时间严格递增，才允许无空行开新块。
		// 形似头部但同名（缺空行的同名续块）或名称像正文且时间不前进：
		// 前者无法归属说话人（歧义，停止发布）；后者按正文处理（安全侧，
		// 与旧行为一致，不误切）。
		if len(match) == 3 && parseCompat && speaker != "" && len(body) > 0 {
			candidate := strings.TrimSpace(match[1])
			parsedStart, parseErr := parseRelativeTimestampMS(match[2])
			if candidate == speaker {
				return nil, fmt.Errorf(
					"transcript line %d repeats speaker %q without a blank line; attribution is ambiguous",
					len(segments)+1, candidate,
				)
			}
			if parseErr == nil &&
				looksLikeSpeakerName(candidate) &&
				parsedStart > startMS {
				if err := flush(); err != nil {
					return nil, err
				}
				speaker = candidate
				startMS = parsedStart
				body = body[:0]
				previousLineBlank = false
				continue
			}
		}
		if speaker == "" {
			preamble = append(preamble, line)
			previousLineBlank = trimmed == ""
			continue
		}
		body = append(body, line)
		previousLineBlank = trimmed == ""
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(segments) == 0 {
		return nil, fmt.Errorf("transcript has no timestamped segments")
	}
	return segments, nil
}

// maxCompatHeaderSpeakerRunes 限制「无空行新块」的说话人长度：真实姓名远短
// 于正文句子。另需当前块已有正文（刚换块后的首行时间结尾是正文特征）。
//
// looksLikeSpeakerName 的判据（#672 评审修正）：真实说话人名称不含句读，
// 也不以常见句首词开头——防止把「我们约在 00:30」这类以时间结尾的正文句
// 误判为新说话人区块。

var compatSpeakerStopPrefixes = []string{
	"我们", "他们", "她们", "那么", "所以", "但是", "然后", "如果",
	"现在", "这个", "那个", "明天", "今天", "昨天", "比如", "其实",
	"不过", "而且", "接着", "最后", "首先", "另外", "就是", "还有",
}

// looksLikeSpeakerName 判定候选是否像真实说话人名称。
func looksLikeSpeakerName(candidate string) bool {
	if candidate == "" || len([]rune(candidate)) > maxCompatHeaderSpeakerRunes {
		return false
	}
	for _, r := range candidate {
		switch {
		case r == '，' || r == '。' || r == '！' || r == '？' || r == '；' ||
			r == '：' || r == '、' || r == '「' || r == '」' || r == '（' || r == '）':
			return false
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			// 英文字母允许（如 "Alex Chen"）。
			return false
		}
	}
	for _, prefix := range compatSpeakerStopPrefixes {
		if strings.HasPrefix(candidate, prefix) {
			return false
		}
	}
	return true
}
const maxCompatHeaderSpeakerRunes = 30

// transcriptSegmentHeaderCompatPattern 兼容单位数时/分的已知变体
// （如 "0:32"、"1:02:03"），正文行不受影响（时间必须在行尾）。
var transcriptSegmentHeaderCompatPattern = regexp.MustCompile(
	`^(.+?)\s+((?:\d{1,3}:)?\d{1,2}:\d{1,2}(?:\.\d{1,9})?)$`,
)

// normalizeClockVariant 把单位数时段补零为标准补零格式。
func normalizeClockVariant(value string) string {
	parts := strings.SplitN(value, ".", 2)
	clock := strings.Split(parts[0], ":")
	for i := range clock {
		if len(clock[i]) == 1 {
			clock[i] = "0" + clock[i]
		}
	}
	normalized := strings.Join(clock, ":")
	if len(parts) == 2 {
		normalized += "." + parts[1]
	}
	return normalized
}

func validTranscriptPreamble(lines []string) bool {
	meaningful := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		meaningful = append(meaningful, trimmed)
	}
	if len(meaningful) == 0 {
		return true
	}
	if !feishuTranscriptMetadataPattern.MatchString(meaningful[0]) {
		return false
	}
	if len(meaningful) == 1 {
		return true
	}
	if meaningful[1] != "Keywords:" {
		return false
	}
	return len(meaningful) <= 3
}

func parseRelativeTimestampMS(value string) (int64, error) {
	parts := strings.SplitN(value, ".", 2)
	clock := strings.Split(parts[0], ":")
	if len(clock) != 2 && len(clock) != 3 {
		return 0, fmt.Errorf("invalid relative timestamp")
	}
	values := make([]int64, len(clock))
	for index, part := range clock {
		number, err := strconv.ParseInt(part, 10, 64)
		if err != nil || number < 0 {
			return 0, fmt.Errorf("invalid relative timestamp")
		}
		values[index] = number
	}
	var hours, minutes, seconds int64
	if len(values) == 3 {
		hours, minutes, seconds = values[0], values[1], values[2]
	} else {
		minutes, seconds = values[0], values[1]
	}
	if minutes > 59 || seconds > 59 {
		return 0, fmt.Errorf("invalid relative timestamp")
	}
	milliseconds := int64(0)
	if len(parts) == 2 {
		fraction := parts[1]
		if len(fraction) > 3 {
			fraction = fraction[:3]
		}
		for len(fraction) < 3 {
			fraction += "0"
		}
		number, err := strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid relative timestamp")
		}
		milliseconds = number
	}
	return ((hours*60+minutes)*60+seconds)*1000 + milliseconds, nil
}
