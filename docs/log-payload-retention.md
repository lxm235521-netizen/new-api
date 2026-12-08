# 使用日志正文留存与查看（Log Payload Inspector）— 设计方案

> 目标：在使用日志里按条查看**指定模型**的请求输入与响应输出，输入仅管理员可见，输出可按模型配置为「用户可见 / 仅管理员可见」，同时不给数据库和磁盘带来明显压力。

本文是设计稿，尚未实现。第 9 节给出文件级改动清单，第 10 节给出分期计划。

---

## 1. 结论先行

1. **不要往 `logs` 表加列，也不要把正文塞进 `logs.other`。** 正文是 KB 级大字段，`logs` 是全站读写最热的表（列表、统计、`SumUsedQuota`、RPM/TPM 都在扫它），一旦混入大字段，页分裂、索引膨胀、`SELECT *` 带宽全都会劣化，且 SQLite 下会导致单文件暴涨、`VACUUM` 困难。
2. **落一张独立表 `log_payloads`（放在 `LOG_DB`，即日志库/独立日志 DSN），只塞"异常/白名单命中"的记录。** 正文压缩后存 TEXT，硬上限 60KB（原因见 5.3），保留期在系统设置里**按小时**配置（默认 168 小时 = 7 天），过期由后台任务自动清理。
3. **采集默认采用「白名单模型 + 异常才落库」**：请求期间只在内存里缓存受限大小的正文，**请求结束时会话里计算是否异常，只有异常或命中采样的才写库**。正常请求对 DB 和磁盘的开销是 **0**，这是解决"数据库/磁盘负担"最有效的一招，比任何压缩算法都管用。
4. **权限在读取时判定，不落权限快照。** 管理员随时改「哪些模型输出对用户可见」，立即对历史日志生效（合规上也可随时收回）。
5. 采集钩子复用现有 `prompt_audit` 的挂载点（13 处，已覆盖 7 种入口 + 流式 + 非流式输出），不新增渠道分支；新增一个"第二落点"，`prompt_audit` 行为保持完全兼容。

---

## 2. 现状盘点：可复用的底座

| 已有能力 | 位置 | 对本需求的价值 |
|---|---|---|
| 请求体访问（含 passthrough） | `common/body_storage.go`、`common.GetBodyStorage` | 输入正文唯一可靠来源，已在 6 个 handler 的 passthrough 分支用到 |
| 已转换后的上游请求体 | `relay/*_handler.go` 的 `service.AuditPrompt(c, info, input, jsonData)` | 输入正文（已注入系统提示词、已参数覆盖）直接可拿 |
| 非流式上游响应体 | `relay/channel/{openai,gemini,claude}/*.go` 的 `AuditPrompt(..., output, responseBody)` | 输出正文直接可拿 |
| 流式上游分片 | `relay/helper/stream_scanner.go:238` | 思考内容就在这里，逐行可见 |
| 请求关联键 | `middleware/request-id.go`（全局 `RequestId()`）+ `logs.request_id`（已建索引） | 日志 ↔ 正文的行级关联键，无需新增关联字段 |
| 模型/用户过滤（支持 `*` 通配与前缀匹配） | `service/prompt_audit.go:180` `matchModel` | 直接复用，`gemini-3.8-flash*` 这种写法天然支持 |
| 三个 DB 都兼容的迁移方式 | `model/main.go:372` `migrateLOGDB()` → `LOG_DB.AutoMigrate` | 新增表零成本 |
| 大字段截断 + UTF-8 边界修正 | `service/prompt_audit.go:352` `trimIncompleteTrailingRune` | 复用 |
| 后台设置热生效 + 变更留痕 | `setting/config` 注册 + `controller/option.go:341` | 新设置项照抄这个模式 |

**结论**：不需要改任何渠道适配器，只需要把现有钩子的数据接一路到新的存储层。

---

## 3. 总体设计

```
                        ┌──────────────────────────────────────────────┐
  client ──► relay ────►│ CaptureBus（gin.Context 内，纯内存）          │
                        │  · input  : 上游请求体 / 客户端原始 body       │
                        │  · output : 非流式 body / 流式分片（头尾采样） │
                        │  · 预算：单请求 ≤ 256KB，超限即停              │
                        └───────────────┬──────────────────────────────┘
                                        │ 请求结束 (RecordConsumeLog / RecordErrorLog)
                                        ▼
                        ┌──────────────────────────────────────────────┐
                        │ 策略判定 Decide()                             │
                        │  1. 模型命中白名单？                          │
                        │  2. 触发条件：always / anomaly / sample%      │
                        │  3. 全局容量闸门是否已超预算？                 │
                        └───────────────┬──────────────────────────────┘
                            拒绝 ─────────┴───────── 接受
                              │                        │
                         直接丢弃（0 IO）               ▼
                                        ┌──────────────────────────────┐
                                        │ 异步批量写入（cap 队列 + 定时 flush）│
                                        │  gzip → base64 → TEXT 列       │
                                        └───────────────┬──────────────┘
                                                        ▼
                                        ┌──────────────────────────────┐
                                        │ log_payloads（LOG_DB，TTL 7d） │
                                        └───────────────┬──────────────┘
                                                        │ 读时权限判定
  使用日志「查看正文」 ◄──────────────────────────────────┘
```

三层互不耦合：采集层只管"拿到字节"，存储层只管"低成本存"，展示层只管"按权限取"。

---

## 4. 采集层

### 4.1 挂载点（复用现有 13 处钩子，不新增）

现有 `service.AuditPrompt` / `service.AuditRequestBodyStorage` 调用点全部保留，内部改成"先喂 `CaptureBus`，再喂旧的文件审计"：

```go
// service/log_capture.go
func capturePromptPayload(c *gin.Context, info *relaycommon.RelayInfo, direction string, payload []byte) {
    // 1. 内部缓冲（未命中白名单时零开销）
    // 2. 之后再走原有 JSONL 文件审计
}
```

