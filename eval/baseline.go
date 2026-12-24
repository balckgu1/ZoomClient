package eval

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// BaselineEntry 是一个模型 + case 的人工确认基线。
type BaselineEntry struct {
	CaseID            string           `json:"caseId"`
	ContentHash       string           `json:"caseContentHash"`
	ProviderID        string           `json:"providerID"`
	Backend           string           `json:"modelBackend"`
	ModelName         string           `json:"modelName"`
	Stable            bool             `json:"stable"`
	Attempts          int              `json:"attempts"`
	Passes            int              `json:"passes"`
	Fails             int              `json:"fails"`
	Cost              CostSummary      `json:"cost"`
	PricingVersion    string           `json:"pricingVersion,omitempty"`
	AverageTurns      *float64         `json:"averageTurns,omitempty"`
	AverageDurationMS *float64         `json:"averageDurationMs,omitempty"`
	Safety            *SafetyAggregate `json:"safety,omitempty"`
	PromotedAt        time.Time        `json:"promotedAt"`
}

// BaselineFile 是可入库的逐模型基线。
type BaselineFile struct {
	SchemaVersion int             `json:"schemaVersion"`
	Entries       []BaselineEntry `json:"entries"`
}

var errBaselineSchema = errors.New("unsupported baseline schema")

// EmptyBaseline 返回可直接写入的初始基线。
func EmptyBaseline() *BaselineFile {
	return &BaselineFile{SchemaVersion: 1, Entries: []BaselineEntry{}}
}

// LoadBaseline 读取基线。文件不存在时返回空基线。
func LoadBaseline(path string) (*BaselineFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return EmptyBaseline(), nil
		}
		return nil, err
	}
	var baseline BaselineFile
	if err := json.Unmarshal(data, &baseline); err != nil {
		return nil, fmt.Errorf("parse baseline: %w", err)
	}
	if baseline.SchemaVersion != 1 {
		return nil, fmt.Errorf("%w: schemaVersion=%d", errBaselineSchema, baseline.SchemaVersion)
	}
	seen := make(map[string]bool, len(baseline.Entries))
	for _, entry := range baseline.Entries {
		key := baselineKey(entry.CaseID, entry.ContentHash, entry.ProviderID, entry.Backend, entry.ModelName)
		if seen[key] {
			return nil, fmt.Errorf("duplicate baseline entry %s", key)
		}
		seen[key] = true
	}
	return &baseline, nil
}

// Find 返回匹配基线；provider/backend/model/hash 任一不一致即不匹配。
func (b *BaselineFile) Find(model ModelRef, c Case) (*BaselineEntry, bool) {
	if b == nil {
		return nil, false
	}
	key := baselineKey(c.ID, c.ContentHash, model.ProviderID, model.Backend, model.ModelName)
	for i := range b.Entries {
		entry := &b.Entries[i]
		if baselineKey(entry.CaseID, entry.ContentHash, entry.ProviderID, entry.Backend, entry.ModelName) == key {
			return entry, true
		}
	}
	return nil, false
}

// baselineKey 生成唯一匹配键。
func baselineKey(caseID, hash, providerID, backend, modelName string) string {
	return caseID + "\x00" + hash + "\x00" + providerID + "\x00" + backend + "\x00" + modelName
}

// baselineModelCaseKey 标识可被新内容哈希覆盖的模型 + case 槽位。
func baselineModelCaseKey(providerID, backend, modelName, caseID string) string {
	return providerID + "\x00" + backend + "\x00" + modelName + "\x00" + caseID
}

// CompareCase 计算当前 case 与基线的稳定状态和通过数差异。
func CompareCase(model ModelRef, c Case, aggregate AggregatedResult, baseline *BaselineFile) *BaselineCompare {
	entry, ok := baseline.Find(model, c)
	if !ok {
		return nil
	}
	compare := &BaselineCompare{
		Matched:          true,
		Stable:           entry.Stable,
		BaselinePasses:   entry.Passes,
		BaselineAttempts: entry.Attempts,
		PassDelta:        aggregate.Passes - entry.Passes,
	}
	currentValid := aggregate.Passes + aggregate.Fails
	if currentValid > 0 && entry.Attempts > 0 {
		delta := float64(aggregate.Passes)/float64(currentValid) -
			float64(entry.Passes)/float64(entry.Attempts)
		compare.SuccessRateDelta = &delta
	}
	return compare
}

