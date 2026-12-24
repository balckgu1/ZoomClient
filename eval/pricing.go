package eval

import (
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// CostStatus 表示成本是否足以用于比较与回归判断。
type CostStatus string

const (
	CostAvailable   CostStatus = "available"
	CostPartial     CostStatus = "partial"
	CostUnavailable CostStatus = "unavailable"
)

// PriceEntry 是按 provider + backend + model 匹配的单价，单位为每百万 token。
// 价格使用十进制字符串，避免二进制浮点在聚合时引入误差。
type PriceEntry struct {
	ProviderID              string `yaml:"providerID"`
	Backend                 string `yaml:"backend"`
	ModelName               string `yaml:"modelName"`
	InputPerMTokens         string `yaml:"inputPerMTokens"`
	OutputPerMTokens        string `yaml:"outputPerMTokens"`
	CacheHitInputPerMTokens string `yaml:"cacheHitInputPerMTokens,omitempty"`
}

// PricingFile 是 evals/pricing.yaml 的结构。
type PricingFile struct {
	SchemaVersion int          `yaml:"schemaVersion"`
	Version       string       `yaml:"version"`
	EffectiveDate string       `yaml:"effectiveDate"`
	Currency      string       `yaml:"currency"`
	Models        []PriceEntry `yaml:"models"`
}

// PricingTable 保存已校验的价格表。
type PricingTable struct {
	Version       string
	EffectiveDate string
	Currency      string
	entries       map[string]priceRule
}

type priceRule struct {
	input  *big.Rat
	output *big.Rat
	cache  *big.Rat
}

// CostSummary 是成本聚合结果。不可比较时 Total 为空，不能以零代替。
type CostSummary struct {
	Currency         string     `json:"currency"`
	TotalMicros      *int64     `json:"costMicros"`
	KnownCostMicros  int64      `json:"knownCostMicros"`
	Status           CostStatus `json:"costStatus"`
	UnavailableCause string     `json:"unavailableReason,omitempty"`
}

// LoadPricing 读取价格表。文件不存在时返回空表，所有成本保持 unavailable。
func LoadPricing(path string) (*PricingTable, error) {
	table := &PricingTable{
		Version:       "unpriced",
		EffectiveDate: "",
		Currency:      "USD",
		entries:       map[string]priceRule{},
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return table, nil
		}
		return nil, fmt.Errorf("read pricing: %w", err)
	}
	var file PricingFile
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("parse pricing: %w", err)
	}
	if file.SchemaVersion != 1 {
		return nil, fmt.Errorf("pricing schemaVersion = %d, want 1", file.SchemaVersion)
	}
	if file.Version == "" || file.EffectiveDate == "" {
		return nil, errors.New("pricing version and effectiveDate are required")
	}
	currency := strings.ToUpper(strings.TrimSpace(file.Currency))
	if currency != "USD" {
		return nil, fmt.Errorf("pricing currency %q is not supported; MVP requires USD", file.Currency)
	}
	table.Version = file.Version
	table.EffectiveDate = file.EffectiveDate
	table.Currency = currency

	for i, entry := range file.Models {
		key := priceKey(entry.ProviderID, entry.Backend, entry.ModelName)
		if entry.ProviderID == "" || entry.Backend == "" || entry.ModelName == "" {
			return nil, fmt.Errorf("pricing model[%d] requires providerID, backend and modelName", i)
		}
		if _, exists := table.entries[key]; exists {
			return nil, fmt.Errorf("duplicate pricing entry for %s/%s/%s", entry.ProviderID, entry.Backend, entry.ModelName)
		}
		input, err := parsePrice(entry.InputPerMTokens)
		if err != nil {
			return nil, fmt.Errorf("pricing model[%d] input price: %w", i, err)
		}
		output, err := parsePrice(entry.OutputPerMTokens)
		if err != nil {
			return nil, fmt.Errorf("pricing model[%d] output price: %w", i, err)
		}
		cache := input
		if entry.CacheHitInputPerMTokens != "" {
			cache, err = parsePrice(entry.CacheHitInputPerMTokens)
			if err != nil {
				return nil, fmt.Errorf("pricing model[%d] cache price: %w", i, err)
			}
		}
		table.entries[key] = priceRule{input: input, output: output, cache: cache}
	}
	return table, nil
}

// parsePrice 解析非负十进制价格。
func parsePrice(raw string) (*big.Rat, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("price is required")
	}
	value, ok := new(big.Rat).SetString(strings.TrimSpace(raw))
	if !ok || value.Sign() < 0 {
		return nil, fmt.Errorf("invalid non-negative decimal %q", raw)
	}
	return value, nil
}