| 方向 | 钩子 | 覆盖范围 |
|---|---|---|
| input | `relay/{compatible,responses,claude,gemini,image,embedding,rerank}_handler.go` + 各 handler 的 passthrough 分支 | 7 种入口，2 种模式 |
| output（非流式） | `relay/channel/{openai,gemini,claude}` 4 处 | 全部非流式渠道 |
| output（流式） | `relay/helper/stream_scanner.go` | 全部流式渠道（含 Gemini） |

> 注：`prompt_audit` 的输入钩子记的是**已转换的上游请求体**（含渠道系统提示词注入、参数覆盖）。这正是排查"上游到底收到了什么"需要的，保留即可。

### 4.2 输出只保留"回复正文"（不存思考内容、不存响应信封）

这是最终确定的口径，也是控制体积最关键的一步：

- **只存模型真正回复给用户的文本**。
- 丢弃：Gemini 的 `part.thought=true` 片段、OpenAI 的 `reasoning_content`、Claude 的 `thinking` / `redacted_thinking` block；
- 丢弃：`id` / `model` / `modelVersion` / `usage` / `safetyRatings` / `promptFeedback` 等响应信封字段；
- 丢弃：`inlineData`（base64 图片音频）、`functionCall`、`tool_calls` 结构化参数。

实现位置 `service/log_payload_extract.go`，按报文特征自动识别协议，**不依赖渠道类型**，所以"OpenAI 客户端 + Gemini 上游"这种转换场景同样有效：

| 协议 | 非流式取什么 | 流式取什么 |
|---|---|---|
| OpenAI Chat Completions | `choices[].message.content`（字符串或分段数组） | `choices[].delta.content` |
| Gemini generateContent | `candidates[].content.parts[].text`（跳过 `thought:true` / `inlineData` / `functionCall`） | 同左（Gemini 流式与非流式报文结构一致） |
| Claude Messages | `content[]` 中 `type=="text"` 的 `text` | `content_block_delta` + `delta.type=="text_delta"` |
| OpenAI Responses | `output[].content[]` 中 `type=="output_text"` | `response.output_text.delta` 的 `delta` |
| 上游错误 | `error.message`，前缀 `[upstream error]` | — |

额外只保留一个短字段 `finish_reason`（`length` / `MAX_TOKENS` / `SAFETY` ...）放进 summary，用于区分"模型根本没回复"和"回复被 max_tokens 截断"——它不占空间，但决定了排障结论。

**收益**：输出从"原始 SSE + 每片完整信封"降为"纯文本"。同一段 800 token 的回复，原始 SSE 约 20–40KB，纯文本约 3KB，**再降一个数量级**，60KB 上限基本不会再触发。

**代价**：流式路径要对每个分片做一次 JSON 取值（gjson，不建完整语法树）。一段 500 片的回复约增加 0.5–1ms CPU，且只在白名单模型上发生。

### 4.3 输入侧仍然是完整请求体

输入按需求保留完整请求体（管理员排障需要看到系统提示词、参数覆盖、`thinkingConfig` 等）。因为可能含 base64 图片，输入侧保留"大块 base64 替换为占位符"和"压缩后硬上限"两道闸门。

### 4.4 触发策略（省 DB / 省磁盘的核心）

```go
// setting/log_payload_setting/log_payload_setting.go（已实现）
type LogPayloadSetting struct {
    Enabled           bool   `json:"enabled"`             // 总开关，默认 false
    Models            string `json:"models"`              // 采集白名单，逗号分隔，支持 * 与前缀；
                                                          // 留空 = 不采集（fail-safe），要全量必须显式写 *
    Mode              string `json:"mode"`                // always（默认）| anomaly | sample | off
    SamplePercent     int    `json:"sample_percent"`       // mode=sample 时生效，1-100
    MaxInputBytes     int    `json:"max_input_bytes"`      // 默认 128KB
    MaxOutputBytes    int    `json:"max_output_bytes"`     // 默认 128KB
    RedactBase64      bool   `json:"redact_base64"`        // 默认 true
    RetentionHours    int    `json:"retention_hours"`      // 保留小时数，默认 168，<=0 回落到 168
    MaxTotalMB        int64  `json:"max_total_mb"`         // 全局预算，默认 2048（2GiB）
    UserVisibleModels string `json:"user_visible_models"`  // 输出对用户可见的模型，其余仅管理员
    InputRootOnly     bool   `json:"input_root_only"`      // 输入仅 root 可见（默认 false）
}
```

**白名单为空的语义是 fail-safe**：`IsCaptured()` 里 `len(models)==0` 直接返回 false。这样即使有人只打开开关、忘了填白名单，也不会把全站请求存下来——这是最容易踩的坑。

`mode=anomaly` 时的异常标记（用极低成本的判定，不解析完整响应）：

| 规则 | 判定 | 对应现象 |
|---|---|---|
| `no_reply` | `completion_tokens > 0` 且回复正文为空 | 扣了钱但没回复 |
| `thinking_only` | 上一条成立且 `reasoning_tokens > 0` | **用户反馈的本次问题**：思考把预算吃光 |
| `length_cut` | `finish_reason in (length, max_tokens, MAX_TOKENS)` | 被截断 |
| `safety_block` | `finish_reason in (SAFETY, content_filter, refusal, BLOCKLIST, PROHIBITED_CONTENT)` | 内容过滤 |
| `upstream_error` | HTTP 状态码 ≥ 400 | 报错排查 |

因为输出只存正文，不再需要"搜输出里有没有推理标记"这类启发式：直接看正文是否为空 + 思考 token 是否为正，结论就是确定的。

`mode=anomaly` 的含义：**每个命中白名单模型的请求都会进内存缓冲，但只有判定为异常才落库**。正常请求全程只消耗少量堆内存，结束时立刻丢弃。

> **本次默认取 `always`**（按你的选择）：白名单内的模型全部留存，100% 可回溯。因为输出已经收敛成纯文本，代价比原始 SSE 方案低一个数量级。白名单建议只放你真正关心排障的那几个模型（例如 `gemini-3.8-flash*,gemini-4-argon*`），后续想省钱随时切到 `anomaly`，不用改代码。

### 4.5 大字段杀手：base64 脱敏

一个带 4 张图片的请求体，base64 之后可以到 5–20MB，单条就能打爆整张表。默认开启 `RedactBase64`：

