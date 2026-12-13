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
`)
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
			segments, err := parseTranscriptSegments(strings.Replace(transcript, "36min 32s", duration, 1))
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
		_, err := parseTranscriptSegments(transcript)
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
			segments, err := parseTranscriptSegments(transcript)
			require.NoError(t, err)
			require.Equal(t, []TranscriptSegment{
				{Order: 1, Speaker: "张三", StartMS: 0, Text: test.body},
				{Order: 2, Speaker: "李四", StartMS: 20000, Text: "回应"},
			}, segments)
		})
	}
}