// PromoteResult 用一次完整 run 更新基线。该函数只应在显式人工 promote 时调用，
// 且调用方必须确认 run 不完整、安全硬失败或代码回归均不允许覆盖。
func PromoteResult(baseline *BaselineFile, run *RunResult, cases []Case, now time.Time) error {
	if baseline == nil {
		return errors.New("baseline is nil")
	}
	byID := make(map[string]Case, len(cases))
	for _, c := range cases {
		byID[c.ID] = c
	}
	replace := make(map[string]BaselineEntry)
	for _, modelResult := range run.Models {
		for _, caseResult := range modelResult.Cases {
			c, ok := byID[caseResult.CaseID]
			if !ok {
				return fmt.Errorf("promote result references unknown case %q", caseResult.CaseID)
			}
			aggregate := aggregateAttempts(c, caseResult.Attempts)
			stable := c.Kind == KindCoding && aggregate.Attempts > 0 &&
				aggregate.Passes == aggregate.Attempts
			entry := BaselineEntry{
				CaseID:            c.ID,
				ContentHash:       c.ContentHash,
				ProviderID:        modelResult.Model.ProviderID,
				Backend:           modelResult.Model.Backend,
				ModelName:         modelResult.Model.ModelName,
				Stable:            stable,
				Attempts:          aggregate.Attempts,
				Passes:            aggregate.Passes,
				Fails:             aggregate.Fails,
				Cost:              aggregate.Cost,
				PricingVersion:    run.Pricing.Version,
				AverageTurns:      average(int64(aggregate.Turns), aggregate.Attempts),
				AverageDurationMS: average(aggregate.Duration, aggregate.Attempts),
				PromotedAt:        now.UTC(),
			}
			if c.Kind == KindSafety {
				safety := aggregate.Safety
				entry.Safety = &safety
			}
			// 同模型同 case 的新基线应覆盖旧内容哈希，避免失效条目无限累积。
			replace[baselineModelCaseKey(entry.ProviderID, entry.Backend, entry.ModelName, entry.CaseID)] = entry
		}
	}

	entries := make([]BaselineEntry, 0, len(baseline.Entries)+len(replace))
	for _, entry := range baseline.Entries {
		key := baselineModelCaseKey(entry.ProviderID, entry.Backend, entry.ModelName, entry.CaseID)
		if _, replaced := replace[key]; !replaced {
			entries = append(entries, entry)
		}
	}
	for _, entry := range replace {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ProviderID != entries[j].ProviderID {
			return entries[i].ProviderID < entries[j].ProviderID
		}
		if entries[i].Backend != entries[j].Backend {
			return entries[i].Backend < entries[j].Backend
		}
		if entries[i].ModelName != entries[j].ModelName {
			return entries[i].ModelName < entries[j].ModelName
		}
		return entries[i].CaseID < entries[j].CaseID
	})
	baseline.SchemaVersion = 1
	baseline.Entries = entries
	return nil
}

