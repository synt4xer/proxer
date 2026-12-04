package tools_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/indexer"
	"github.com/synt4xer/proxer/internal/tools"
)

type polyglotFile struct {
	relPath string
	content string
}

type polyglotQuery struct {
	name         string
	family       string
	category     string
	keyword      string
	kind         string
	expectedPath string
	minLine      int // optional: if > 0, hit must be within [minLine, maxLine] or chunk overlaps
	maxLine      int
}

type evalResult struct {
	query         polyglotQuery
	rank          int // 1-indexed rank of first match, 0 if missed
	recall5       float64
	rr            float64
	searchBytes   int
	readBytes     int
	totalBytes    int
	roundTrips    int
	searchLatency time.Duration
	readLatency   time.Duration
}

// buildPolyglotFixture creates a deterministic multi-language repository covering
// 13 language families with definitions, imports, tests, docs, and a 220-line file.
func buildPolyglotFixture(tb testing.TB, root string) {
	tb.Helper()

	var largeFile strings.Builder
	largeFile.WriteString("package routing\n\nimport (\n\t\"context\"\n\t\"errors\"\n)\n\n")
	for i := 0; i < 38; i++ {
		fmt.Fprintf(&largeFile, "func RouteStep%02d(ctx context.Context, path string) error {\n", i)
		fmt.Fprintf(&largeFile, "\tif path == \"\" {\n\t\treturn errors.New(\"empty path\")\n\t}\n")
		fmt.Fprintf(&largeFile, "\treturn nil\n}\n")
	}
	largeFile.WriteString("func ResolveFailoverUpstream(ctx context.Context, region string) (string, error) {\n")
	largeFile.WriteString("\tif region == \"\" {\n\t\treturn \"\", errors.New(\"missing region\")\n\t}\n")
	largeFile.WriteString("\treturn \"upstream-\" + region, nil\n}\n")

	files := []polyglotFile{
		// Go
		{
			relPath: "services/auth/token_verifier.go",
			content: `package auth

import (
	"crypto/sha256"
	"errors"
)

type TokenClaims struct {
	TokenID string ` + "`json:\"token_id\"`" + `
	Subject string ` + "`json:\"subject\"`" + `
}

func VerifyAccessToken(raw string, secret []byte) (TokenClaims, error) {
	if raw == "" || len(secret) == 0 {
		return TokenClaims{}, errors.New("invalid token input")
	}
	sum := sha256.Sum256(append([]byte(raw), secret...))
	return TokenClaims{TokenID: string(sum[:8]), Subject: "svc"}, nil
}
`,
		},
		{
			relPath: "services/auth/token_verifier_test.go",
			content: `package auth

import "testing"

func TestVerifyAccessToken(t *testing.T) {
	_, err := VerifyAccessToken("abc", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
}
`,
		},
		{
			relPath: "services/auth/handler.go",
			content: `package auth

import (
	"net/http"
)

func HandleAuthRequest(w http.ResponseWriter, r *http.Request) {
	_, err := VerifyAccessToken(r.Header.Get("Authorization"), []byte("k"))
	if err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusOK)
}
`,
		},
		{
			relPath: "services/routing/failover_router.go",
			content: largeFile.String(),
		},

		// Rust
		{
			relPath: "crates/ledger/src/settlement.rs",
			content: `use std::collections::HashMap;

pub struct SettlementBatcher {
    pub batch_limit: usize,
    pending: HashMap<String, u64>,
}

impl SettlementBatcher {
    pub fn new(batch_limit: usize) -> Self {
        Self { batch_limit, pending: HashMap::new() }
    }

    pub fn enqueue_transfer(&mut self, account_id: &str, amount: u64) -> usize {
        *self.pending.entry(account_id.to_string()).or_insert(0) += amount;
        self.pending.len()
    }
}
`,
		},
		{
			relPath: "crates/ledger/tests/settlement_test.rs",
			content: `use ledger::settlement::SettlementBatcher;

#[test]
fn test_settlement_batcher_enqueue() {
    let mut batcher = SettlementBatcher::new(10);
    assert_eq!(batcher.enqueue_transfer("acct-1", 50), 1);
}
`,
		},

		// Java
		{
			relPath: "jvm/src/main/java/com/acme/billing/InvoiceProcessor.java",
			content: `package com.acme.billing;

import java.math.BigDecimal;
import java.util.Objects;

public class InvoiceProcessor {
    public BigDecimal calculateNetTotal(BigDecimal subtotal, BigDecimal taxRate) {
        Objects.requireNonNull(subtotal, "subtotal");
        return subtotal.add(subtotal.multiply(taxRate));
    }
}
`,
		},
		{
			relPath: "jvm/src/test/java/com/acme/billing/InvoiceProcessorTest.java",
			content: `package com.acme.billing;

import java.math.BigDecimal;

public class InvoiceProcessorTest {
    public void testCalculateNetTotal() {
        InvoiceProcessor proc = new InvoiceProcessor();
        proc.calculateNetTotal(BigDecimal.TEN, BigDecimal.ZERO);
    }
}
`,
		},

		// C++
		{
			relPath: "native/src/ring_buffer.hpp",
			content: `#pragma once
#include <vector>
#include <cstddef>

namespace telemetry {

class RingBuffer {
public:
    explicit RingBuffer(std::size_t capacity);
    bool pushFrame(int sample);
private:
    std::vector<int> buffer_;
    std::size_t head_ = 0;
};

}
`,
		},
		{
			relPath: "native/src/ring_buffer.cpp",
			content: `#include "ring_buffer.hpp"

namespace telemetry {

RingBuffer::RingBuffer(std::size_t capacity) : buffer_(capacity, 0) {}

bool RingBuffer::pushFrame(int sample) {
    if (buffer_.empty()) {
        return false;
    }
    buffer_[head_ % buffer_.size()] = sample;
    head_++;
    return true;
}

}
`,
		},

		// C#
		{
			relPath: "dotnet/Services/OrderDispatcher.cs",
			content: `using System;
using System.Threading.Tasks;

namespace Acme.Orders
{
    public sealed class OrderDispatcher
    {
        public Task<bool> DispatchPriorityOrderAsync(string orderId)
        {
            if (string.IsNullOrWhiteSpace(orderId))
            {
                return Task.FromResult(false);
            }
            return Task.FromResult(true);
        }
    }
}
`,
		},
		{
			relPath: "dotnet/Tests/OrderDispatcherTests.cs",
			content: `using Acme.Orders;

namespace Acme.Orders.Tests
{
    public class OrderDispatcherTests
    {
        public void DispatchesValidOrder()
        {
            var dispatcher = new OrderDispatcher();
            _ = dispatcher.DispatchPriorityOrderAsync("ord-99");
        }
    }
}
`,
		},

		// TypeScript / JavaScript
		{
			relPath: "web/src/hooks/useSessionSync.ts",
			content: `import { useEffect, useState } from "react";

export interface SessionSnapshot {
  sessionId: string;
  expiresAt: number;
}

export function useSessionSync(channelName: string): SessionSnapshot | null {
  const [snapshot, setSnapshot] = useState<SessionSnapshot | null>(null);
  useEffect(() => {
    if (!channelName) return;
    setSnapshot({ sessionId: channelName, expiresAt: Date.now() + 60000 });
  }, [channelName]);
  return snapshot;
}
`,
		},
		{
			relPath: "web/src/hooks/useSessionSync.test.ts",
			content: `import { useSessionSync } from "./useSessionSync";

export function verifyHookImport() {
  return typeof useSessionSync === "function";
}
`,
		},
		{
			relPath: "web/src/utils/formatCurrency.js",
			content: `export function formatLedgerCurrency(cents, currencyCode = "USD") {
  const dollars = (cents / 100).toFixed(2);
  return currencyCode + " " + dollars;
}
`,
		},

		// Python
		{
			relPath: "py/pipeline/rate_limiter.py",
			content: `import time
from collections import deque


class SlidingWindowLimiter:
    def __init__(self, max_requests: int, window_seconds: float) -> None:
        self.max_requests = max_requests
        self.window_seconds = window_seconds
        self.events = deque()

    def allow_request(self, now: float | None = None) -> bool:
        ts = now if now is not None else time.monotonic()
        cutoff = ts - self.window_seconds
        while self.events and self.events[0] < cutoff:
            self.events.popleft()
        if len(self.events) >= self.max_requests:
            return False
        self.events.append(ts)
        return True
`,
		},
		{
			relPath: "py/tests/test_rate_limiter.py",
			content: `from pipeline.rate_limiter import SlidingWindowLimiter


def test_sliding_window_limiter_blocks_burst():
    limiter = SlidingWindowLimiter(max_requests=2, window_seconds=10.0)
    assert limiter.allow_request(1.0)
    assert limiter.allow_request(2.0)
    assert not limiter.allow_request(3.0)
`,
		},

		// Ruby
		{
			relPath: "ruby/lib/webhook_signer.rb",
			content: `require "openssl"

class WebhookSigner
  def initialize(signing_secret)
    @signing_secret = signing_secret
  end

  def compute_signature(payload_body, timestamp_sec)
    message = "#{timestamp_sec}.#{payload_body}"
    OpenSSL::HMAC.hexdigest("SHA256", @signing_secret, message)
  end
end
`,
		},
		{
			relPath: "ruby/spec/webhook_signer_spec.rb",
			content: `require_relative "../lib/webhook_signer"

def verify_webhook_signer_spec
  signer = WebhookSigner.new("secret")
  signer.compute_signature("{}", 100)
end
`,
		},

		// PHP
		{
			relPath: "php/src/Cache/TenantResolver.php",
			content: `<?php

namespace Acme\Cache;

class TenantResolver
{
    public function resolveTenantKey(string $hostHeader): string
    {
        $normalized = strtolower(trim($hostHeader));
        if ($normalized === '') {
            return 'default-tenant';
        }
        return explode(':', $normalized)[0];
    }
}
`,
		},

		// Elixir (BEAM / Functional)
		{
			relPath: "beam/lib/cluster/quorum_monitor.ex",
			content: `defmodule Cluster.QuorumMonitor do
  def evaluate_quorum(active_nodes, required_quorum) do
    if length(active_nodes) >= required_quorum do
      {:ok, :quorum_healthy}
    else
      {:error, :quorum_heartbeat_timeout}
    end
  end
end
`,
		},
		{
			relPath: "beam/test/cluster/quorum_monitor_test.exs",
			content: `defmodule Cluster.QuorumMonitorTest do
  alias Cluster.QuorumMonitor

  def check_quorum do
    QuorumMonitor.evaluate_quorum([:n1, :n2], 2)
  end
end
`,
		},

		// SQL
		{
			relPath: "db/migrations/000042_create_audit_events.sql",
			content: `CREATE TABLE audit_events (
    event_id UUID PRIMARY KEY,
    actor_id TEXT NOT NULL,
    action_name TEXT NOT NULL,
    retention_days INTEGER NOT NULL DEFAULT 90,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_audit_events_actor ON audit_events (actor_id, created_at);
`,
		},

		// HCL / YAML
		{
			relPath: "infra/modules/vpc/main.tf",
			content: `resource "aws_vpc" "primary_backbone" {
  cidr_block           = var.vpc_cidr_block
  enable_dns_hostnames = true
  tags = {
    Environment = var.environment_name
  }
}
`,
		},
		{
			relPath: "infra/k8s/ingress_gateway.yaml",
			content: `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: edge-ingress-gateway
spec:
  ingressClassName: envoy
  rules:
    - host: api.internal.example
`,
		},

		// Markdown
		{
			relPath: "docs/architecture/circuit_breaker.md",
			content: `# Circuit Breaker & Exponential Backoff

The circuit breaker trips after five consecutive upstream timeouts and enters an open state with jittered exponential backoff before probing recovery.
`,
		},
	}

	for _, f := range files {
		full := filepath.Join(root, filepath.FromSlash(f.relPath))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(f.content), 0o644); err != nil {
			tb.Fatal(err)
		}
	}
}

