package service

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func automaticPricingDatabase(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
	if dialect != "sqlite" && dsn == "" {
		t.Skip("database DSN is not configured")
	}
	previousDB, previousLog := model.DB, model.LOG_DB
	previousOptions := common.OptionMap
	previousMain, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousSQLite := common.IsMasterNode, common.SQLitePath
	previousConfig := model.GetAutomaticPricingConfig()
	previousSelf, previousMemory, previousRedis := operation_setting.SelfUseModeEnabled, common.MemoryCacheEnabled, common.RedisEnabled
	common.IsMasterNode = false
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	common.OptionMap = map[string]string{}
	if dialect == "sqlite" {
		common.SQLitePath = filepath.Join(t.TempDir(), "pricing.db") + "?_pragma=busy_timeout(5000)"
		dsn = "local"
	}
	t.Setenv("SQL_DSN", dsn)
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitDB())
	db := model.DB
	model.LOG_DB = db
	connection, err := db.DB()
	require.NoError(t, err)
	if dialect == "sqlite" {
		connection.SetMaxOpenConns(1)
	}
	// Unchanged pre-feature tables form a representative upgrade with real
	// existing options/channel data, rather than an empty new-table migration.
	tables := []any{&model.PricingSourceSnapshot{}, &model.AutomaticPricingRecord{}, &model.SystemTaskLock{}, &model.SystemTask{}, &model.Option{}, &model.Channel{}, &model.Ability{}, &model.Model{}}
	require.NoError(t, db.Migrator().DropTable(tables...))
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.Channel{}, &model.Ability{}, &model.Model{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.Vendor{}))
	require.NoError(t, db.Create(&model.Option{Key: "ModelPrice", Value: `{"manual-zero":0}`}).Error)
	channel := model.Channel{Name: "existing", Type: 1, Status: 1, Models: "manual-zero", Group: "default"}
	require.NoError(t, db.Create(&channel).Error)
	common.IsMasterNode = true
	for range 2 {
		previousConnection := connection
		require.NoError(t, model.InitDB()) // real application startup/migration path
		db = model.DB
		connection, err = db.DB()
		require.NoError(t, err)
		require.NoError(t, previousConnection.Close())
	}
	common.IsMasterNode = false
	model.LOG_DB = db
	if dialect == "sqlite" {
		connection.SetMaxOpenConns(1)
	}
	var preserved model.Option
	require.NoError(t, db.Where("value = ?", `{"manual-zero":0}`).First(&preserved).Error)
	assert.Equal(t, "ModelPrice", preserved.Key)
	assert.Error(t, db.Create(&model.Option{Key: "ModelPrice", Value: "{}"}).Error, "existing unique key must survive repeated migration")
	var version string
	query := "SELECT version()"
	if dialect == "sqlite" {
		query = "SELECT sqlite_version()"
	}
	require.NoError(t, db.Raw(query).Scan(&version).Error)
	t.Logf("database=%s version=%s", dialect, version)
	model.InitOptionMap()
	t.Cleanup(func() {
		raw, _ := common.Marshal(previousConfig)
		_ = model.UpdateOption(model.AutomaticPricingOption, string(raw))
		operation_setting.SelfUseModeEnabled = previousSelf
		common.MemoryCacheEnabled, common.RedisEnabled = previousMemory, previousRedis
		common.IsMasterNode, common.SQLitePath = previousMaster, previousSQLite
		common.OptionMap = previousOptions
		model.DB, model.LOG_DB = previousDB, previousLog
		common.SetDatabaseTypes(previousMain, previousLogType)
		_ = connection.Close()
	})
	return db
}

func automaticPricingPolicy(t *testing.T, enabled bool) {
	t.Helper()
	policy := model.DefaultAutomaticPricingConfig()
	policy.Enabled = enabled
	encoded, err := common.Marshal(policy)
	require.NoError(t, err)
	require.NoError(t, model.UpdateOption(model.AutomaticPricingOption, string(encoded)))
}

