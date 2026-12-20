package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hostreasoning "github.com/QuantumNous/new-api/setting/reasoning"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const AutomaticPricingOption = "AutomaticPricing"

var AutomaticPricingChanges = make(chan struct{}, 1)

func NotifyAutomaticPricingChange() {
	select {
	case AutomaticPricingChanges <- struct{}{}:
	default:
	}
}

// One option publishes the entire policy; changing the priority never reprices
// models that already have a price. Provider selection is explicit, per ID.
type AutomaticPricingConfig struct {
	Enabled          bool              `json:"enabled"`
	ScanSeconds      int               `json:"scan_seconds"`
	SnapshotSeconds  int               `json:"snapshot_seconds"`
	WaitMilliseconds int               `json:"wait_milliseconds"`
	Sources          []string          `json:"sources"`
	Providers        map[string]string `json:"providers"`
	Aliases          map[string]string `json:"aliases"`
}

var automaticPricingConfig atomic.Pointer[AutomaticPricingConfig]
var validatedAutomaticExpressions sync.Map
var automaticPricingModelSet atomic.Pointer[map[string]bool]

func DefaultAutomaticPricingConfig() AutomaticPricingConfig {
	return AutomaticPricingConfig{ScanSeconds: 60, SnapshotSeconds: 3600, WaitMilliseconds: 1500,
		Sources: []string{"basellm", "models.dev"}, Providers: map[string]string{}, Aliases: map[string]string{}}
}

func GetAutomaticPricingConfig() AutomaticPricingConfig {
	if config := automaticPricingConfig.Load(); config != nil {
		return *config
	}
	return DefaultAutomaticPricingConfig()
}

func ParseAutomaticPricingConfig(raw string) (AutomaticPricingConfig, error) {
	config := DefaultAutomaticPricingConfig()
	if err := common.UnmarshalJsonStr(raw, &config); err != nil {
		return config, err
	}
	if config.ScanSeconds < 15 || config.ScanSeconds > 86400 || config.SnapshotSeconds < 60 || config.SnapshotSeconds > 86400 || config.WaitMilliseconds < 0 || config.WaitMilliseconds > 3000 {
		return config, errors.New("automatic pricing intervals are out of range")
	}
	if len(config.Sources) != 2 || !slices.Contains(config.Sources, "basellm") || !slices.Contains(config.Sources, "models.dev") {
		return config, errors.New("automatic pricing requires basellm and models.dev in priority order")
	}
	for name, id := range config.Aliases {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(id) == "" {
			return config, errors.New("automatic pricing aliases require exact non-empty IDs")
		}
	}
	return config, nil
}

// Records are audit/provenance, not an alternative price store. Pricing remains
// in the versioned options transaction. Never delete these when a model leaves
// a channel; deletion/re-addition must not silently reprice it.
type AutomaticPricingRecord struct {
	ID            string `json:"-" gorm:"primaryKey;size:64"`
	ModelName     string `json:"model_name" gorm:"size:191;index"`
	Status        string `json:"status" gorm:"size:32"`
	Reason        string `json:"reason" gorm:"type:text"`
	Source        string `json:"source" gorm:"size:32"`
	Provider      string `json:"provider" gorm:"size:191"`
	SourceID      string `json:"source_id" gorm:"type:text"`
	SourceVersion string `json:"source_version" gorm:"size:64"`
	Expression    string `json:"expression" gorm:"type:text"`
	Candidates    string `json:"candidates" gorm:"type:text"`
	FetchedAt     int64  `json:"fetched_at"`
	AppliedAt     int64  `json:"applied_at"`
	CheckedAt     int64  `json:"checked_at"`
	PriceVersion  string `json:"price_version" gorm:"size:64"`
	PolicyVersion string `json:"policy_version" gorm:"size:64"`
}

// MySQL's usual case-insensitive collation must not merge distinct exact IDs.
func (record *AutomaticPricingRecord) BeforeCreate(_ *gorm.DB) error {
	record.ID = automaticPricingRecordID(record.ModelName)
	return nil
}

