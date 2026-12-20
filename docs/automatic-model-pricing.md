# Automatic model pricing

Automatic pricing fills the global customer-facing base price of an exact model
that has no explicit price. It is disabled on upgrade. A root user enables it once
under **System Settings → Models → Automatic model pricing**, then saves settings.
The first scan includes all existing channel models and exact metadata models;
later scans include additions made through the channel UI, APIs, upstream model
discovery, and external SQL. No per-model synchronization is required.

The default scan interval is 60 seconds. Scheduling is checked every 15 seconds
by the internal SystemTask runner, so discovery may take the configured interval
plus one scheduler tick and queue/HTTP processing. A master node must run the
existing SystemTask service. Its database lease deduplicates scans across master
replicas. Neither Redis nor the channel memory cache is required. Normal channel
writes/cache refreshes and model metadata writes wake the same task queue.
External SQL is found by full keyset scans, not an `updated_time` watermark.

SQL writers must preserve the existing `channels`/`abilities` routing contract.
Pricing discovery does not make an inconsistent route valid and does not repair
abilities. Metadata prefix/contains/suffix rules are not concrete model IDs.
Other replicas receive complete price snapshots through existing configuration
polling (`SYNC_FREQUENCY`, default 60 seconds). A first invocation with no local
price reloads the committed database snapshot before resolving or reserving any
charge, preventing a stale node from using the self-use default rate.

## Price policy and source data

The default priority is the basellm llm-metadata expression preset, followed by
models.dev. Prices use the source reference **USD** coefficients at **1×**.
Existing group rates, user/group overrides, recharge discounts, and gift-credit
rules are unchanged. Changing the display currency is not a conversion of the
source price or the site's billing unit. The automatic price is a customer base
price, not the procurement cost of a particular channel.

Existing manual prices (including zero), wildcard inheritance recognized by the
gateway, built-in prices and previously applied automatic prices are protected.
Any partial manual configuration is protected too and requires manual completion
if it cannot produce a valid charge. Self-use's synthetic 37.5 fallback is not an
explicit price. Applied prices do not automatically follow later source changes.
Changing priority or provider selection only affects models still without a price.
The existing manual price editor and upstream synchronization remain available.

Matching uses exact IDs. `aliases` provides explicit model-to-source-ID mappings;
channel model mappings, approximate names, dates and removed prefixes are not
used to infer source prices. `providers` explicitly selects the models.dev
provider for an exact model. A single complete provider candidate may be used
without an override; multiple provider candidates require an explicit selection,
even if one is cheaper or all have identical prices. A provider override never
combines dimensions from different candidates or sources.

basellm expressions retain their complete cache, context-tier and request
conditions and pass the existing compiler and smoke validation before application.
Unsupported syntax such as `cc12h` is reported as incompatible, not stripped.
models.dev requires complete numeric input/output/cache-read prices. Cache-write
TTL prices require a complete source expression; their raw dimensions are retained
as an incompatible candidate. Unknown cost dimensions, missing required prices,
independent audio/video prices, and unconfirmed all-zero prices are withheld.
Omitted source dimensions are never synthesized as zero. Task-usage expressions
use a different USD/usage contract; token-source expressions are withheld for
task models rather than installed with the wrong scale. Configure such prices
manually with the existing task-aware editor.

Source snapshots default to a one-hour TTL. Fetches use fixed HTTPS preset URLs,
the site's protected fetch client, no redirects, a ten-second deadline and a
10 MiB decoded-body limit. Conditional requests use ETag/Last-Modified. In-process
singleflight merges concurrent fetches; failures back off for 60–900 seconds,
including 403 and 429. The last successful body and validators are persisted in
the primary DB. A last-success snapshot remains usable for at most 24 hours;
source failure and retry time remain visible. Once a price is applied, a later
source outage cannot change or invalidate it. This host's network results do not
describe production availability of either source.

Ordinary HTTP/streaming, Realtime, fixed-response, and asynchronous task billing
pass the readiness gate before charge calculation and reservation. The first
call prefers a complete local price, then the committed DB snapshot and source
cache. A cold source request is shared and the caller waits at most the configured
source wait. A complete higher-priority cached candidate is applied without
waiting for a lower-priority source failure; available lower candidates remain
visible in provenance. Source wait defaults to 1500 ms (maximum 3000 ms),
following a separate bounded three-second DB confirmation. On timeout, absence, ambiguity or incompatibility,
the request fails with `model_price_error` before upstream submission or funding.
Background work continues. Self-use and `AcceptUnsetRatioModel` do not bypass this
gate while automatic pricing is enabled. Turning it off restores their existing
behavior; already stored automatic prices remain ordinary explicit prices.

Price writes use the existing validation, price-option transaction and per-model
version mechanism. A database revision row serializes initial and later writers
across replicas before reading the complete price snapshot. The transaction
rechecks administrator intent and stores provenance with the applied price.
Mode and expression are published together under the pricing reader lock on the
writing node; no network fetch holds a channel cache or pricing write lock.
Removal/re-addition of a channel model does not remove its price or provenance.

## Root API

`GET /api/option/automatic_pricing?offset=0` returns
`{success, data: {config, records, sources, total, offset}}`. Records are paged at
50 models; `models=id1,id2` instead selects at most 100 exact IDs. Each record
contains `model_name`, `status`, `reason`, source/provider/source ID, expression,
all candidates as JSON, source hash/version, fetch/application/check times and
the applied per-model price version and policy version. Sources expose snapshot hash, fetch time,
retry time and the last error. This administrative endpoint is not public pricing.

`PATCH /api/option/automatic_pricing` replaces the complete policy:

```json
{
  "enabled": true,
  "scan_seconds": 60,
  "snapshot_seconds": 3600,
  "wait_milliseconds": 1500,
  "sources": ["basellm", "models.dev"],
  "providers": {"example-model": "provider-id"},
  "aliases": {"customer-model": "exact-source-model-id"}
}
```

`scan_seconds` accepts 15–86400, snapshot TTL 60–86400 and wait 0–3000 ms. Both
presets must be present exactly once, in priority order. A successful policy
write queues a scan. The same complete JSON is available as root option
`AutomaticPricing`. Ordinary users and channel administrators have no authority
to change this global policy or apply an arbitrary global price.

The status page shows pending, preserved, applied, unmatched, provider ambiguity,
source failure and expression incompatibility, with source diagnostics and manual
pricing access. Source/application timestamps and versions are historical audit
data; the embedded ModelPricingPanel always shows the currently effective price.