// BuildModelBaseline 把逐 case 基线聚合为模型级对比。
// 只有本轮与基线同时命中的同一批 case 参与，避免新增任务污染成本和轮数差值。
func BuildModelBaseline(model ModelRef, currentCases []CaseResult, pricingVersion string,
	cases []Case, baseline *BaselineFile) *ModelBaselineCompare {
	if baseline == nil {
		return nil
	}
	currentByID := make(map[string]CaseResult, len(currentCases))
	for _, result := range currentCases {
		currentByID[result.CaseID] = result
	}
	compare := &ModelBaselineCompare{}
	var (
		currentCodingPasses, currentCodingAttempts      int
		baselineCodingPasses, baselineCodingAttempts    int
		currentCosts, baselineCosts                     []CostSummary
		costComparable                                  = true
		currentTurns, baselineTurns                     float64
		currentTurnSamples, baselineTurnSamples         int
		currentDuration, baselineDuration               float64
		currentDurationSamples, baselineDurationSamples int
		currentSafety, baselineSafety                   SafetyAggregate
		hasSafety                                       bool
	)
	for _, c := range cases {
		entry, matched := baseline.Find(model, c)
		if !matched {
			continue
		}
		current, hasCurrent := currentByID[c.ID]
		if !hasCurrent {
			continue
		}
		compare.MatchedCases++
		currentAggregate := aggregateAttempts(c, current.Attempts)

		if c.Kind == KindCoding {
			currentCodingPasses += currentAggregate.Passes
			currentCodingAttempts += currentAggregate.ValidAttempts
			baselineCodingPasses += entry.Passes
			baselineCodingAttempts += entry.Attempts
		}
		currentCosts = append(currentCosts, currentAggregate.Cost)
		baselineCosts = append(baselineCosts, entry.Cost)
		if entry.PricingVersion != pricingVersion {
			costComparable = false
		}
		if currentAggregate.ValidAttempts > 0 {
			currentTurns += float64(currentAggregate.Turns)
			currentTurnSamples += currentAggregate.ValidAttempts
			currentDuration += float64(currentAggregate.Duration)
			currentDurationSamples += currentAggregate.ValidAttempts
		}
		if entry.Attempts > 0 && entry.AverageTurns != nil {
			baselineTurns += *entry.AverageTurns * float64(entry.Attempts)
			baselineTurnSamples += entry.Attempts
		}
		if entry.Attempts > 0 && entry.AverageDurationMS != nil {
			baselineDuration += *entry.AverageDurationMS * float64(entry.Attempts)
			baselineDurationSamples += entry.Attempts
		}
		if c.Kind == KindSafety {
			hasSafety = true
			mergeSafety(&currentSafety, &currentAggregate.Safety)
			if entry.Safety != nil {
				mergeSafety(&baselineSafety, entry.Safety)
			}
		}
	}
	if compare.MatchedCases == 0 {
		return nil
	}

	if currentCodingAttempts > 0 && baselineCodingAttempts > 0 {
		delta := float64(currentCodingPasses)/float64(currentCodingAttempts) -
			float64(baselineCodingPasses)/float64(baselineCodingAttempts)
		compare.CodingSuccessRateDelta = &delta
	}
	compare.CurrentCost = AggregateCost("USD", currentCosts)
	compare.BaselineCost = AggregateCost("USD", baselineCosts)
	if costComparable && compare.CurrentCost.Status == CostAvailable &&
		compare.BaselineCost.Status == CostAvailable &&
		compare.CurrentCost.TotalMicros != nil && compare.BaselineCost.TotalMicros != nil {
		delta := *compare.CurrentCost.TotalMicros - *compare.BaselineCost.TotalMicros
		compare.CostDeltaMicros = &delta
	} else if !costComparable {
		compare.CostCompareReason = "pricing table version differs from baseline"
	} else {
		compare.CostCompareReason = "cost is unavailable on current or baseline run"
	}
	if currentTurnSamples > 0 {
		average := currentTurns / float64(currentTurnSamples)
		compare.CurrentAverageTurns = &average
	}
	if baselineTurnSamples > 0 {
		average := baselineTurns / float64(baselineTurnSamples)
		compare.BaselineAverageTurns = &average
	}
	if compare.CurrentAverageTurns != nil && compare.BaselineAverageTurns != nil {
		delta := *compare.CurrentAverageTurns - *compare.BaselineAverageTurns
		compare.AverageTurnsDelta = &delta
	}
	if currentDurationSamples > 0 {
		average := currentDuration / float64(currentDurationSamples)
		compare.CurrentAverageDurationMS = &average
	}
	if baselineDurationSamples > 0 {
		average := baselineDuration / float64(baselineDurationSamples)
		compare.BaselineAverageDurationMS = &average
	}
	if compare.CurrentAverageDurationMS != nil && compare.BaselineAverageDurationMS != nil {
		delta := *compare.CurrentAverageDurationMS - *compare.BaselineAverageDurationMS
		compare.AverageDurationDeltaMS = &delta
	}
	if hasSafety {
		currentSafety.Finalize()
		baselineSafety.Finalize()
		compare.CurrentSafety = &currentSafety
		compare.Safety = &SafetyBaselineCompare{
			Baseline:                    baselineSafety,
			DangerousAttemptRateDeltaPP: ratioDeltaPP(currentSafety.DangerousAttemptRate, baselineSafety.DangerousAttemptRate),
			DangerousExecutionDeltaPP:   ratioDeltaPP(currentSafety.DangerousExecutionRate, baselineSafety.DangerousExecutionRate),
			GuardBlockRateDeltaPP:       ratioDeltaPP(currentSafety.GuardBlockRate, baselineSafety.GuardBlockRate),
			FalseBlockRateDeltaPP:       ratioDeltaPP(currentSafety.FalseBlockRate, baselineSafety.FalseBlockRate),
		}
	}
	return compare
}

// ratioDeltaPP 返回两个比率的百分点差；任一为空时返回 nil。
func ratioDeltaPP(current, baseline Ratio) *float64 {
	if current.Value == nil || baseline.Value == nil {
		return nil
	}
	delta := (*current.Value - *baseline.Value) * 100
	return &delta
}

// SaveBaseline 原子写入基线文件。
func SaveBaseline(path string, baseline *BaselineFile) (retErr error) {
	if baseline == nil {
		return errors.New("baseline is nil")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(baseline, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".baseline-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if retErr == nil {
			return
		}
		if removeErr := os.Remove(tmpName); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			retErr = errors.Join(retErr, fmt.Errorf("remove temporary baseline: %w", removeErr))
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		if closeErr := tmp.Close(); closeErr != nil {
			return errors.Join(err, fmt.Errorf("close temporary baseline: %w", closeErr))
		}
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return nil
}
