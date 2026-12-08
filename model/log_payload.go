package model

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// LogPayload 使用日志正文留存。
//
// 独立于 logs 表的原因：正文是 KB 级大字段，塞进 logs 会让全站读写最热的
// 那张表出现页分裂、索引膨胀、SELECT * 带宽恶化；独立成表后可以给正文
// 单独的保留期、单独清理，也可以随 LOG_SQL_DSN 落到独立的日志库。
//
// 关联方式：request_id 与 logs.request_id 逻辑关联（日志表会被批量删除，
// 所以不建外键）。
type LogPayload struct {
	Id            int64  `json:"id" gorm:"primaryKey"`
	RequestId     string `json:"request_id" gorm:"type:varchar(64);not null;default:'';index:idx_log_payloads_request_id"`
	CreatedAt     int64  `json:"created_at" gorm:"bigint;not null;default:0;index:idx_log_payloads_created_at"`
	UserId        int    `json:"user_id" gorm:"default:0;index"`
	Username      string `json:"username" gorm:"type:varchar(64);default:''"`
	TokenName     string `json:"token_name" gorm:"type:varchar(64);default:''"`
	ModelName     string `json:"model_name" gorm:"type:varchar(128);default:'';index"`
	UpstreamModel string `json:"upstream_model" gorm:"type:varchar(128);default:''"`
	ChannelId     int    `json:"channel_id" gorm:"default:0"`
	IsStream      bool   `json:"is_stream"`
	Attempt       int    `json:"attempt" gorm:"default:0"`

	// 输入：完整请求体（已做 base64 脱敏），仅管理员可见
	InputBytes     int    `json:"input_bytes" gorm:"default:0"`
	InputStored    int    `json:"input_stored" gorm:"default:0"`
	InputTruncated bool   `json:"input_truncated"`
	InputBody      string `json:"-" gorm:"type:text"`

	// 输出：只保存模型回复正文（不含思考内容与响应信封其他参数）
	OutputBytes     int    `json:"output_bytes" gorm:"default:0"`
	OutputStored    int    `json:"output_stored" gorm:"default:0"`
	OutputTruncated bool   `json:"output_truncated"`
	OutputBody      string `json:"-" gorm:"type:text"`

	Compression string `json:"compression" gorm:"type:varchar(16);default:''"`
	// Summary 是体积很小的 JSON：结束原因与异常标记。
	// 注意不要往里塞正文或 usage 明细，它会被列表接口读取。
	Summary string `json:"summary" gorm:"type:text"`
}

func (LogPayload) TableName() string {
	return "log_payloads"
}

// CreateLogPayloadBatch 批量写入，降低事务次数。
func CreateLogPayloadBatch(rows []*LogPayload) error {
	if len(rows) == 0 {
		return nil
	}
	return LOG_DB.CreateInBatches(rows, 100).Error
}

// GetLogPayloadByRequestId 取某个请求最新的一条正文。
// 重试会产生多条（attempt 递增），取最新的那条即可。
func GetLogPayloadByRequestId(requestId string) (*LogPayload, error) {
	if requestId == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var payload LogPayload
	err := LOG_DB.Where("request_id = ?", requestId).Order("id desc").Limit(1).Find(&payload).Error
	if err != nil {
		return nil, err
	}
	if payload.Id == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return &payload, nil
}

// GetLogPayloadRequestIds 批量判断哪些 request_id 有正文留存。
// 列表页一次查询即可标注"是否可查看正文"，不需要往 logs.other 里写标记。
func GetLogPayloadRequestIds(requestIds []string) (map[string]struct{}, error) {
	result := make(map[string]struct{}, len(requestIds))
	if len(requestIds) == 0 {
		return result, nil
	}
	var found []string
	err := LOG_DB.Model(&LogPayload{}).
		Where("request_id IN ?", requestIds).
		Distinct().
		Pluck("request_id", &found).Error
	if err != nil {
		return result, err
	}
	for _, requestId := range found {
		result[requestId] = struct{}{}
	}
	return result, nil
}

// CountLogPayloads 返回当前行数，用于行数预算校准。
func CountLogPayloads() (int64, error) {
	var count int64
	err := LOG_DB.Model(&LogPayload{}).Count(&count).Error
	return count, err
}

