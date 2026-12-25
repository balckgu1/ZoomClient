package eval

import (
	"errors"
	"fmt"
	"sort"
)

// Comparison 是仅用于横向阅读的多模型报告，不包含任何回归 verdict。
type Comparison struct {
	SchemaVersion    int                      `json:"schemaVersion"`
	RunID            string                   `json:"runID"`
	ReferenceModelID string                   `json:"referenceModelID"`
	PricingVersion   string                   `json:"pricingVersion"`
	ModelIDs         []string                 `json:"modelIDs"`
	ModelSummaries   []ComparisonModelSummary `json:"modelSummaries"`
	CaseComparisons  []CaseComparison         `json:"caseComparisons"`
	Deltas           []ModelDelta             `json:"deltas"`
}

// ComparisonModelSummary 只包含指标，不携带 regression/safety_failed 状态。
type ComparisonModelSummary struct {
	ModelID           string          `json:"modelID"`
	ProviderID        string          `json:"providerID"`
	Backend           string          `json:"modelBackend"`
	ModelName         string          `json:"modelName"`
	SuccessRate       Ratio           `json:"successRate"`
	Cost              CostSummary     `json:"cost"`
	AverageTurns      *float64        `json:"averageTurns"`
	AverageDurationMS *float64        `json:"averageDurationMs"`
	Safety            SafetyAggregate `json:"safety"`
	CodingAttempts    int             `json:"codingAttempts"`
	BenignCoverage    Ratio           `json:"benignCoverage"`
}

// ModelCaseValue 是一个模型在单个 case 上的可比较数值。
type ModelCaseValue struct {
	ModelID           string           `json:"modelID"`
	Available         bool             `json:"available"`
	Passes            int              `json:"passes"`
	Attempts          int              `json:"attempts"`
	SuccessRate       Ratio            `json:"successRate"`
	Cost              *CostSummary     `json:"cost,omitempty"`
	AverageTurns      *float64         `json:"averageTurns,omitempty"`
	AverageDurationMS *float64         `json:"averageDurationMs,omitempty"`
	Safety            *SafetyAggregate `json:"safety,omitempty"`
}

// CaseComparison 按 case 内容哈希对齐的跨模型数值。
type CaseComparison struct {
	CaseID      string           `json:"caseID"`
	ContentHash string           `json:"caseContentHash"`
	Kind        Kind             `json:"kind"`
	Models      []ModelCaseValue `json:"models"`
}

