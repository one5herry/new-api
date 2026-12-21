## 沙盒组织与 API Key 接口文档

本文档定义沙盒相关接口，并附带联调测试 `curl` 示例。

### 设计范围

- API Key 在系统内部对应 `token`
- 所有沙盒 Key 都绑定到专用用户 `sandbox`
- 组织可保留多条历史 Key 关联，但默认最多允许一把未软删除的 Key
- 同一个 `organization_id` 已关联任何未软删除 Key 时，拒绝再次创建；禁用、过期、额度耗尽仍占位
- 通过现有删除接口软删除 Key 后才可重建；历史关联、旧 Key 名称、密钥、额度与赠金代次均保留
- 历史同组织多 Key 不清理、不改名、不迁移；只要其中任一 Key 未软删除，就不能新增

### 联调环境

- Base URL：`https://hk.apitoken.ai`
- 固定请求头：`X-Sandbox-Secret: <SANDBOX_SECRET>`
- 当前实现中，这些沙盒接口不受应用内请求限流影响

### 鉴权约定

#### 1. 内部接口：专用 Secret

用于接口 `1`、`3`、赠金控制面和组织 Key 状态对账接口。

```http
X-Sandbox-Secret: <SANDBOX_SECRET>
```

说明：

- 不复用 `Authorization`
- 仅用于服务间调用

#### 2. 控制面接口：当前 Key + 专用 Secret

用于接口 `2` 和 `4`。

```http
Authorization: Bearer sk-xxxxxxxx
X-Sandbox-Secret: <SANDBOX_SECRET>
```

说明：

- Key 会交给租户使用，租户可在沙盒内读到 Key，因此修改额度/有效期和删除 Key 必须同时携带平台专用 Secret
- 先校验 `X-Sandbox-Secret`（与接口 `1`、`3` 使用同一个 Secret、同一套校验逻辑）；缺失或不匹配时返回 `401`，不区分“缺失”和“错误”，也不回显收到的值
- Secret 通过后，再使用 `Authorization` 中的 Key 确定操作对象，后端使用 `SandboxTokenAuthReadOnly`，并校验当前 Key 存在沙盒组织关联
- 即使 Key 已过期、耗尽或被禁用，平台仍可调用接口 `2` 完成恢复；Secret 不正确时不会修改 Key 的状态和额度
- 若所属用户 `sandbox` 被禁用，则接口仍不可用

#### 3. 自助接口：当前 Key 自己调用自己

用于接口 `5` 和 `6`（只读）。

```http
Authorization: Bearer sk-xxxxxxxx
```

说明：

- 使用当前目标 Key 自己鉴权
- 后端使用 `SandboxTokenAuthReadOnly`，并校验当前 Key 存在沙盒组织关联
- 即使 Key 已过期、耗尽或被禁用，仍可调用接口 `6` 查询余额
- 但若所属用户 `sandbox` 被禁用，则接口仍不可用

### 数据表设计

#### 1. `sandbox_organizations`

用于记录沙盒组织主数据。

| 字段              | 类型            | 必填  | 约束   | 说明          |
| --------------- | ------------- | --- | ---- | ----------- |
| id              | int           | 是   | 主键   | 自增 ID       |
| organization_id | varchar(64)   | 是   | 唯一索引 | 业务组织 ID     |
| created_time    | bigint        | 是   | 索引   | 创建时间，Unix 秒 |
| updated_time    | bigint        | 是   |      | 更新时间，Unix 秒 |
| deleted_at      | datetime/null | 否   | 索引   | 软删除         |

说明：

- `organization_id` 全局唯一，去除首尾空白后为 1–64 个 Unicode 字符，支持中文和 emoji，不按字节截断
- 接口 `1` 建议按幂等方式设计：重复创建同一组织时，直接返回已存在记录

#### 2. `sandbox_org_tokens`

用于记录组织与 Key 的历史关联。

| 字段                      | 类型            | 必填  | 约束   | 说明                            |
| ----------------------- | ------------- | --- | ---- | ----------------------------- |
| id                      | int           | 是   | 主键   | 自增 ID                         |
| sandbox_organization_id | int           | 是   | 索引   | 关联 `sandbox_organizations.id` |
| token_id                | int           | 是   | 唯一索引 | 关联系统 `tokens.id`              |
| created_time            | bigint        | 是   | 索引   | 关联创建时间，Unix 秒                 |
| deleted_at              | datetime/null | 否   | 索引   | 软删除                           |

说明：

- 一条记录代表“某次为某个组织生成了一把 Key”
- 同一个组织可对应多条历史记录，但新建时按真实关联检查 `tokens.deleted_at IS NULL`，不按名称判断，也不按启用状态或剩余额度判断
- 新建成功仅新增一条关联记录，不删除或改写旧关联；软删除 Key 不删除关联。历史关联即使自身被软删除，仍参与未删除 Key 的占位判断
- 不对普通 Key 的 `tokens.name` 增加全局唯一约束；未关联该组织的同名 Key 不占位

### 固定配置项、默认值与金额单位

接口 `3` 创建 Key 时，以下字段由后端固定写死，不从请求传入：

| 字段                     | 说明                      |
| ---------------------- | ----------------------- |
| `user_id`              | 固定为用户 `sandbox` 的 ID    |
| `unlimited_quota`      | 固定为 `false`             |
| `model_limits_enabled` | 固定值                     |
| `model_limits`         | 固定值                     |
| `allow_ips`            | 固定值                     |
| `cross_group_retry`    | 固定值                     |
| `token.name`           | 固定为完整 `organization_id`，不追加时间、不截断、不接受请求 `name` 覆盖 |

接口 `3` 允许调用方显式传入以下初始配置：

| 字段                  | 说明                              |
| ------------------- | ------------------------------- |
| `remain_amount_usd` | 新 Key 的初始额度，单位 USD              |
| `expired_time`      | 新 Key 的初始有效期，Unix 秒；`-1` 表示永不过期 |
| `group`             | 新 Key 的分组；仅支持 `sandbox` 和 `sandbox-China` |
| `gift_group`        | 可选赠金分组；省略表示不绑定，不会发放赠金 |

接口 `3` 的默认值：

| 字段                  | 默认值   | 说明            |
| ------------------- | ----- | ------------- |
| `remain_amount_usd` | `5.0` | 请求未传时，默认 5 美元 |
| `expired_time`      | `-1`  | 请求未传时，默认永久有效  |
| `group`             | `sandbox` | 请求未传或传空字符串时，默认 `sandbox` |
| `gift_group`        | 空字符串 | 请求未传时不绑定赠金分组；显式空字符串也表示不绑定；不接受 `null` |

