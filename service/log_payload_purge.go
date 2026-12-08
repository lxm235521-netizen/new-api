package service

import (
	"context"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	log_payload_setting "github.com/QuantumNous/new-api/setting/log_payload_setting"

	"github.com/bytedance/gopkg/util/gopool"
)

// 正文留存按小时过期清理。
//
// 保留期由后台设置 log_payload_setting.retention_hours 控制（小时），
// 清理任务每小时跑一次；管理员把保留期改小后，保存配置的那一刻会额外
// 触发一次清理，不需要等下一个整点。
const logPayloadPurgeInterval = time.Hour

// StartLogPayloadPurgeTask 在 master 节点启动清理任务。
func StartLogPayloadPurgeTask() {
	if !common.IsMasterNode {
		return
	}
	gopool.Go(func() {
		ticker := time.NewTicker(logPayloadPurgeInterval)
		defer ticker.Stop()
		for {
			PurgeExpiredLogPayload(context.Background())
			<-ticker.C
		}
	})
}

// PurgeExpiredLogPayload 删除超过保留期的正文，返回删除条数。
func PurgeExpiredLogPayload(ctx context.Context) int64 {
	snapshot := log_payload_setting.GetSnapshot()
	hours := snapshot.RetentionHours
	if hours <= 0 {
		return 0
	}
	before := common.GetTimestamp() - int64(hours)*3600
	deleted, err := model.DeleteOldLogPayload(ctx, before, 500)
	if err != nil {
		common.SysError("failed to purge expired log payloads: " + err.Error())
		return 0
	}
	if deleted > 0 {
		AdjustLogPayloadRowCount(deleted)
		common.SysLog(fmt.Sprintf("purged %d expired log payload(s), retention=%dh", deleted, hours))
	}
	return deleted
}

// TriggerLogPayloadPurgeAsync 供配置变更时异步触发一次清理。
func TriggerLogPayloadPurgeAsync() {
	gopool.Go(func() {
		PurgeExpiredLogPayload(context.Background())
	})
}