// Real HTTP fixtures exercise headers, status codes, conditional retrieval and
// source parser together. No test asserts production reachability from this host.
func automaticPricingHTTP(t *testing.T, handler http.HandlerFunc) *pricingSourceCache {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	cache := &pricingSourceCache{entries: map[string]*pricingSourceEntry{}}
	cache.fetch = func(ctx context.Context, source string, req *http.Request) (*http.Response, error) {
		copy := req.Clone(ctx)
		target, err := url.Parse(server.URL + "/" + source)
		if err != nil {
			return nil, err
		}
		copy.URL = target
		return server.Client().Do(copy)
	}
	return cache
}

func TestAutomaticPricingDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := automaticPricingDatabase(t, dialect)
			previousSources := publicPricingSources
			t.Cleanup(func() { publicPricingSources = previousSources; clear(automaticPricingNegative) })
			var fetches atomic.Int32
			publicPricingSources = automaticPricingHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				fetches.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("ETag", `"fixture-v1"`)
				if r.URL.Path == "/models.dev" {
					_, _ = io.WriteString(w, `{"native":{"models":{"new-dev":{"cost":{"input":2.5,"output":10,"cache_read":1.25}},"ambiguous":{"cost":{"input":1,"output":4,"cache_read":0.1}},"incomplete":{"cost":{"input":4}},"tiered-dev":{"cost":{"input":1,"output":4,"input_above_200k":2}},"zero-source":{"cost":{"input":0,"output":0}}}},"other":{"models":{"ambiguous":{"cost":{"input":0.2,"output":0.4,"cache_read":0.1}}}}}`)
					return
				}
				_, _ = io.WriteString(w, `{"success":true,"data":{"billing_mode":{"new-sql":"tiered_expr","new-meta":"tiered_expr","first-call":"tiered_expr","incompatible":"tiered_expr","manual-zero":"tiered_expr","racing-zero":"tiered_expr"},"billing_expr":{"new-sql":"tier(\"base\", p * 2.5 + c * 10 + cr * 1.25)","new-meta":"len <= 200000 ? tier(\"short\", p * 3 + c * 15 + cc * 3.75 + cc1h * 6) : tier(\"long\", p * 6 + c * 30 + cc * 7.5 + cc1h * 12)","first-call":"tier(\"base\", p * 2.5 + c * 10)","incompatible":"tier(\"base\", p * 3 + cc12h * 4)","manual-zero":"tier(\"base\", p * 9)","racing-zero":"tier(\"base\", p * 9)"}}}`)
			})
			ctx := context.Background()
			assert.False(t, model.GetAutomaticPricingConfig().Enabled)
			require.NoError(t, EnsureModelPricing(ctx, "no-price-disabled"))
			assert.Zero(t, fetches.Load())
			automaticPricingPolicy(t, true)
			operation_setting.SelfUseModeEnabled = true
			// Direct SQL does not update a watermark or run hooks. No abilities
			// are inserted; discovery must not invent routing repairs.
			keyColumn := "`key`"
			if dialect == "postgres" {
				keyColumn = `"key"`
			}
			require.NoError(t, db.Exec("INSERT INTO channels (name, models, "+keyColumn+") VALUES (?, ?, ?)", "external SQL", "new-sql,new-dev,ambiguous,incomplete,tiered-dev,incompatible,zero-source", "fixture-key").Error)
			require.NoError(t, db.Create(&model.Model{ModelName: "new-meta", NameRule: model.NameRuleExact}).Error)
			require.NoError(t, db.Create(&model.Model{ModelName: "prefix-only", NameRule: model.NameRulePrefix}).Error)
			for _, memory := range []bool{false, true} {
				common.MemoryCacheEnabled = memory
				count, err := RunAutomaticPricingScan(ctx)
				require.NoError(t, err)
				assert.GreaterOrEqual(t, count, 9)
			}
			assert.True(t, model.ModelPricingReady("new-sql"))
			assert.True(t, model.ModelPricingReady("new-meta"))
			assert.True(t, model.ModelPricingReady("new-dev"))
			assert.True(t, model.ModelPricingReady("manual-zero"))
			largeBody := []byte(`{"p":{"models":{"large":{"cost":{"input":1,"output":2,"cache_read":0.1}}},"padding":"` + strings.Repeat("x", 70<<10) + `"}}`)
			_, parseErr := ParsePricingSource("models.dev", largeBody)
			require.NoError(t, parseErr)
			require.NoError(t, db.Create(&model.PricingSourceSnapshot{Source: "large-fixture", Body: largeBody}).Error)
			var largeStored model.PricingSourceSnapshot
			require.NoError(t, db.Where("source = ?", "large-fixture").First(&largeStored).Error)
			assert.Equal(t, largeBody, largeStored.Body, "valid source snapshots exceed MySQL TEXT's 64 KiB boundary")
			assert.False(t, model.ModelPricingReady("prefix-only"))
			for _, name := range []string{"ambiguous", "incomplete", "tiered-dev", "incompatible", "zero-source", "no-match"} {
				require.Error(t, EnsureModelPricing(ctx, name), name)
				assert.False(t, model.ModelPricingReady(name), name)
			}
			var abilityCount int64
			require.NoError(t, db.Model(&model.Ability{}).Count(&abilityCount).Error)
			assert.Zero(t, abilityCount, "pricing must not repair external SQL routing")
			rows, err := model.AutomaticPricingRecords([]string{"new-sql", "new-meta", "new-dev", "ambiguous", "incompatible"}, 0, 100)
			require.NoError(t, err)
			require.Len(t, rows, 5)
			for _, row := range rows {
				if strings.HasPrefix(row.ModelName, "new-") {
					assert.Equal(t, "applied", row.Status)
					assert.NotEmpty(t, row.SourceVersion)
					assert.NotEmpty(t, row.PriceVersion)
					assert.Positive(t, row.AppliedAt)
				}
			}
			// Cold first invocation must persist and publish before returning.
			require.NoError(t, db.Create(&model.Model{ModelName: "first-call", NameRule: model.NameRuleExact}).Error)
			var wg sync.WaitGroup
			errors := make(chan error, 8)
			for range 8 {
				wg.Go(func() { errors <- EnsureModelPricing(ctx, "first-call") })
			}
			wg.Wait()
			close(errors)
			for err := range errors {
				require.NoError(t, err)
			}
			expression, ok := billing_setting.GetBillingExpr("first-call")
			require.True(t, ok)
			cost, _, err := billingexpr.RunExpr(expression, billingexpr.TokenParams{P: 1000000, C: 1000000})
			require.NoError(t, err)
			assert.Equal(t, 12.5e6, cost)
			assert.Equal(t, int32(2), fetches.Load(), "whole-source TTL cache must deduplicate all model resolutions")
			// Simulate the old replica lacking the newly committed expression.
			require.NoError(t, model.ReloadModelPricing(ctx))
			before, err := model.GetModelPricingSnapshot([]string{"new-sql"})
			require.NoError(t, err)
			require.NoError(t, db.Where("name = ?", "external SQL").Delete(&model.Channel{}).Error)
			require.NoError(t, db.Exec("INSERT INTO channels (name, models, "+keyColumn+") VALUES (?, ?, ?)", "readded", "new-sql", "fixture-key").Error)
			_, err = RunAutomaticPricingScan(ctx)
			require.NoError(t, err)
			after, err := model.GetModelPricingSnapshot([]string{"new-sql"})
			require.NoError(t, err)
			assert.Equal(t, before.Entries[0].Version, after.Entries[0].Version, "deletion and re-addition must not reprice")
			// Existing automatic, manual zero, built-in and wildcard strategies
			// are checked again inside the same locked write transaction.
			builtin := ""
			for name := range billing_setting.GetBuiltinBillingExprCopy() {
				builtin = name
				break
			}
			require.NotEmpty(t, builtin)
			snapshot, err := model.GetModelPricingSnapshot([]string{"gpt-4-gizmo-*"})
			require.NoError(t, err)
			require.NoError(t, model.UpdateModelPricing([]model.ModelPricingChange{{ModelName: "gpt-4-gizmo-*", ExpectedVersion: snapshot.Entries[0].Version, Pricing: model.PricingValues{"ModelRatio": float64(0)}}}))
			for _, name := range []string{"manual-zero", "manual-zero@thinking:on", builtin, "gpt-4-gizmo-test", "new-sql"} {
				applied, err := model.ApplyAutomaticModelPricing(ctx, model.AutomaticPricingRecord{ModelName: name, Expression: `tier("base", p * 99)`})
				require.NoError(t, err)
				assert.False(t, applied, name)
			}
			// Concurrent replicas are separate OS processes, so they cannot share
			// the process-local pricing mutex or source singleflight.
			executable, err := os.Executable()
			require.NoError(t, err)
			commands := []*exec.Cmd{}
			for _, name := range []string{"replica-one", "replica-two", "replica-shared", "replica-shared"} {
				command := exec.Command(executable, "-test.run=^TestAutomaticPricingReplica$", "-test.v")
				command.Env = append(os.Environ(), "AUTOMATIC_PRICING_REPLICA="+name, "AUTOMATIC_PRICING_SQLITE="+common.SQLitePath)
				commands = append(commands, command)
			}
			outputs := make(chan string, 4)
			for _, command := range commands {
				wg.Go(func() { output, err := command.CombinedOutput(); outputs <- fmt.Sprintf("%v %s", err, output) })
			}
			wg.Wait()
			close(outputs)
			sharedApplied := 0
			for output := range outputs {
				require.True(t, strings.HasPrefix(output, "<nil>"), output)
				if strings.Contains(output, "replica-shared applied=true") {
					sharedApplied++
				}
			}
			assert.Equal(t, 1, sharedApplied, "only one process may apply a shared missing model")
			require.NoError(t, model.ReloadModelPricing(ctx))
			assert.True(t, model.ModelPricingReady("replica-one"))
			assert.True(t, model.ModelPricingReady("replica-two"))
			for _, name := range []string{"Exact-Case", "exact-case"} {
				applied, err := model.ApplyAutomaticModelPricing(ctx, model.AutomaticPricingRecord{ModelName: name, SourceID: name, Expression: `tier("base", p * 5)`})
				require.NoError(t, err)
				assert.True(t, applied)
			}
			caseRecords, err := model.AutomaticPricingRecords([]string{"Exact-Case", "exact-case"}, 0, 10)
			require.NoError(t, err)
			require.Len(t, caseRecords, 2, "case-insensitive MySQL collation must not merge provenance")
			caseRecords, err = model.AutomaticPricingRecords([]string{"Exact-Case"}, 0, 10)
			require.NoError(t, err)
			require.Len(t, caseRecords, 1)
			assert.Equal(t, "Exact-Case", caseRecords[0].SourceID)
			// Keep a replica alive with an old runtime snapshot, then publish on
			// this process. Its first call must reload the DB without HTTP.
			childCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			stale := exec.CommandContext(childCtx, executable, "-test.run=^TestAutomaticPricingReplica$", "-test.v")
			stale.Env = append(os.Environ(), "AUTOMATIC_PRICING_REPLICA=stale-node", "AUTOMATIC_PRICING_VERIFY_STALE=1", "AUTOMATIC_PRICING_SQLITE="+common.SQLitePath)
			stdout, err := stale.StdoutPipe()
			require.NoError(t, err)
			stdin, err := stale.StdinPipe()
			require.NoError(t, err)
			var stderr bytes.Buffer
			stale.Stderr = &stderr
			require.NoError(t, stale.Start())
			scanner := bufio.NewScanner(stdout)
			ready := false
			for scanner.Scan() {
				if scanner.Text() == "PRICE_REPLICA_READY" {
					ready = true
					break
				}
			}
			require.True(t, ready, "replica did not announce readiness")
			applied, err := model.ApplyAutomaticModelPricing(ctx, model.AutomaticPricingRecord{ModelName: "stale-node", Expression: `tier("base", p * 4 + c * 8)`})
			require.NoError(t, err)
			require.True(t, applied)
			_, err = io.WriteString(stdin, "go\n")
			require.NoError(t, err)
			require.NoError(t, stdin.Close())
			var childOutput strings.Builder
			for scanner.Scan() {
				childOutput.WriteString(scanner.Text())
				childOutput.WriteByte('\n')
			}
			require.NoError(t, stale.Wait(), childOutput.String()+stderr.String())
			// The DB lease must also choose a single scheduler worker.
			task, err := model.CreateSystemTask(automaticPricingTaskType, nil, nil)
			require.NoError(t, err)
			_, claimed, err := model.ClaimSystemTask(task.ID, task.Type, "replica-a", time.Now().Unix()+60)
			require.NoError(t, err)
			require.True(t, claimed)
			_, claimed, err = model.ClaimSystemTask(task.ID, task.Type, "replica-b", time.Now().Unix()+60)
			require.NoError(t, err)
			assert.False(t, claimed)
		})
	}
}

