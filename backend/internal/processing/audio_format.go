package processing

// 按实际音轨识别音频格式（#667 / 风险 R1）。
//
// 旧版只凭 URL 后缀 × 响应 Content-Type 的精确匹配做判断：订阅源缺失类型、
// 网关返回通用二进制、CDN 写错类型都会把有效音频拒之门外。识别路径只作为
// 下载后的二次验证：声明信息仅作参考，实际容器与音轨以受限媒体工具的探测
// 结果为准；只凭文件头不得上传——完整解码仍发生在转写规划（planParts），
// 该处结论继续作为上传前的最终闸门。
//
// 错误码保持可区分：audio_source_rejected（网页/接口报错等文本内容）、
// audio_no_track（容器有效但无音轨）、audio_format_unsupported（未支持容器）、
// audio_decode_failed（无法解析）。日志不携带任何签名 URL。

import (
	"context"
	"encoding/json"
	"os"
	"strings"
)

const (
	// AudioErrorSourceRejected 表示响应内容是网页/文本/接口报错，不是音频。
	AudioErrorSourceRejected = "audio_source_rejected"
	// AudioErrorNoTrack 表示容器可解析但没有音轨。
	AudioErrorNoTrack = "audio_no_track"
	// AudioErrorDecodeFailed 与 audio_parts.go 的字面量一致：无法解码。
	AudioErrorDecodeFailed = "audio_decode_failed"
)

// ffprobe 结构按需字段；未知字段直接忽略。
type audioProbeResult struct {
	Format struct {
		FormatName string `json:"format_name"`
	} `json:"format"`
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
	} `json:"streams"`
}

// looksLikeTextContent 粗判「响应是文本而不是音频」：网页、登录页、接口报错、
// 播放列表文本的共同特征是几乎全部字节可打印且含标签/JSON 结构。真实音频
// 首块必带大量非可打印字节。
func looksLikeTextContent(head []byte) bool {
	if len(head) == 0 {
		return false
	}
	nonPrintable := 0
	for _, b := range head {
		if b < 0x09 || (b > 0x0D && b < 0x20) || b >= 0x7F {
			nonPrintable++
		}
	}
	if nonPrintable*100 > len(head)*2 { // 超过 2% 非可打印即视为二进制
		return false
	}
	text := strings.ToLower(string(head))
	return strings.Contains(text, "<!doctype") ||
		strings.Contains(text, "<html") ||
		strings.Contains(text, "<?xml") ||
		strings.Contains(text, "{\"") ||
		strings.Contains(text, "{\"err")
}

// audioFormatForContainer 把 ffprobe 的 format_name 映射到受支持的
// (扩展名, 媒体类型)。第二返回值为 false 表示容器未受支持。
func audioFormatForContainer(formatName string, hasVideo bool) (string, string, bool) {
	name := strings.ToLower(formatName)
	switch {
	case strings.Contains(name, "mp3"):
		return "mp3", "audio/mpeg", true
	case strings.Contains(name, "mp4"), strings.Contains(name, "mov"), strings.Contains(name, "m4a"),
		strings.Contains(name, "3gp"), strings.Contains(name, "3g2"), strings.Contains(name, "mj2"):
		// MP4 家族按实际流形态落位：仅音轨即 M4A（AAC 在 M4A 容器内不得当作
		// 裸 AAC 保存），带视频轨保留 MP4 容器声明。
		if hasVideo {
			return "mp4", "video/mp4", true
		}
		return "m4a", "audio/mp4", true
	case strings.Contains(name, "aac"):
		// 裸 ADTS AAC：容器映射回 aac/audio/aac（M4A 内 AAC 已在上方按
		// MP4 家族落位为 m4a/audio/mp4，不受此分支影响）。
		return "aac", "audio/aac", true
	case strings.Contains(name, "wav"), strings.Contains(name, "wave"):
		return "wav", "audio/wav", true
	case strings.Contains(name, "ogg"):
		return "ogg", "audio/ogg", true
	case strings.Contains(name, "asf"):
		return "wma", "audio/x-ms-wma", true
	case strings.Contains(name, "amr"):
		return "amr", "audio/amr", true
	case strings.Contains(name, "avi"):
		return "avi", "video/x-msvideo", true
	case strings.Contains(name, "flv"):
		return "flv", "video/x-flv", true
	case strings.Contains(name, "mpeg"), strings.Contains(name, "mp2"), strings.Contains(name, "ts"):
		return "mpeg", "video/mpeg", true
	default:
		return "", "", false
	}
}

// identifyAudioFromProbe 用受限媒体工具探测文件的实际容器与音轨。
// 返回 (扩展名, 媒体类型, 错误)。探测复用 runMedia 的受限约束：
// 只允许 file 协议与音频/容器 demuxer 白名单，不给任何网络或引用能力。
func identifyAudioFromProbe(ctx context.Context, path string) (string, string, error) {
	out, err := runMedia(ctx, "ffprobe",
		"-show_entries", "format=format_name",
		"-show_entries", "stream=codec_type,codec_name",
		"-of", "json", path)
	if err != nil {
		// 归一为存储层错误（非可重试）：AdapterError 会被
		// classifyAudioRequestError 误判为可重试的下载失败，导致内容问题
		// 触发额外整集下载。
		return "", "", newAudioStoreError(
			AudioErrorDecodeFailed,
			"音频无法解析，请检查文件是否损坏后重试。",
			false,
		)
	}
	var probe audioProbeResult
	if unmarshalErr := json.Unmarshal([]byte(out), &probe); unmarshalErr != nil {
		return "", "", newAudioStoreError(AudioErrorDecodeFailed, "音频探测结果无法解析，请检查文件后重试。", false)
	}
	hasAudio := false
	hasVideo := false
	for _, stream := range probe.Streams {
		switch stream.CodecType {
		case "audio":
			hasAudio = true
		case "video":
			hasVideo = true
		}
	}
	if !hasAudio {
		return "", "", newAudioStoreError(
			AudioErrorNoTrack,
			"音频文件中没有可用的音轨，请检查来源后重试。",
			false,
		)
	}
	extension, mediaType, supported := audioFormatForContainer(probe.Format.FormatName, hasVideo)
	if !supported {
		return "", "", newAudioStoreError(
			AudioErrorFormatUnsupported,
			"episode audio container is not supported",
			false,
		)
	}
	return extension, mediaType, nil
}

// rejectTextContentFile 读取文件头部做文本内容粗判：网页/登录页/接口报错/
// 播放列表文本一律拒绝，错误码可区分（audio_source_rejected）。
func rejectTextContentFile(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return nil // 打不开的留给后续探测/上传路径报更准确的错
	}
	defer file.Close()
	head := make([]byte, 2048)
	n, _ := file.Read(head)
	if looksLikeTextContent(head[:n]) {
		return newAudioStoreError(
			AudioErrorSourceRejected,
			"episode audio response is not audio content",
			false,
		)
	}
	return nil
}
