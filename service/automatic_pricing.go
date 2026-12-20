package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"golang.org/x/sync/singleflight"
)

const automaticPricingTaskType = model.SystemTaskTypeAutomaticPricing

var automaticPricingFlights singleflight.Group
var automaticPricingSlots = make(chan struct{}, 8)
var automaticPricingNegativeMu sync.Mutex
var automaticPricingNegative = map[string]time.Time{}

type automaticPricingHandler struct{}

func (automaticPricingHandler) Type() string  { return automaticPricingTaskType }
func (automaticPricingHandler) Enabled() bool { return model.GetAutomaticPricingConfig().Enabled }
func (automaticPricingHandler) Interval() time.Duration {
	return time.Duration(model.GetAutomaticPricingConfig().ScanSeconds) * time.Second
}
func (automaticPricingHandler) NewPayload() any { return nil }
func (automaticPricingHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	count, err := RunAutomaticPricingScan(ctx)
	status := model.SystemTaskStatusSucceeded
	message := ""
	if err != nil {
		status = model.SystemTaskStatusFailed
		message = err.Error()
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, status, map[string]any{"models": count}, message); err != nil {
		common.SysError(err.Error())
	}
}

func init() { RegisterSystemTaskHandler(automaticPricingHandler{}) }

// Normal writes may wake the same leased scanner. SQL is covered by its
// independent scheduled pass, including when both channel caches are disabled.
func QueueAutomaticPricingScan() {
	if !model.GetAutomaticPricingConfig().Enabled {
		return
	}
	if _, _, err := EnqueueSystemTask(automaticPricingTaskType, nil); err != nil {
		common.SysError(err.Error())
	}
}

func RunAutomaticPricingScan(ctx context.Context) (int, error) {
	if !model.GetAutomaticPricingConfig().Enabled {
		return 0, nil
	}
	if err := model.ReloadModelPricing(ctx); err != nil {
		return 0, err
	}
	names, err := model.AutomaticPricingModels(ctx)
	if err != nil {
		return 0, err
	}
	// Refresh the two shared snapshots on enabled startup/periodic passes,
	// even when every currently discovered model already has a price.
	var warm sync.WaitGroup
	for _, source := range model.GetAutomaticPricingConfig().Sources {
		warm.Go(func() { _, _ = LoadPricingSource(ctx, source) })
	}
	warm.Wait()
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if model.HasExplicitModelPricing(name) {
			continue
		}
		// Shared with first-call resolution; source work never holds a channel
		// lock. Individual unmatched models do not fail the entire scan.
		result := automaticPricingFlights.DoChan(name, func() (any, error) { return nil, resolveAutomaticModelPricing(ctx, name) })
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-result:
		}
	}
	return len(names), nil
}