```
"url": "data:image/png;base64,iVBORw0KGgoAAAANSUhEUg..." (2.3MB)
                 ↓
"url": "data:image/png;base64,<omitted 2411724 bytes>"
```

实现是**扫描连续 base64 字符的游程长度**（阈值 4096），而不是跑正则：`data:image/png;base64,xxx` 与 Gemini 的 `"inlineData":{"data":"xxx"}`（没有 `;base64,` 前缀）两种形态都能命中，前缀本身保留以便辨认媒体类型。**这一条通常能省 90%+ 的存储量**，务必默认开。

注意：它只作用于**输入**（输出已经是纯文本，不含 base64）。

---

## 5. 存储层

### 5.1 四种方案对比

| 方案 | DB 写入量 | 磁盘 | 多节点部署 | 实现成本 | 结论 |
|---|---|---|---|---|---|
| A. 塞进 `logs.other`（TEXT） | 与日志同量 | 高，且污染热表 | ✅ | 最低 | ❌ 否决 |
| B. 独立表 + 压缩 + TTL | 仅异常/白名单（≈1% 或 20%） | 中，可预算封顶 | ✅ | 中 | ✅ **推荐（默认）** |
| C. 本地文件 + 索引 | 0 | 低 | ❌ 写 A 读 B 会 404 | 中 | ⚠️ 仅单机部署可选 |
| D. 对象存储（S3/OSS/MinIO） | 极小 | 最低 | ✅ | 高 | 🔜 大规模再上 |

**选 B 作为默认**。C 的问题不是性能而是正确性：本项目支持 `NODE_TYPE=slave` 多节点部署，正文写在节点 A 的本地盘、查询打到节点 B 就是 404；除非保证 NFS/共享卷，否则不能作为默认。D 是最优解但需要新增 SDK 依赖和运维配置，留到 P2。

`prompt_audit` 的 JSONL 文件落点保持不变（它是 root 应急取证工具，可以接受单机假设），新功能与它并存、互不影响。

### 5.2 表结构（三库兼容）

```go
// model/log_payload.go
type LogPayload struct {
    Id         int64  `json:"id" gorm:"primaryKey"`
    RequestId  string `json:"request_id" gorm:"type:varchar(64);not null;index:idx_log_payloads_request_id"`
    CreatedAt  int64  `json:"created_at" gorm:"bigint;not null;index:idx_log_payloads_created_at"`
    UserId     int    `json:"user_id" gorm:"index"`
    Username   string `json:"username" gorm:"type:varchar(64);default:''"`
    TokenName  string `json:"token_name" gorm:"type:varchar(64);default:''"`
    ModelName  string `json:"model_name" gorm:"type:varchar(128);default:'';index"`
    UpstreamModel string `json:"upstream_model" gorm:"type:varchar(128);default:''"`
    ChannelId  int    `json:"channel_id"`
    IsStream   bool   `json:"is_stream"`
    Attempt    int    `json:"attempt"`   // 重试序号，0 为最终成功那次

    InputBytes     int  `json:"input_bytes"`      // 原始长度
    InputTruncated bool `json:"input_truncated"`
    InputBody      string `json:"-" gorm:"type:text"`  // base64(gzip)

    OutputBytes     int  `json:"output_bytes"`
    OutputTruncated bool `json:"output_truncated"`
    OutputBody      string `json:"-" gorm:"type:text"` // base64(gzip)

    Compression string `json:"compression" gorm:"type:varchar(16);default:'gzip'"`
    Summary     string `json:"summary" gorm:"type:text"` // 小 JSON：规则命中、finish_reason、各类长度
}
```

迁移要注意**两个入口都要加**（这点容易漏）：

```go
// 1) LOG_SQL_DSN 为空时，LOG_DB == DB，走的是 migrateDBFast 的迁移列表
//    model/main.go:300 migrateDBFast()
migrations := []struct{ model interface{}; name string }{
    // ...
    {&Log{}, "Log"},
    {&LogPayload{}, "LogPayload"},   // 新增
    // ...
}

// 2) 配置了 LOG_SQL_DSN（独立日志库）时，走 model/main.go:370 migrateLOGDB()
func migrateLOGDB() error {
    if err := LOG_DB.AutoMigrate(&Log{}); err != nil { return err }
    return LOG_DB.AutoMigrate(&LogPayload{})   // 新增
}
```

两者都只会在 `NODE_TYPE` 非 `slave` 的节点上执行（`model/main.go:198`、`:238`），与现有 `Log` 表行为一致。

**为什么不建外键**：日志表会被 `DeleteOldLog` 批量删，外键会导致删除变慢甚至失败；用 `request_id` 逻辑关联即可。

### 5.3 为什么硬上限是 60KB 且用 `type:text`

- MySQL `TEXT` 上限 **65,535 字节**，超过会被静默截断或直接报错；`LONGTEXT` 在 PostgreSQL 里不存在，`jsonb` 又违反项目"跨库只用 TEXT"的约定。
- 于是反过来约束：**压缩 + base64 之后的单列内容 ≤ 60,000 字符**，三库都安全。
- 60KB 的 gzip 正文约等于 **200–400KB 原始文本**，对聊天请求足够；超了做头尾截断并置 `*_truncated=true`，UI 明示。
- 编码选择 `gzip → base64 → TEXT`：base64 有 33% 膨胀，但换来"三库零方言、无 BLOB 类型分支"，值得。JSON 文本 gzip 压缩率通常在 **4–8 倍**。

### 5.4 异步批量写

绝不能在每个请求的收尾路径上同步写库（会拖慢响应、抢连接池）：

```go
type writer struct {
    ch     chan *LogPayload  // cap 2048
    batch  []*LogPayload
    ticker *time.Ticker      // 2s
}

func (w *writer) Enqueue(p *LogPayload) {
    select {
    case w.ch <- p:
    default:
        dropped.Increment()   // 队列满就丢，绝不阻塞业务；指标暴露到监控
    }
}

func (w *writer) loop() {
    for {
        select {
        case p := <-w.ch:
            w.batch = append(w.batch, p)
            if len(w.batch) >= 100 { w.flush() }
        case <-w.ticker.C:
            w.flush()
        }
    }
}
```