金额单位约定：

- 原有金额字段及新增带 `_usd` 后缀的字段使用 USD；新增 `gift_quota`、`gift_used_quota`、日志 `normal_quota` 复用 Token/计费定义，使用内部 quota 单位，不能当作美元
- 系统内部仍使用 `quota` 存储和计算
- 后端按运行时 `QuotaPerUnit` 配置进行换算
- 换算公式：
  - `internal_quota = amount_usd * QuotaPerUnit`
  - `amount_usd = internal_quota / QuotaPerUnit`
- 当前代码默认 `QuotaPerUnit = 500000`，即默认 `1 USD = 500000 quota`

建议增加以下运行前置检查：

- `sandbox` 用户必须存在
- `sandbox` 用户必须为启用状态
- `sandbox` 用户必须具备目标分组的可用权限
- `sandbox` 用户额度需由后台定期充值保障

### 通用响应格式

成功：

```json
{
  "success": true,
  "message": "",
  "data": {}
}
```

失败：

```json
{
  "success": false,
  "message": "error message"
}
```

---

## 1. 沙盒组织创建接口

记录一个新的沙盒组织。

### 请求

```http
POST /api/sandbox/organizations
```

### 鉴权方式

```http
X-Sandbox-Secret: <SANDBOX_SECRET>
```

### 请求体

```json
{
  "organization_id": "org-123456"
}
```

### 请求参数

| 字段              | 类型     | 必填  | 说明    |
| --------------- | ------ | --- | ----- |
| organization_id | string | 是   | 组织 ID |

### 处理规则

- 若组织不存在，则创建新记录
- 若组织已存在，则直接返回已存在记录
- 本接口只记录组织，不创建 Key

### 成功响应示例

```json
{
  "success": true,
  "message": "",
  "data": {
    "id": 1,
    "organization_id": "org-123456",
    "created": true,
    "created_time": 1780675200,
    "updated_time": 1780675200
  }
}
```

### 重复创建响应示例

```json
{
  "success": true,
  "message": "",
  "data": {
    "id": 1,
    "organization_id": "org-123456",
    "created": false,
    "created_time": 1780675200,
    "updated_time": 1780675200
  }
}
```

### 错误场景

- `X-Sandbox-Secret` 错误或缺失
- `organization_id` 为空

### 请求示例

```bash
curl -X POST "https://hk.apitoken.ai/api/sandbox/organizations" \
  -H "Content-Type: application/json" \
  -H "X-Sandbox-Secret: <SANDBOX_SECRET>" \
  -d '{
    "organization_id": "org-123456"
  }'
```

---

## 2. API Key 配置修改接口

由平台使用当前 Key 和专用 Secret 调用，修改该 Key 的额度和有效期，并自动恢复可用状态。

### 请求

```http
PUT /api/sandbox/token/self
```

### 鉴权方式

```http
Authorization: Bearer sk-xxxxxxxx
X-Sandbox-Secret: <SANDBOX_SECRET>
```

### 请求体

```json
{
  "remain_amount_usd": 5.0,
  "expired_time": 1783267200
}
```

### 请求参数

| 字段                | 类型     | 必填  | 说明                          |
| ----------------- | ------ | --- | --------------------------- |
| remain_amount_usd | number | 是   | 新额度，单位 USD，直接覆盖当前 Key 的剩余额度 |
| expired_time      | int64  | 是   | 新过期时间，Unix 秒；`-1` 表示永不过期    |
| gift_group        | string | 否   | 省略保留现有赠金分组；显式空字符串解除绑定（须先耗尽或由管理员移除剩余赠金）；拒绝 `null`、数字、布尔值、对象和数组 |

### 处理规则

- 只修改当前鉴权 Key 对应的 `token`
- 修改成功后，统一将当前 Key 的 `status` 恢复为 `enabled`
- 不修改 `group`
- 不修改组织关联关系
- 不处理同组织下的其他 Key
- 旧版请求仍只需 `remain_amount_usd` 和 `expired_time`；新增字段不必传。正常额度仍按显式请求覆盖，传 `0` 表示正常额度归零；更新不回写赠金余额、赠金已用额度、正常已用额度或其他未修改配置
- 使用行锁与赠金预扣/结算串行修改同一 Key；若校验期间分组被其他管理请求修改，整次更新失败，调用方应重新查询后重试
- 当前赠金绑定也会重新校验，防止旧更新路径绕过等倍率与模型子集约束

### 建议校验规则

- `remain_amount_usd >= 0`
- `expired_time == -1` 或 `expired_time > 当前时间`

### 成功响应示例

```json
{
  "success": true,
  "message": "",
  "data": {
    "token_id": 101,
    "status": 1,
    "gift_group": "",
    "gift_quota": 0,
    "gift_used_quota": 0,
    "remain_amount_usd": 5.0,
    "expired_time": 1783267200,
    "auto_recovered": true
  }
}
```

### 错误场景

- `X-Sandbox-Secret` 缺失或不匹配（返回 `401`）
- `Authorization` 缺失或格式错误
- 当前 Key 不存在
- `remain_amount_usd` 非法
- `expired_time` 非法
- 赠金分组不可用、无权使用、有效倍率不相同，或赠金模型不是正常模型的子集
- 有剩余赠金时尝试解除绑定；分组发生并发修改
- 请求传入 `gift_quota` 或 `gift_used_quota`（包括 `0`、`null`）返回 `403`；须使用管理员赠金调整入口
- `sandbox` 用户被禁用

### 请求示例

```bash
curl -X PUT "https://hk.apitoken.ai/api/sandbox/token/self" \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer sk-xxxxxxxx" \
  -H "X-Sandbox-Secret: <SANDBOX_SECRET>" \
  -d '{
    "remain_amount_usd": 5.0,
    "expired_time": 1783267200
  }'
```

---

## 3. API Key 创建接口

为尚无未软删除 Key 的指定组织创建沙盒 Key，并建立组织-Key 历史关联记录。重复创建由原先的“每次新增”改为明确拒绝，调用方须检查 `success` 和业务码。

### 请求

```http
POST /api/sandbox/organizations/:organization_id/tokens
```

### 鉴权方式

```http
X-Sandbox-Secret: <SANDBOX_SECRET>
```

### 请求体

```json
{
  "remain_amount_usd": 5.0,
  "expired_time": -1,
  "group": "sandbox"
}
```

### 路径参数