func TestAutomaticPricingReplica(t *testing.T) {
	name := os.Getenv("AUTOMATIC_PRICING_REPLICA")
	if name == "" {
		t.Skip("subprocess-only replica")
	}
	common.IsMasterNode = false
	common.SQLitePath = os.Getenv("AUTOMATIC_PRICING_SQLITE")
	require.NoError(t, model.InitDB())
	model.LOG_DB = model.DB
	model.InitOptionMap()
	if os.Getenv("AUTOMATIC_PRICING_VERIFY_STALE") == "1" {
		assert.False(t, model.ModelPricingReady(name))
		fmt.Println("PRICE_REPLICA_READY")
		_, err := bufio.NewReader(os.Stdin).ReadString('\n')
		require.NoError(t, err)
		publicPricingSources = &pricingSourceCache{entries: map[string]*pricingSourceEntry{}, fetch: func(context.Context, string, *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("unexpected source request on stale replica")
		}}
		require.NoError(t, EnsureModelPricing(context.Background(), name))
		expression, exists := billing_setting.GetBillingExpr(name)
		require.True(t, exists)
		assert.Equal(t, `tier("base", p * 4 + c * 8)`, expression)
		return
	}
	applied, err := model.ApplyAutomaticModelPricing(context.Background(), model.AutomaticPricingRecord{ModelName: name, Expression: `tier("base", p * 3 + c * 9)`, Source: "fixture", SourceVersion: "v1"})
	require.NoError(t, err)
	t.Logf("%s applied=%t", name, applied)
}