// DeleteOldLogPayload 分批删除过期正文。
//
// 不能直接写 DELETE ... LIMIT：PostgreSQL 不支持该语法，SQLite 需要编译选项；
// 也不能写 IN (SELECT ... LIMIT)：MySQL 5.7 明确禁止子查询带 LIMIT。
// 所以统一用"先查 id、再按 id 删"的两步法，三库都安全。
func DeleteOldLogPayload(ctx context.Context, before int64, batch int) (int64, error) {
	if batch <= 0 {
		batch = 500
	}
	var total int64
	for {
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		default:
		}

		var ids []int64
		if err := LOG_DB.Model(&LogPayload{}).
			Where("created_at < ?", before).
			Limit(batch).
			Pluck("id", &ids).Error; err != nil {
			return total, err
		}
		if len(ids) == 0 {
			return total, nil
		}

		deleted := LOG_DB.Where("id IN ?", ids).Delete(&LogPayload{})
		if deleted.Error != nil {
			return total, deleted.Error
		}
		total += deleted.RowsAffected
		if len(ids) < batch {
			return total, nil
		}

		// 分批之间让出，避免长时间占用连接与锁。
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// DeleteLogPayloadByIds 按 id 删除（手动清理用）。
func DeleteLogPayloadByIds(ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	deleted := LOG_DB.Where("id IN ?", ids).Delete(&LogPayload{})
	return deleted.RowsAffected, deleted.Error
}

// DeleteLogPayloadByModel 按模型删除（手动清理用）。
func DeleteLogPayloadByModel(ctx context.Context, modelName string) (int64, error) {
	if modelName == "" {
		return 0, nil
	}
	var total int64
	for {
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		default:
		}

		var ids []int64
		if err := LOG_DB.Model(&LogPayload{}).
			Where("model_name = ?", modelName).
			Limit(500).
			Pluck("id", &ids).Error; err != nil {
			return total, err
		}
		if len(ids) == 0 {
			return total, nil
		}
		deleted := LOG_DB.Where("id IN ?", ids).Delete(&LogPayload{})
		if deleted.Error != nil {
			return total, deleted.Error
		}
		total += deleted.RowsAffected
		if len(ids) < 500 {
			return total, nil
		}
	}
}

// DeleteLogPayloadByUserId 按用户删除（合规请求用）。
func DeleteLogPayloadByUserId(ctx context.Context, userId int) (int64, error) {
	var total int64
	for {
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		default:
		}

		var ids []int64
		if err := LOG_DB.Model(&LogPayload{}).
			Where("user_id = ?", userId).
			Limit(500).
			Pluck("id", &ids).Error; err != nil {
			return total, err
		}
		if len(ids) == 0 {
			return total, nil
		}
		deleted := LOG_DB.Where("id IN ?", ids).Delete(&LogPayload{})
		if deleted.Error != nil {
			return total, deleted.Error
		}
		total += deleted.RowsAffected
		if len(ids) < 500 {
			return total, nil
		}
	}
}

// ExistsLogByRequestIdAndUser 校验普通用户是否有权查看该 request_id。
func ExistsLogByRequestIdAndUser(requestId string, userId int) (bool, error) {
	if requestId == "" || userId <= 0 {
		return false, nil
	}
	var count int64
	err := LOG_DB.Model(&Log{}).
		Where("request_id = ? AND user_id = ?", requestId, userId).
		Count(&count).Error
	return count > 0, err
}

type LogPayloadModelStat struct {
	ModelName string `json:"model_name"`
	Count     int64  `json:"count" gorm:"column:cnt"`
	Stored    int64  `json:"stored" gorm:"column:stored"`
}

// LogPayloadStats 是容量统计。
//
// 注意这里只聚合整数列，不去 SUM(LENGTH(text 列))：后者会把整张表的
// 大字段页全部读出来，几百万行时足以把数据库 buffer pool 冲干净。
// 原始字节数用 input_bytes/output_bytes，落库占用用 input_stored/output_stored，
// 两者都是 in-page 的 int 列，扫描成本极低。
type LogPayloadStats struct {
	TotalCount  int64                 `json:"total_count"`
	StoredBytes int64                 `json:"stored_bytes"`
	OriginBytes int64                 `json:"origin_bytes"`
	Earliest    int64                 `json:"earliest"`
	Latest      int64                 `json:"latest"`
	Models      []LogPayloadModelStat `json:"models"`
}

func GetLogPayloadStats() (*LogPayloadStats, error) {
	stats := &LogPayloadStats{}
	var row struct {
		Cnt      int64 `gorm:"column:cnt"`
		Stored   int64 `gorm:"column:stored"`
		Origin   int64 `gorm:"column:origin"`
		Earliest int64 `gorm:"column:earliest"`
		Latest   int64 `gorm:"column:latest"`
	}
	err := LOG_DB.Model(&LogPayload{}).
		Select("count(*) as cnt, coalesce(sum(input_stored + output_stored), 0) as stored, coalesce(sum(input_bytes + output_bytes), 0) as origin, coalesce(min(created_at), 0) as earliest, coalesce(max(created_at), 0) as latest").
		Scan(&row).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	stats.TotalCount = row.Cnt
	stats.StoredBytes = row.Stored
	stats.OriginBytes = row.Origin
	stats.Earliest = row.Earliest
	stats.Latest = row.Latest

	var models []LogPayloadModelStat
	err = LOG_DB.Model(&LogPayload{}).
		Select("model_name, count(*) as cnt, coalesce(sum(input_stored + output_stored), 0) as stored").
		Group("model_name").
		Order("cnt desc").
		Limit(10).
		Scan(&models).Error
	if err != nil {
		return stats, nil
	}
	stats.Models = models
	return stats, nil
}
