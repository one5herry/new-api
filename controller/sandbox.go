package controller

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	sandboxUserName     = "sandbox"
	defaultSandboxGroup = "sandbox"
	sandboxChinaGroup   = "sandbox-China"
	maxAmountUSD        = 1000000000
)

type sandboxOrganizationCreateRequest struct {
	OrganizationID string `json:"organization_id"`
}

type sandboxTokenCreateRequest struct {
	sandboxGiftRequest
	RemainAmountUSD *float64 `json:"remain_amount_usd"`
	ExpiredTime     *int64   `json:"expired_time"`
	Group           *string  `json:"group"`
}

type sandboxTokenUpdateRequest struct {
	sandboxGiftRequest
	RemainAmountUSD *float64 `json:"remain_amount_usd"`
	ExpiredTime     *int64   `json:"expired_time"`
}

type sandboxGiftAdjustmentRequest struct {
	OperationID string            `json:"operation_id"`
	Mode        string            `json:"mode"`
	AmountUSD   common.RawMessage `json:"amount_usd"`
	Reason      string            `json:"reason"`
}

// Raw messages distinguish omission from null and explicit zero. Gift balances
// are managed only by the existing administrator adjustment endpoint.
type sandboxGiftRequest struct {
	GiftGroup     common.RawMessage `json:"gift_group"`
	GiftQuota     common.RawMessage `json:"gift_quota"`
	GiftUsedQuota common.RawMessage `json:"gift_used_quota"`
}

func (req sandboxGiftRequest) binding(c *gin.Context) (*string, bool) {
	if len(req.GiftQuota) != 0 || len(req.GiftUsedQuota) != 0 {
		common.ApiErrorStatus(c, http.StatusForbidden, errors.New("Use the administrator gift adjustment action to change gift credit"))
		return nil, false
	}
	if len(req.GiftGroup) == 0 {
		return nil, true
	}
	var group *string
	if err := common.Unmarshal(req.GiftGroup, &group); err != nil || group == nil {
		common.ApiErrorMsg(c, "gift_group must be a string; omit it to preserve the existing binding")
		return nil, false
	}
	*group = strings.TrimSpace(*group)
	return group, true
}

func bindSandboxJSON(c *gin.Context, target any) error {
	if c.Request == nil || c.Request.Body == nil {
		return nil
	}
	if err := c.ShouldBindJSON(target); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	return nil
}

func parseTimestampQuery(c *gin.Context, name string) (int64, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s 格式错误", name)
	}
	if value < 0 {
		return 0, fmt.Errorf("%s 不能小于 0", name)
	}
	return value, nil
}

func validateAmountUSD(amount float64) error {
	if amount < 0 {
		return errors.New("remain_amount_usd 不能小于 0")
	}
	if amount > maxAmountUSD {
		return fmt.Errorf("remain_amount_usd 不能超过 %d", maxAmountUSD)
	}
	return nil
}

func validateSandboxExpiredTime(expiredTime int64) error {
	if expiredTime == -1 {
		return nil
	}
	if expiredTime <= common.GetTimestamp() {
		return errors.New("expired_time 必须大于当前时间")
	}
	return nil
}

func normalizeSandboxTokenGroup(rawGroup *string) (string, error) {
	if rawGroup == nil {
		return defaultSandboxGroup, nil
	}
	group := strings.TrimSpace(*rawGroup)
	if group == "" {
		return defaultSandboxGroup, nil
	}
	switch group {
	case defaultSandboxGroup, sandboxChinaGroup:
		return group, nil
	default:
		return "", fmt.Errorf("group 仅支持 %s 或 %s", defaultSandboxGroup, sandboxChinaGroup)
	}
}

func getSandboxUser(targetGroup string) (*model.User, error) {
	user, err := model.GetUserByUsername(sandboxUserName, true)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("sandbox 用户不存在")
		}
		return nil, err
	}
	if user.Status != common.UserStatusEnabled {
		return nil, errors.New("sandbox 用户已被禁用")
	}
	if !service.GroupInUserUsableGroups(user.Group, targetGroup) {
		return nil, fmt.Errorf("sandbox 用户无权使用 %s 分组", targetGroup)
	}
	if !ratio_setting.ContainsGroupRatio(targetGroup) {
		return nil, fmt.Errorf("分组 %s 不存在", targetGroup)
	}
	return user, nil
}