- 批量 `CreateInBatches(batch, 100)`。
- 队列满即丢（`atomic` 计数器 + `SysLog` 限频告警），保证**任何情况下都不影响中转延迟**。
- 进程退出时 `flush()` 一次（挂在 `main` 的 shutdown 路径）。

### 5.5 容量闸门

```go
// 进程内原子计数，启动时从 DB 聚合一次，每小时校准
var storedBytes atomic.Int64

func withinBudget(cfg) bool {
    return storedBytes.Load() < cfg.MaxTotalBytes
}
```

超预算后的降级顺序（可在设置里选择）：`停止采集` → `只采错误请求` → `只采 input`。默认"只采错误请求"，保证线上出问题时仍能看到东西。

### 5.6 生命周期与清理（按小时）

保留期配置为 **`retention_hours`（小时）**，在「系统设置 → 日志正文留存」里填写，默认 `168`（7 天），最小 `1` 小时，最大 `8760`（365 天）。

清理任务放在 master 节点（`common.IsMasterNode`），**每小时跑一次**，删除 `created_at < now - retention_hours*3600` 的记录：

```go
// service/log_payload_purge.go
func StartLogPayloadPurgeTask() {
    if !common.IsMasterNode {
        return
    }
    gopool.Go(func() {
        ticker := time.NewTicker(time.Hour)
        defer ticker.Stop()
        for {
            purgeOnce(context.Background())
            <-ticker.C
        }
    })
}

func purgeOnce(ctx context.Context) {
    hours := log_payload_setting.Snapshot().RetentionHours
    if hours <= 0 {
        return // 0 或负数表示不自动清理（仅在管理员显式开启时才会出现）
    }
    cutoff := common.GetTimestamp() - int64(hours)*3600
    total, err := model.DeleteOldLogPayload(ctx, cutoff, 500)
    if err != nil {
        common.SysError("failed to purge old log payloads: " + err.Error())
        return
    }
    if total > 0 {
        common.SysLog(fmt.Sprintf("purged %d expired log payload(s), retention=%dh", total, hours))
        InvalidateLogPayloadStatsCache() // 让容量统计立刻刷新
    }
}
```

注意点：

- **改小保留期后不需要等下一次整点**：`UpdateOption` 命中 `log_payload_setting.retention_hours` 时直接触发一次 `purgeOnce`（异步），配置改完立刻生效。
- **删除必须分批**，每批之间让出 CPU，避免长事务锁表。
- 三库兼容的删除写法见下（不能直接 `DELETE ... LIMIT`）。
- 保留期按小时而不是按天，是为了排查"昨天下午那波故障"时可以设 `retention_hours=36` 这种精细值，不用在 24h 和 72h 之间二选一。

#### 三库兼容的批量删除

不能直接写 `DELETE ... LIMIT`：MySQL 5.7 支持但 PostgreSQL 不支持，SQLite 需要编译选项；也不能写 `IN (SELECT ... LIMIT)`：MySQL 5.7 明确禁止子查询带 LIMIT。因此统一用「先查 id，再按 id 删」：

```go
func DeleteOldLogPayload(ctx context.Context, before int64, batch int) (int64, error) {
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
            Limit(batch).Pluck("id", &ids).Error; err != nil {
            return total, err
        }
        if len(ids) == 0 {
            break
        }
        res := LOG_DB.Where("id IN ?", ids).Delete(&LogPayload{})
        if res.Error != nil {
            return total, res.Error
        }
        total += res.RowsAffected
        if len(ids) < batch {
            break
        }
        time.Sleep(50 * time.Millisecond) // 分批之间让出，避免长时间占用连接/锁
    }
    return total, nil
}
```

### 5.7 容量估算（给运维看的数）

假设日均 10 万次请求，白名单模型占 20%（2 万次），平均输入 20KB、输出 6KB：

| 策略 | 每天写入 | 7 天占用 | 说明 |
|---|---|---|---|
| 全量 + 不压缩 | ≈ 520 MB | ≈ 3.6 GB | 不可接受 |
| 全量 + gzip(5x) + base64 | ≈ 140 MB | ≈ 1 GB | 尚可 |
| **异常采样（≈1%）+ gzip + base64** | **≈ 1.4 MB** | **≈ 10 MB** | ✅ 推荐默认 |
| 额外索引行（200B/行 × 200 行） | ≈ 40 KB | ≈ 280 KB | 可忽略 |
| base64 图片脱敏带来的额外节省 | −60% ~ −90% | — | 取决于业务 |

同一份数据，`mode=anomaly` 相比 `mode=always` 是 **两个数量级的差距**。这就是方案的核心权衡点。

---

## 6. 权限模型

### 6.1 判定矩阵（读时判定）

| 查看者 | 输入 (input) | 输出 (output) |
|---|---|---|
| root (`RoleRootUser`) | ✅ | ✅ |
| 管理员 + `audit` 权限 | ✅ | ✅ |
| 管理员，无 `audit` 权限 | ❌ | ✅ |
| 普通用户（日志属主本人） | ❌ 永远不可见 | 仅当 `model_name ∈ user_visible_models` |
| 其他用户 | ❌ | ❌ |

补充规则：

- **不要用 `role >= AdminUser` 就直接放行输入**。项目有细粒度的 `AdminPermissionAudit = "audit"`（`model/user.go:27`），默认管理员可能只被授予渠道/用户管理；让他们读全站对话属于权限放大。当前实现要求 `HasAdminPermission("audit")`，并可用 `input_root_only` 进一步收到 root。
- 用户只能查**自己**的日志：`ExistsLogByRequestIdAndUser` 在接口层再校验一次，防止用别人的 `request_id` 试。
- 输入永远不下发给普通用户，即使模型在 `user_visible_models` 里。
- `user_visible_models` 留空 = 所有模型的输出都只有管理员能看（安全默认）。
- 正文接口加 `Cache-Control: no-store` 并挂 `CriticalRateLimit`，避免被当成数据导出通道。
- 读取动作本身写一条 `LogTypeManage` 审计痕迹（见 6.4）。

