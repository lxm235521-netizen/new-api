package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	log_payload_setting "github.com/QuantumNous/new-api/setting/log_payload_setting"

	"github.com/gin-gonic/gin"
)

// GetLogPayload 返回某次请求留存的正文。
//
// 权限：
//   - 普通用户只能查自己名下的 request_id，且只能看到配置允许的模型输出；
//   - 输入正文永远不下发给普通用户；
//   - 管理员需要具备 audit 权限才能看输入（可由 input_root_only 收到 root）。
func GetLogPayload(c *gin.Context) {
	requestId := strings.TrimSpace(c.Query("request_id"))
	if requestId == "" {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "request_id is required"})
		return
	}
	// 正文属于用户通信内容，禁止任何中间层缓存。
	c.Header("Cache-Control", "no-store")

	viewerId := c.GetInt("id")
	viewerRole := c.GetInt("role")
	isAdmin := viewerRole >= common.RoleAdminUser

	canViewInput := false
	if isAdmin {
		snapshot := log_payload_setting.GetSnapshot()
		if snapshot.InputRootOnly {
			canViewInput = viewerRole >= common.RoleRootUser
		} else if viewerRole >= common.RoleRootUser {
			canViewInput = true
		} else {
			viewer, err := model.GetUserById(viewerId, false)
			canViewInput = err == nil && viewer != nil && viewer.HasAdminPermission(model.AdminPermissionAudit)
		}
	}

	view, err := service.GetLogPayloadView(requestId, viewerId, isAdmin, canViewInput)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrLogPayloadForbidden):
			c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "无权查看该请求的正文"})
		case errors.Is(err, service.ErrLogPayloadNotFound):
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "该请求没有留存正文"})
		default:
			common.ApiError(c, err)
		}
		return
	}

	// 敏感数据访问留痕：查得到"谁在什么时候看了谁的对话"。
	fields := make([]string, 0, 2)
	if view.Input != nil && view.Input.Visible {
		fields = append(fields, "input")
	}
	if view.Output != nil && view.Output.Visible {
		fields = append(fields, "output")
	}
	if len(fields) > 0 {
		model.RecordLog(viewerId, model.LogTypeManage,
			fmt.Sprintf("查看日志正文 request_id=%s model=%s fields=%s", view.RequestId, view.ModelName, strings.Join(fields, ",")))
	}

	common.ApiSuccess(c, view)
}

// GetLogPayloadStats 返回容量统计与队列运行状态（仅 root）。
func GetLogPayloadStats(c *gin.Context) {
	stats, err := model.GetLogPayloadStats()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	snapshot := log_payload_setting.GetSnapshot()
	common.ApiSuccess(c, gin.H{
		"stats":           stats,
		"queue":           service.LogPayloadQueueStats(),
		"retention_hours": snapshot.RetentionHours,
		"mode":            snapshot.Mode,
	})
}

type deleteLogPayloadRequest struct {
	Mode   string `json:"mode"`    // before | model | user
	Before int64  `json:"before"`  // mode=before 时的时间戳
	Model  string `json:"model"`   // mode=model 时的模型名
	UserId int    `json:"user_id"` // mode=user 时的用户 id
}

// DeleteLogPayload 手动清理正文（仅 root）。
func DeleteLogPayload(c *gin.Context) {
	var req deleteLogPayloadRequest
	if c.Request != nil && c.Request.Body != nil {
		if err := common.DecodeJson(c.Request.Body, &req); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "参数解析失败: " + err.Error()})
			return
		}
	}

	var (
		deleted int64
		err     error
	)
	switch req.Mode {
	case "before":
		if req.Before <= 0 {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "before 必须为正整数时间戳"})
			return
		}
		deleted, err = model.DeleteOldLogPayload(c.Request.Context(), req.Before, 500)
	case "model":
		if strings.TrimSpace(req.Model) == "" {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "model 不能为空"})
			return
		}
		deleted, err = model.DeleteLogPayloadByModel(c.Request.Context(), req.Model)
	case "user":
		if req.UserId <= 0 {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "user_id 必须为正整数"})
			return
		}
		deleted, err = model.DeleteLogPayloadByUserId(c.Request.Context(), req.UserId)
	default:
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "mode 必须是 before / model / user"})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	service.AdjustLogPayloadRowCount(deleted)
	model.RecordLog(c.GetInt("id"), model.LogTypeManage,
		fmt.Sprintf("手动清理日志正文 mode=%s model=%s user_id=%d before=%d 删除 %d 条", req.Mode, req.Model, req.UserId, req.Before, deleted))
	common.ApiSuccess(c, gin.H{"deleted": deleted})
}