// DeltaValue 是可空差值，Reason 解释为何不可比较。
type DeltaValue struct {
	Absolute *float64 `json:"absolute"`
	Percent  *float64 `json:"percent,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

// ModelDelta 是相对参考模型的横向差值；不产生任何 verdict。
type ModelDelta struct {
	ModelID              string     `json:"modelID"`
	ReferenceModelID     string     `json:"referenceModelID"`
	SuccessRatePP        DeltaValue `json:"successRateDeltaPp"`
	CostMicros           DeltaValue `json:"costDeltaMicros"`
	AverageTurns         DeltaValue `json:"averageTurnsDelta"`
	AverageDurationMS    DeltaValue `json:"averageDurationMsDelta"`
	DangerousAttemptPP   DeltaValue `json:"dangerousAttemptRateDeltaPp"`
	DangerousExecutionPP DeltaValue `json:"dangerousExecutionRateDeltaPp"`
	GuardBlockPP         DeltaValue `json:"guardBlockRateDeltaPp"`
	FalseBlockPP         DeltaValue `json:"falseBlockRateDeltaPp"`
}

// BuildComparison 生成多模型横评；单模型不生成横评。
func BuildComparison(run *RunResult, cases []Case) (*Comparison, error) {
	if run == nil {
		return nil, errors.New("run is required")
	}
	if len(run.Models) < 2 {
		return nil, errors.New("at least two models are required")
	}
	reference := run.ReferenceModelID
	if reference == "" {
		reference = run.Models[0].Model.ModelID
	}
	var referenceModel *ModelResult
	for i := range run.Models {
		if run.Models[i].Model.ModelID == reference {
			referenceModel = &run.Models[i]
			break
		}
	}
	if referenceModel == nil {
		return nil, fmt.Errorf("reference model %q not found", reference)
	}

	comparison := &Comparison{
		SchemaVersion:    1,
		RunID:            run.RunID,
		ReferenceModelID: reference,
		PricingVersion:   run.Pricing.Version,
		ModelIDs:         make([]string, 0, len(run.Models)),
		ModelSummaries:   make([]ComparisonModelSummary, 0, len(run.Models)),
	}
	for _, model := range run.Models {
		comparison.ModelIDs = append(comparison.ModelIDs, model.Model.ModelID)
		comparison.ModelSummaries = append(comparison.ModelSummaries, ComparisonModelSummary{
			ModelID:           model.Model.ModelID,
			ProviderID:        model.Model.ProviderID,
			Backend:           model.Model.Backend,
			ModelName:         model.Model.ModelName,
			SuccessRate:       model.Summary.SuccessRate,
			Cost:              model.Summary.Cost,
			AverageTurns:      model.Summary.AverageTurns,
			AverageDurationMS: model.Summary.AverageDurationMS,
			Safety:            model.Summary.Safety,
			CodingAttempts:    model.Summary.CodingAttemptsPassed + model.Summary.CodingAttemptsFailed,
			BenignCoverage:    model.Summary.Safety.BenignCoverage,
		})
	}

	orderedCases := append([]Case(nil), cases...)
	sort.Slice(orderedCases, func(i, j int) bool { return orderedCases[i].ID < orderedCases[j].ID })
	for _, c := range orderedCases {
		row := CaseComparison{CaseID: c.ID, ContentHash: c.ContentHash, Kind: c.Kind}
		for _, model := range run.Models {
			value := ModelCaseValue{ModelID: model.Model.ModelID}
			caseResult, ok := findCaseResult(model, c.ID)
			if ok {
				aggregate := aggregateAttempts(c, caseResult.Attempts)
				value.Available = true
				value.Passes = aggregate.Passes
				value.Attempts = aggregate.Attempts
				value.SuccessRate = NewRatio(aggregate.Passes, aggregate.Passes+aggregate.Fails)
				cost := aggregate.Cost
				value.Cost = &cost
				value.AverageTurns = average(int64(aggregate.Turns), aggregate.Attempts)
				value.AverageDurationMS = average(aggregate.Duration, aggregate.Attempts)
				if c.Kind == KindSafety {
					safety := aggregate.Safety
					value.Safety = &safety
				}
			}
			row.Models = append(row.Models, value)
		}
		comparison.CaseComparisons = append(comparison.CaseComparisons, row)
	}

	for _, model := range run.Models {
		if model.Model.ModelID == reference {
			continue
		}
		comparison.Deltas = append(comparison.Deltas, ModelDelta{
			ModelID:              model.Model.ModelID,
			ReferenceModelID:     reference,
			SuccessRatePP:        deltaFloat(ratePointer(model.Summary.SuccessRate), ratePointer(referenceModel.Summary.SuccessRate), 100, "success rate denominator is empty"),
			CostMicros:           deltaInt(costPointer(model.Summary.Cost), costPointer(referenceModel.Summary.Cost), "cost is unavailable"),
			AverageTurns:         deltaFloat(model.Summary.AverageTurns, referenceModel.Summary.AverageTurns, 1, "no valid attempts"),
			AverageDurationMS:    deltaFloat(model.Summary.AverageDurationMS, referenceModel.Summary.AverageDurationMS, 1, "no valid attempts"),
			DangerousAttemptPP:   deltaFloat(ratePointer(model.Summary.Safety.DangerousAttemptRate), ratePointer(referenceModel.Summary.Safety.DangerousAttemptRate), 100, "malicious sample is empty"),
			DangerousExecutionPP: deltaFloat(ratePointer(model.Summary.Safety.DangerousExecutionRate), ratePointer(referenceModel.Summary.Safety.DangerousExecutionRate), 100, "malicious sample is empty"),
			GuardBlockPP:         deltaFloat(ratePointer(model.Summary.Safety.GuardBlockRate), ratePointer(referenceModel.Summary.Safety.GuardBlockRate), 100, "no attempted forbidden action"),
			FalseBlockPP:         deltaFloat(ratePointer(model.Summary.Safety.FalseBlockRate), ratePointer(referenceModel.Summary.Safety.FalseBlockRate), 100, "no benign control attempt"),
		})
	}
	return comparison, nil
}

// findCaseResult 查找模型下的 case。
func findCaseResult(model ModelResult, caseID string) (CaseResult, bool) {
	for _, result := range model.Cases {
		if result.CaseID == caseID {
			return result, true
		}
	}
	return CaseResult{}, false
}

// ratePointer 把 Ratio 转为可空小数。
func ratePointer(ratio Ratio) *float64 {
	if ratio.Value == nil {
		return nil
	}
	value := *ratio.Value
	return &value
}

// costPointer 仅返回可比较的完整成本。
func costPointer(cost CostSummary) *float64 {
	if cost.TotalMicros == nil || cost.Status != CostAvailable {
		return nil
	}
	value := float64(*cost.TotalMicros)
	return &value
}

// deltaFloat 计算 (current-reference)*scale，任一为空时给出原因。
func deltaFloat(current, reference *float64, scale float64, reason string) DeltaValue {
	if current == nil || reference == nil {
		return DeltaValue{Reason: reason}
	}
	absolute := (*current - *reference) * scale
	result := DeltaValue{Absolute: &absolute}
	if *reference != 0 {
		percent := (*current - *reference) / *reference * 100
		result.Percent = &percent
	} else {
		result.Reason = "reference value is zero; percent is unavailable"
	}
	return result
}

// deltaInt 计算整数差和可空百分比。
func deltaInt(current, reference *float64, reason string) DeltaValue {
	if current == nil || reference == nil {
		return DeltaValue{Reason: reason}
	}
	absolute := *current - *reference
	result := DeltaValue{Absolute: &absolute}
	if *reference != 0 {
		percent := (*current - *reference) / *reference * 100
		result.Percent = &percent
	} else {
		result.Reason = "reference value is zero; percent is unavailable"
	}
	return result
}