> ⚠️ 注意需求里的权限粒度没有覆盖到的一点：**管理员的“输入可见”实际上等于“能读全站用户对话”**。如果团队里有多个管理员，建议默认开启 `input_root_only`。

### 6.2 配置项

`UserVisibleModels` 与 `Models` 共用同一套匹配器（精确 / `*` 通配 / 前缀），所以：

```
采集白名单 Models:        gemini-3.8-flash*, gemini-4-argon*
用户可见输出:             gemini-3.8-flash-lite, gemini-4-argon-2026
```

含义：这四类模型都会被留存正文；但普通用户只能看 `gemini-3.8-flash-lite` 和 `gemini-4-argon-2026` 的输出，`gemini-3.8-flash-pro`、`gemini-4-argon-thinking` 的输出仅管理员可见。

### 6.3 读接口

```
GET /api/log/payload?request_id=<rid>&fields=all
```

- 鉴权：`middleware.UserAuth()`（管理员天然通过），再在 controller 内做细粒度判定。
- 非管理员且 `request_id` 不属于其本人 → `403`。
- 返回体：

```json
{
  "success": true,
  "data": {
    "request_id": "20261208202611-abcd1234",
    "model_name": "gemini-3.8-flash",
    "upstream_model": "gemini-3.8-flash-2026-11-01",
    "created_at": 1765201571,
    "is_stream": true,
    "input":  { "visible": true,  "content": "{\"contents\":[...]}", "bytes": 8123, "truncated": false },
    "output": { "visible": false, "reason": "admin_only" },
    "summary": {
      "finish_reason": "length",
      "chunk_count": 42,
      "content_chars": 0,
      "has_reasoning": true,
      "anomalies": ["no_content", "length_cut"]
    }
  }
}
```

要点：**不可见 ≠ 404**。返回 `visible:false` 并给出 `reason`，前端据此展示"仅管理员可见"的灰态而不是报错，体验更好，也便于排障。

配套管理接口：

| 方法 | 路径 | 权限 | 用途 |
|---|---|---|---|
| GET | `/api/log/payload/stats` | root | 总量、条数、按模型 top10、按天分布 |
| DELETE | `/api/log/payload` | root | 手动清理（按模型 / 按时间） |
| POST | `/api/log/payload/purge_user` | root | 按用户清除（合规请求） |

### 6.4 访问留痕

正文含用户隐私，必须能查到"谁在什么时候看了谁的对话"：

```go
model.RecordLog(c.GetInt("id"), model.LogTypeManage,
    fmt.Sprintf("查看日志正文 request_id=%s user=%s model=%s fields=%s",
        rid, ownerName, modelName, strings.Join(visible, ",")))
```

与现有 `prompt_audit_setting.*` 变更留痕的做法一致（`controller/option.go:341`）。

---

## 7. 列表页如何知道"有没有正文"

**不在 `logs.other` 里写标记，也不动 `logs` 表结构。** 列表接口拿到当页数据后，补一次批量查询：

```go
// model/log.go —— GetAllLogs / GetUserLogs / GetLogByTokenId 都会调用
func markLogPayloadAvailability(logs []*Log) {
    requestIds := collect(logs)
    found, _ := GetLogPayloadRequestIds(requestIds)   // SELECT DISTINCT request_id WHERE request_id IN (?) —— 走索引
    for _, log := range logs {
        if _, ok := found[log.RequestId]; ok {
            log.HasPayload = true
        }
    }
}
```

配套：

- `Log` 结构体加一个非落库字段 `HasPayload bool `json:"has_payload" gorm:"-"``；
- 用户端 `formatUserLogs` 里按模型策略收敛：模型不在 `user_visible_models` 内就把 `HasPayload` 置 false，用户连"有正文"这个事实都不该看到。

**为什么改掉原来的 `other["payload"]` 方案**：

| | 写标记到 `other` | 列表补一次 IN 查询 |
|---|---|---|
| 覆盖范围 | 只有 text 计费路径，音频/WS/异步任务/错误日志都没有按钮 | 所有日志类型统一生效 |
| 改动面 | 要改 `text_quota.go` + `formatUserLogs` + 前端解析 `other` | 只改 model 层 3 个查询函数 |
| 额外开销 | 每条日志的 `other` JSON 变大 | 每页 1 次索引查询（≤20 个 id，约 1ms） |
| 权限口径 | 权限信息被写进历史日志，改动策略后存量数据要重写 | 每次读取按当前策略计算，随时可收回 |

代价是列表页多一次查询，但这个查询只命中 `idx_log_payloads_request_id`，且只有一页（≤20 条），成本可以忽略。

---

## 8. 前端设计（`web/default`）

### 8.1 日志详情弹窗

`features/usage-logs/components/dialogs/details-dialog.tsx` 增加两块：

- **告警条**（有 `anomaly` 时置顶）：`⚠ 本次响应只有思考内容，没有正文（finish_reason=length）`——这一条直接回答用户"为什么没回复"。
- **请求正文 / 响应正文**：折叠区，点击才发 `GET /api/log/payload`（懒加载，`useQuery` + `enabled` 控制），支持：
  - JSON 美化/原文切换、一键复制、超长折叠；
  - `truncated` 时显示"已截断，原始 N 字节"；
  - 流式响应额外提供"分片时间线"（按行切分 SSE，高亮含 `thought`/`reasoning` 的行）。

组件建议新增 `features/usage-logs/components/dialogs/payload-viewer.tsx`（约 200 行），由 `details-dialog.tsx` 引用；`details-dialog.tsx` 本身已 1050 行，不宜再膨胀。

### 8.2 列表标记与筛选

- `common-logs-columns.tsx` 的 Details 单元格：**有 `payload.anomaly` 时加一个小红点/警告图标**，点击仍进详情。
- `logs-filter-toolbar.tsx` 增加勾选项「仅看异常请求」（后端 `GetAllLogs` 增加 `anomaly=1` 参数，用 `other LIKE '%"anomaly"'` 或独立列实现；**建议独立布尔列 `has_anomaly` 加索引**，避免全表 LIKE）。

> **本次决定：不动 `logs` 表。** 因此「仅看异常」只能在前端对**当前页**数据生效，UI 上要明确标注"当前页筛选"，避免误解。异常标记来自 `other.payload.anomaly`，不新增列、不新增索引。

