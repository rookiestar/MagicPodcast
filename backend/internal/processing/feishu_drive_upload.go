package processing

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"magicpodcast/internal/logger"
)

const (
	driveUploadAuthorizationUnavailable = "lark_drive_auth_check_unavailable"
	driveUploadFailureFilename          = "drive-upload-failures.jsonl"
)

// Feishu returns a hexadecimal log ID in structured errors. Reject arbitrary
// text rather than persisting it as a request reference.
var feishuRequestLogID = regexp.MustCompile(`^[0-9A-Fa-f]{24,64}$`)

func (a *FeishuMinutesAdapter) verifyDriveUploadAuthorization(ctx context.Context, request TranscriptionRequest, dir string) error {
	checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	output, commandErr := a.runFeishuPhase(checkCtx, request.RunID, "drive_authorization_check", dir,
		"auth", "status", "--json", "--verify")
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := driveUploadAuthorizationError(output, commandErr); err != nil {
		a.recordDriveUploadFailure(request, feishuDriveFailure{
			Stage: "authorization_check", Outcome: "not_started", ErrorCode: classifyAdapterError(err).code,
		}, commandErr)
		return err
	}
	return nil
}

func driveUploadAuthorizationError(output []byte, commandErr error) error {
	if commandErr != nil {
		mapped, _ := classifyLarkCommandError(commandErr)
		switch classifyAdapterError(mapped).code {
		case "lark_auth_expired", "lark_permission_denied", "lark_cli_unavailable":
			return mapped
		}
	} else {
		var status struct {
			Identities struct {
				User struct {
					Status    string `json:"status"`
					Available bool   `json:"available"`
					Verified  bool   `json:"verified"`
					Scope     string `json:"scope"`
				} `json:"user"`
			} `json:"identities"`
		}
		if strictJSONDecode(output, &status) == nil {
			user := status.Identities.User
			switch user.Status {
			case "missing", "not_configured", "expired":
				return NewAdapterError("lark_auth_expired", "Feishu user login is required before Drive upload", false)
			case "ready", "needs_refresh":
				if user.Available && user.Verified {
					// Some credential providers do not report scopes. For a
					// reported scope list, accept the file upload scope or
					// either broader scope accepted by the Drive API.
					if scopes := strings.Fields(user.Scope); len(scopes) > 0 &&
						!slices.Contains(scopes, "drive:file:upload") &&
						!slices.Contains(scopes, "drive:file") &&
						!slices.Contains(scopes, "drive:drive") {
						return NewAdapterError("lark_permission_denied", "Feishu user lacks the Drive upload scope", false)
					}
					return nil
				}
			}
		}
	}
	return NewAdapterError(driveUploadAuthorizationUnavailable, "Feishu user authorization could not be verified before upload", true)
}

type feishuDriveFailure struct {
	RunID        uint      `json:"run_id"`
	EpisodeID    uint      `json:"episode_id"`
	OccurredAt   time.Time `json:"occurred_at"`
	Stage        string    `json:"stage"`
	Outcome      string    `json:"outcome"`
	ErrorCode    string    `json:"error_code"`
	Reason       string    `json:"reason,omitempty"`
	CLIExitCode  *int      `json:"cli_exit_code,omitempty"`
	ProviderCode int64     `json:"provider_code,omitempty"`
	RequestID    string    `json:"request_id,omitempty"`
}

func (a *FeishuMinutesAdapter) recordDriveUploadFailure(request TranscriptionRequest, failure feishuDriveFailure, err error) {
	failure.RunID = request.RunID
	failure.EpisodeID = request.EpisodeID
	failure.OccurredAt = a.nowUTC()
	if errors.Is(err, context.DeadlineExceeded) {
		failure.Reason = "timeout"
	}
	var commandErr *larkCommandError
	if errors.As(err, &commandErr) {
		failure.CLIExitCode = &commandErr.exitCode
		envelope, ok := decodeLarkErrorEnvelope(commandErr.stderr)
		if !ok {
			envelope, ok = decodeLarkUploadProgressError(commandErr.stderr)
		}
		if !ok {
			envelope, ok = decodeLarkErrorEnvelope(commandErr.stdout)
		}
		if ok {
			code := rawJSONScalar(envelope.Error.Code)
			if code == "" {
				code = rawJSONScalar(envelope.Code)
			}
			if providerCode, parseErr := strconv.ParseInt(code, 10, 32); parseErr == nil {
				failure.ProviderCode = providerCode
			}
			if feishuRequestLogID.MatchString(envelope.Error.LogID) {
				failure.RequestID = envelope.Error.LogID
			}
		}
	}

	fields := map[string]any{
		"run_id": failure.RunID, "episode_id": failure.EpisodeID,
		"stage": failure.Stage, "outcome": failure.Outcome, "error_code": failure.ErrorCode,
	}
	if failure.Reason != "" {
		fields["reason"] = failure.Reason
	}
	if failure.CLIExitCode != nil {
		fields["cli_exit_code"] = *failure.CLIExitCode
	}
	if failure.ProviderCode != 0 {
		fields["provider_code"] = failure.ProviderCode
	}
	if failure.RequestID != "" {
		fields["request_id"] = failure.RequestID
	}
	if a.appendDriveUploadFailure(failure) != nil {
		fields["diagnostic_write_failed"] = true
	}
	logger.WithFields(fields).Warn("Feishu Drive upload failed")
}

func (a *FeishuMinutesAdapter) appendDriveUploadFailure(failure feishuDriveFailure) error {
	dir, err := a.runDirectory(failure.RunID)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, driveUploadFailureFilename), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	writeErr := json.NewEncoder(file).Encode(failure)
	return errors.Join(writeErr, file.Close())
}
