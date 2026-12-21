package model

import (
	"errors"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const SandboxOrganizationIDMaxLength = 64

var ErrSandboxOrganizationHasToken = errors.New("sandbox organization already has an undeleted key")

type SandboxOrganization struct {
	Id             int            `json:"id"`
	OrganizationID string         `json:"organization_id" gorm:"size:64;not null;uniqueIndex"`
	CreatedTime    int64          `json:"created_time" gorm:"bigint;index"`
	UpdatedTime    int64          `json:"updated_time" gorm:"bigint"`
	DeletedAt      gorm.DeletedAt `json:"-" gorm:"index"`
}

type SandboxOrgToken struct {
	Id                    int            `json:"id"`
	SandboxOrganizationId int            `json:"sandbox_organization_id" gorm:"not null;index"`
	TokenId               int            `json:"token_id" gorm:"not null;uniqueIndex"`
	CreatedTime           int64          `json:"created_time" gorm:"bigint;index"`
	DeletedAt             gorm.DeletedAt `json:"-" gorm:"index"`
}

func GetSandboxOrganizationByOrganizationID(organizationID string) (*SandboxOrganization, error) {
	if organizationID == "" {
		return nil, errors.New("organization_id 不能为空")
	}
	var organization SandboxOrganization
	if err := DB.Where("organization_id = ?", organizationID).First(&organization).Error; err != nil {
		return nil, err
	}
	return &organization, nil
}

// SandboxTokenStatus is a reconciliation projection, never a Token or a key.
// Nullable fields distinguish a dangling association from a real token.
type SandboxTokenStatus struct {
	TokenID         int     `json:"token_id"`
	KeySuffix       string  `json:"key_suffix"`
	Status          *int    `json:"status"`
	CreatedTime     *int64  `json:"created_time"`
	Group           *string `json:"group"`
	Deleted         bool    `json:"deleted"`
	RelationDeleted bool    `json:"relation_deleted"`
	OwnerState      string  `json:"owner_state"`
}

type SandboxOrganizationTokenStatus struct {
	Exists         bool                 `json:"exists"`
	UndeletedCount int64                `json:"undeleted_count"`
	Total          int64                `json:"total"`
	Page           int                  `json:"p"`
	Size           int                  `json:"size"`
	Items          []SandboxTokenStatus `json:"items"`
}

// GetSandboxOrganizationTokenStatus only reads the authoritative associations.
// Include deleted associations even by default, matching the creation occupancy
// rule. Do not authenticate a token, recover it, or populate any token cache.
func GetSandboxOrganizationTokenStatus(organizationID string, includeDeleted bool, page, size int) (*SandboxOrganizationTokenStatus, error) {
	result := &SandboxOrganizationTokenStatus{Page: page, Size: size, Items: []SandboxTokenStatus{}}
	query := DB.Table("sandbox_org_tokens AS r").
		Joins("JOIN sandbox_organizations AS o ON o.id = r.sandbox_organization_id AND o.deleted_at IS NULL").
		Joins("LEFT JOIN tokens AS t ON t.id = r.token_id").
		Where("o.organization_id = ?", organizationID)
	if !includeDeleted {
		query = query.Where("t.deleted_at IS NULL")
	}
	var counts struct {
		Total          int64
		UndeletedCount int64
	}
	if err := query.Session(&gorm.Session{}).
		Select("COUNT(*) AS total, COALESCE(SUM(CASE WHEN t.id IS NOT NULL AND t.deleted_at IS NULL THEN 1 ELSE 0 END), 0) AS undeleted_count").
		Scan(&counts).Error; err != nil {
		return nil, err
	}
	result.Total = counts.Total
	result.UndeletedCount = counts.UndeletedCount
	result.Exists = counts.UndeletedCount > 0

	length := "CHAR_LENGTH(t." + commonKeyCol + ")"
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		length = "LENGTH(t." + commonKeyCol + ")"
	}
	// Short or corrupt keys must not be returned in full, even as a suffix.
	projection := "r.token_id, CASE WHEN " + length + " > 4 THEN SUBSTR(t." + commonKeyCol + ", " + length + " - 3, 4) ELSE '' END AS key_suffix, " +
		"t.status, t.created_time, t." + commonGroupCol + " AS " + commonGroupCol + ", " +
		"CASE WHEN t.deleted_at IS NULL THEN 0 ELSE 1 END AS deleted, " +
		"CASE WHEN r.deleted_at IS NULL THEN 0 ELSE 1 END AS relation_deleted, " +
		"CASE WHEN t.id IS NULL THEN 'missing_token' WHEN u.id IS NULL THEN 'missing_user' " +
		"WHEN u.deleted_at IS NOT NULL THEN 'deleted_user' WHEN u.username <> 'sandbox' THEN 'non_sandbox' " +
		"WHEN u.status <> ? THEN 'disabled_sandbox' ELSE 'sandbox' END AS owner_state"
	if err := query.Session(&gorm.Session{}).
		Joins("LEFT JOIN users AS u ON u.id = t.user_id").
		Select(projection, common.UserStatusEnabled).
		Order("r.token_id ASC, r.id ASC").Offset((page - 1) * size).Limit(size).
		Scan(&result.Items).Error; err != nil {
		return nil, err
	}
	return result, nil
}