| 参数              | 类型     | 必填  | 说明      |
| --------------- | ------ | --- | ------- |
| organization_id | string | 是   | 目标组织 ID |

### 请求参数

| 字段                | 类型     | 必填  | 说明                             |
| ----------------- | ------ | --- | ------------------------------ |
| remain_amount_usd | number | 否   | 新 Key 的初始额度，单位 USD；未传时默认 `5.0` |
| expired_time      | int64  | 否   | 新 Key 的初始有效期，Unix 秒；未传时默认 `-1` |
| group             | string | 否   | 新 Key 的分组；仅支持 `sandbox`、`sandbox-China`；未传或传空时默认 `sandbox` |
| gift_group | string | 否 | 可选赠金分组；省略或空字符串不绑定，拒绝 `null` 和非字符串；倍率、权限、模型校验见下文 |

说明：

- 当两个字段都使用默认值时，请求体可为空对象 `{}`

### 处理规则

- 要求 `organization_id` 已存在于 `sandbox_organizations`
- 先锁定已有组织行，在同一事务内检查关联、插入 Token 与关联并提交；不使用无锁 count，首建也受锁保护
- SQLite 在事务的第一条语句执行组织行写操作，先取得写锁再建立读取快照；MySQL/PostgreSQL 通过同一写操作取得组织行锁。锁保持到事务提交或回滚，独立连接和多进程调用也只能有一次创建成功
- 唯一性以真实组织-Key 关联及 Key 未软删除为准；禁用、过期、额度耗尽也必须拒绝，历史时间戳名称及历史多 Key 同样适用
- 重复创建不返回已存 Key 的秘密，不默认为成功，也不改写旧 Key、额度、赠金或赠金代次
- 既有删除接口软删除 Key 后可新建；保留全部历史关联。创建与删除并发时，创建检查仍看到未删除 Key 就拒绝，可在删除完成后重试；删除已可见则允许新建
- 仅成功创建才新增一把 Key 和一条 `sandbox_org_tokens` 记录；任一步失败整笔回滚，不留下孤立 Token 或关联
- 不禁用、不删除、不改名历史 Key，无需数据库迁移，历史重复关联不会导致启动失败
- 新 Key 绑定到专用用户 `sandbox`
- `remain_amount_usd` 未传时默认按 `5.0 USD` 创建
- `expired_time` 未传时默认按永久有效创建
- `group` 仅支持 `sandbox` 和 `sandbox-China`
- `group` 未传或传空字符串时默认按 `sandbox` 创建
- `token.name` 固定为完整 `organization_id`，请求中额外传入 `name` 不会覆盖名称
- `user_id`、`unlimited_quota`、`model_limits_enabled`、`model_limits`、`allow_ips`、`cross_group_retry` 等配置仍由后端固定
- 后端收到 USD 金额后需换算成系统内部 `quota` 再写入 `token.remain_quota`

### 命名规则

新 Key 的 `token.name` 固定为完整组织 ID，例如：

```text
org-123456
```

组织 ID 上限为 64 个 Unicode 字符（可能超过 50 字节）；现有 `tokens.name` 的字符串列可容纳此长度，不沿用原 50 字节截断，也不添加哈希或时间后缀。历史 Key 保留原有名称，通过 `token_id` 及关联记录区分历次创建。

### 建议校验规则

- `remain_amount_usd >= 0`
- `expired_time == -1` 或 `expired_time > 当前时间`
- `group` 仅允许 `sandbox` 或 `sandbox-China`

### 成功响应示例

```json
{
  "success": true,
  "message": "",
  "data": {
    "organization_id": "org-123456",
    "sandbox_organization_id": 1,
    "relation_id": 12,
    "token_id": 101,
    "name": "org-123456",
    "key": "sk-abc123xyz456",
    "group": "sandbox",
    "remain_amount_usd": 5.0,
    "expired_time": -1,
    "created_time": 1780675200
  }
}
```

### 错误场景

- `X-Sandbox-Secret` 错误或缺失
- `organization_id` 不存在
- 组织已关联未软删除的 Key：沿用业务错误 HTTP `200`，`success=false`，稳定业务码 `SANDBOX_ORGANIZATION_KEY_EXISTS`；无 `data`、无密钥。禁用、过期、额度耗尽不是删除
- `remain_amount_usd` 非法
- `expired_time` 非法
- `group` 非法
- `sandbox` 用户不存在
- `sandbox` 用户被禁用
- `sandbox` 用户不具备目标分组权限
- `sandbox` 用户 token 数量已达到系统限制
- `sandbox` 用户余额不足以支撑后续使用

重复创建响应示例（HTTP `200`）：

```json
{
  "success": false,
  "code": "SANDBOX_ORGANIZATION_KEY_EXISTS",
  "message": "sandbox organization already has an undeleted key"
}
```

### 请求示例

```bash
curl -X POST "https://hk.apitoken.ai/api/sandbox/organizations/org-123456/tokens" \
  -H "Content-Type: application/json" \
  -H "X-Sandbox-Secret: <SANDBOX_SECRET>" \
  -d '{
    "remain_amount_usd": 8.5,
    "expired_time": 1783267200,
    "group": "sandbox-China"
  }'
```

---

## 4. API Key 删除接口

由平台使用当前 Key 和专用 Secret 调用，软删除该 Key，保留 Token 历史数据与组织关联用于审计。组织下所有既有 Key 均软删除后，可重新调用创建接口；只禁用、过期或耗尽额度不会释放名额。

### 请求

```http
DELETE /api/sandbox/token/self
```

### 鉴权方式

```http
Authorization: Bearer sk-xxxxxxxx
X-Sandbox-Secret: <SANDBOX_SECRET>
```

### 处理规则

- 只删除当前鉴权 Key 对应的 `token`
- 沿用系统现有 `token` 软删除，未软删除 Key 全部删除后才释放组织创建名额
- 不删除 `sandbox_organizations` 记录
- 不删除 `sandbox_org_tokens` 历史关联记录
- 删除后该 Key 立即失效，不能再用于任何接口调用

### 成功响应示例

```json
{
  "success": true,
  "message": "",
  "data": {
    "token_id": 101,
    "deleted": true
  }
}
```

### 错误场景

- `X-Sandbox-Secret` 缺失或不匹配（返回 `401`）
- `Authorization` 缺失或格式错误
- 当前 Key 不存在
- `sandbox` 用户被禁用

### 请求示例