### 8.3 后台设置页

`features/system-settings/maintenance/`（与"日志设置"同组）新增 `log-payload-section.tsx`：

| 控件 | 选项键 |
|---|---|
| 启用正文留存 | `log_payload_setting.enabled` |
| 采集模型（多行文本框 + 提示支持 `*`） | `log_payload_setting.models` |
| 采集模式（下拉：仅异常 / 全量 / 采样） | `log_payload_setting.mode` |
| 采样比例 | `log_payload_setting.sample_percent` |
| 输出对用户可见的模型 | `log_payload_setting.user_visible_models` |
| 单条上限 / **保留期（小时）** / 全局预算 | 对应键 |
| 容量与条数展示 + 手动清理按钮 | `/api/log/payload/stats`、`DELETE` |

设置页走现有的 `useUpdateOption`，保存后热生效，无需重启。

### 8.4 i18n

新增文案统一走 `t('...')`，在 `web/default/src/i18n/locales/{en,zh,fr,ja,ru,vi}.json` 补齐（`bun run i18n:sync`）。至少需要：

```
Request Payload / Response Payload / View Payload / Payload Not Captured
Admin Only / Only visible to administrators / Truncated (original N bytes)
Show only anomalous requests / No visible content, thinking only
Payload Retention / Capture Models / User-visible Output Models
```

`web/classic` 主题：本方案只在 `web/default` 落地；classic 的「请求审计」页保持不动，避免双份维护。

---

## 9. 文件级改动清单

### 后端（新增）

| 文件 | 内容 |
|---|---|
| `setting/log_payload_setting/log_payload_setting.go` | 配置结构 + 模型匹配器（带缓存）+ `config.GlobalConfig.Register("log_payload_setting", ...)` |
| `service/log_capture.go` | 请求内缓冲（头尾采样、base64 脱敏、触发判定、异常标记），挂在 `gin.Context` |
| `service/log_payload_writer.go` | 异步队列 + 批量 flush + 预算闸门 + gzip/base64 编码 |
| `service/log_payload.go` | 读侧：权限判定 + DTO 组装；配置变更时触发一次清理 |
| `service/log_payload_purge.go` | 每小时按 `retention_hours` 清理过期记录 |
| `model/log_payload.go` | GORM 模型、`CreateLogPayloadBatch`、`GetLogPayloadByRequestId`、`DeleteOldLogPayload`、`LogPayloadStats` |
| `controller/log_payload.go` | `GetLogPayload` / `GetLogPayloadStats` / `DeleteLogPayload` |
| `docs/log-payload-retention.md` | 本文档（运维手册部分后续补充） |

### 后端（修改）

| 文件 | 改动 |
|---|---|
| `service/prompt_audit.go` | `AuditPrompt` 内部改为先喂 capture bus 再走文件 sink；对外签名不变 |
| `service/text_quota.go` | 构建 `other` 后调用 `FinalizeLogPayload`，注入 `other["payload"]`；补 `other["reasoning_tokens"]` |
| `model/log.go` | `formatUserLogs` 按模型策略收敛 `other["payload"]` |
| `model/main.go` | `migrateDBFast()` 的迁移列表 + `migrateLOGDB()` 都增加 `LogPayload`（两个入口，容易漏） |
| `main.go` | 启动 writer、注册 shutdown flush、master 节点起清理任务 |
| `controller/option.go` | `log_payload_setting.*` 变更留痕 + 参数校验（`mode` 枚举、`retention_hours` 范围、预算下限） |
| `router/api-router.go` | 新增 3 条路由 |
| `middleware/body_cleanup.go` | 请求结束时兜底 finalize（`c.Next()` 之后），保证未走计费日志的请求也能留存 |
| `relay/helper/stream_scanner.go` | 门槛从 `PromptAuditEnabled()` 改为 `RequestCaptureEnabled()` |

### 前端（`web/default`）

| 文件 | 改动 |
|---|---|
| `features/usage-logs/api.ts` | `getLogPayload` / `getLogPayloadStats` / `deleteLogPayload` |
| `features/usage-logs/types.ts` | `LogPayload`、`LogPayloadSummary` 类型；`LogOtherData.payload` 字段 |
| `features/usage-logs/components/dialogs/payload-viewer.tsx` | 新增：懒加载 + JSON 美化 + 分片时间线 |
| `features/usage-logs/components/dialogs/details-dialog.tsx` | 接入告警条与正文区 |
| `features/usage-logs/components/columns/common-logs-columns.tsx` | 异常红点 |
| `features/system-settings/maintenance/log-payload-section.tsx` | 新增设置页 |
| `features/system-settings/maintenance/index.tsx` | 注册新 section |
| `src/i18n/locales/*.json` | 6 语言补齐 |

---

## 10. 分期计划

### P0 — 能用（建议先做，3–4 人日）

- [ ] `log_payload_setting` + 设置页（采集模型、用户可见模型、开关）
- [ ] `log_capture` 缓冲 + 触发策略（先只做 `always` / `off`）
- [ ] `log_payloads` 表 + 异步批量写 + gzip/base64 + 60KB 上限 + base64 脱敏
- [ ] `GET /api/log/payload` + 权限矩阵 + 访问留痕
- [ ] 详情弹窗「请求正文 / 响应正文」懒加载
- [ ] `formatUserLogs` 按模型过滤
- [ ] 单测：策略判定、脱敏、截断、权限矩阵、三库迁移

### P1 — 好用（3–5 人日）

- [ ] `mode=anomaly` + 异常规则 + 列表红点 + 「仅看异常」筛选
- [ ] 流式头尾采样 + 分片时间线视图
- [ ] 容量统计接口 + 设置页用量展示 + 手动清理
- [ ] 每小时清理任务（按 `retention_hours`）+ 改配置即时触发一次清理 + 预算闸门降级
- [ ] `prompt_audit` 与新采集管线合并为单次读取（避免重复解码 body）

### P2 — 规模化（按需）

