package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm/clause"
)

const BasellmPricingURL = "https://basellm.github.io/llm-metadata/api/newapi/ratio_config-v1-base.json"
const ModelsDevPricingURL = "https://models.dev/api.json"
const pricingSourceMaxBytes = 10 << 20

type PricingCandidate struct {
	Source     string         `json:"source"`
	Provider   string         `json:"provider"`
	ID         string         `json:"id"`
	Expression string         `json:"expression"`
	Reason     string         `json:"reason,omitempty"`
	Cost       map[string]any `json:"cost,omitempty"`
}

type PricingSourceView struct {
	Source     string                        `json:"source"`
	Version    string                        `json:"version"`
	FetchedAt  int64                         `json:"fetched_at"`
	RetryAt    int64                         `json:"retry_at"`
	Error      string                        `json:"error,omitempty"`
	Candidates map[string][]PricingCandidate `json:"-"`
}

type pricingSourceCache struct {
	mu      sync.Mutex
	group   singleflight.Group
	entries map[string]*pricingSourceEntry
	// Only tests replace transport/URL. Production endpoints are fixed presets;
	// root configuration cannot turn this worker into an arbitrary URL fetcher.
	fetch func(context.Context, string, *http.Request) (*http.Response, error)
}

type pricingSourceEntry struct {
	snapshot model.PricingSourceSnapshot
	view     PricingSourceView
	loaded   bool
	failures int
}

var publicPricingSources = &pricingSourceCache{entries: map[string]*pricingSourceEntry{}}

func pricingSourceURL(source string) string {
	if source == "basellm" {
		return BasellmPricingURL
	}
	if source == "models.dev" {
		return ModelsDevPricingURL
	}
	return ""
}

func PricingSourceForURL(url string) string {
	for _, source := range []string{"basellm", "models.dev"} {
		if url == pricingSourceURL(source) {
			return source
		}
	}
	return ""
}

func fetchPublicPricing(ctx context.Context, source string, req *http.Request) (*http.Response, error) {
	if req.URL.String() != pricingSourceURL(source) {
		return nil, errors.New("invalid pricing preset URL")
	}
	if err := ValidateSSRFProtectedFetchURL(req.URL.String(), ctx); err != nil {
		return nil, err
	}
	base := GetSSRFProtectedHTTPClient()
	if base == nil {
		return nil, errors.New("pricing HTTP client is not initialized")
	}
	client := *base
	client.Timeout = 10 * time.Second
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return errors.New("pricing preset redirects are not permitted")
	}
	return client.Do(req)
}

func LoadPricingSource(ctx context.Context, source string) (PricingSourceView, error) {
	return publicPricingSources.load(ctx, source)
}

func (cache *pricingSourceCache) load(ctx context.Context, source string) (PricingSourceView, error) {
	if pricingSourceURL(source) == "" {
		return PricingSourceView{}, errors.New("unknown pricing source")
	}
	result := cache.group.DoChan(source, func() (any, error) { return cache.refresh(source) })
	select {
	case <-ctx.Done():
		return PricingSourceView{}, ctx.Err()
	case result := <-result:
		if result.Val == nil {
			return PricingSourceView{}, result.Err
		}
		return result.Val.(PricingSourceView), result.Err
	}
}

func (cache *pricingSourceCache) refresh(source string) (PricingSourceView, error) {
	cache.mu.Lock()
	entry := cache.entries[source]
	if entry == nil {
		entry = &pricingSourceEntry{view: PricingSourceView{Source: source}}
		cache.entries[source] = entry
	}
	if !entry.loaded {
		var stored model.PricingSourceSnapshot
		if err := model.DB.Where("source = ?", source).First(&stored).Error; err == nil {
			if candidates, err := ParsePricingSource(source, stored.Body); err == nil {
				entry.snapshot = stored
				entry.view = PricingSourceView{Source: source, Version: stored.Version, FetchedAt: stored.FetchedAt, Candidates: candidates}
			}
		}
		entry.loaded = true
	}
	now := time.Now().Unix()
	view := entry.view
	if now < view.RetryAt || (view.Error == "" && view.FetchedAt > 0 && now-view.FetchedAt < int64(model.GetAutomaticPricingConfig().SnapshotSeconds)) {
		cache.mu.Unlock()
		return usablePricingSource(view)
	}
	previous := entry.snapshot
	cache.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pricingSourceURL(source), nil)
	if err != nil {
		return view, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "new-api-pricing/1")
	if previous.ETag != "" {
		req.Header.Set("If-None-Match", previous.ETag)
	}
	if previous.LastModified != "" {
		req.Header.Set("If-Modified-Since", previous.LastModified)
	}
	fetch := cache.fetch
	if fetch == nil {
		fetch = fetchPublicPricing
	}
	resp, fetchErr := fetch(ctx, source, req)
	var body []byte
	retryAfter := int64(0)
	if fetchErr == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotModified && len(previous.Body) > 0 {
			body = previous.Body
		} else if resp.StatusCode != http.StatusOK {
			fetchErr = fmt.Errorf("pricing source HTTP %d", resp.StatusCode)
			if seconds, err := strconv.ParseInt(resp.Header.Get("Retry-After"), 10, 64); err == nil {
				retryAfter = min(max(seconds, 60), 900)
			}
		} else {
			body, fetchErr = io.ReadAll(io.LimitReader(resp.Body, pricingSourceMaxBytes+1))
			if len(body) > pricingSourceMaxBytes {
				fetchErr = errors.New("pricing source exceeds 10 MiB")
			}
		}
	}
	var candidates map[string][]PricingCandidate
	if fetchErr == nil {
		candidates, fetchErr = ParsePricingSource(source, body)
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if fetchErr != nil {
		entry.failures++
		entry.view.Error = fetchErr.Error()
		entry.view.RetryAt = now + max(retryAfter, min(int64(60)<<min(entry.failures-1, 4), 900))
		return usablePricingSource(entry.view)
	}
	stored := model.PricingSourceSnapshot{Source: source, Body: body, Version: fmt.Sprintf("%x", sha256.Sum256(body)), FetchedAt: now}
	if resp.StatusCode == http.StatusNotModified {
		stored.ETag = previous.ETag
		stored.LastModified = previous.LastModified
	} else {
		stored.ETag = resp.Header.Get("ETag")
		stored.LastModified = resp.Header.Get("Last-Modified")
	}
	if err := model.DB.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Create(&stored).Error; err != nil {
		return entry.view, err
	}
	entry.snapshot = stored
	entry.view = PricingSourceView{Source: source, Version: stored.Version, FetchedAt: now, Candidates: candidates}
	entry.failures = 0
	return entry.view, nil
}