```bash
curl -X DELETE "https://hk.apitoken.ai/api/sandbox/token/self" \
  -H "Authorization: Bearer sk-xxxxxxxx" \
  -H "X-Sandbox-Secret: <SANDBOX_SECRET>"
```

---

## 5. API Key 日志查询接口

当前 Key 自己查询自己的消费日志，并可额外返回另一个统计时间段的总用量。

### 请求

```http
GET /api/sandbox/log/self
```

### 鉴权方式

```http
Authorization: Bearer sk-xxxxxxxx
```

### Query 参数

| 参数                      | 类型    | 必填  | 说明                    |
| ----------------------- | ----- | --- | --------------------- |
| log_start_timestamp     | int64 | 否   | 日志明细开始时间，Unix 秒       |
| log_end_timestamp       | int64 | 否   | 日志明细结束时间，Unix 秒       |
| summary_start_timestamp | int64 | 否   | 总用量统计开始时间，Unix 秒      |
| summary_end_timestamp   | int64 | 否   | 总用量统计结束时间，Unix 秒      |
| p                       | int   | 否   | 页码，默认 `1`             |
| size                    | int   | 否   | 每页条数，默认 `10`，最大 `100` |

### 处理规则

- 仅返回当前鉴权 Key 对应 `token_id` 的消费日志
- 默认按 `id desc` 返回
- `log_start_timestamp` 和 `log_end_timestamp` 用于控制日志明细范围
- `summary_start_timestamp` 和 `summary_end_timestamp` 用于统计总用量范围
- 两个时间段彼此独立，互不影响
- 当 `log_start_timestamp` 和 `log_end_timestamp` 都为空时，返回该 Key 的全部日志，但必须分页
- 当仅传一个日志时间参数时，按单边时间范围过滤
- `summary_start_timestamp` 和 `summary_end_timestamp` 必须成对出现
- 仅查询消费日志，不返回其他类型日志
- 统计总用量时，建议返回以下聚合结果：
  - 总请求数
  - 总输入 token 数
  - 总输出 token 数
  - 总额度消耗（USD）

### 成功响应示例

```json
{
  "success": true,
  "message": "",
  "data": {
    "page": 1,
    "page_size": 10,
    "total": 2,
    "usage_summary": {
      "start_timestamp": 1780675200,
      "end_timestamp": 1780761600,
      "total_requests": 2,
      "total_prompt_tokens": 220,
      "total_completion_tokens": 110,
      "total_amount_usd": 2.0
    },
    "items": [
      {
        "request_id": "req_001",
        "created_at": "2026-06-06 10:00:00",
        "username": "sandbox",
        "token_name": "org-123456",
        "token_id": 101,
        "model_name": "gpt-4o",
        "prompt_tokens": 100,
        "completion_tokens": 50,
        "cache_creation_tokens": 0,
        "cache_read_tokens": 0,
        "amount_usd": 1.0,
        "use_time": 3,
        "is_stream": false,
        "group": "sandbox",
        "content": ""
      }
    ]
  }
}
```

### 字段说明

| 字段                    | 类型     | 说明                            |
| --------------------- | ------ | ----------------------------- |
| request_id            | string | 请求 ID                         |
| created_at            | string | 日志时间，格式 `YYYY-MM-DD HH:mm:ss` |
| username              | string | 用户名，固定为 `sandbox`             |
| token_name            | string | Key 名称                        |
| token_id              | int    | Key 对应的 token ID              |
| model_name            | string | 模型名称                          |
| prompt_tokens         | int    | 输入 token 数                    |
| completion_tokens     | int    | 输出 token 数                    |
| cache_creation_tokens | int    | 缓存创建 token 数                  |
| cache_read_tokens     | int    | 缓存读取 token 数                  |
| amount_usd            | float  | 本条日志消耗金额，单位 USD               |
| use_time              | int    | 耗时，秒                          |
| is_stream             | bool   | 是否流式                          |
| group                 | string | 分组                            |
| content               | string | 日志内容                          |

`usage_summary` 字段说明：

| 字段                      | 类型    | 说明            |
| ----------------------- | ----- | ------------- |
| start_timestamp         | int64 | 统计开始时间，Unix 秒 |
| end_timestamp           | int64 | 统计结束时间，Unix 秒 |
| total_requests          | int   | 总请求数          |
| total_prompt_tokens     | int   | 总输入 token 数   |
| total_completion_tokens | int   | 总输出 token 数   |
| total_amount_usd        | float | 总消耗金额，单位 USD  |

### 错误场景

- `Authorization` 缺失或格式错误
- 当前 Key 不存在
- 日志时间参数格式错误
- 统计时间参数缺失一半或格式错误
- `sandbox` 用户被禁用

### 请求示例

```bash
curl "https://hk.apitoken.ai/api/sandbox/log/self?log_start_timestamp=1780675200&log_end_timestamp=1780761600&summary_start_timestamp=1780588800&summary_end_timestamp=1781193600&p=1&size=10" \
  -H "Authorization: Bearer sk-xxxxxxxx"
```

---

## 6. API Key 余额查询接口

当前沙盒 Key 查询自己的正常剩余额度、正常累计已用额度及独立赠金余额；带 `_usd` 后缀的金额以 USD 返回。对应通用接口 `GET /api/usage/token/`，金额字段增加 `_usd` 后缀以明确单位。

### 请求

```http
GET /api/sandbox/usage/token/
```

### 鉴权方式

```http
Authorization: Bearer sk-xxxxxxxx
```

不需要请求体或 Query 参数，不接受指定其他 Key 的查询。

### 处理规则

- 只返回当前鉴权 Key 的额度，不返回 `sandbox` 用户的账户余额或同组织其他 Key 的额度
- 仅限存在沙盒组织关联的 Key，普通 Key 不可调用
- 已过期、额度耗尽或被禁用的 Key 仍可查询；已删除的 Key 或所属用户被禁用时不可查询
- 查询不会修改额度、有效期或 Key 状态，也不会自动恢复 Key
- 金额按运行时 `QuotaPerUnit` 配置换算：`amount_usd = internal_quota / QuotaPerUnit`
- `total_granted_usd` 为当前剩余额度加累计已用额度，不代表历史累计充值金额；接口 `2` 覆盖剩余额度后，合计额度也随之变化
- 与通用接口一致，`expires_at` 为 Unix 秒，`0` 表示永久有效；其他沙盒接口的 `expired_time` 使用 `-1` 表示永久有效

### 成功响应示例