func automaticPricingRecordID(name string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
}

type PricingSourceSnapshot struct {
	Source       string `gorm:"primaryKey;size:32"`
	Body         []byte `gorm:"size:16777215"`
	ETag         string `gorm:"type:text"`
	LastModified string `gorm:"type:text"`
	Version      string `gorm:"size:64"`
	FetchedAt    int64
}

func AutomaticPricingModels(ctx context.Context) ([]string, error) {
	names := map[string]bool{}
	var channels []struct {
		Id     int
		Models string
	}
	// Keyset pagination includes SQL writes without relying on updated_time.
	last := 0
	for {
		if err := DB.WithContext(ctx).Model(&Channel{}).Select("id", "models").Where("id > ?", last).Order("id").Limit(500).Find(&channels).Error; err != nil {
			return nil, err
		}
		for _, channel := range channels {
			for name := range strings.SplitSeq(channel.Models, ",") {
				name = strings.TrimSpace(name)
				if name != "" && !strings.ContainsAny(name, "*?") {
					names[name] = true
				}
			}
			last = channel.Id
		}
		if len(channels) < 500 {
			break
		}
	}
	var exact []string
	if err := DB.WithContext(ctx).Model(&Model{}).Where("name_rule = ?", NameRuleExact).Pluck("model_name", &exact).Error; err != nil {
		return nil, err
	}
	for _, name := range exact {
		if name != "" && !strings.ContainsAny(name, "*?") {
			names[name] = true
		}
	}
	result := make([]string, 0, len(names))
	for name := range names {
		result = append(result, name)
	}
	slices.Sort(result)
	automaticPricingModelSet.Store(&names)
	return result, nil
}

func IsAutomaticPricingModel(ctx context.Context, name string) (bool, error) {
	if names := automaticPricingModelSet.Load(); names != nil && (*names)[name] {
		return true, nil
	}
	names, err := AutomaticPricingModels(ctx)
	return slices.Contains(names, name), err
}

// An explicit primary price protects even a broken manual draft; automatic
// pricing must never repair or overwrite administrator intent. Self-use's
// synthetic 37.5 is intentionally absent from this database-based check.
func hasExplicitModelPricing(values map[string]map[string]any, name string) bool {
	// These are inheritance protections from the existing billing resolver,
	// never aliases for matching an external source price.
	names := append([]string{name}, hostreasoning.CanonicalBillingModelNames(name)...)
	names = append(names, hostreasoning.BaseModelName(name))
	for _, candidate := range names {
		alias := ratio_setting.FormatMatchingModelName(candidate)
		for _, key := range []string{"ModelPrice", "ModelRatio"} {
			if _, ok := values[key][alias]; ok {
				return true
			}
		}
		if _, builtin := ratio_setting.GetDefaultModelPriceMap()[candidate]; builtin {
			return true
		}
		if len(modelPricingValues(values, candidate)) > 0 {
			return true
		}
		if _, builtin := billing_setting.GetBuiltinBillingExpr(candidate); builtin {
			return true
		}
	}
	return false
}

func HasExplicitModelPricing(name string) bool {
	snapshot := runtimeModelPricing.Load()
	return snapshot != nil && hasExplicitModelPricing(*snapshot, name)
}

func ConfirmModelPricing(ctx context.Context, name string) (bool, error) {
	if err := ReloadModelPricing(ctx); err != nil {
		return false, err
	}
	return HasExplicitModelPricing(name), nil
}

