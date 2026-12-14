package processing

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

type FeishuRetryResolution struct {
	ExistingURL     string `json:"existing_url"`
	ConfirmedAbsent bool   `json:"confirmed_absent"`
}

type FeishuRetryCheckError struct {
	Message string
}

func (e *FeishuRetryCheckError) Error() string {
	return e.Message
}

func feishuRetryState(db *gorm.DB, run models.EpisodeProcessingRun) (models.ProcessingCheckpoint, feishuCheckpoint, error) {
	var stored models.ProcessingCheckpoint
	var state feishuCheckpoint
	if run.Status != models.ProcessingRunStatusFailed {
		return stored, state, ErrRetryUnsafe
	}
	switch run.ErrorCode {
	case "lark_drive_result_unknown", "lark_minutes_result_unknown", "lark_result_unknown", "external_result_unknown":
	default:
		return stored, state, ErrRetryUnsafe
	}
	err := db.Where("run_id = ? AND step = ?", run.ID, StepTranscription).First(&stored).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return stored, state, ErrRetryUnsafe
	}
	if err != nil {
		return stored, state, err
	}
	if stored.Adapter != feishuMinutesAdapterName || stored.AdapterVersion != feishuMinutesAdapterVersion ||
		stored.Status != ExternalProgressWaiting || !checkpointIsValid(stored) {
		return stored, state, ErrRetryUnsafe
	}
	state, err = decodeFeishuCheckpoint(json.RawMessage(stored.StateJSON))
	if err != nil || state.AudioDigest != run.AudioDigest {
		return stored, state, ErrRetryUnsafe
	}
	switch state.Phase {
	case feishuPhaseDriveIntent:
		if run.ErrorCode == "lark_minutes_result_unknown" || state.FileToken != "" || state.MinuteToken != "" {
			return stored, state, ErrRetryUnsafe
		}
	case feishuPhaseMinutesIntent:
		if run.ErrorCode == "lark_drive_result_unknown" || !larkTokenPattern.MatchString(state.FileToken) || state.MinuteToken != "" {
			return stored, state, ErrRetryUnsafe
		}
	default:
		return stored, state, ErrRetryUnsafe
	}
	return stored, state, nil
}