func polyglotEvalQueries() []polyglotQuery {
	return []polyglotQuery{
		// 13 language families — symbol definition & conceptual queries
		{name: "go_symbol", family: "go", category: "symbol_def", keyword: "VerifyAccessToken", expectedPath: "services/auth/token_verifier.go"},
		{name: "rust_symbol", family: "rust", category: "symbol_def", keyword: "SettlementBatcher", expectedPath: "crates/ledger/src/settlement.rs"},
		{name: "java_symbol", family: "java", category: "symbol_def", keyword: "InvoiceProcessor", expectedPath: "jvm/src/main/java/com/acme/billing/InvoiceProcessor.java"},
		{name: "cpp_symbol", family: "cpp", category: "symbol_def", keyword: "RingBuffer", expectedPath: "native/src/ring_buffer.hpp"},
		{name: "csharp_symbol", family: "csharp", category: "symbol_def", keyword: "OrderDispatcher", expectedPath: "dotnet/Services/OrderDispatcher.cs"},
		{name: "ts_symbol", family: "tsjs", category: "symbol_def", keyword: "useSessionSync", expectedPath: "web/src/hooks/useSessionSync.ts"},
		{name: "js_symbol", family: "tsjs", category: "symbol_def", keyword: "formatLedgerCurrency", expectedPath: "web/src/utils/formatCurrency.js"},
		{name: "python_symbol", family: "python", category: "symbol_def", keyword: "SlidingWindowLimiter", expectedPath: "py/pipeline/rate_limiter.py"},
		{name: "ruby_symbol", family: "ruby", category: "symbol_def", keyword: "WebhookSigner", expectedPath: "ruby/lib/webhook_signer.rb"},
		{name: "php_symbol", family: "php", category: "symbol_def", keyword: "TenantResolver", expectedPath: "php/src/Cache/TenantResolver.php"},
		{name: "elixir_symbol", family: "elixir", category: "symbol_def", keyword: "QuorumMonitor", expectedPath: "beam/lib/cluster/quorum_monitor.ex"},
		{name: "sql_ddl", family: "sql", category: "symbol_def", keyword: "audit_events", expectedPath: "db/migrations/000042_create_audit_events.sql"},
		{name: "hcl_resource", family: "iac", category: "symbol_def", keyword: "primary_backbone", expectedPath: "infra/modules/vpc/main.tf"},
		{name: "md_concept", family: "markdown", category: "multi_term", keyword: "circuit breaker exponential backoff", kind: "docs", expectedPath: "docs/architecture/circuit_breaker.md"},

		// Multi-term conceptual lookups
		{name: "py_conceptual", family: "python", category: "multi_term", keyword: "sliding window max_requests", expectedPath: "py/pipeline/rate_limiter.py"},
		{name: "ex_conceptual", family: "elixir", category: "multi_term", keyword: "quorum heartbeat timeout", expectedPath: "beam/lib/cluster/quorum_monitor.ex"},
		{name: "sql_conceptual", family: "sql", category: "multi_term", keyword: "audit events retention_days", expectedPath: "db/migrations/000042_create_audit_events.sql"},

		// camelCase / snake_case sub-token lookups
		{name: "go_subtoken", family: "go", category: "subtoken", keyword: "Verifier", expectedPath: "services/auth/token_verifier.go"},
		{name: "rust_subtoken", family: "rust", category: "subtoken", keyword: "Batcher", expectedPath: "crates/ledger/src/settlement.rs"},
		{name: "cs_subtoken", family: "csharp", category: "subtoken", keyword: "Priority", expectedPath: "dotnet/Services/OrderDispatcher.cs"},

		// Punctuation / struct-tag / literal-style lookups
		{name: "go_struct_tag", family: "go", category: "literal", keyword: `json:"token_id"`, expectedPath: "services/auth/token_verifier.go"},
		{name: "cpp_include", family: "cpp", category: "literal", keyword: `#include "ring_buffer.hpp"`, expectedPath: "native/src/ring_buffer.cpp"},

		// Path / filename lookups
		{name: "sql_path", family: "sql", category: "path", keyword: "000042_create_audit_events", expectedPath: "db/migrations/000042_create_audit_events.sql"},
		{name: "yaml_path", family: "iac", category: "path", keyword: "ingress_gateway", expectedPath: "infra/k8s/ingress_gateway.yaml"},

		// Common-token stress queries
		{name: "common_return_go", family: "go", category: "common_token", keyword: "return TokenClaims", expectedPath: "services/auth/token_verifier.go"},

		// Large-file deep navigation (220+ lines, target at end of file)
		{name: "large_file_deep", family: "go", category: "large_file", keyword: "ResolveFailoverUpstream", expectedPath: "services/routing/failover_router.go", minLine: 195, maxLine: 240},
	}
}

