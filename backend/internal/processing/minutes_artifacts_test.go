package processing

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseTranscriptSegmentsSupportsMinutesAndHours(t *testing.T) {
	segments, err := parseTranscriptSegments(`
张三 00:00
开场

李四 01:02.345
中段第一行
中段第二行

王五 02:03:04.500
尾段
`, false)
	require.NoError(t, err)
	require.Equal(t, []TranscriptSegment{
		{Order: 1, Speaker: "张三", StartMS: 0, Text: "开场"},
		{Order: 2, Speaker: "李四", StartMS: 62345, Text: "中段第一行\n中段第二行"},
		{Order: 3, Speaker: "王五", StartMS: 7384500, Text: "尾段"},
	}, segments)
}

func TestParseTranscriptSegmentsAllowsFeishuMetadataPrelude(t *testing.T) {
	transcript := `
2026-08-30 08:13:51 CST|36min 32s

Keywords:
成本、迭代、第三方

Speaker 1 00:00:01.890
there's something there.

Speaker 2 00:18:16.830
中段内容
`
	want := []TranscriptSegment{
		{
			Order:   1,
			Speaker: "Speaker 1",
			StartMS: 1890,
			Text:    "there's something there.",
		},
		{
			Order:   2,
			Speaker: "Speaker 2",
			StartMS: 1096830,
			Text:    "中段内容",
		},
	}
	for _, duration := range []string{"36min 32s", "1h 3min 4s", "1h 7s", "1h 0s"} {
		t.Run(duration, func(t *testing.T) {
			segments, err := parseTranscriptSegments(strings.Replace(transcript, "36min 32s", duration, 1), false)
			require.NoError(t, err)
			require.Equal(t, want, segments)
		})
	}
}

func TestParseTranscriptSegmentsRejectsMissingOrRegressingTimeline(t *testing.T) {
	for _, transcript := range []string{
		"没有时间轴",
		"任意前言\n\n张三 00:00\n正文",
		"2026-08-30 08:13:51 CST|1h 7\n\n张三 00:00\n正文",
		"张三 00:02\n后段\n\n李四 00:01\n前段",
		"张三 00:00\n\n李四 00:01\n有内容",
	} {
		_, err := parseTranscriptSegments(transcript, false)
		require.Error(t, err, transcript)
	}
}

func TestParseTranscriptSegmentsKeepsSpokenClockTimesInBody(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "first body line", body: "会议安排在 10:30\n继续讨论"},
		{name: "later body line", body: "先讨论议程\n会议安排在 10:30\n继续讨论"},
	} {
		t.Run(test.name, func(t *testing.T) {
			transcript := "张三 00:00:00.000\n" + test.body +
				"\n\n李四 00:00:20.000\n回应"
			segments, err := parseTranscriptSegments(transcript, false)
			require.NoError(t, err)
			require.Equal(t, []TranscriptSegment{
				{Order: 1, Speaker: "张三", StartMS: 0, Text: test.body},
				{Order: 2, Speaker: "李四", StartMS: 20000, Text: "回应"},
			}, segments)
		})
	}
}

// #672 兼容路径：缺空行但边界明确（短名 + 时间严格递增）识别新说话人块。
func TestParseTranscriptSegmentsCompatMissingBlankLine(t *testing.T) {
	transcript := `2026-12-18 08:30:00 硅谷观察|3min 12s
主持人 00:00
大家好，欢迎收听本期节目。
嘉宾 00:32
谢谢邀请，这个话题我很熟悉。
主持人 01:05
明天 10:30 我们还会做一场直播。
`
	segments, err := parseTranscriptSegments(transcript, true)
	require.NoError(t, err)
	require.Equal(t, []TranscriptSegment{
		{Order: 1, Speaker: "主持人", StartMS: 0, Text: "大家好，欢迎收听本期节目。"},
		{Order: 2, Speaker: "嘉宾", StartMS: 32000, Text: "谢谢邀请，这个话题我很熟悉。"},
		{Order: 3, Speaker: "主持人", StartMS: 65000, Text: "明天 10:30 我们还会做一场直播。"},
	}, segments)

	// 严格模式：缺空行保持旧行为（并入正文）。
	strictSegments, err := parseTranscriptSegments(transcript, false)
	require.NoError(t, err)
	require.Len(t, strictSegments, 1)
}

// #672：单位数时间格式是已知变体，兼容模式下归一识别；严格模式保持拒绝。
func TestParseTranscriptSegmentsCompatSingleDigitTimes(t *testing.T) {
	transcript := `2026-12-18 08:30:00 硅谷观察|3min 12s

主持人 0:00
大家好，欢迎收听本期节目。

嘉宾 0:32
谢谢邀请。
`
	segments, err := parseTranscriptSegments(transcript, true)
	require.NoError(t, err)
	require.Len(t, segments, 2)
	require.Equal(t, "嘉宾", segments[1].Speaker)
	require.EqualValues(t, 32000, segments[1].StartMS)

	_, err = parseTranscriptSegments(transcript, false)
	require.Error(t, err)
}

// #672：形似头部但无法判定（同名说话人缺空行）视为歧义，兼容模式停止发布。
func TestParseTranscriptSegmentsCompatAmbiguousStops(t *testing.T) {
	transcript := `2026-12-18 08:30:00 硅谷观察|3min 12s

主持人 00:00
大家好，欢迎收听本期节目。
主持人 01:00
同名说话人无空行，边界无法区分。
`
	_, err := parseTranscriptSegments(transcript, true)
	require.Error(t, err)
}

// #672：以时间结尾的正文行（无空行、说话人不可判定）不误切也不误停。
func TestParseTranscriptSegmentsCompatBodyTimeStaysBody(t *testing.T) {
	transcript := `2026-12-18 08:30:00 硅谷观察|3min 12s

嘉宾 00:00
我们把这期内容又听了一遍 01:30:00
对，完整重听了一遍。
`
	segments, err := parseTranscriptSegments(transcript, true)
	require.NoError(t, err)
	require.Len(t, segments, 1)
	require.Contains(t, segments[0].Text, "01:30:00")
}

// #672 评审修正：以时间结尾的正文句（如「我们约在 00:30」）不得被当成
// 新说话人区块——即使当前块已有正文且时间递增。
func TestParseTranscriptSegmentsCompatRejectsSentenceLikeSpeaker(t *testing.T) {
	transcript := `2026-12-18 08:30:00 硅谷观察|3min 12s

张三 00:00
开场介绍。
我们约在 00:30
请准时到场。
`
	segments, err := parseTranscriptSegments(transcript, true)
	require.NoError(t, err)
	require.Len(t, segments, 1)
	require.Equal(t, "张三", segments[0].Speaker)
	require.Contains(t, segments[0].Text, "我们约在 00:30")
	require.Contains(t, segments[0].Text, "请准时到场。")
}