// EnsureModelPricing is called before every supported billing resolver. An
// unset SelfUse/AcceptUnset fallback is not an effective automatic price.
// Waiting is bounded for the caller; a single shared job continues in the
// background so the next request can use the committed price.
func EnsureModelPricing(ctx context.Context, name string) error {
	config := model.GetAutomaticPricingConfig()
	if !config.Enabled {
		return nil
	}
	if model.ModelPricingReady(name) {
		return nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := model.ConfirmModelPricing(checkCtx, name); err != nil {
		return fmt.Errorf("model %s price confirmation failed: %w", name, err)
	}
	if model.ModelPricingReady(name) {
		return nil
	}
	if model.HasExplicitModelPricing(name) {
		return fmt.Errorf("model %s has an incomplete or incompatible manual price", name)
	}
	automaticPricingNegativeMu.Lock()
	until := automaticPricingNegative[name]
	automaticPricingNegativeMu.Unlock()
	if time.Now().Before(until) {
		return fmt.Errorf("model %s is unpriced; automatic pricing is pending, inspect automatic pricing status", name)
	}
	result := automaticPricingFlights.DoChan(name, func() (any, error) {
		jobCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		return nil, resolveAutomaticModelPricing(jobCtx, name)
	})
	timer := time.NewTimer(time.Duration(config.WaitMilliseconds) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return fmt.Errorf("model %s pricing is preparing; retry after the background scan", name)
	case resolved := <-result:
		if resolved.Err != nil {
			return fmt.Errorf("model %s is unpriced: %w", name, resolved.Err)
		}
		if model.ModelPricingReady(name) {
			return nil
		}
		return fmt.Errorf("model %s pricing is preparing", name)
	}
}

func EnsureTaskModelPricing(ctx context.Context, name string) error {
	if !model.GetAutomaticPricingConfig().Enabled {
		return nil
	}
	// Provider overrides are explicit prices even without a model-level base.
	if model.HasExplicitModelPricing(name) {
		return nil // The task resolver validates the selected provider and schema.
	}
	if _, err := model.ConfirmModelPricing(ctx, name); err != nil {
		return err
	}
	if model.HasExplicitModelPricing(name) {
		return nil
	}
	return EnsureModelPricing(ctx, name)
}

func resolveAutomaticModelPricing(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case automaticPricingSlots <- struct{}{}:
	default:
		return errors.New("automatic pricing queue is busy; retry after the background scan")
	}
	defer func() { <-automaticPricingSlots }()
	config := model.GetAutomaticPricingConfig()
	if !config.Enabled {
		return errors.New("automatic pricing disabled")
	}
	if model.HasExplicitModelPricing(name) {
		return nil
	}
	configured, err := model.IsAutomaticPricingModel(ctx, name)
	if err != nil {
		return err
	}
	if !configured {
		return errors.New("model is absent from configured channels and exact metadata")
	}
	id := name
	if alias := config.Aliases[name]; alias != "" {
		id = alias
	}
	views := make(map[string]PricingSourceView, 2)
	type sourceResult struct {
		view PricingSourceView
		err  error
	}
	results := make(map[string]chan sourceResult, 2)
	for _, source := range config.Sources {
		result := make(chan sourceResult, 1)
		results[source] = result
		go func() { view, err := LoadPricingSource(ctx, source); result <- sourceResult{view, err} }()
	}
	var selected *PricingCandidate
	var candidates []PricingCandidate
	reason := "no exact source model ID matched"
	status := "unmatched"
	for _, source := range config.Sources {
		var result sourceResult
		if selected == nil {
			select {
			case result = <-results[source]:
			case <-ctx.Done():
				return ctx.Err()
			}
		} else {
			// A complete higher-priority cache hit must not wait for a lower
			// source outage. Retain lower candidates already in local cache.
			select {
			case result = <-results[source]:
			default:
				if publicPricingSources.mu.TryLock() {
					if entry := publicPricingSources.entries[source]; entry != nil {
						result.view = entry.view
					}
					publicPricingSources.mu.Unlock()
				}
			}
		}
		views[source] = result.view
		if result.err != nil {
			status = "source_failed"
			reason = result.err.Error()
			continue
		}
		list := views[source].Candidates[id]
		if len(list) == 0 {
			continue
		}
		provider := config.Providers[name]
		if provider == "" {
			provider = config.Providers[id]
		}
		var eligible []PricingCandidate
		for _, candidate := range list {
			if candidate.Reason == "" {
				if err := billing_setting.SmokeTestExpr(candidate.Expression); err != nil {
					candidate.Reason = err.Error()
				}
			}
			candidates = append(candidates, candidate)
			if source != "models.dev" || provider == "" || candidate.Provider == provider {
				eligible = append(eligible, candidate)
			}
		}
		if len(eligible) != 1 {
			status = "ambiguous"
			reason = "select an explicit models.dev provider for this exact model ID"
			continue
		}
		candidate := eligible[0]
		if candidate.Reason != "" {
			status = "incompatible"
			reason = candidate.Reason
			continue
		}
		generation := jsplugin.DefaultRegistry.Generation()
		_, taskModel := generation.GetByModel(name)
		_, taskAlias := model.ResolveTaskModelAlias(generation, name)
		if taskModel || taskAlias {
			status = "incompatible"
			reason = "token source expressions cannot price task usage; configure a task expression manually"
			continue
		}
		if len(billingexpr.UsedUsageKeys(candidate.Expression)) > 0 {
			status = "incompatible"
			reason = "source usage schema is not defined"
			continue
		}
		cost, _, err := billingexpr.RunExpr(candidate.Expression, billingexpr.TokenParams{P: 1000000, C: 1000000, Len: 1000000})
		if err != nil || cost <= 0 {
			status = "incompatible"
			reason = "zero or unevaluable source prices require manual confirmation"
			continue
		}
		if selected == nil {
			selected = &candidate
		}
	}
	encoded, _ := common.Marshal(candidates)
	record := model.AutomaticPricingRecord{ModelName: name, Status: status, Reason: reason, CheckedAt: time.Now().Unix(), Candidates: string(encoded), PolicyVersion: model.ModelPricingVersion(model.PricingValues{"policy": config})}
	if selected != nil {
		view := views[selected.Source]
		record.Source = selected.Source
		record.Provider = selected.Provider
		record.SourceID = selected.ID
		record.Expression = selected.Expression
		record.SourceVersion = view.Version
		record.FetchedAt = view.FetchedAt
		record.Reason = ""
		for _, candidate := range candidates {
			if candidate.Reason == "" && candidate.Expression != "" && candidate.Expression != selected.Expression {
				record.Reason = "price candidates differ; selected by configured source priority"
				break
			}
		}
		if view.Error != "" {
			record.Reason = "using last successful source snapshot"
		}
		_, err := model.ApplyAutomaticModelPricing(ctx, record)
		if err == nil {
			return nil
		}
		record.Status = "incompatible"
		record.Reason = err.Error()
	}
	if err := model.SaveAutomaticPricingStatus(ctx, record); err != nil {
		return err
	}
	automaticPricingNegativeMu.Lock()
	if len(automaticPricingNegative) >= 10000 {
		clear(automaticPricingNegative)
	}
	automaticPricingNegative[name] = time.Now().Add(time.Minute)
	automaticPricingNegativeMu.Unlock()
	return errors.New(strings.TrimSpace(record.Reason))
}