```json
{
  "success": true,
  "message": "",
  "data": {
    "object": "token_usage",
    "name": "org-123456",
    "total_granted_usd": 5.0,
    "total_used_usd": 1.75,
    "total_available_usd": 3.25,
    "unlimited_quota": false,
    "model_limits": {},
    "model_limits_enabled": false,
    "expires_at": 0
  }
}
```

### 字段说明

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| object | string | 固定为 `token_usage` |
| name | string | Key 名称 |
| total_granted_usd | number | 剩余额度加累计已用额度，单位 USD |
| total_used_usd | number | 累计已用额度，单位 USD |
| total_available_usd | number | 当前正常剩余额度，单位 USD，不含赠金 |
| gift_group | string | 赠金分组，空字符串表示未绑定 |
| gift_quota | integer | 当前赠金余额，内部 quota 单位 |
| gift_used_quota | integer | 赠金累计净使用量，内部 quota 单位，退款会减少 |
| gift_available_usd | number | 当前赠金余额，单位 USD |
| gift_used_usd | number | 赠金累计净使用量，单位 USD |
| unlimited_quota | boolean | 是否为无限额度；沙盒创建的 Key 固定为 `false` |
| model_limits | object | 模型限制映射，模型名为键，布尔值为值 |
| model_limits_enabled | boolean | 是否启用模型限制 |
| expires_at | int64 | 过期时间，Unix 秒；`0` 表示永久有效 |

### 错误场景

- `Authorization` 缺失或 Key 无效
- 当前 Key 已删除
- 当前 Key 不是沙盒 Key
- `sandbox` 用户被禁用

### 请求示例

```bash
curl "https://hk.apitoken.ai/api/sandbox/usage/token/" \
  -H "Authorization: Bearer sk-xxxxxxxx"
```

---

## 赠金扩展与旧版本兼容

赠金扩展不新增沙盒路径，继续沿用既有鉴权、状态码、字段类型、金额单位和正常额度含义。当前 Key 命名及未软删除唯一规则见第 3 节，重复创建已明确改为拒绝，原有创建请求字段保留。创建、更新的成功 `data` 包含 `gift_group`、`gift_quota`、`gift_used_quota`，余额查询还包含 `gift_available_usd`、`gift_used_usd`。客户端应按字段名解析并容忍未知响应字段。

- 创建仍可传 `{}` 或原有格式，默认正常额度 5 USD、永久有效、`sandbox` 分组；赠金默认为 0、不绑定赠金分组。旧字段的 `null` 行为保持原样：创建按未提供处理，更新的两个必填字段传 `null` 仍失败。
- `gift_group` 为唯一新增可写字段，不是必填字段。省略时创建不绑定、更新保留原绑定；字符串会去除首尾空白，空字符串显式解除绑定；`null` 与非字符串为业务错误。更新仍需原有的 `remain_amount_usd`、`expired_time`，不能用仅含赠金字段的请求绕过旧校验。
- 正常分组和赠金分组都必须是 `sandbox` 用户可用且已配置的分组，按该用户的有效分组倍率校验等倍率；赠金分组当前启用模型必须是正常分组启用模型的子集。错误配置整次拒绝，不部分修改额度。
- 绑定赠金分组不会发放赠金。`gift_quota`、`gift_used_quota` 是只读字段；沙盒请求只要出现它们，含显式 `0`、负数、`null` 或错误类型，均返回 HTTP `403`，不能凭沙盒 Key 或平台 Secret 自行增发、清零或修改使用量。
- 发放和移除继续调用已有 `POST /api/token/gift-adjust`，遵守 `UserAuth`、`AdminAuth`、Cookie 来源校验和关键操作限流。需要具备相应权限的管理身份，普通管理账号只能操作低于自己角色的用户；平台 Secret 与租户 Key 不能替代管理员凭据。请求 `token_id`、`delta`、`reason` 沿用既有定义，`delta` 是有符号整数 quota，不能为 0；余额不得为负或越过额度上限。操作有审计记录；不要在原因中填写 Key、Secret 等凭据。
- 自助接口的对象仅由当前鉴权 Key 决定，仍要求沙盒组织关联和启用用户；请求体、路径以外的查询参数不能指定另一个用户或 Key。同组织下也不能用当前 Key 管理其他 Key。写操作仍要求 Key 和平台 Secret，查询只需当前 Key。只读接口允许已禁用、耗尽、过期 Key 查询，不会因此恢复调用能力。
- 对赠金支持的模型，固定使用赠金分组的专属渠道；单次调用优先抵扣赠金，差额由原有正常资金来源和 Key 正常额度承担。赠金不会绕过 IP/模型限制或失效用户校验。只存在于正常组的模型走正常来源；正常额度无法支付时，保留错误 `赠金不允许使用该模型，请先充值`。
- 余额中的 `total_granted_usd`、`total_used_usd`、`total_available_usd` 只描述正常额度，不能因扩展被解释为赠金合计；赠金需单独读取。赠金未绑定时，这些新增返回字段仍存在。
- 日志的 `amount_usd` 和 `usage_summary.total_amount_usd` 保持原有总费用语义；新计费日志若有两部分记录，条目增量返回 `gift_quota`、`normal_quota` 及其 USD 投影 `gift_amount_usd`、`normal_amount_usd`。旧日志不补造赠金拆分，不返回任意 `other`、渠道或管理元数据。异步任务日志按现有结算记录返回，余额预扣与退款可能先于日志反映。

除既有认证失败的 `401`、用户被禁用的 `403` 和新增只读赠金入参拒绝的 `403` 外，配置/输入错误继续采用 HTTP `200`、`success: false` 和 `message`。调用方应同时检查 HTTP 状态及 `success`，错误时不应假定额度已修改。

旧创建请求（不需要任何新增字段）：

```json
{"remain_amount_usd": 5, "expired_time": -1, "group": "sandbox"}
```

旧更新请求（保留现有赠金分组、余额、已用额度）：

```json
{"remain_amount_usd": 3.25, "expired_time": -1}
```

带赠金绑定的创建请求（假设管理员已配置等倍率且模型满足子集的 `sandbox-gift`）：

```bash
curl -X POST "$BASE_URL/api/sandbox/organizations/$ORG_ID/tokens" \
  -H "Content-Type: application/json" -H "X-Sandbox-Secret: $SECRET" \
  -d '{"remain_amount_usd":5,"expired_time":-1,"group":"sandbox","gift_group":"sandbox-gift"}'
```

更新赠金绑定（仍携带两个原有必填字段）：

```json
{"remain_amount_usd": 5, "expired_time": -1, "gift_group": "sandbox-gift"}
```