func TestAutomaticPricingSourceHTTP(t *testing.T) {
	db := automaticPricingDatabase(t, "sqlite")
	var calls atomic.Int32
	var mode atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	cache := automaticPricingHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if mode.Load() == 1 {
			assert.Equal(t, `"fixture"`, r.Header.Get("If-None-Match"))
			assert.Equal(t, "Mon, 01 Dec 2025 00:00:00 GMT", r.Header.Get("If-Modified-Since"))
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if mode.Load() == 2 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if mode.Load() == 3 {
			w.Header().Set("Retry-After", "100")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if mode.Load() == 4 {
			_, _ = io.WriteString(w, strings.Repeat("x", pricingSourceMaxBytes+1))
			return
		}
		if mode.Load() == 5 {
			close(started)
			<-release
		}
		w.Header().Set("ETag", `"fixture"`)
		w.Header().Set("Last-Modified", "Mon, 01 Dec 2025 00:00:00 GMT")
		_, _ = io.WriteString(w, `{"p":{"models":{"m":{"cost":{"input":1,"output":2,"cache_read":0.1}}}}}`)
	})
	ctx := context.Background()
	view, err := cache.load(ctx, "models.dev")
	require.NoError(t, err)
	assert.NotEmpty(t, view.Version)
	_, err = cache.load(ctx, "models.dev")
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load())
	for _, next := range []int32{1, 2, 3, 4} {
		mode.Store(next)
		cache.mu.Lock()
		cache.entries["models.dev"].view.FetchedAt = time.Now().Unix() - 4000
		cache.entries["models.dev"].view.RetryAt = 0
		cache.mu.Unlock()
		view, err = cache.load(ctx, "models.dev")
		require.NoError(t, err, "retained success remains usable for at most 24h")
		if next > 1 {
			assert.NotEmpty(t, view.Error)
			before := calls.Load()
			_, err = cache.load(ctx, "models.dev")
			require.NoError(t, err)
			assert.Equal(t, before, calls.Load(), "failure backoff must throttle HTTP retries")
		}
	}
	var stored model.PricingSourceSnapshot
	require.NoError(t, db.Where("source = ?", "models.dev").First(&stored).Error)
	assert.NotEmpty(t, stored.ETag)
	// Restart uses the persisted last-success snapshot without an HTTP call.
	restarted := &pricingSourceCache{entries: map[string]*pricingSourceEntry{}, fetch: cache.fetch}
	before := calls.Load()
	_, err = restarted.load(ctx, "models.dev")
	require.NoError(t, err)
	assert.Equal(t, before, calls.Load())
	cache.mu.Lock()
	cache.entries["models.dev"].view.FetchedAt = time.Now().Unix() - 90000
	cache.entries["models.dev"].view.RetryAt = 0
	cache.mu.Unlock()
	_, err = cache.load(ctx, "models.dev")
	require.Error(t, err, "expired retained snapshots must fail closed")
	// Caller cancellation is honored while shared background HTTP can finish.
	mode.Store(5)
	short, cancel := context.WithCancel(ctx)
	finished := make(chan error, 1)
	go func() { _, err := cache.load(short, "basellm"); finished <- err }()
	<-started
	cancel()
	require.ErrorIs(t, <-finished, context.Canceled)
	close(release)
	_, _ = cache.load(ctx, "basellm") // join the bounded shared job before fixture cleanup
	// A cold failed source must not fabricate a zero price or a snapshot.
	failed := &pricingSourceCache{entries: map[string]*pricingSourceEntry{}, fetch: func(context.Context, string, *http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	}}
	_, err = failed.load(ctx, "basellm")
	require.Error(t, err)
	assert.Empty(t, failed.entries["basellm"].view.Candidates)
	previousSources := publicPricingSources
	publicPricingSources = failed
	t.Cleanup(func() { publicPricingSources = previousSources; clear(automaticPricingNegative) })
	automaticPricingPolicy(t, true)
	operation_setting.SelfUseModeEnabled = true
	require.NoError(t, db.Create(&model.Model{ModelName: "failed-cold", NameRule: model.NameRuleExact}).Error)
	require.Error(t, EnsureModelPricing(ctx, "failed-cold"))
	assert.False(t, model.ModelPricingReady("failed-cold"), "source failure must not accept self-use's default rate")
	unpriced, err := model.GetModelPricingSnapshot([]string{"failed-cold"})
	require.NoError(t, err)
	assert.Empty(t, unpriced.Entries[0].Configured)
	require.NoError(t, EnsureModelPricing(ctx, "manual-zero"), "existing explicit prices survive source failure")
}