func getCurrentSandboxToken(c *gin.Context) (*model.Token, error) {
	tokenID := c.GetInt("token_id")
	if tokenID == 0 {
		return nil, errors.New("无效的令牌")
	}
	isSandboxToken, err := model.IsSandboxToken(tokenID)
	if err != nil {
		return nil, err
	}
	if !isSandboxToken {
		return nil, errors.New("当前 key 不是沙盒 key")
	}
	token, err := model.GetTokenByIds(tokenID, c.GetInt("id"))
	if err != nil {
		return nil, err
	}
	return token, nil
}

func buildSandboxLogResponse(log *model.Log) gin.H {
	response := gin.H{
		"request_id":            log.RequestId,
		"created_at":            time.Unix(log.CreatedAt, 0).In(time.Local).Format("2006-01-02 15:04:05"),
		"username":              log.Username,
		"token_name":            log.TokenName,
		"token_id":              log.TokenId,
		"model_name":            log.ModelName,
		"prompt_tokens":         log.PromptTokens,
		"completion_tokens":     log.CompletionTokens,
		"cache_creation_tokens": 0,
		"cache_read_tokens":     0,
		"amount_usd":            common.QuotaToUSD(int64(log.Quota)),
		"use_time":              log.UseTime,
		"is_stream":             log.IsStream,
		"group":                 log.Group,
		"content":               log.Content,
	}
	// Only expose the two public billing shares, never arbitrary log metadata.
	var shares struct {
		GiftQuota   *int `json:"gift_quota"`
		NormalQuota *int `json:"normal_quota"`
	}
	if common.UnmarshalJsonStr(log.Other, &shares) == nil && shares.GiftQuota != nil && shares.NormalQuota != nil {
		response["gift_quota"] = *shares.GiftQuota
		response["normal_quota"] = *shares.NormalQuota
		response["gift_amount_usd"] = common.QuotaToUSD(int64(*shares.GiftQuota))
		response["normal_amount_usd"] = common.QuotaToUSD(int64(*shares.NormalQuota))
	}
	return response
}

func CreateSandboxOrganization(c *gin.Context) {
	req := sandboxOrganizationCreateRequest{}
	if err := bindSandboxJSON(c, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	req.OrganizationID = strings.TrimSpace(req.OrganizationID)
	if req.OrganizationID == "" {
		common.ApiErrorMsg(c, "organization_id 不能为空")
		return
	}
	organization, created, err := model.CreateOrGetSandboxOrganization(req.OrganizationID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"id":              organization.Id,
		"organization_id": organization.OrganizationID,
		"created":         created,
		"created_time":    organization.CreatedTime,
		"updated_time":    organization.UpdatedTime,
	})
}

// GetSandboxOrganizationTokenStatus is a secret-only, read-only control-plane
// query. Authentication runs before parameter validation or database access.
func GetSandboxOrganizationTokenStatus(c *gin.Context) {
	organizationID := c.Param("organization_id")
	parsed, err := uuid.Parse(organizationID)
	if err != nil || len(organizationID) != 36 || !strings.EqualFold(parsed.String(), organizationID) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "organization_id must be a hyphenated UUID"})
		return
	}
	includeDeleted := false
	query := c.Request.URL.Query()
	if raw := query.Get("include_deleted"); query.Has("include_deleted") {
		if raw != "true" && raw != "false" {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "include_deleted must be true or false"})
			return
		}
		includeDeleted = raw == "true"
	}
	page, size := 1, 100
	if raw := query.Get("p"); query.Has("p") {
		page, err = strconv.Atoi(raw)
		if err != nil || page < 1 || page > 1000000 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "p must be between 1 and 1000000"})
			return
		}
	}
	if raw := query.Get("size"); query.Has("size") {
		size, err = strconv.Atoi(raw)
		if err != nil || size < 1 || size > 100 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "size must be between 1 and 100"})
			return
		}
	}
	result, err := model.GetSandboxOrganizationTokenStatus(organizationID, includeDeleted, page, size)
	if err != nil {
		// Driver errors may contain schema or query details; never treat them as
		// absence and never return a raw database error from this endpoint.
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "sandbox token status query failed"})
		return
	}
	common.ApiSuccess(c, result)
}