func ApplyAutomaticModelPricing(ctx context.Context, record AutomaticPricingRecord) (bool, error) {
	applied := false
	err := mutateModelPricingOptionsContext(ctx, func(tx *gorm.DB, values map[string]map[string]any) error {
		var policy Option
		if err := tx.Where(commonKeyCol+" = ?", AutomaticPricingOption).First(&policy).Error; err != nil {
			return err
		}
		config, err := ParseAutomaticPricingConfig(policy.Value)
		if err != nil {
			return err
		}
		if !config.Enabled || hasExplicitModelPricing(values, record.ModelName) {
			return nil
		}
		if record.PolicyVersion != "" && record.PolicyVersion != ModelPricingVersion(PricingValues{"policy": config}) {
			return ErrModelPricingConflict
		}
		generation := jsplugin.DefaultRegistry.Generation()
		_, taskModel := generation.GetByModel(record.ModelName)
		_, taskAlias := ResolveTaskModelAlias(generation, record.ModelName)
		if taskModel || taskAlias {
			return errors.New("source token pricing is incompatible with task usage")
		}
		// Token expressions must not be installed as task USD expressions.
		pricing := PricingValues{"billing_setting.billing_mode": billing_setting.BillingModeTieredExpr, "billing_setting.billing_expr": record.Expression}
		if err := validateModelPricing(record.ModelName, pricing, modelPricingValues(values, record.ModelName)); err != nil {
			return err
		}
		if len(billingexpr.UsedUsageKeys(record.Expression)) > 0 {
			return errors.New("source usage expressions require an explicit task pricing policy")
		}
		replaceModelPricing(values, record.ModelName, pricing)
		record.Status = "applied"
		record.AppliedAt = time.Now().Unix()
		record.PriceVersion = ModelPricingVersion(pricing)
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&record).Error; err != nil {
			return err
		}
		applied = true
		return nil
	})
	return applied, err
}

func SaveAutomaticPricingStatus(ctx context.Context, record AutomaticPricingRecord) error {
	// Never replace applied provenance with a later source outage or scan.
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		record.ID = automaticPricingRecordID(record.ModelName)
		var previous AutomaticPricingRecord
		err := lockForUpdate(tx).Where("id = ?", record.ID).First(&previous).Error
		if err == nil && previous.AppliedAt > 0 {
			return nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record).Error; err != nil {
			return err
		}
		return tx.Model(&AutomaticPricingRecord{}).Where("id = ? AND applied_at = ?", record.ID, 0).Select("status", "reason", "candidates", "checked_at", "policy_version").Updates(&record).Error
	})
}

func AutomaticPricingRecords(names []string, offset, limit int) ([]AutomaticPricingRecord, error) {
	var rows []AutomaticPricingRecord
	query := DB.Order("model_name").Offset(offset).Limit(limit)
	if len(names) > 0 {
		ids := make([]string, len(names))
		for i, name := range names {
			ids[i] = automaticPricingRecordID(name)
		}
		query = query.Where("id IN ?", ids)
	}
	err := query.Find(&rows).Error
	return rows, err
}

func PricingSnapshotVersion(values map[string]map[string]any) string {
	return ModelPricingVersion(PricingValues{"snapshot": values})
}

func ModelPricingReady(name string) bool {
	snapshot := runtimeModelPricing.Load()
	if snapshot == nil {
		return false
	}
	values := *snapshot
	effective := effectiveModelPricing(values, name)
	if effective["billing_setting.billing_mode"] == billing_setting.BillingModeTieredExpr {
		expression, _ := effective["billing_setting.billing_expr"].(string)
		if valid, exists := validatedAutomaticExpressions.Load(expression); exists {
			return valid.(bool)
		}
		valid := billing_setting.SmokeTestExpr(expression) == nil
		validatedAutomaticExpressions.Store(expression, valid)
		return valid
	}
	alias := ratio_setting.FormatMatchingModelName(name)
	for _, key := range []string{"ModelPrice", "ModelRatio"} {
		if price, ok := values[key][alias].(float64); ok && price >= 0 {
			return true
		}
	}
	return false
}

func ModelPricingReadyPerCall(name string) bool {
	if ModelPricingReady(name) {
		return true
	}
	_, builtin := ratio_setting.GetDefaultModelPriceMap()[name]
	return builtin
}