func usablePricingSource(view PricingSourceView) (PricingSourceView, error) {
	if len(view.Candidates) == 0 || time.Now().Unix()-view.FetchedAt > 86400 {
		return view, fmt.Errorf("pricing source unavailable: %s", view.Error)
	}
	// Retain last success for at most 24h. The status endpoint still exposes
	// source failures and backoff; existing applied prices never depend on TTL.
	return view, nil
}

func ParsePricingSource(source string, body []byte) (map[string][]PricingCandidate, error) {
	result := map[string][]PricingCandidate{}
	if source == "basellm" {
		var data struct {
			Success bool `json:"success"`
			Data    struct {
				Mode map[string]string `json:"billing_mode"`
				Expr map[string]string `json:"billing_expr"`
			} `json:"data"`
		}
		if err := common.Unmarshal(body, &data); err != nil {
			return nil, err
		}
		if !data.Success {
			return nil, errors.New("basellm pricing response was unsuccessful")
		}
		for id, expr := range data.Data.Expr {
			if data.Data.Mode[id] != "tiered_expr" || strings.TrimSpace(expr) == "" {
				continue
			}
			result[id] = []PricingCandidate{{Source: source, ID: id, Expression: expr}}
		}
	} else if source == "models.dev" {
		var providers map[string]struct {
			Models map[string]struct {
				ID         string         `json:"id"`
				Cost       map[string]any `json:"cost"`
				Modalities struct {
					Input  []string `json:"input"`
					Output []string `json:"output"`
				} `json:"modalities"`
			} `json:"models"`
		}
		if err := common.Unmarshal(body, &providers); err != nil {
			return nil, err
		}
		for provider, data := range providers {
			for id, item := range data.Models {
				candidate := PricingCandidate{Source: source, Provider: provider, ID: id, Cost: item.Cost}
				if item.ID != "" && item.ID != id {
					candidate.Reason = "source ID differs from model key"
				}
				input, hasInput := item.Cost["input"].(float64)
				output, hasOutput := item.Cost["output"].(float64)
				if !hasInput || !hasOutput {
					candidate.Reason = "input and output prices are required"
				}
				if _, hasCacheRead := item.Cost["cache_read"].(float64); !hasCacheRead {
					candidate.Reason = "an explicit cache read price is required; missing dimensions are not inferred"
				}
				if item.Cost["cache_write"] != nil {
					candidate.Reason = "cache write TTL pricing requires a complete source expression"
				}
				for key, value := range item.Cost {
					if key != "input" && key != "output" && key != "cache_read" && key != "cache_write" && value != nil {
						candidate.Reason = "unsupported pricing dimension: " + key
						continue
					}
					if value == nil {
						continue
					}
					number, ok := value.(float64)
					if !ok || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
						candidate.Reason = "invalid or missing source price"
					}
				}
				// Separate modality prices and cache TTL tiers must come from a
				// complete expression, never a flattened text input/output pair.
				for _, modality := range append(item.Modalities.Input, item.Modalities.Output...) {
					if modality == "audio" || modality == "video" {
						candidate.Reason = "separate modality pricing requires a complete expression"
					}
				}
				if input == 0 && output == 0 {
					candidate.Reason = "zero source prices require manual confirmation"
				}
				for _, modality := range item.Modalities.Output {
					if modality == "image" {
						candidate.Reason = "separate modality pricing requires a complete expression"
					}
				}
				if candidate.Reason == "" {
					expression := fmt.Sprintf("p * %s + c * %s", strconv.FormatFloat(input, 'g', -1, 64), strconv.FormatFloat(output, 'g', -1, 64))
					for _, field := range []struct{ key, variable string }{{"cache_read", "cr"}} {
						if price, ok := item.Cost[field.key].(float64); ok {
							expression += fmt.Sprintf(" + %s * %s", field.variable, strconv.FormatFloat(price, 'g', -1, 64))
						}
					}
					candidate.Expression = "tier(\"base\", " + expression + ")"
				}
				result[id] = append(result[id], candidate)
			}
		}
		for id := range result {
			sort.Slice(result[id], func(i, j int) bool { return result[id][i].Provider < result[id][j].Provider })
		}
	} else {
		return nil, errors.New("unknown pricing source")
	}
	if len(result) == 0 {
		return nil, errors.New("no complete pricing candidates in source")
	}
	return result, nil
}

func PricingSourceStatus() []PricingSourceView {
	publicPricingSources.mu.Lock()
	defer publicPricingSources.mu.Unlock()
	result := make([]PricingSourceView, 0, 2)
	for _, source := range []string{"basellm", "models.dev"} {
		if entry := publicPricingSources.entries[source]; entry != nil {
			result = append(result, entry.view)
		} else {
			result = append(result, PricingSourceView{Source: source})
		}
	}
	return result
}