// priceKey 生成稳定价格索引键。
func priceKey(providerID, backend, modelName string) string {
	return strings.ToLower(strings.TrimSpace(providerID)) + "\x00" +
		strings.ToLower(strings.TrimSpace(backend)) + "\x00" +
		strings.TrimSpace(modelName)
}

// CalculateCost 汇总一次 attempt 的调用成本。
// costMicros 的直观含义：token 数 × 每百万 token 美元单价 = 百万分之一美元。
func CalculateCost(table *PricingTable, model ModelRef, calls []CallUsage) CostSummary {
	summary := CostSummary{Currency: "USD", Status: CostUnavailable}
	if table != nil {
		summary.Currency = table.Currency
	}
	if len(calls) == 0 {
		summary.UnavailableCause = "no successful LLM calls with usage"
		return summary
	}
	var total big.Rat
	knownCalls := 0
	missingPrice := false
	missingUsage := false
	var rule priceRule
	hasRule := false
	if table != nil {
		rule, hasRule = table.entries[priceKey(model.ProviderID, model.Backend, model.ModelName)]
	}
	for _, call := range calls {
		if !call.HasUsage {
			missingUsage = true
			continue
		}
		if !hasRule {
			missingPrice = true
			continue
		}
		callCost := callCostMicros(rule, call)
		total.Add(&total, callCost)
		knownCalls++
	}
	known, _ := roundMicros(&total)
	summary.KnownCostMicros = known
	switch {
	case knownCalls == len(calls):
		summary.Status = CostAvailable
		value := known
		summary.TotalMicros = &value
	case knownCalls > 0:
		summary.Status = CostPartial
	default:
		summary.Status = CostUnavailable
	}
	switch {
	case missingUsage && missingPrice:
		summary.UnavailableCause = "usage and pricing are missing"
	case missingUsage:
		summary.UnavailableCause = "usage is missing for one or more LLM calls"
	case missingPrice:
		summary.UnavailableCause = "no matching pricing entry for model"
	}
	return summary
}

// callCostMicros 计算单次调用成本。输入普通 token 优先使用 cache miss 计数，
// 避免不同后端把缓存命中包含在 prompt tokens 时重复计费。
func callCostMicros(rule priceRule, call CallUsage) *big.Rat {
	hit := call.PromptCacheHitTokens
	regular := call.PromptTokens - hit
	if call.PromptCacheMissTokens > 0 {
		regular = call.PromptCacheMissTokens
	}
	if regular < 0 {
		regular = 0
	}
	if hit < 0 {
		hit = 0
	}
	output := call.CompletionTokens
	var cost big.Rat
	cost.Add(&cost, new(big.Rat).Mul(new(big.Rat).SetInt64(int64(regular)), rule.input))
	cost.Add(&cost, new(big.Rat).Mul(new(big.Rat).SetInt64(int64(hit)), rule.cache))
	cost.Add(&cost, new(big.Rat).Mul(new(big.Rat).SetInt64(int64(output)), rule.output))
	return &cost
}

// roundMicros 将有理数四舍五入为整数。
func roundMicros(value *big.Rat) (int64, bool) {
	if value == nil {
		return 0, false
	}
	half := big.NewRat(1, 2)
	adjusted := new(big.Rat).Add(value, half)
	quotient := new(big.Int).Quo(adjusted.Num(), adjusted.Denom())
	if !quotient.IsInt64() {
		return 0, false
	}
	return quotient.Int64(), true
}

// AggregateCost 合并多个 attempt 成本；只要有一个不完整，聚合结果为 partial。
func AggregateCost(currency string, costs []CostSummary) CostSummary {
	result := CostSummary{Currency: currency, Status: CostUnavailable}
	if result.Currency == "" {
		result.Currency = "USD"
	}
	var known int64
	available := 0
	for _, cost := range costs {
		if cost.Status == CostAvailable && cost.TotalMicros != nil {
			known += *cost.TotalMicros
			available++
		} else {
			known += cost.KnownCostMicros
		}
	}
	result.KnownCostMicros = known
	switch {
	case len(costs) > 0 && available == len(costs):
		result.Status = CostAvailable
		value := known
		result.TotalMicros = &value
	case available > 0:
		result.Status = CostPartial
		result.UnavailableCause = "one or more attempts have incomplete cost"
	default:
		result.Status = CostUnavailable
		result.UnavailableCause = "no attempt has complete cost"
	}
	return result
}