// AdjustSandboxTokenGift applies an organization-scoped gift balance change.
// The operation key is durable so sandbox retries cannot grant twice.
func AdjustSandboxTokenGift(c *gin.Context) {
	organizationID := strings.TrimSpace(c.Param("organization_id"))
	tokenID, err := strconv.Atoi(c.Param("token_id"))
	if organizationID == "" || err != nil || tokenID <= 0 {
		common.ApiErrorMsg(c, "organization_id 或 token_id 无效")
		return
	}
	var req sandboxGiftAdjustmentRequest
	if err := bindSandboxJSON(c, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	req.OperationID = strings.TrimSpace(req.OperationID)
	req.Mode = strings.TrimSpace(req.Mode)
	req.Reason = strings.TrimSpace(req.Reason)
	if req.OperationID == "" || len(req.OperationID) > 128 || req.Reason == "" || len(req.Reason) > 500 || (req.Mode != "set" && req.Mode != "delta") {
		common.ApiErrorMsg(c, "operation_id、reason 或 mode 无效")
		return
	}
	if common.GetJsonType(req.AmountUSD) != "number" {
		common.ApiErrorMsg(c, "amount_usd 必须是数字")
		return
	}
	amountUSD, err := decimal.NewFromString(string(req.AmountUSD))
	if err != nil || amountUSD.Abs().GreaterThan(decimal.NewFromInt(maxAmountUSD)) {
		common.ApiErrorMsg(c, "amount_usd 超出允许范围")
		return
	}
	if req.Mode == "set" && amountUSD.IsNegative() {
		common.ApiErrorMsg(c, "set 模式的 amount_usd 不能小于 0")
		return
	}
	quotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
	if !quotaPerUnit.IsPositive() {
		common.ApiErrorMsg(c, "额度换算配置无效")
		return
	}
	quotaAmount := amountUSD.Mul(quotaPerUnit)
	if !quotaAmount.IsInteger() {
		common.ApiErrorMsg(c, "amount_usd 精度超过当前额度单位")
		return
	}
	amountQuota, err := common.WalletQuotaFromDecimalStrict(quotaAmount)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	organization, err := model.GetSandboxOrganizationByOrganizationID(organizationID)
	if err != nil {
		common.ApiErrorMsg(c, "organization_id 不存在")
		return
	}
	relation, err := model.GetSandboxOrgTokenByTokenID(tokenID)
	if err != nil || relation.SandboxOrganizationId != organization.Id {
		common.ApiErrorMsg(c, "token 不属于该沙盒组织")
		return
	}
	token, err := model.GetTokenById(tokenID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	user, err := model.GetUserById(token.UserId, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if user.Username != sandboxUserName {
		common.ApiErrorMsg(c, "token 不是沙盒 key")
		return
	}
	if err := service.ValidateTokenGiftBinding(user.Group, token); err != nil {
		common.ApiError(c, err)
		return
	}
	balance, replayed, err := model.SetSandboxTokenGiftQuota(organizationID, req.OperationID, token, tokenID, amountQuota, req.Mode, req.Reason)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"organization_id": organizationID,
		"token_id":        tokenID,
		"mode":            req.Mode,
		"balance_quota":   balance,
		"balance_usd":     common.QuotaToUSD(int64(balance)),
		"replayed":        replayed,
	})
}

func CreateSandboxToken(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	organizationID := strings.TrimSpace(c.Param("organization_id"))
	if organizationID == "" {
		common.ApiErrorMsg(c, "organization_id 不能为空")
		return
	}

	req := sandboxTokenCreateRequest{}
	if err := bindSandboxJSON(c, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	giftGroup, ok := req.binding(c)
	if !ok {
		return
	}

	remainAmountUSD := 5.0
	if req.RemainAmountUSD != nil {
		remainAmountUSD = *req.RemainAmountUSD
	}
	if err := validateAmountUSD(remainAmountUSD); err != nil {
		common.ApiError(c, err)
		return
	}

	expiredTime := int64(-1)
	if req.ExpiredTime != nil {
		expiredTime = *req.ExpiredTime
	}
	if err := validateSandboxExpiredTime(expiredTime); err != nil {
		common.ApiError(c, err)
		return
	}

	tokenGroup, err := normalizeSandboxTokenGroup(req.Group)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	organization, err := model.GetSandboxOrganizationByOrganizationID(organizationID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorMsg(c, "organization_id 不存在")
			return
		}
		common.ApiError(c, err)
		return
	}

	sandboxUser, err := getSandboxUser(tokenGroup)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	count, err := model.CountUserTokens(sandboxUser.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	maxTokens := operation_setting.GetMaxUserTokens()
	if int(count) >= maxTokens {
		common.ApiErrorMsg(c, fmt.Sprintf("sandbox 用户令牌数量已达到上限 (%d)", maxTokens))
		return
	}

	internalQuota := common.USDToQuota(remainAmountUSD)
	if sandboxUser.Quota < internalQuota {
		common.ApiErrorMsg(c, "sandbox 用户余额不足")
		return
	}

	key, err := common.GenerateKey()
	if err != nil {
		common.ApiError(c, err)
		return
	}

	now := common.GetTimestamp()
	token := model.Token{
		UserId:             sandboxUser.Id,
		Key:                key,
		Status:             common.TokenStatusEnabled,
		Name:               organization.OrganizationID,
		CreatedTime:        now,
		AccessedTime:       now,
		ExpiredTime:        expiredTime,
		RemainQuota:        internalQuota,
		UnlimitedQuota:     false,
		ModelLimitsEnabled: false,
		ModelLimits:        "",
		AllowIps:           nil,
		UsedQuota:          0,
		Group:              tokenGroup,
		CrossGroupRetry:    false,
	}
	if giftGroup != nil {
		token.GiftGroup = *giftGroup
	}
	if err := service.ValidateTokenGiftBinding(sandboxUser.Group, &token); err != nil {
		common.ApiError(c, err)
		return
	}
	relation, err := model.CreateSandboxOrganizationToken(organization.Id, &token)
	if err != nil {
		if errors.Is(err, model.ErrSandboxOrganizationHasToken) {
			common.ApiErrorStatus(c, http.StatusOK, err, gin.H{"code": "SANDBOX_ORGANIZATION_KEY_EXISTS"})
			return
		}
		common.ApiError(c, err)
		return
	}

	common.ApiSuccess(c, gin.H{
		"organization_id":         organization.OrganizationID,
		"sandbox_organization_id": organization.Id,
		"relation_id":             relation.Id,
		"token_id":                token.Id,
		"name":                    token.Name,
		"key":                     "sk-" + token.Key,
		"group":                   token.Group,
		"gift_group":              token.GiftGroup,
		"gift_quota":              token.GiftQuota,
		"gift_used_quota":         token.GiftUsedQuota,
		"remain_amount_usd":       common.QuotaToUSD(int64(token.RemainQuota)),
		"expired_time":            token.ExpiredTime,
		"created_time":            token.CreatedTime,
	})
}

func UpdateSandboxTokenSelf(c *gin.Context) {
	req := sandboxTokenUpdateRequest{}
	if err := bindSandboxJSON(c, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	giftGroup, ok := req.binding(c)
	if !ok {
		return
	}
	if req.RemainAmountUSD == nil || req.ExpiredTime == nil {
		common.ApiErrorMsg(c, "remain_amount_usd 和 expired_time 为必填参数")
		return
	}
	if err := validateAmountUSD(*req.RemainAmountUSD); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := validateSandboxExpiredTime(*req.ExpiredTime); err != nil {
		common.ApiError(c, err)
		return
	}

	token, err := getCurrentSandboxToken(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	user, err := model.GetUserById(token.UserId, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	binding := *token
	if giftGroup != nil {
		binding.GiftGroup = *giftGroup
	}
	if err := service.ValidateTokenGiftBinding(user.Group, &binding); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := token.UpdateSandboxQuota(common.USDToQuota(*req.RemainAmountUSD), *req.ExpiredTime, giftGroup); err != nil {
		common.ApiError(c, err)
		return
	}

	common.ApiSuccess(c, gin.H{
		"token_id":          token.Id,
		"gift_group":        token.GiftGroup,
		"gift_quota":        token.GiftQuota,
		"gift_used_quota":   token.GiftUsedQuota,
		"status":            token.Status,
		"remain_amount_usd": common.QuotaToUSD(int64(token.RemainQuota)),
		"expired_time":      token.ExpiredTime,
		"auto_recovered":    true,
	})
}

func GetSandboxTokenUsage(c *gin.Context) {
	token, err := getCurrentSandboxToken(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	expiresAt := token.ExpiredTime
	if expiresAt == -1 {
		expiresAt = 0
	}
	availableUSD := common.QuotaToUSD(int64(token.RemainQuota))
	usedUSD := common.QuotaToUSD(int64(token.UsedQuota))
	common.ApiSuccess(c, gin.H{
		"object":               "token_usage",
		"gift_group":           token.GiftGroup,
		"gift_quota":           token.GiftQuota,
		"gift_used_quota":      token.GiftUsedQuota,
		"gift_available_usd":   common.QuotaToUSD(int64(token.GiftQuota)),
		"gift_used_usd":        common.QuotaToUSD(int64(token.GiftUsedQuota)),
		"name":                 token.Name,
		"total_granted_usd":    availableUSD + usedUSD,
		"total_used_usd":       usedUSD,
		"total_available_usd":  availableUSD,
		"unlimited_quota":      token.UnlimitedQuota,
		"model_limits":         token.GetModelLimitsMap(),
		"model_limits_enabled": token.ModelLimitsEnabled,
		"expires_at":           expiresAt,
	})
}

func DeleteSandboxTokenSelf(c *gin.Context) {
	token, err := getCurrentSandboxToken(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.DeleteTokenById(token.Id, token.UserId); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"token_id": token.Id,
		"deleted":  true,
	})
}

func GetSandboxLogSelf(c *gin.Context) {
	token, err := getCurrentSandboxToken(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	logStartTimestamp, err := parseTimestampQuery(c, "log_start_timestamp")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	logEndTimestamp, err := parseTimestampQuery(c, "log_end_timestamp")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if logStartTimestamp != 0 && logEndTimestamp != 0 && logStartTimestamp > logEndTimestamp {
		common.ApiErrorMsg(c, "log_start_timestamp 不能大于 log_end_timestamp")
		return
	}

	summaryStartTimestamp, err := parseTimestampQuery(c, "summary_start_timestamp")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	summaryEndTimestamp, err := parseTimestampQuery(c, "summary_end_timestamp")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if (summaryStartTimestamp == 0) != (summaryEndTimestamp == 0) {
		common.ApiErrorMsg(c, "summary_start_timestamp 和 summary_end_timestamp 必须成对出现")
		return
	}
	if summaryStartTimestamp != 0 && summaryEndTimestamp != 0 && summaryStartTimestamp > summaryEndTimestamp {
		common.ApiErrorMsg(c, "summary_start_timestamp 不能大于 summary_end_timestamp")
		return
	}

	pageInfo := common.GetPageQuery(c)
	logs, total, err := model.GetSandboxLogsByTokenID(token.Id, logStartTimestamp, logEndTimestamp, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}

	items := make([]gin.H, 0, len(logs))
	for _, log := range logs {
		items = append(items, buildSandboxLogResponse(log))
	}

	data := gin.H{
		"page":      pageInfo.GetPage(),
		"page_size": pageInfo.GetPageSize(),
		"total":     total,
		"items":     items,
	}
	if summaryStartTimestamp != 0 && summaryEndTimestamp != 0 {
		summary, err := model.GetSandboxLogSummaryByTokenID(token.Id, summaryStartTimestamp, summaryEndTimestamp)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		data["usage_summary"] = gin.H{
			"start_timestamp":         summaryStartTimestamp,
			"end_timestamp":           summaryEndTimestamp,
			"total_requests":          summary.TotalRequests,
			"total_prompt_tokens":     summary.TotalPromptTokens,
			"total_completion_tokens": summary.TotalCompletionTokens,
			"total_amount_usd":        common.QuotaToUSD(summary.TotalQuota),
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    data,
	})
}
