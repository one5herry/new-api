package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// These endpoints share the root-only option route. Ordinary channel/model
// administrators cannot choose a provider, expression or global pricing policy.
func GetAutomaticPricing(c *gin.Context) {
	names := strings.FieldsFunc(c.Query("models"), func(r rune) bool { return r == ',' })
	if len(names) > 100 {
		common.ApiErrorT(c, "Too many models")
		return
	}
	all, err := model.AutomaticPricingModels(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	offset, _ := strconv.Atoi(c.Query("offset"))
	offset = min(max(offset, 0), len(all))
	end := min(offset+50, len(all))
	selected := names
	if len(selected) == 0 {
		selected = all[offset:end]
	}
	rows := []model.AutomaticPricingRecord{}
	if len(selected) > 0 {
		pricing, err := model.GetModelPricingSnapshot(selected)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		versions := map[string]string{}
		for _, entry := range pricing.Entries {
			versions[entry.ModelName] = entry.Version
		}
		stored, err := model.AutomaticPricingRecords(selected, 0, 100)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		byName := make(map[string]model.AutomaticPricingRecord, len(stored))
		for _, row := range stored {
			byName[row.ModelName] = row
		}
		for _, name := range selected {
			row, exists := byName[name]
			if row.AppliedAt > 0 && versions[name] != row.PriceVersion {
				row.Status = "preserved"
			}
			if !exists {
				row = model.AutomaticPricingRecord{ModelName: name, Status: "pending"}
				if model.HasExplicitModelPricing(name) {
					row.Status = "preserved"
				}
			}
			rows = append(rows, row)
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"config": model.GetAutomaticPricingConfig(), "records": rows, "sources": service.PricingSourceStatus(), "total": len(all), "offset": offset}})
}

func UpdateAutomaticPricing(c *gin.Context) {
	var config model.AutomaticPricingConfig
	if err := c.ShouldBindJSON(&config); err != nil {
		common.ApiError(c, err)
		return
	}
	encoded, err := common.Marshal(config)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.UpdateOption(model.AutomaticPricingOption, string(encoded)); err != nil {
		common.ApiError(c, err)
		return
	}
	service.QueueAutomaticPricingScan()
	recordManageAudit(c, "model.pricing.automatic.configure", map[string]any{"enabled": config.Enabled, "sources": config.Sources})
	c.JSON(http.StatusOK, gin.H{"success": true, "data": model.GetAutomaticPricingConfig()})
}