func CreateOrGetSandboxOrganization(organizationID string) (*SandboxOrganization, bool, error) {
	if organizationID == "" {
		return nil, false, errors.New("organization_id 不能为空")
	}
	if !utf8.ValidString(organizationID) || utf8.RuneCountInString(organizationID) > SandboxOrganizationIDMaxLength {
		return nil, false, errors.New("organization_id 必须为有效 UTF-8，且不能超过 64 个字符")
	}
	organization, err := GetSandboxOrganizationByOrganizationID(organizationID)
	if err == nil {
		return organization, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	now := common.GetTimestamp()
	organization = &SandboxOrganization{
		OrganizationID: organizationID,
		CreatedTime:    now,
		UpdatedTime:    now,
	}
	if err := DB.Create(organization).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			existing, getErr := GetSandboxOrganizationByOrganizationID(organizationID)
			return existing, false, getErr
		}
		// Fall back to a second read for databases/drivers that do not surface duplicated-key uniformly.
		existing, getErr := GetSandboxOrganizationByOrganizationID(organizationID)
		if getErr == nil {
			return existing, false, nil
		}
		return nil, false, err
	}
	return organization, true, nil
}

// CreateSandboxOrganizationToken serializes creation on the existing organization
// row, including the first key. The write is deliberately the first transaction
// statement: it acquires SQLite's writer lock before any read snapshot, and a row
// lock on MySQL/PostgreSQL, held through the token and association commit.
// Historical associations stay intact; only the token's soft deletion frees a slot.
func CreateSandboxOrganizationToken(organizationID int, token *Token) (*SandboxOrgToken, error) {
	relation := &SandboxOrgToken{SandboxOrganizationId: organizationID, CreatedTime: token.CreatedTime}
	err := DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&SandboxOrganization{}).Where("id = ?", organizationID).
			UpdateColumn("updated_time", gorm.Expr("updated_time"))
		if result.Error != nil {
			return result.Error
		}
		// MySQL may report zero affected rows for a no-op update. Check existence
		// after the write instead of relying on RowsAffected across dialects.
		var organization SandboxOrganization
		if err := tx.First(&organization, organizationID).Error; err != nil {
			return err
		}
		token.Name = organization.OrganizationID
		var count int64
		if err := tx.Model(&Token{}).Where("id IN (?)",
			tx.Unscoped().Model(&SandboxOrgToken{}).Select("token_id").
				Where("sandbox_organization_id = ?", organizationID)).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrSandboxOrganizationHasToken
		}
		if err := tx.Create(token).Error; err != nil {
			return err
		}
		relation.TokenId = token.Id
		return tx.Create(relation).Error
	})
	if err != nil {
		return nil, err
	}
	return relation, nil
}

func (relation *SandboxOrgToken) Insert() error {
	relation.CreatedTime = common.GetTimestamp()
	return DB.Create(relation).Error
}

func GetSandboxOrgTokenByTokenID(tokenID int) (*SandboxOrgToken, error) {
	if tokenID == 0 {
		return nil, errors.New("token_id 不能为空")
	}
	var relation SandboxOrgToken
	if err := DB.Where("token_id = ?", tokenID).First(&relation).Error; err != nil {
		return nil, err
	}
	return &relation, nil
}

func IsSandboxToken(tokenID int) (bool, error) {
	_, err := GetSandboxOrgTokenByTokenID(tokenID)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return false, err
}

// UpdateSandboxQuota replaces the explicitly requested normal cap, while gift
// reservations and administrator adjustments remain the authority for gift money.
// Lock the same token row as gift billing, and never write a loaded balance back.
func (token *Token) UpdateSandboxQuota(quota int, expiredTime int64, giftGroup *string) error {
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		common.SysLog(common.LogText("failed to invalidate token cache before update: %s", cacheErr.Error()))
	}
	var current Token
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", token.Id, token.UserId).First(&current).Error; err != nil {
			return err
		}
		// The controller validated this binding. A concurrent group edit must be
		// revalidated in a new request, rather than silently overwriting it.
		if current.Group != token.Group || current.GiftGroup != token.GiftGroup || current.AutoGroups != token.AutoGroups {
			return errors.New("Token group changed concurrently; retry the update")
		}
		changes := map[string]any{
			"remain_quota": quota, "expired_time": expiredTime,
			"status": common.TokenStatusEnabled, "unlimited_quota": false,
		}
		if giftGroup != nil {
			if *giftGroup == "" && current.GiftQuota > 0 {
				return errors.New("Spend or remove gift credit before unbinding its group")
			}
			changes["gift_group"] = *giftGroup
			current.GiftGroup = *giftGroup
		}
		if err := tx.Model(&current).Updates(changes).Error; err != nil {
			return err
		}
		current.RemainQuota = quota
		current.ExpiredTime = expiredTime
		current.Status = common.TokenStatusEnabled
		current.UnlimitedQuota = false
		return nil
	})
	if err == nil {
		*token = current
	}
	return err
}