func runPolyglotEval(t *testing.T, db *sqlx.DB, root string) []evalResult {
	t.Helper()

	queries := polyglotEvalQueries()
	results := make([]evalResult, 0, len(queries))
	for _, q := range queries {
		startSearch := time.Now()
		resp, err := tools.PerformSearch(db, root, q.keyword, tools.SearchOptions{
			Kind:      q.kind,
			Limit:     5,
			NoRefresh: true,
		})
		searchDur := time.Since(startSearch)
		require.NoError(t, err, "query %s failed", q.name)

		searchJSON, err := json.Marshal(resp)
		require.NoError(t, err)

		rank := 0
		for idx, hit := range resp.Results {
			if hit.Filepath != q.expectedPath {
				continue
			}
			if q.minLine > 0 && (hit.Line < q.minLine || hit.Line > q.maxLine) {
				continue
			}
			rank = idx + 1
			break
		}

		var recall5, rr float64
		if rank > 0 {
			recall5 = 1.0
			rr = 1.0 / float64(rank)
		}

		var readBytes int
		var readDur time.Duration
		roundTrips := 1
		if len(resp.Results) > 0 {
			top := resp.Results[0]
			startLine := max(1, top.Line-10)
			endLine := startLine + 35
			startRead := time.Now()
			readResp, err := tools.PerformRead(root, top.Filepath, startLine, endLine)
			readDur = time.Since(startRead)
			require.NoError(t, err)
			readJSON, err := json.Marshal(readResp)
			require.NoError(t, err)
			readBytes = len(readJSON)
			roundTrips = 2
		}

		results = append(results, evalResult{
			query:         q,
			rank:          rank,
			recall5:       recall5,
			rr:            rr,
			searchBytes:   len(searchJSON),
			readBytes:     readBytes,
			totalBytes:    len(searchJSON) + readBytes,
			roundTrips:    roundTrips,
			searchLatency: searchDur,
			readLatency:   readDur,
		})
	}
	return results
}