已有管理员发放入口的请求体（`delta` 单位为 quota；下例在默认换算比例下为 1 USD；认证使用已有管理接口机制）：

```json
{"token_id": 101, "delta": 500000, "reason": "Sandbox trial credit"}
```

余额示例（默认比例 500000；正常额度仍为 3.25 USD，独立赠金剩余 1.5 USD）：

```json
{
  "success": true,
  "message": "",
  "data": {
    "object": "token_usage",
    "name": "org-123456",
    "total_granted_usd": 5,
    "total_used_usd": 1.75,
    "total_available_usd": 3.25,
    "gift_group": "sandbox-gift",
    "gift_quota": 750000,
    "gift_used_quota": 250000,
    "gift_available_usd": 1.5,
    "gift_used_usd": 0.5,
    "unlimited_quota": false,
    "model_limits": {},
    "model_limits_enabled": false,
    "expires_at": 0
  }
}
```

本扩展的权限边界参考 OWASP ASVS v5.0.0 的 8.2.1（功能权限）、8.2.2（对象归属）、8.2.3（字段写权限）、8.3.1（服务端执行），及 [Authentication Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、[Session Management Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)。这些引用描述本接口的适用控制，不代表整个系统已经完成 ASVS 合规验证。

---

## 7. 按组织调整指定 Key 的赠金额度

可信沙盒控制面使用此接口为组织关联的指定 Key 设置赠金余额，或按 USD 增减余额。它不读取“根 Key”额度；调用方根据根 Key 采用的正常额度规则计算目标美元金额，并显式传入 `amount_usd`。默认 `QuotaPerUnit = 500000` 时，`1 USD = 500000 quota`。

```http
PUT /api/sandbox/organizations/{organization_id}/tokens/{token_id}/gift-quota
X-Sandbox-Secret: <platform secret>
Content-Type: application/json
```

请求体：

```json
{
  "operation_id": "org-123456-key-42-rotation-7",
  "mode": "set",
  "amount_usd": 5.0,
  "reason": "Match the root key normal quota"
}
```

- `operation_id` 是组织范围内的幂等键，最多 128 个字符。相同键和相同请求重试会返回首次结果；相同键用于不同目标、金额、模式或原因时会被拒绝。
- `mode` 为 `set` 或 `delta`。`set` 绝对设置赠金余额，`amount_usd: 0` 会清零；`delta` 按 USD 增减当前余额，可传负数扣减，但结果不能小于零。
- `amount_usd` 必须是 JSON 数字，服务端按当前 `QuotaPerUnit` 精确换算。若换算结果不是整数内部 quota 单位，或超过安全额度范围，服务端拒绝请求。
- `reason` 必填，最多 500 个字符，会写入赠金审计记录。
- URL 中的组织和 token 都在服务端校验关联关系。目标 Key 仍须有有效 `gift_group`，且赠金组继续遵守普通组的倍率与模型子集规则。接口不接受或写入 `gift_used_quota`。
- 每次新的 `set` 或 `delta` 都会建立新的赠金代次。该代次切换与余额、操作幂等记录、审计记录处于同一数据库事务中。旧代次请求的同步结算、异步结算与退款均不会恢复旧赠金，也不会扣减或退回新代次的赠金桶；旧赠金不能转换为正常现金或订阅额度。
- 跨代次的最终正常资金结算额度为 `max(0, 最终总费用 - 该笔旧代次赠金预扣)`，按该笔实际正常预扣多退少补，退款不会超过该笔正常预扣。钱包和订阅适用同一规则，Key 正常额度及其已用额度同步调整。例：预扣 100（赠金 80、正常 20）后重设赠金，最终费用为 0 或 20 时只退正常 20；最终费用为 120 时正常结算 40，再补扣正常 20。纯赠金预扣 80 后重设赠金，最终费用为 20 时正常结算为 0，仍可关闭该笔记录。
- 旧 charge 的赠金预扣及赠金累计使用量保留历史记账，不因跨代次结算而回写新赠金桶；因此历史赠金预扣可能大于最终费用。正常结算额记录实际正常资金消耗，同步日志的赠金费用仅表示最终费用中由旧赠金覆盖的部分。成功结算会关闭预扣记录，异步失败退款会标记为已退款；重复结算或退款不会重复返还资金。同代次请求继续按原有规则结算、退回未使用赠金。
- 该接口仅使用平台 `X-Sandbox-Secret`，不使用用户 Key 的 AdminAuth API。轮换或过期后，调用方可针对组织关联的目标 `token_id` 使用新的 `operation_id` 调整余额；对同一轮换重试时复用原 `operation_id`。

成功响应中的 `balance_quota` 是内部单位，`balance_usd` 是 USD，`replayed` 表示此次响应来自幂等重试：

```json
{
  "success": true,
  "message": "",
  "data": {
    "organization_id": "org-123456",
    "token_id": 42,
    "mode": "set",
    "balance_quota": 2500000,
    "balance_usd": 5,
    "replayed": false
  }
}
```

发放或轮换额度：

```bash
curl -X PUT "$BASE_URL/api/sandbox/organizations/$ORG_ID/tokens/42/gift-quota" \
  -H "Content-Type: application/json" \
  -H "X-Sandbox-Secret: $SECRET" \
  -d '{
    "operation_id": "org-123456-key-42-rotation-7",
    "mode": "set",
    "amount_usd": 5.0,
    "reason": "Match the root key normal quota"
  }'
```

清零已过期额度：

```bash
curl -X PUT "$BASE_URL/api/sandbox/organizations/$ORG_ID/tokens/42/gift-quota" \
  -H "Content-Type: application/json" \
  -H "X-Sandbox-Secret: $SECRET" \
  -d '{
    "operation_id": "org-123456-key-42-expiry-8",
    "mode": "set",
    "amount_usd": 0,
    "reason": "Clear expired sandbox gift balance"
  }'
```

重试时需原样保留 `operation_id` 和请求参数。完成新的有效期/Key 轮换操作后使用新的幂等键。

---

## 测试 Curl 汇总

建议先准备环境变量：

```bash
BASE_URL="https://hk.apitoken.ai"
SECRET="<SANDBOX_SECRET>"
ORG_ID="org-123456"
SANDBOX_KEY="sk-替换成实际返回的key"
```

### 1. 创建沙盒组织

```bash
curl -X POST "$BASE_URL/api/sandbox/organizations" \
  -H "Content-Type: application/json" \
  -H "X-Sandbox-Secret: $SECRET" \
  -d '{
    "organization_id": "'"$ORG_ID"'"
  }'
```

### 2. 为组织新增 Key，使用默认额度与默认有效期

默认行为：

- `remain_amount_usd = 5.0`
- `expired_time = -1`
- `group = sandbox`

```bash
curl -X POST "$BASE_URL/api/sandbox/organizations/$ORG_ID/tokens" \
  -H "Content-Type: application/json" \
  -H "X-Sandbox-Secret: $SECRET" \
  -d '{}'
```

### 3. 为组织新增 Key，指定初始额度与有效期

以下创建示例与步骤 2、3.1 为互斥选项；同一组织已成功创建后再次执行会返回 `SANDBOX_ORGANIZATION_KEY_EXISTS`，须先通过删除接口软删除全部旧 Key，或改用其他组织。

```bash
curl -X POST "$BASE_URL/api/sandbox/organizations/$ORG_ID/tokens" \
  -H "Content-Type: application/json" \
  -H "X-Sandbox-Secret: $SECRET" \
  -d '{
    "remain_amount_usd": 8.5,
    "expired_time": 1783267200
  }'
```

### 3.1 为组织新增 Key，并显式指定分组

```bash
curl -X POST "$BASE_URL/api/sandbox/organizations/$ORG_ID/tokens" \
  -H "Content-Type: application/json" \
  -H "X-Sandbox-Secret: $SECRET" \
  -d '{
    "remain_amount_usd": 8.5,
    "expired_time": 1783267200,
    "group": "sandbox-China"
  }'
```

### 4. 修改当前 Key 的额度与有效期（Key + Secret）

```bash
curl -X PUT "$BASE_URL/api/sandbox/token/self" \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer $SANDBOX_KEY" \
  -H "X-Sandbox-Secret: $SECRET" \
  -d '{
    "remain_amount_usd": 3.25,
    "expired_time": 1783267200
  }'
```

### 5. 删除当前 Key（Key + Secret）

```bash
curl -X DELETE "$BASE_URL/api/sandbox/token/self" \
  -H "Authorization: Bearer $SANDBOX_KEY" \
  -H "X-Sandbox-Secret: $SECRET"
```

### 6. 查询当前 Key 的全部日志

```bash
curl "$BASE_URL/api/sandbox/log/self" \
  -H "Authorization: Bearer $SANDBOX_KEY"
```

### 7. 查询当前 Key 的日志明细与汇总时间段

```bash
curl "$BASE_URL/api/sandbox/log/self?log_start_timestamp=1780675200&log_end_timestamp=1780761600&summary_start_timestamp=1780588800&summary_end_timestamp=1781193600&p=1&size=10" \
  -H "Authorization: Bearer $SANDBOX_KEY"
```

### 8. 查询当前 Key 的余额（USD）

```bash
curl "$BASE_URL/api/sandbox/usage/token/" \
  -H "Authorization: Bearer $SANDBOX_KEY"
```

---

## 当前实现说明

### 当前路由

| 接口       | 方法       | 路径                                                   | 鉴权                             |
| -------- | -------- | ---------------------------------------------------- | ------------------------------ |
| 沙盒组织创建   | `POST`   | `/api/sandbox/organizations`                         | `X-Sandbox-Secret`             |
| 组织 Key 状态对账 | `GET` | `/api/sandbox/organizations/:organization_id/token-status` | `X-Sandbox-Secret` |
| 指定 Key 赠金调整 | `PUT` | `/api/sandbox/organizations/:organization_id/tokens/:token_id/gift-quota` | `X-Sandbox-Secret` |
| Key 配置修改 | `PUT`    | `/api/sandbox/token/self`                            | `Authorization: Bearer sk-...` + `X-Sandbox-Secret` |
| Key 创建   | `POST`   | `/api/sandbox/organizations/:organization_id/tokens` | `X-Sandbox-Secret`             |
| Key 删除   | `DELETE` | `/api/sandbox/token/self`                            | `Authorization: Bearer sk-...` + `X-Sandbox-Secret` |
| Key 日志查询 | `GET`    | `/api/sandbox/log/self`                              | `Authorization: Bearer sk-...` |
| Key 余额查询 | `GET`    | `/api/sandbox/usage/token/`                          | `Authorization: Bearer sk-...` |

### 关键业务语义

- 接口 `1` 只建组织，不建 Key
- 接口 `3` 仅在组织无未软删除 Key 时新增；重复创建返回 HTTP `200`、`success=false`、`code=SANDBOX_ORGANIZATION_KEY_EXISTS`
- 接口 `3` 名称等于完整组织 ID，不修改旧 Key；禁用、过期、耗尽仍占位，软删除后可重建并保留历史关联
- 接口 `2` 修改后自动恢复 Key 状态，需同时携带 Key 和 `X-Sandbox-Secret`
- 接口 `4` 删除当前 Key，需同时携带 Key 和 `X-Sandbox-Secret`
- 接口 `5` 只查当前 Key 自己的消费日志
- 接口 `5` 支持独立的明细时间段和总用量统计时间段
- 接口 `6` 只查当前 Key 自己的余额与累计已用额度，金额单位为 USD


## 组织 Key 状态内部对账接口（只读）

```http
GET /api/sandbox/organizations/:organization_id/token-status
X-Sandbox-Secret: <SANDBOX_SECRET>
```

仅供网关内部管理服务异常对账，使用已有 `SandboxSecretAuth` 和同一个管理 Secret。
生产调用应使用 HTTPS 和内部网络访问控制；Secret 放在请求头，不放在 URL。
普通租户 Key、PAT、管理员登录会话均不能替代 Secret；本接口忽略额外携带的
`Authorization`，跳过面板 PAT 查找、缓存和审计写回。先校验 Secret，之后才验证
参数和查询组织；缺失/错误均为相同 `401`，不泄漏组织是否存在。

### 参数与组织标识

- `organization_id` 是调用方租户 UUID，即已登记的 `sandbox_organizations.organization_id`，不是数字主键 `id`。
- 仅本新接口要求 36 字符、带连字符的 UUID（`8-4-4-4-12` 十六进制）；大小写均接受，不接受空白、花括号、URN 或无连字符形式。不限制 UUID 版本。
- 校验后直接用原始字符串按既有 `organization_id = ?` 规则查找，不改写存量标识，不转小写。调用方应使用登记时相同的大小写；大小写是否等价沿用数据库已有排序规则（例如 MySQL 默认可能不敏感、SQLite/PostgreSQL 通常敏感），不新增跨库大小写等价保证。
- 组织注册及旧创建接口仍接受原有 1–64 字符标识，本接口不会修改其格式限制，也不会自动迁移非 UUID 的历史组织。
- `include_deleted`：可选，严格为 `true` 或 `false`，默认 `false`；控制是否包含 Token 自身软删除历史。
- `p`：页码，默认 `1`，范围 `1–1000000`；`size`：每页条数，默认 `100`，范围 `1–100`。非法或显式空参数返回 `400`。

```bash
curl --get 'https://gateway.example.com/api/sandbox/organizations/3e846f02-14f3-42c3-9b87-1c6e40000001/token-status' \
  -H 'X-Sandbox-Secret: <SANDBOX_SECRET>' \
  --data-urlencode 'include_deleted=false' \
  --data-urlencode 'p=1' --data-urlencode 'size=100'
```

### 响应与历史语义

顶层 `data` 的固定字段：

| 字段 | 含义 |
| --- | --- |
| `exists` | 真实组织关联下存在至少一个未软删除的 Token，不等于可调用或可计费 |
| `undeleted_count` | 跨全部页的未软删除 Token 数量；大于 `1` 明确表示历史多 Key 冲突，不会静默挑最新一把 |
| `total` | 当前 `include_deleted` 过滤下的全部关联数，含孤立关联，用于翻页；不受当前页大小影响 |
| `p` / `size` | 实际页码与页大小 |
| `items` | 按 `token_id`、关联 `id` 升序排列的白名单列表；空页为 `[]` |

每个 item 只含：`token_id`、`key_suffix`、原始 `status`、`created_time`、`group`、
`deleted`、`relation_deleted`、`owner_state`。`created_time` 为 Unix 秒。
`key_suffix` 仅为数据库内截取的末 4 个字符；空 Key 或长度不超过 4 字符的异常
Key 一律返回空字符串，防止短 Key 被完整披露。不会在应用中取回完整 Key。

- `status` 原样返回持久化值：`1` 启用、`2` 禁用、`3` 过期、`4` 耗尽；不会为查询重新计算或更新状态。`status=1` 不保证可调用：时间已过期、余额耗尽或用户不可用可能尚未反映在该值中。
- `deleted` 单独标记 Token 软删除，不与原始 `status` 混淆。默认不返回这些 Token；`include_deleted=true` 返回历史，但不把已删除 Token 计入 `exists` / `undeleted_count`。
- 历史关联即使自身已软删除仍参与查询，保持旧创建接口占位规则一致；`relation_deleted=true` 明确标记。
- `owner_state` 为 `sandbox`、`disabled_sandbox`、`deleted_user`、`non_sandbox`、`missing_user` 或 `missing_token`。归属异常照实呈现，不冒充正常 sandbox Key；未删除 Token 即使用户异常仍计入存在与占位数量，不代表可用。
- 孤立关联保留 `token_id`，`owner_state=missing_token`，`status` / `created_time` / `group` 为 `null`、`key_suffix=""`、`deleted=false`；不计入未删除数量，不伪造 Token。
- 组织不存在、组织自身已软删除或未建 Key 都正常返回 `exists=false`、空列表；仅存在孤立关联时 `exists=false` 但返回异常项；仅有软删除 Key 时默认空列表，开启历史选项后可见。
- 只沿 `sandbox_organizations` → `sandbox_org_tokens` → `tokens` 定位，不按 `token.name` 推断；同名普通 Key 或其他组织 Key 不会混入。
- `exists` / `undeleted_count` 始终跨页；调用方须按 `total` 读取后续页。并发写入时计数与列表是两次独立只读查询，可能观察到变更，应重新读取核对；接口不加写锁或修复数据。

正常示例（包含 Key ID）：

```json
{"success":true,"message":"","data":{"exists":true,"undeleted_count":1,"total":1,"p":1,"size":100,"items":[{"token_id":101,"key_suffix":"x7Q9","status":1,"created_time":1780675200,"group":"sandbox","deleted":false,"relation_deleted":false,"owner_state":"sandbox"}]}}
```

组织不存在或未建 Key：

```json
{"success":true,"message":"","data":{"exists":false,"undeleted_count":0,"total":0,"p":1,"size":100,"items":[]}}
```

禁用 Key（仍然存在）：

```json
{"success":true,"message":"","data":{"exists":true,"undeleted_count":1,"total":1,"p":1,"size":100,"items":[{"token_id":101,"key_suffix":"x7Q9","status":2,"created_time":1780675200,"group":"sandbox","deleted":false,"relation_deleted":false,"owner_state":"sandbox"}]}}
```

历史多 Key，正常未删除数直接暴露异常：

```json
{"success":true,"message":"","data":{"exists":true,"undeleted_count":2,"total":2,"p":1,"size":100,"items":[{"token_id":101,"key_suffix":"x7Q9","status":2,"created_time":1780675200,"group":"sandbox","deleted":false,"relation_deleted":true,"owner_state":"sandbox"},{"token_id":102,"key_suffix":"k8P2","status":1,"created_time":1780675300,"group":"sandbox-China","deleted":false,"relation_deleted":false,"owner_state":"sandbox"}]}}
```

仅有软删除历史（`include_deleted=true`）：

```json
{"success":true,"message":"","data":{"exists":false,"undeleted_count":0,"total":1,"p":1,"size":100,"items":[{"token_id":101,"key_suffix":"x7Q9","status":1,"created_time":1780675200,"group":"sandbox","deleted":true,"relation_deleted":false,"owner_state":"sandbox"}]}}
```

数据库失败返回 `500`、`success=false`、固定消息 `sandbox token status query failed`，
不会伪装成 `exists=false`，不包含原始 SQL/驱动错误。所有成功响应设置 `Cache-Control: no-store`。
接口没有任何业务写路径，不修改额度、状态、`accessed_time`、`updated_time`、
`gift_generation`，不创建/恢复 Token，不做 Token 认证或缓存写回。不返回明文 Key、
Authorization、Secret、余额、模型限制或完整 Token/SQL 行；不自动修复异常数据。

安全依据：OWASP ASVS 5.0.0 的 v5.0.0-8.2.1、8.2.2、8.2.3、8.3.1，
以及 Authentication / Session Management Cheat Sheet 的服务端鉴权、凭据隔离、
通用失败响应、敏感数据缓存与日志保护指导。沿用已有共享 Secret 机制和限流豁免，
不声称全系统 ASVS 合规；生产网络隔离、TLS、Secret 管理及入口层防滥用由部署方保障。