func TestAutomaticPricingManualRace(t *testing.T) {
	db := automaticPricingDatabase(t, "sqlite")
	require.NoError(t, db.Create(&model.Model{ModelName: "racing-zero", NameRule: model.NameRuleExact}).Error)
	automaticPricingPolicy(t, true)
	previous := publicPricingSources
	t.Cleanup(func() { publicPricingSources = previous; clear(automaticPricingNegative) })
	started, release := make(chan struct{}), make(chan struct{})
	publicPricingSources = automaticPricingHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models.dev" {
			_, _ = io.WriteString(w, `{"p":{"models":{"unused":{"cost":{"input":1,"output":2}}}}}`)
			return
		}
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, `{"success":true,"data":{"billing_mode":{"racing-zero":"tiered_expr"},"billing_expr":{"racing-zero":"tier(\"base\", p * 9)"}}}`)
	})
	finished := make(chan error, 1)
	go func() { finished <- resolveAutomaticModelPricing(context.Background(), "racing-zero") }()
	<-started
	snapshot, err := model.GetModelPricingSnapshot([]string{"racing-zero"})
	require.NoError(t, err)
	require.NoError(t, model.UpdateModelPricing([]model.ModelPricingChange{{ModelName: "racing-zero", ExpectedVersion: snapshot.Entries[0].Version, Pricing: model.PricingValues{"ModelPrice": float64(0)}}}))
	close(release)
	require.NoError(t, <-finished)
	snapshot, err = model.GetModelPricingSnapshot([]string{"racing-zero"})
	require.NoError(t, err)
	assert.Equal(t, float64(0), snapshot.Entries[0].Configured["ModelPrice"])
	assert.NotContains(t, snapshot.Entries[0].Configured, "billing_setting.billing_expr")
	// A zero-wait caller fails before a cold fetch completes, while the same
	// bounded background job continues and publishes the next call's price.
	require.NoError(t, db.Where("source IN ?", []string{"basellm", "models.dev"}).Delete(&model.PricingSourceSnapshot{}).Error)
	require.NoError(t, db.Create(&model.Model{ModelName: "preparing-first", NameRule: model.NameRuleExact}).Error)
	policy := model.GetAutomaticPricingConfig()
	policy.WaitMilliseconds = 0
	encoded, err := common.Marshal(policy)
	require.NoError(t, err)
	require.NoError(t, model.UpdateOption(model.AutomaticPricingOption, string(encoded)))
	preparingStarted, preparingRelease := make(chan struct{}), make(chan struct{})
	publicPricingSources = automaticPricingHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models.dev" {
			_, _ = io.WriteString(w, `{"p":{"models":{"unused":{"cost":{"input":1,"output":2,"cache_read":0.1}}}}}`)
			return
		}
		close(preparingStarted)
		select {
		case <-preparingRelease:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, `{"success":true,"data":{"billing_mode":{"preparing-first":"tiered_expr"},"billing_expr":{"preparing-first":"tier(\"base\", p * 2 + c * 6)"}}}`)
	})
	require.ErrorContains(t, EnsureModelPricing(context.Background(), "preparing-first"), "preparing")
	<-preparingStarted
	assert.False(t, model.ModelPricingReady("preparing-first"))
	close(preparingRelease)
	_, err, _ = automaticPricingFlights.Do("preparing-first", func() (any, error) { return nil, resolveAutomaticModelPricing(context.Background(), "preparing-first") })
	require.NoError(t, err)
	assert.True(t, model.ModelPricingReady("preparing-first"))
	// Lower-priority cold HTTP is deliberately blocked. A complete cached
	// basellm expression must become effective before that source is released.
	cache := publicPricingSources
	require.NoError(t, db.Create(&model.Model{ModelName: "cached-first", NameRule: model.NameRuleExact}).Error)
	cache.mu.Lock()
	cache.entries["basellm"].view.Candidates["cached-first"] = []PricingCandidate{{Source: "basellm", ID: "cached-first", Expression: `tier("base", p * 2 + c * 7)`}}
	delete(cache.entries, "models.dev")
	cache.mu.Unlock()
	require.NoError(t, db.Where("source = ?", "models.dev").Delete(&model.PricingSourceSnapshot{}).Error)
	lowerStarted, lowerRelease := make(chan struct{}), make(chan struct{})
	previousFetch := cache.fetch
	cache.fetch = func(ctx context.Context, source string, req *http.Request) (*http.Response, error) {
		if source == "models.dev" {
			close(lowerStarted)
			select {
			case <-lowerRelease:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return previousFetch(ctx, source, req)
	}
	job, jobCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer jobCancel()
	result := make(chan error, 1)
	go func() { result <- resolveAutomaticModelPricing(job, "cached-first") }()
	<-lowerStarted
	err = <-result
	close(lowerRelease)
	require.NoError(t, err, "cached priority price must not wait for lower source HTTP")
	_, _ = cache.load(context.Background(), "models.dev")
	assert.True(t, model.ModelPricingReady("cached-first"))
}
