package processing

// 隔离验证用整集提炼替身（#666-#677 隔离栈专用）。
// 仅由 MAGICPODCAST_RUNTIME_STUB=1 启用：从转写文本取真实发言行作为引用，
// 生成确定性、可通过 safeEpisodeText 校验的整集纪要。生产路径不经过此类型。

import (
	"context"
	"fmt"
	"strings"
)

type stubRuntimeAdapter struct{}

func NewStubRuntimeAdapter() RuntimeAdapter {
	return stubRuntimeAdapter{}
}

func (stubRuntimeAdapter) Name() string { return "stub-runtime" }

func (stubRuntimeAdapter) Version() string { return "stub-runtime-v1" }

func (stubRuntimeAdapter) Cancel(context.Context, uint) error { return nil }

func (stubRuntimeAdapter) Execute(_ context.Context, request RuntimeRequest) (RuntimeResult, error) {
	lines := make([]string, 0)
	for _, line := range strings.Split(request.Transcript, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(trimmed, "|") || // 元数据行
			len([]rune(trimmed)) > 200 {
			continue
		}
		lines = append(lines, trimmed)
	}
	quote := "本集内容已完成整集提炼。"
	if len(lines) > 0 {
		quote = lines[len(lines)/2]
	}
	summary := "隔离验证整集提炼：本集围绕转写文本覆盖的话题展开，共提炼一个验证议题。"
	notes := fmt.Sprintf(
		`{"summary":%q,"topics":[{"title":"隔离验证议题","body":%q,"quote":%q,"order":1}]}`,
		summary, "以验证文本与引用锚点为核心的验证性提炼。", quote,
	)
	return RuntimeResult{
		EpisodeNotes:   notes,
		RuntimeVersion: "stub-runtime-v1",
		PromptVersion:  "stub-prompt-v1",
		SkillVersions:  map[string]string{},
	}, nil
}