func percentileDuration(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := slices.Clone(samples)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

func TestPolyglotEvalBaseline(t *testing.T) {
	root := t.TempDir()
	buildPolyglotFixture(t, root)

	dbPath := filepath.Join(t.TempDir(), config.DBFile)
	db, err := database.Open(dbPath, database.OpenOptions{Chunking: indexer.Chunking()})
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	summary, err := indexer.IndexProject(db, root, config.DefaultIgnoredDirs)
	require.NoError(t, err)
	require.Zero(t, summary.Skipped, "all polyglot fixture files must be indexed without skips")

	results := runPolyglotEval(t, db, root)

	var sumRecall, sumRR float64
	var totalBytes, totalTrips int
	searchLatencies := make([]time.Duration, 0, len(results))
	byFamily := map[string][]evalResult{}
	byCategory := map[string][]evalResult{}

	for _, r := range results {
		sumRecall += r.recall5
		sumRR += r.rr
		totalBytes += r.totalBytes
		totalTrips += r.roundTrips
		searchLatencies = append(searchLatencies, r.searchLatency)
		byFamily[r.query.family] = append(byFamily[r.query.family], r)
		byCategory[r.query.category] = append(byCategory[r.query.category], r)

		assert.Equal(t, 1.0, r.recall5, "expected %s (%s/%s) to hit %s in top 5", r.query.name, r.query.family, r.query.category, r.query.expectedPath)
	}

	n := float64(len(results))
	recall5 := sumRecall / n
	mrr := sumRR / n
	p50 := percentileDuration(searchLatencies, 0.50)
	p95 := percentileDuration(searchLatencies, 0.95)

	t.Logf("POLYGLOT OVERALL: queries=%d Recall@5=%.4f MRR=%.4f totalBytes=%d estTokens=%d avgTrips=%.2f search_p50=%s search_p95=%s",
		len(results), recall5, mrr, totalBytes, totalBytes/4, float64(totalTrips)/n, p50, p95)

	families := make([]string, 0, len(byFamily))
	for fam := range byFamily {
		families = append(families, fam)
	}
	sort.Strings(families)
	for _, fam := range families {
		group := byFamily[fam]
		var fRec, fRR float64
		for _, r := range group {
			fRec += r.recall5
			fRR += r.rr
		}
		t.Logf("  family=%-10s n=%d Recall@5=%.4f MRR=%.4f", fam, len(group), fRec/float64(len(group)), fRR/float64(len(group)))
	}

	cats := make([]string, 0, len(byCategory))
	for cat := range byCategory {
		cats = append(cats, cat)
	}
	sort.Strings(cats)
	for _, cat := range cats {
		group := byCategory[cat]
		var cRec, cRR float64
		for _, r := range group {
			cRec += r.recall5
			cRR += r.rr
		}
		t.Logf("  category=%-12s n=%d Recall@5=%.4f MRR=%.4f", cat, len(group), cRec/float64(len(group)), cRR/float64(len(group)))
	}

	// Regression gate floors for Phases 2-6
	assert.GreaterOrEqual(t, recall5, 0.95, "overall Recall@5 regression gate")
	assert.GreaterOrEqual(t, mrr, 0.85, "overall MRR regression gate")
}