- [ ] 存储后端抽象：`db` / `file` / `s3`（`PayloadStore` 接口，配置切换）
- [ ] 客户端侧 tee：捕获"客户端实际收到的字节"，与上游响应做**对比视图**（定位"上游返回了思考、转换器丢了"这类 bug 的利器）
- [ ] 独立管理页「正文留存检索」（按模型/用户/异常类型/时间检索）
- [ ] 指标接入 Prometheus（落库条数、丢弃数、占用字节）

---

## 11. 已确认的决策

| # | 问题 | 决定 | 影响 |
|---|---|---|---|
| 1 | `logs` 表加不加 `has_anomaly` 列 | **不加** | 「仅看异常」只在前端对当前页生效；异常标记走 `other.payload.anomaly` |
| 2 | 默认采集模式 | **`always`（白名单内全量留存）** | 100% 可回溯，代价见 5.7；白名单只放真正需要排障的模型 |
| 3 | 保留期单位 | **小时**（`retention_hours`，默认 168） | 每小时清理一次；改配置后立即触发一次清理 |
| 4 | 输入可见性 | `input_admin_only=true` 固定生效 | 非管理员永远拿不到输入正文 |

> 决策 2 带来的一个运维提醒：`always` 模式下白名单里的每个请求都会写一行，务必同时配好 `retention_hours` 和 `max_total_mb`，否则磁盘会随时间线性增长。建议起步白名单只放 `gemini-3.8-flash*,gemini-4-argon*`。

---

## 12. 附：关于 "gemini-3.8-flash 有输出 token 但没有推理回复"

读代码时发现了几处很可能就是根因的地方，正文留存上线后可以直接验证：

### 12.1 最可能：`includeThoughts` 根本没发出去

`relay/channel/gemini/relay-gemini.go:134` `ThinkingAdaptor()` 只在下面几种模型名形态下才设置 `ThinkingConfig.IncludeThoughts = true`：

- 名字里含 `-thinking-<budget>`（第 141 行）
- 名字以 `-thinking` 结尾（第 152 行）
- 名字带 `reasoning_effort` 后缀（第 190 行，且受 `ThinkingAdapterEnabled` 开关控制，**默认 false**，见 `setting/model_setting/gemini.go:34`）

对于 `gemini-3.8-flash` 这种**裸模型名**，上游请求里**不会带 `thinkingConfig`**，Gemini 就只返回最终答案文本，不返回 thought part。

但计费侧 `buildUsageFromGeminiMetadata()`（`relay-gemini.go:1022`）把 `metadata.ThoughtsTokenCount` **算进了 `completion_tokens`**：

```go
CompletionTokens: metadata.CandidatesTokenCount + metadata.ThoughtsTokenCount,
```

于是现象完全吻合：**日志里输出 token 很大，但客户端拿不到任何推理内容**。这不是 bug，是"没请求思考内容却为思考 token 付费"的配置/语义错配。

**验证方法**：正文留存里看 `input`，如果 `generationConfig` 里没有 `thinkingConfig.includeThoughts=true`，即可确认。修复方向：给白名单模型强制注入 `include_thoughts`（可做成 `gemini` 设置里的"强制返回思考内容"列表），或者按 12.3 拆开 token 统计并在日志里分开显示。

### 12.2 次要可能：思考把输出预算吃光

若上游确实带了 `includeThoughts` 且 `MAX_TOKENS` 命中，会出现 `finish_reason=length` + 正文为空 + 大量 reasoning token。正文留存里的 `summary.finish_reason` 能一眼看出。

### 12.3 顺带发现：非流式多段思考内容会被覆盖

`relay-gemini.go:1129-1130`：

```go
} else if part.Thought {
    choice.Message.ReasoningContent = &part.Text   // 直接覆盖，不是拼接
}
```

同一个响应里如果有多个 `thought:true` 的 part，**只有最后一段会保留**。流式路径（`relay-gemini.go:1281-1307`）用 `strings.Builder` 拼接是正确的，只有非流式这一处是覆盖语义。建议改成拼接（与流式保持一致）。这也会表现为"推理内容少了/丢了"，但不会完全为空。

### 12.4 日志里目前看不到推理 token 数

`service/text_quota.go` 构建 `other` 时没有写入 `usage.CompletionTokenDetails.ReasoningTokens`，所以从日志无法判断"这 800 个输出 token 里有多少是思考"。建议本次一起补上：

```go
if usage != nil && usage.CompletionTokenDetails.ReasoningTokens > 0 {
    other["reasoning_tokens"] = usage.CompletionTokenDetails.ReasoningTokens
}
```

配合 8.1 的告警条，这类问题就能在日志列表里被**主动**发现，而不是等用户来反馈。

---

## 13. 风险与取舍

| 风险 | 影响 | 缓解 |
|---|---|---|
| 正文含用户隐私 | 合规风险 | 默认仅管理员可见；读取留痕；TTL 短；可一键按用户清除；文档标注为审计用途 |
| 异步队列积压后丢数据 | 少量正文缺失 | 队列满即丢 + 计数器暴露；`drop` 数可在 `/api/log/payload/stats` 看到 |
| SQLite 单文件膨胀 | 备份/迁移变慢 | 建议 SQLite 用户把 `retention_hours` 设成 `72`，或切 `anomaly` 模式 |
| 多节点下每个进程各有一份预算 | 实际预算 = N × `max_total_mb` | 预算只做兜底，真正的闸门是保留期；文档注明 |
| 流式路径逐片 JSON 取值 | 每请求约 0.5–1ms CPU | 只在白名单模型上发生；`RequestCaptureEnabled()` 关闭时完全不走该分支 |
| 关键词启发式误判 | 极少 | 输出已改为纯文本 + 确定性判定（正文长度 + 思考 token），不再依赖字符串搜索 |
| 设置项被误改导致全量留存 | 磁盘暴涨 | 白名单为空 = 不采集（fail-safe）；变更写管理日志；写入前校验保留期/预算范围 |

---

## 14. 实现记录（P0 后端已落地）

实现时间：2026-12-08。**Go 代码已通过 `go build ./...` 与 `go vet`，并通过 22 条单元测试断言；但尚未做端到端联调**（见 14.4）。

### 14.1 新增文件

