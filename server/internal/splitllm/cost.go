package splitllm

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"math/big"
	"strings"
)

// PricingError reports that a cost could not be computed from the declared
// price basis and observed usage. Callers must fail closed: unknown cost is
// never treated as zero.
var PricingError = errors.New("splitllm: cost is unknown")

// ComputeCostMicros converts observed token usage to micro-units of currency
// using the deployment-admin supplied per-million-token prices. The result is
// rounded up so the ledger never under-counts a fractional micro-unit. It is
// overflow-safe and rejects negative inputs or non-positive prices.
func ComputeCostMicros(promptTokens, completionTokens, inputMicrosPerMillion, outputMicrosPerMillion int64) (int64, error) {
	if inputMicrosPerMillion <= 0 || outputMicrosPerMillion <= 0 {
		return 0, PricingError
	}
	if promptTokens < 0 || completionTokens < 0 {
		return 0, PricingError
	}
	if promptTokens > math.MaxInt64/inputMicrosPerMillion || completionTokens > math.MaxInt64/outputMicrosPerMillion {
		return 0, PricingError
	}
	// big.Int keeps the sum overflow-safe even when both products are large.
	total := new(big.Int).Mul(big.NewInt(promptTokens), big.NewInt(inputMicrosPerMillion))
	total.Add(total, new(big.Int).Mul(big.NewInt(completionTokens), big.NewInt(outputMicrosPerMillion)))
	total.Add(total, big.NewInt(999_999))
	total.Quo(total, big.NewInt(1_000_000))
	if !total.IsInt64() {
		return 0, PricingError
	}
	return total.Int64(), nil
}

// WorstCaseCallCostMicros returns a conservative upper bound of one call's
// cost from the maximum request bytes (a token cannot be smaller than one
// byte, so request bytes upper-bound the prompt token count) and the configured
// maximum output tokens. It is used for the pre-call budget check.
func WorstCaseCallCostMicros(requestBytes int64, maxOutputTokens int, inputMicrosPerMillion, outputMicrosPerMillion int64) (int64, error) {
	if requestBytes < 0 || maxOutputTokens <= 0 {
		return 0, PricingError
	}
	return ComputeCostMicros(requestBytes, int64(maxOutputTokens), inputMicrosPerMillion, outputMicrosPerMillion)
}

// worstCaseRequestBytes returns a conservative upper bound of the outbound
// request body size. The desensitized prompt payload is re-encoded JSON, which
// can expand relative to the raw layer input, and the system template is sent
// verbatim.
func worstCaseRequestBytes(templateBody string, input []byte) int64 {
	return int64(len(templateBody)) + int64(len(input))*6 + 1024
}

// TenantKeyedDigest computes a keyed digest bound to one tenant and one
// provider credential. The provider credential is the HMAC key and never
// leaves the server; the tenant id is domain-separated into the message so the
// same value yields unrelated digests in different tenants or generations.
func TenantKeyedDigest(secret, tenantID, domain string, data []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("splitllm-tenant-digest-v1\x00"))
	mac.Write([]byte(strings.ToLower(strings.TrimSpace(tenantID))))
	mac.Write([]byte("\x00"))
	mac.Write([]byte(domain))
	mac.Write([]byte("\x00"))
	mac.Write(data)
	return "hmac-sha256:" + hex.EncodeToString(mac.Sum(nil))
}

// statusClass buckets an HTTP provider status into a coarse class suitable for
// audit records: it never carries a body, message or header.
func statusClass(status int) string {
	switch {
	case status == 0:
		return "none"
	case status >= 200 && status <= 299:
		return "2xx"
	case status == 429:
		return "429"
	case status >= 400 && status <= 499:
		return "4xx"
	case status >= 500 && status <= 599:
		return "5xx"
	}
	currentClass := status / 100
	if currentClass >= 1 && currentClass <= 9 {
		return []string{"", "1xx", "2xx", "3xx", "4xx", "5xx", "6xx", "7xx", "8xx", "9xx"}[currentClass]
	}
	return "other"
}
