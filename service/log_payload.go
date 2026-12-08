package service

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	log_payload_setting "github.com/QuantumNous/new-api/setting/log_payload_setting"
)

// 正文读取与权限判定。
//
// 权限矩阵（读时判定，不落快照，便于随时收回）：
//
//	查看者                      输入          输出
//	root / 具备 audit 权限的管理员  ✅            ✅
//	其他管理员                    ❌(可配置)     ✅
//	普通用户（日志属主本人）        ❌           仅当模型在 user_visible_models 内
//	其他用户                     ❌            ❌
var (
	ErrLogPayloadNotFound  = errors.New("log payload not found")
	ErrLogPayloadForbidden = errors.New("log payload forbidden")
)

// LogPayloadBodyView 是正文单侧的返回结构。
// 不可见时不返回正文，只给出原因，前端据此展示灰态而不是报错。
type LogPayloadBodyView struct {
	Visible   bool   `json:"visible"`
	Reason    string `json:"reason,omitempty"`
	Content   string `json:"content,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	Truncated bool   `json:"truncated"`
}

type LogPayloadView struct {
	RequestId     string              `json:"request_id"`
	ModelName     string              `json:"model_name"`
	UpstreamModel string              `json:"upstream_model"`
	CreatedAt     int64               `json:"created_at"`
	IsStream      bool                `json:"is_stream"`
	Username      string              `json:"username,omitempty"`
	TokenName     string              `json:"token_name,omitempty"`
	Input         *LogPayloadBodyView `json:"input"`
	Output        *LogPayloadBodyView `json:"output"`
	Summary       map[string]any      `json:"summary,omitempty"`
}

// GetLogPayloadView 读取某次请求的正文，并按查看者身份裁剪。
//
// canViewInput 由调用方根据管理员权限算好传入（输入永远对普通用户不可见）。
func GetLogPayloadView(requestId string, viewerId int, isAdmin bool, canViewInput bool) (*LogPayloadView, error) {
	if requestId == "" {
		return nil, ErrLogPayloadNotFound
	}

	payload, err := model.GetLogPayloadByRequestId(requestId)
	if err != nil {
		return nil, ErrLogPayloadNotFound
	}

	if !isAdmin {
		owned, ownErr := model.ExistsLogByRequestIdAndUser(requestId, viewerId)
		if ownErr != nil {
			return nil, ownErr
		}
		if !owned {
			return nil, ErrLogPayloadForbidden
		}
	}

	snapshot := log_payload_setting.GetSnapshot()
	canViewOutput := isAdmin || snapshot.UserCanSeeOutput(payload.ModelName)

	view := &LogPayloadView{
		RequestId:     payload.RequestId,
		ModelName:     payload.ModelName,
		UpstreamModel: payload.UpstreamModel,
		CreatedAt:     payload.CreatedAt,
		IsStream:      payload.IsStream,
		Username:      payload.Username,
		TokenName:     payload.TokenName,
		Summary:       parseLogPayloadSummary(payload.Summary),
	}

	view.Input = buildLogPayloadBodyView(payload.InputBody, payload.InputBytes, payload.InputTruncated, canViewInput, "admin_only")
	view.Output = buildLogPayloadBodyView(payload.OutputBody, payload.OutputBytes, payload.OutputTruncated, canViewOutput, "admin_only")
	return view, nil
}

func buildLogPayloadBodyView(encoded string, originBytes int, truncated bool, visible bool, hiddenReason string) *LogPayloadBodyView {
	if !visible {
		return &LogPayloadBodyView{Visible: false, Reason: hiddenReason}
	}
	decoded, err := DecodeLogPayloadBody(encoded)
	if err != nil {
		return &LogPayloadBodyView{Visible: false, Reason: "decode_failed"}
	}
	return &LogPayloadBodyView{
		Visible:   true,
		Content:   string(decoded),
		Bytes:     originBytes,
		Truncated: truncated,
	}
}

func parseLogPayloadSummary(raw string) map[string]any {
	if raw == "" {
		return nil
	}
	var summary map[string]any
	if err := common.UnmarshalJsonStr(raw, &summary); err != nil {
		return nil
	}
	return summary
}