func (a *FeishuMinutesAdapter) resolveRetry(
	ctx context.Context,
	episodeID uint,
	state feishuCheckpoint,
	resolution FeishuRetryResolution,
) (feishuCheckpoint, error) {
	resolution.ExistingURL = strings.TrimSpace(resolution.ExistingURL)
	if resolution.ConfirmedAbsent && resolution.ExistingURL != "" {
		return state, ErrRetryUnsafe
	}
	audioPath, digest, err := a.readyAudio(ctx, episodeID)
	if err != nil || digest != state.AudioDigest {
		return state, ErrProcessingInputUnavailable
	}
	directory, name, err := validateReadyAudioPath(audioPath)
	if err != nil {
		return state, ErrProcessingInputUnavailable
	}
	if len(state.Parts) > 0 {
		name = state.partName(audioPath)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if state.Phase == feishuPhaseDriveIntent {
		token, err := a.findRetryDriveFile(ctx, directory, name, resolution.ExistingURL)
		if err != nil {
			return state, err
		}
		if token != "" {
			state.Phase, state.FileToken = feishuPhaseDriveUploaded, token
			return state, nil
		}
		if !resolution.ConfirmedAbsent {
			return state, &FeishuRetryCheckError{Message: "云空间根目录未找到对应音频。请在飞书核对后，选择「确认未创建，继续」。"}
		}
		state.Phase = feishuPhaseDriveReady
		return state, nil
	}
	if resolution.ConfirmedAbsent {
		state.Phase = feishuPhaseMinutesReady
		return state, nil
	}
	minuteURL, token, err := a.findRetryMinute(ctx, directory, name, resolution.ExistingURL)
	if err != nil {
		return state, err
	}
	state.Phase, state.MinuteURL, state.MinuteToken = feishuPhaseMinutesCreated, minuteURL, token
	return state, nil
}

func (a *FeishuMinutesAdapter) findRetryDriveFile(ctx context.Context, directory, name, existingURL string) (string, error) {
	var requestedToken string
	if existingURL != "" {
		_, requestedToken = feishuRetryLink(existingURL, "file")
		if requestedToken == "" {
			return "", &FeishuRetryCheckError{Message: "请粘贴飞书云空间里的音频文件链接。"}
		}
	}
	output, err := a.runner.Run(ctx, directory, "drive", "files", "list", "--as", "user", "--format", "json")
	var response struct {
		OK   bool `json:"ok"`
		Data struct {
			HasMore *bool `json:"has_more"`
			Files   []struct {
				Name  string `json:"name"`
				Token string `json:"token"`
				Type  string `json:"type"`
			} `json:"files"`
		} `json:"data"`
	}
	if err != nil || strictJSONDecode(output, &response) != nil || !response.OK ||
		response.Data.HasMore == nil || *response.Data.HasMore || response.Data.Files == nil {
		return "", &FeishuRetryCheckError{Message: "暂时无法核对飞书云空间，请检查用户授权后再试。"}
	}
	var match string
	for _, file := range response.Data.Files {
		if file.Name != name || file.Type != "file" ||
			(requestedToken != "" && file.Token != requestedToken) {
			continue
		}
		if !larkTokenPattern.MatchString(file.Token) {
			return "", &FeishuRetryCheckError{Message: "云空间有同名音频，但飞书未提供可核对的文件链接。"}
		}
		if match != "" && match != file.Token {
			return "", &FeishuRetryCheckError{Message: "飞书有多个同名音频。请粘贴核对过的音频文件链接。"}
		}
		match = file.Token
	}
	if match == "" && requestedToken != "" {
		return "", &FeishuRetryCheckError{Message: "这个链接与云空间根目录中本集的音频不匹配。"}
	}
	return match, nil
}

func (a *FeishuMinutesAdapter) findRetryMinute(ctx context.Context, directory, name, existingURL string) (string, string, error) {
	minuteURL, token := feishuRetryLink(existingURL, "minutes")
	if token == "" {
		return "", "", &FeishuRetryCheckError{Message: "请粘贴这集在飞书妙记里的链接。"}
	}
	params, _ := json.Marshal(map[string]string{"minute_token": token})
	output, err := a.runner.Run(ctx, directory, "minutes", "minutes", "get", "--params", string(params), "--as", "user", "--format", "json")
	var response struct {
		OK   bool `json:"ok"`
		Data struct {
			Minute struct {
				Title string `json:"title"`
				Token string `json:"token"`
			} `json:"minute"`
		} `json:"data"`
	}
	if err != nil || strictJSONDecode(output, &response) != nil || !response.OK {
		return "", "", &FeishuRetryCheckError{Message: "暂时无法核对这条妙记。请确认链接和飞书授权，妙记仍在生成时可以稍后再试。"}
	}
	minute := response.Data.Minute
	if minute.Token != token || (minute.Title != name && minute.Title != strings.TrimSuffix(name, filepath.Ext(name))) {
		return "", "", &FeishuRetryCheckError{Message: "这条妙记与本集音频不匹配。"}
	}
	return minuteURL, token, nil
}

func feishuRetryLink(raw, resource string) (string, string) {
	link, err := url.Parse(raw)
	if err != nil || link.Scheme != "https" || link.User != nil || link.Port() != "" {
		return "", ""
	}
	host := strings.ToLower(link.Hostname())
	for _, suffix := range feishuLinkHosts {
		if host != suffix && !strings.HasSuffix(host, "."+suffix) {
			continue
		}
		parts := strings.Split(strings.Trim(link.Path, "/"), "/")
		if len(parts) < 2 || parts[len(parts)-2] != resource || !larkTokenPattern.MatchString(parts[len(parts)-1]) {
			return "", ""
		}
		token := parts[len(parts)-1]
		canonical := url.URL{Scheme: "https", Host: host, Path: "/" + resource + "/" + token}
		return canonical.String(), token
	}
	return "", ""
}