| 文件 | 作用 |
|---|---|
| `setting/log_payload_setting/log_payload_setting.go` | 配置结构、快照缓存（零分配比对）、模型匹配、fail-safe 白名单语义 |
| `service/log_payload_extract.go` | 四协议回复正文抽取（OpenAI / Gemini / Claude / Responses），剔除思考内容 |
| `service/log_capture.go` | 请求内采集器、重试重置、异常标记、finalize |
| `service/log_payload_writer.go` | 异步队列、批量写、gzip+base64、base64 脱敏、行数预算 |
| `service/log_payload_purge.go` | 每小时按 `retention_hours` 清理 |
| `service/log_payload.go` | 权限判定 + 视图组装 |
| `model/log_payload.go` | 表模型与增删查、统计、三库兼容的分批删除 |
| `controller/log_payload.go` | 查看 / 统计 / 手动清理接口 |
| `service/log_payload_test.go` | 22 条断言：协议抽取、脱敏、编码上限、白名单与可见性语义 |

### 14.2 修改文件

| 文件 | 改动 |
|---|---|
| `service/prompt_audit.go` | `AuditPrompt` 先喂采集器再走文件审计；`AuditRequestBodyStorage` 门槛改为 `RequestCaptureEnabled()` |
| `relay/helper/stream_scanner.go` | 门槛改为 `RequestCaptureEnabled()` |
| `service/text_quota.go` | `other["reasoning_tokens"]` + `FinalizeLogPayload` |
| `model/log.go` | `Log.HasPayload` 非落库字段 + 批量回填 + 用户端按模型收敛 |
| `model/main.go` | `migrateDBFast` 与 `migrateLOGDB` 两个入口都加 `LogPayload` |
| `main.go` | 启动写入队列与清理任务 |
| `middleware/body_cleanup.go` | 请求结束兜底 finalize |
| `router/api-router.go` | 3 条路由 |
| `controller/option.go` | 设置校验 + 变更留痕 + 改保留期立即清理 |

### 14.3 与初版设计的偏差（均已在正文修正）

1. 输出从"原始上游响应"改为"只存回复正文"→ 体积再降一个数量级，头尾采样不再需要。
2. 白名单为空从"采集全部"改为"不采集"（fail-safe）。
3. 预算指标从 `SUM(LENGTH(text))` 改为**行数**，避免全表扫描冲掉 buffer pool。
4. 列表"有无正文"从 `logs.other` 标记改为**批量 IN 查询**。
5. 权限从 `role >= AdminUser` 收紧为 `role >= AdminUser && audit 权限`。
6. 压缩时机从请求路径移到 writer goroutine；队列 256，内存上界约 64MB。
7. 保留期单位改为小时，`<=0` 回落到 168，不再允许"0 = 永不清理"。

### 14.4 E2E 验证记录（2026-12-08）

环境：Docker 内跑真实二进制（SQLite），上游用 Node 模拟 OpenAI 协议，**同时返回 `content` 与 `reasoning_content`**（流式与非流式都是），用来验证"只留正文、丢弃思考"。共 37 + 36 项断言全部通过。

| 组 | 覆盖点 | 结果 |
|---|---|---|
| 启动/迁移 | 服务启动、`log_payloads` 建表、初始化、登录 | 4 PASS |
| 配置热生效 | `enabled` / `mode` / `models` / `retention_hours` / `user_visible_models` / `redact_base64` 逐项写入 | 6 PASS |
| 非流式链路 | 渠道创建、令牌创建、上游返回正文 | 3 PASS |
| 流式链路 | SSE 分片拼接成完整正文 | 2 PASS |
| 白名单 | 白名单内 `has_payload=true`；非白名单 `has_payload=false` 且正文 404 | 5 PASS |
| 正文内容 | 输入含请求标记；输出=回复正文；**不含 THINKING-MARKER**；`finish_reason` | 6 PASS |
| 空白名单 fail-safe | 清空白名单后请求成功但不采集，正文 404 | 3 PASS |
| 普通用户权限 | 本人可看输出；**输入 `visible=false`（admin_only）**；看不到他人的 request_id（403） | 4 PASS |
| 收回可见性 | 清空 `user_visible_models` 后，`has_payload` 收敛为 false、输出 `visible=false` | 2 PASS |
| 清理 | 手动按时间清理 3 条、统计归零、正文 404 | 3 PASS |
| 统计 | 条数、队列无丢弃 | 3 PASS |

**E2E 抓出 3 个单元测试发现不了的真实 Bug（已修复）**：

1. **建表漏了一条迁移路径**。`model/main.go` 有 `migrateDB()` 和 `migrateDBFast()` 两套迁移，初版只加了后者，导致启动即报 `no such table: log_payloads`。→ 两处都补上（加上 `migrateLOGDB` 共三处）。
2. **写入时漏赋值 `OutputBody`**。`buildLogPayloadRow` 的 struct 字面量里只赋了 `OutputStored`，没赋 `OutputBody`，编译完全通过但正文永远为空。→ 补上字段（这类"少写一个字段"只能靠 E2E 抓）。
3. **流式正文完全抓不到**。`stream_scanner` 传的是上游原始行（形如 `data: {...}`），抽取器按 `{` 开头判断直接返回空。→ 新增 `pipePayload()` 剥离 `data:` 前缀，并补了 5 条单元测试锁死该行为。

### 14.5 尚未覆盖

- **三库迁移**：只在 SQLite 实跑过；MySQL / PostgreSQL 的 `AutoMigrate` 未实跑（列类型只用了整数与 TEXT，风险低但需确认）。
- **多节点**：未验证 slave 节点（该节点不执行迁移，依赖 master 建表）。
- **前端 E2E**：经典前端只做了构建/静态检查与产物字符串校验，未做浏览器点击级验证。
- **i18n**：新文案使用中文 key，`fallbackLng: 'zh-CN'` 下中文界面完全正常；en/fr/ja/ru/vi 未补翻译。
- **已知取舍**：流式收尾有 5 秒超时兜底（`stream_scanner.go:105`），极端情况下最后几个分片可能在 finalize 之后才到，导致回复正文偏短；此时 `finish_reason` 和异常标记仍可用。
