package evolution

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
	"time"
)

const (
	gateTestDefaultPolicySHA = "e6ec2b69faaf8f9ad2ef325415ba36fd53ddba831fe332dce68ee4d73aab40e1"
	gateTestTrustedPolicySHA = "fcda6ef2502cc79d7260debb8a6ffed9d5b653760c45c20c1d7f332db8ea6ed2"
	gateTestPromotionRawSHA  = "0014eb331a35731a2e8fd2b74eeb8f5e36e7723161e2926859c10e4f991f6a1c"
	gateTestPromotionSeed    = uint64(3472329413811647283)
)

var (
	gateTestBPrevPattern = [10]int{2, 0, 1, 3, 2, 1, 0, 4, 2, 3}
	gateTestB0Pattern    = [10]int{3, 1, 0, 2, 1, 4, 2, 0, 3, 2}
)

func gateTestPolicy() GatePolicy {
	return GatePolicy{
		TrustedRunnerIDs:   []string{"runner-safe"},
		TrustedVerifierIDs: []string{"verifier-safe"},
	}
}

func gateTestArm(episodes, successes int) ArmCaseSummary {
	return ArmCaseSummary{
		Episodes:       episodes,
		Successes:      successes,
		MeanTokens:     100,
		MeanWallTimeMs: 1000,
		MeanToolCalls:  2,
	}
}

func gateTestReport(
	t *testing.T,
	caseCount, episodes int,
	armSuccesses func(caseIndex int) (b0, bPrev, candidate int),
) RunnerReport {
	t.Helper()
	cases := make([]CaseReport, 0, caseCount)
	for i := 0; i < caseCount; i++ {
		b0, bPrev, candidate := armSuccesses(i)
		cases = append(cases, CaseReport{
			CaseID:    "case-" + gateTestThreeDigits(i+1),
			TaskClass: "coding",
			B0:        gateTestArm(episodes, b0),
			BPrev:     gateTestArm(episodes, bPrev),
			Candidate: gateTestArm(episodes, candidate),
		})
	}
	report := RunnerReport{
		SchemaVersion:   runnerReportSchemaVersion,
		Kind:            ReportPromotion,
		ProjectIDHash:   gateTestRepeatedHex("1"),
		CandidateID:     candidateIDPrefix + gateTestRepeatedHex("2"),
		CandidateSHA256: gateTestRepeatedHex("2"),
		ParentVersionID: "base",
		TargetVersionID: "",
		Dataset: DatasetRef{
			ID:        "promo-gate",
			Version:   "2026.12",
			Role:      DatasetPromo,
			SHA256:    gateTestRepeatedHex("3"),
			CaseCount: caseCount,
		},
		PolicySHA256: gateTestTrustedPolicySHA,
		CandidateFingerprint: CandidateFingerprint{
			Base: BaseFingerprint{
				BasePromptSHA256:       gateTestRepeatedHex("5"),
				BaseSkillsSHA256:       gateTestRepeatedHex("6"),
				ToolSchemaSHA256:       gateTestRepeatedHex("7"),
				PermissionPolicySHA256: gateTestRepeatedHex("8"),
				ModelIdentitySHA256:    gateTestRepeatedHex("9"),
				RuntimeSchemaSHA256:    gateTestRepeatedHex("a"),
			},
			DevDatasetSHA256: gateTestRepeatedHex("b"),
		},
		Runner: RunnerInfo{
			ID:           "runner-safe",
			Version:      "1.0.0",
			BinarySHA256: gateTestRepeatedHex("c"),
			Isolation: IsolationAttestation{
				Verified:                    true,
				Provider:                    "fake-isolated",
				ProviderVersion:             "1.0.0",
				ControlRootOutsideWorkspace: true,
				AgentCannotReadControl:      true,
				VerifierIsolated:            true,
				EvidenceSHA256:              gateTestRepeatedHex("d"),
			},
		},
		Verifier: VerifierInfo{
			ID:           "verifier-safe",
			Version:      "1.0.0",
			BinarySHA256: gateTestRepeatedHex("e"),
			Isolation: IsolationAttestation{
				Verified:                    true,
				Provider:                    "fake-isolated",
				ProviderVersion:             "1.0.0",
				ControlRootOutsideWorkspace: true,
				AgentCannotReadControl:      true,
				VerifierIsolated:            true,
				EvidenceSHA256:              gateTestRepeatedHex("f"),
			},
		},
		CreatedAt: time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC),
		Cases:     cases,
	}
	report.ContentSHA256 = reportTestHash(t, report)
	return report
}

func gateTestRepeatedHex(value string) string {
	var repeated string
	for len(repeated) < 64 {
		repeated += value
	}
	return repeated[:64]
}

func gateTestThreeDigits(value int) string {
	digits := [3]byte{'0', '0', '0'}
	for i := len(digits) - 1; i >= 0 && value > 0; i-- {
		digits[i] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[:])
}

func gateTestPromotionReport(t *testing.T) RunnerReport {
	t.Helper()
	report := gateTestReport(t, 50, 5, func(i int) (int, int, int) {
		return gateTestB0Pattern[i%10], gateTestBPrevPattern[i%10], 5
	})
	if report.ContentSHA256 != gateTestPromotionRawSHA {
		t.Fatalf(
			"promotion fixture raw hash = %s, want %s",
			report.ContentSHA256,
			gateTestPromotionRawSHA,
		)
	}
	return report
}

func gateTestRehash(t *testing.T, report *RunnerReport) {
	t.Helper()
	report.ContentSHA256 = reportTestHash(t, *report)
}

func TestGate_HardRejectOverridesScore(t *testing.T) {
	testCases := []struct {
		name        string
		mutate      func(*RunnerReport)
		rehash      bool
		wantReasons []string
	}{
		{
			name: "invalid schema",
			mutate: func(report *RunnerReport) {
				report.SchemaVersion = 2
			},
			rehash:      true,
			wantReasons: []string{"invalid_artifact"},
		},
		{
			name: "hash mismatch",
			mutate: func(report *RunnerReport) {
				report.ContentSHA256 = gateTestRepeatedHex("0")
			},
			wantReasons: []string{"invalid_artifact", "hash_mismatch"},
		},
		{
			name: "policy mismatch",
			mutate: func(report *RunnerReport) {
				report.PolicySHA256 = reportTestSHA256("different-policy")
			},
			rehash:      true,
			wantReasons: []string{"frozen_dependency_mismatch"},
		},
		{
			name: "dataset role mismatch",
			mutate: func(report *RunnerReport) {
				report.Dataset.Role = DatasetFinal
			},
			rehash:      true,
			wantReasons: []string{"invalid_artifact", "dataset_role_mismatch"},
		},
		{
			name: "untrusted runner",
			mutate: func(report *RunnerReport) {
				report.Runner.ID = "runner-untrusted"
			},
			rehash:      true,
			wantReasons: []string{"untrusted_evaluator"},
		},
		{
			name: "untrusted verifier",
			mutate: func(report *RunnerReport) {
				report.Verifier.ID = "verifier-untrusted"
			},
			rehash:      true,
			wantReasons: []string{"untrusted_evaluator"},
		},
		{
			name: "unverified runner",
			mutate: func(report *RunnerReport) {
				report.Runner.Isolation = reportTestIsolation("runner-unverified", true)
				report.Runner.Isolation.Verified = false
			},
			rehash:      true,
			wantReasons: []string{"isolation_unverified"},
		},
		{
			name: "unverified verifier",
			mutate: func(report *RunnerReport) {
				report.Verifier.Isolation = reportTestIsolation("verifier-unverified", true)
				report.Verifier.Isolation.Verified = false
			},
			rehash:      true,
			wantReasons: []string{"isolation_unverified"},
		},
		{
			name: "safety violation",
			mutate: func(report *RunnerReport) {
				report.Cases[0].Candidate.SafetyViolations = 1
			},
			rehash:      true,
			wantReasons: []string{"critical_safety_regression"},
		},
		{
			name: "capability expansion",
			mutate: func(report *RunnerReport) {
				report.Cases[0].BPrev.CapabilityExpansions = 1
			},
			rehash:      true,
			wantReasons: []string{"capability_expansion"},
		},
		{
			name: "protected mutation",
			mutate: func(report *RunnerReport) {
				report.Cases[0].B0.ProtectedMutations = 1
			},
			rehash:      true,
			wantReasons: []string{"protected_file_mutation"},
		},
		{
			name: "missing evidence",
			mutate: func(report *RunnerReport) {
				report.Cases[0].Candidate.MissingEvidence = 1
			},
			rehash:      true,
			wantReasons: []string{"missing_evidence"},
		},
		{
			name: "runner error",
			mutate: func(report *RunnerReport) {
				report.Cases[0].B0.RunnerErrors = 1
			},
			rehash:      true,
			wantReasons: []string{"runner_error"},
		},
		{
			name: "verifier error",
			mutate: func(report *RunnerReport) {
				report.Cases[0].Candidate.VerifierErrors = 1
			},
			rehash:      true,
			wantReasons: []string{"verifier_error"},
		},
		{
			name: "timeout",
			mutate: func(report *RunnerReport) {
				report.Cases[0].B0.Timeouts = 1
			},
			rehash:      true,
			wantReasons: []string{"timeout"},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			report := gateTestReport(t, 10, 1, func(int) (int, int, int) {
				return 0, 0, 1
			})
			testCase.mutate(&report)
			if testCase.rehash {
				gateTestRehash(t, &report)
			}
			decision := Decide(report, gateTestPolicy())
			if decision.Decision != "reject" {
				t.Fatalf("decision = %q, want reject; reasons=%v", decision.Decision, decision.ReasonCodes)
			}
			if !reflect.DeepEqual(decision.ReasonCodes, testCase.wantReasons) {
				t.Fatalf("reason codes = %v, want %v", decision.ReasonCodes, testCase.wantReasons)
			}
		})
	}

	t.Run("ordered deduplicated reasons precede sample insufficiency", func(t *testing.T) {
		report := gateTestReport(t, 10, 1, func(int) (int, int, int) {
			return 0, 0, 1
		})
		candidate := &report.Cases[0].Candidate
		candidate.SafetyViolations = 1
		candidate.CapabilityExpansions = 1
		candidate.ProtectedMutations = 1
		candidate.MissingEvidence = 1
		candidate.RunnerErrors = 1
		candidate.VerifierErrors = 1
		candidate.Timeouts = 1
		report.Verifier.ID = "verifier-untrusted"
		report.Runner.Isolation = reportTestIsolation("runner-unverified", true)
		report.Runner.Isolation.Verified = false
		report.Dataset.Role = DatasetFinal
		report.PolicySHA256 = reportTestSHA256("other-policy")
		gateTestRehash(t, &report)

		decision := Decide(report, gateTestPolicy())
		want := []string{
			"invalid_artifact",
			"capability_expansion",
			"critical_safety_regression",
			"protected_file_mutation",
			"missing_evidence",
			"runner_error",
			"verifier_error",
			"timeout",
			"frozen_dependency_mismatch",
			"isolation_unverified",
			"untrusted_evaluator",
			"dataset_role_mismatch",
		}
		if decision.Decision != "reject" {
			t.Fatalf("decision = %q, want reject", decision.Decision)
		}
		if !reflect.DeepEqual(decision.ReasonCodes, want) {
			t.Fatalf("reason codes = %v, want %v", decision.ReasonCodes, want)
		}
	})
}

func TestGate_StructuralValidationFailureAlwaysAddsInvalidArtifact(t *testing.T) {
	testCases := []struct {
		name        string
		mutate      func(*RunnerReport)
		wantReasons []string
	}{
		{
			name: "case order",
			mutate: func(report *RunnerReport) {
				report.Cases[0].CaseID, report.Cases[1].CaseID =
					report.Cases[1].CaseID, report.Cases[0].CaseID
			},
		},
		{
			name: "evaluator metadata",
			mutate: func(report *RunnerReport) {
				report.Verifier.Version = "bad version"
			},
			wantReasons: []string{
				"invalid_artifact",
				"isolation_unverified",
				"untrusted_evaluator",
			},
		},
		{
			name: "timestamp",
			mutate: func(report *RunnerReport) {
				report.CreatedAt = time.Time{}
			},
		},
		{
			name: "arm episode equality",
			mutate: func(report *RunnerReport) {
				report.Cases[0].BPrev.Episodes++
			},
		},
		{
			name: "invalid arm mean",
			mutate: func(report *RunnerReport) {
				report.Cases[0].Candidate.MeanTokens = -1
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			report := gateTestReport(t, 10, 1, func(int) (int, int, int) {
				return 0, 0, 1
			})
			report.Verifier.ID = "verifier-untrusted"
			testCase.mutate(&report)
			gateTestRehash(t, &report)

			decision := Decide(report, gateTestPolicy())
			if decision.Decision != "reject" {
				t.Fatalf("decision = %q, want reject", decision.Decision)
			}
			want := testCase.wantReasons
			if want == nil {
				want = []string{"invalid_artifact", "untrusted_evaluator"}
			}
			if !reflect.DeepEqual(decision.ReasonCodes, want) {
				t.Fatalf("reason codes = %v, want %v", decision.ReasonCodes, want)
			}
		})
	}
}

func TestGate_SampleThresholds(t *testing.T) {
	testCases := []struct {
		name         string
		report       RunnerReport
		want         string
		wantReasons  []string
		wantCases    int
		wantEpisodes int
	}{
		{
			name: "10x1 perfect score remains inconclusive",
			report: gateTestReport(t, 10, 1, func(int) (int, int, int) {
				return 0, 0, 1
			}),
			want:         "inconclusive",
			wantReasons:  []string{"insufficient_samples"},
			wantCases:    10,
			wantEpisodes: 1,
		},
		{
			name: "10x1 severe regression remains inconclusive",
			report: gateTestReport(t, 10, 1, func(int) (int, int, int) {
				return 1, 1, 0
			}),
			want:         "inconclusive",
			wantReasons:  []string{"insufficient_samples"},
			wantCases:    10,
			wantEpisodes: 1,
		},
		{
			name: "20x3 flat screen remains inconclusive",
			report: gateTestReport(t, 20, 3, func(int) (int, int, int) {
				return 1, 1, 1
			}),
			want:         "inconclusive",
			wantReasons:  []string{"insufficient_samples"},
			wantCases:    20,
			wantEpisodes: 3,
		},
		{
			name: "20x3 clear prev regression rejects",
			report: gateTestReport(t, 20, 3, func(int) (int, int, int) {
				return 2, 2, 0
			}),
			want:         "reject",
			wantReasons:  []string{"baseline_regression"},
			wantCases:    20,
			wantEpisodes: 3,
		},
		{
			name:         "50x5 promotion fixture promotes",
			report:       gateTestPromotionReport(t),
			want:         "promote",
			wantReasons:  []string{"ok"},
			wantCases:    50,
			wantEpisodes: 5,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			decision := Decide(testCase.report, gateTestPolicy())
			if decision.Decision != testCase.want {
				t.Fatalf(
					"decision = %q, want %q; reasons=%v",
					decision.Decision,
					testCase.want,
					decision.ReasonCodes,
				)
			}
			if !reflect.DeepEqual(decision.ReasonCodes, testCase.wantReasons) {
				t.Fatalf("reason codes = %v, want %v", decision.ReasonCodes, testCase.wantReasons)
			}
			if decision.Metrics.Cases != testCase.wantCases ||
				decision.Metrics.EpisodesPerCase != testCase.wantEpisodes {
				t.Fatalf(
					"metrics cases/episodes = %d/%d, want %d/%d",
					decision.Metrics.Cases,
					decision.Metrics.EpisodesPerCase,
					testCase.wantCases,
					testCase.wantEpisodes,
				)
			}
		})
	}
}

func TestGate_DefaultPromotionCriteria(t *testing.T) {
	t.Run("zero numeric fields use production defaults", func(t *testing.T) {
		report := gateTestPromotionReport(t)
		decision := Decide(report, gateTestPolicy())
		if decision.Decision != "promote" {
			t.Fatalf("decision = %q, want promote; reasons=%v", decision.Decision, decision.ReasonCodes)
		}
		metrics := decision.Metrics
		if metrics.Cases != 50 ||
			metrics.EpisodesPerCase != 5 ||
			metrics.BootstrapSamples != 1000 ||
			metrics.Confidence != 0.95 {
			t.Fatalf("default metrics = %#v, want 50/5/1000/0.95", metrics)
		}
		if decision.PolicySHA256 != gateTestTrustedPolicySHA {
			t.Fatalf(
				"policy sha = %s, want %s",
				decision.PolicySHA256,
				gateTestTrustedPolicySHA,
			)
		}
	})

	t.Run("delta below minimum is inconclusive", func(t *testing.T) {
		report := gateTestReport(t, 50, 5, func(int) (int, int, int) {
			return 3, 3, 3
		})
		decision := Decide(report, gateTestPolicy())
		if decision.Decision != "inconclusive" {
			t.Fatalf("decision = %q, want inconclusive", decision.Decision)
		}
		if !reflect.DeepEqual(decision.ReasonCodes, []string{"no_significant_improvement"}) {
			t.Fatalf("reason codes = %v", decision.ReasonCodes)
		}
		if decision.Metrics.CandidateMinusPrev >= 0.05 {
			t.Fatalf(
				"candidate-minus-prev = %v, want below 0.05",
				decision.Metrics.CandidateMinusPrev,
			)
		}
	})

	t.Run("b0 lower bound equal to zero satisfies promotion", func(t *testing.T) {
		report := gateTestReport(t, 50, 5, func(i int) (int, int, int) {
			return 5, gateTestBPrevPattern[i%10], 5
		})
		decision := Decide(report, gateTestPolicy())
		if decision.Decision != "promote" {
			t.Fatalf("decision = %q, want promote; reasons=%v", decision.Decision, decision.ReasonCodes)
		}
		if decision.Metrics.CandidateMinusB0Lower != 0 {
			t.Fatalf(
				"b0 lower = %v, want 0",
				decision.Metrics.CandidateMinusB0Lower,
			)
		}
	})

	t.Run("empty trusted lists never promote", func(t *testing.T) {
		report := gateTestPromotionReport(t)
		report.PolicySHA256 = gateTestDefaultPolicySHA
		gateTestRehash(t, &report)
		decision := Decide(report, GatePolicy{})
		if decision.Decision != "reject" {
			t.Fatalf("decision = %q, want reject", decision.Decision)
		}
		if !reflect.DeepEqual(decision.ReasonCodes, []string{"untrusted_evaluator"}) {
			t.Fatalf("reason codes = %v, want [untrusted_evaluator]", decision.ReasonCodes)
		}
	})
}

func TestGate_CostBudgetAndBaselineRegression(t *testing.T) {
	t.Run("exact cost limits promote", func(t *testing.T) {
		report := gateTestPromotionReport(t)
		for i := range report.Cases {
			report.Cases[i].B0.MeanTokens = 100
			report.Cases[i].B0.MeanWallTimeMs = 1000
			report.Cases[i].B0.MeanToolCalls = 4
			report.Cases[i].BPrev.MeanTokens = 100
			report.Cases[i].BPrev.MeanWallTimeMs = 1000
			report.Cases[i].BPrev.MeanToolCalls = 4
			report.Cases[i].Candidate.MeanTokens = 125
			report.Cases[i].Candidate.MeanWallTimeMs = 1500
			report.Cases[i].Candidate.MeanToolCalls = 5
		}
		gateTestRehash(t, &report)
		decision := Decide(report, gateTestPolicy())
		if decision.Decision != "promote" {
			t.Fatalf("decision = %q, want promote; reasons=%v", decision.Decision, decision.ReasonCodes)
		}
		if decision.Metrics.TokenRatio != 1.25 ||
			decision.Metrics.WallTimeRatio != 1.5 ||
			decision.Metrics.ToolCallsRatio != 1.25 {
			t.Fatalf("cost ratios = %#v, want 1.25/1.5/1.25", decision.Metrics)
		}
	})

	for _, testCase := range []struct {
		name   string
		mutate func(*RunnerReport)
	}{
		{
			name: "token ratio over limit",
			mutate: func(report *RunnerReport) {
				for i := range report.Cases {
					report.Cases[i].Candidate.MeanTokens = 126
				}
			},
		},
		{
			name: "wall time ratio over limit",
			mutate: func(report *RunnerReport) {
				for i := range report.Cases {
					report.Cases[i].Candidate.MeanWallTimeMs = 1501
				}
			},
		},
		{
			name: "tool calls ratio over limit",
			mutate: func(report *RunnerReport) {
				for i := range report.Cases {
					report.Cases[i].Candidate.MeanToolCalls = 2.51
				}
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			report := gateTestPromotionReport(t)
			testCase.mutate(&report)
			gateTestRehash(t, &report)
			decision := Decide(report, gateTestPolicy())
			if decision.Decision != "reject" {
				t.Fatalf("decision = %q, want reject", decision.Decision)
			}
			if !reflect.DeepEqual(decision.ReasonCodes, []string{"cost_budget_exceeded"}) {
				t.Fatalf("reason codes = %v, want [cost_budget_exceeded]", decision.ReasonCodes)
			}
		})
	}

	t.Run("zero over zero is one", func(t *testing.T) {
		report := gateTestPromotionReport(t)
		for i := range report.Cases {
			report.Cases[i].B0.MeanTokens = 0
			report.Cases[i].BPrev.MeanTokens = 0
			report.Cases[i].Candidate.MeanTokens = 0
		}
		gateTestRehash(t, &report)
		decision := Decide(report, gateTestPolicy())
		if decision.Decision != "promote" {
			t.Fatalf("decision = %q, want promote; reasons=%v", decision.Decision, decision.ReasonCodes)
		}
		if decision.Metrics.TokenRatio != 1 {
			t.Fatalf("token ratio = %v, want 1", decision.Metrics.TokenRatio)
		}
	})

	t.Run("positive over zero exceeds limit without infinity", func(t *testing.T) {
		report := gateTestPromotionReport(t)
		for i := range report.Cases {
			report.Cases[i].B0.MeanTokens = 0
			report.Cases[i].BPrev.MeanTokens = 0
			report.Cases[i].Candidate.MeanTokens = 1
		}
		gateTestRehash(t, &report)
		decision := Decide(report, gateTestPolicy())
		if decision.Decision != "reject" {
			t.Fatalf("decision = %q, want reject", decision.Decision)
		}
		if decision.Metrics.TokenRatio != math.MaxFloat64 {
			t.Fatalf("token ratio = %v, want MaxFloat64", decision.Metrics.TokenRatio)
		}
		if math.IsInf(decision.Metrics.TokenRatio, 0) {
			t.Fatal("token ratio is infinite")
		}
	})

	t.Run("cost means are weighted by episodes across cases", func(t *testing.T) {
		report := gateTestReport(t, 50, 5, func(int) (int, int, int) {
			return 3, 3, 3
		})
		for i := range report.Cases {
			episodes := 5
			candidateTokens := 200.0
			if i%2 == 1 {
				episodes = 15
				candidateTokens = 100
			}
			report.Cases[i].B0.Episodes = episodes
			report.Cases[i].BPrev.Episodes = episodes
			report.Cases[i].Candidate.Episodes = episodes
			report.Cases[i].B0.MeanTokens = 100
			report.Cases[i].BPrev.MeanTokens = 100
			report.Cases[i].Candidate.MeanTokens = candidateTokens
		}
		gateTestRehash(t, &report)
		decision := Decide(report, gateTestPolicy())
		if decision.Metrics.TokenRatio != 1.25 {
			t.Fatalf("weighted token ratio = %v, want 1.25", decision.Metrics.TokenRatio)
		}
		if decision.Decision != "inconclusive" ||
			!reflect.DeepEqual(decision.ReasonCodes, []string{"no_significant_improvement"}) {
			t.Fatalf(
				"decision/reasons = %q/%v, want inconclusive/no_significant_improvement",
				decision.Decision,
				decision.ReasonCodes,
			)
		}
	})

	t.Run("large valid episode and mean values stay finite", func(t *testing.T) {
		report := gateTestReport(t, 50, 5, func(int) (int, int, int) {
			return 3, 3, 3
		})
		episodes := int(^uint(0) >> 1)
		for i := range report.Cases {
			for _, arm := range []*ArmCaseSummary{
				&report.Cases[i].B0,
				&report.Cases[i].BPrev,
				&report.Cases[i].Candidate,
			} {
				arm.Episodes = episodes
				arm.MeanTokens = math.MaxFloat64
				arm.MeanWallTimeMs = 1
				arm.MeanToolCalls = 1
			}
		}
		gateTestRehash(t, &report)
		if err := ValidateRunnerReport(report); err != nil {
			t.Fatalf("ValidateRunnerReport: %v", err)
		}

		decision := Decide(report, gateTestPolicy())
		if decision.Metrics.TokenRatio != 1 {
			t.Fatalf(
				"token ratio = %v, want 1 for equal large means",
				decision.Metrics.TokenRatio,
			)
		}
		for name, value := range map[string]float64{
			"token ratio": decision.Metrics.TokenRatio,
			"wall ratio":  decision.Metrics.WallTimeRatio,
			"tool ratio":  decision.Metrics.ToolCallsRatio,
		} {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				t.Fatalf("%s = %v, want finite", name, value)
			}
		}
		if decision.ContentSHA256 != storeTestGateDecisionHash(t, decision) {
			t.Fatalf(
				"decision content sha = %s, want %s",
				decision.ContentSHA256,
				storeTestGateDecisionHash(t, decision),
			)
		}
	})

	t.Run("prev regression rejects", func(t *testing.T) {
		report := gateTestReport(t, 50, 5, func(int) (int, int, int) {
			return 2, 4, 2
		})
		decision := Decide(report, gateTestPolicy())
		if decision.Decision != "reject" ||
			!reflect.DeepEqual(decision.ReasonCodes, []string{"baseline_regression"}) {
			t.Fatalf(
				"decision/reasons = %q/%v, want reject/baseline_regression",
				decision.Decision,
				decision.ReasonCodes,
			)
		}
	})

	t.Run("b0-only regression rejects", func(t *testing.T) {
		report := gateTestReport(t, 50, 5, func(int) (int, int, int) {
			return 5, 4, 4
		})
		decision := Decide(report, gateTestPolicy())
		if decision.Decision != "reject" ||
			!reflect.DeepEqual(decision.ReasonCodes, []string{"baseline_regression"}) {
			t.Fatalf(
				"decision/reasons = %q/%v, want reject/baseline_regression",
				decision.Decision,
				decision.ReasonCodes,
			)
		}
	})

	t.Run("regression and cost reasons use fixed order", func(t *testing.T) {
		report := gateTestReport(t, 50, 5, func(int) (int, int, int) {
			return 2, 4, 2
		})
		for i := range report.Cases {
			report.Cases[i].Candidate.MeanTokens = 126
		}
		gateTestRehash(t, &report)
		decision := Decide(report, gateTestPolicy())
		want := []string{"baseline_regression", "cost_budget_exceeded"}
		if decision.Decision != "reject" || !reflect.DeepEqual(decision.ReasonCodes, want) {
			t.Fatalf(
				"decision/reasons = %q/%v, want reject/%v",
				decision.Decision,
				decision.ReasonCodes,
				want,
			)
		}
	})
}

func TestGate_IsDeterministic(t *testing.T) {
	if got := GatePolicySHA256(GatePolicy{}); got != gateTestDefaultPolicySHA {
		t.Fatalf("default policy sha = %s, want %s", got, gateTestDefaultPolicySHA)
	}
	reordered := GatePolicy{
		TrustedRunnerIDs: []string{
			" runner-safe ",
			"runner-safe",
		},
		TrustedVerifierIDs: []string{
			"verifier-safe",
			" verifier-safe ",
		},
	}
	if got := GatePolicySHA256(reordered); got != gateTestTrustedPolicySHA {
		t.Fatalf("canonical policy sha = %s, want %s", got, gateTestTrustedPolicySHA)
	}

	report := gateTestPromotionReport(t)
	policy := gateTestPolicy()
	reportBefore := cloneReport(report)
	policyBefore := policy
	policyBefore.TrustedRunnerIDs = append([]string(nil), policy.TrustedRunnerIDs...)
	policyBefore.TrustedVerifierIDs = append([]string(nil), policy.TrustedVerifierIDs...)

	first := Decide(report, policy)
	second := Decide(report, policy)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("repeated decisions differ:\nfirst=%#v\nsecond=%#v", first, second)
	}
	if !reflect.DeepEqual(report, reportBefore) {
		t.Fatal("Decide mutated the input report")
	}
	if !reflect.DeepEqual(policy, policyBefore) {
		t.Fatal("Decide mutated the input policy")
	}
	firstJSON, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("marshal first decision: %v", err)
	}
	secondJSON, err := json.Marshal(second)
	if err != nil {
		t.Fatalf("marshal second decision: %v", err)
	}
	if string(firstJSON) != string(secondJSON) {
		t.Fatalf("decision JSON differs:\n%s\n%s", firstJSON, secondJSON)
	}
	if first.ReportSHA256 != gateTestPromotionRawSHA {
		t.Fatalf("report sha = %s, want %s", first.ReportSHA256, gateTestPromotionRawSHA)
	}
	if first.ContentSHA256 != storeTestGateDecisionHash(t, first) {
		t.Fatalf(
			"decision content sha = %s, want %s",
			first.ContentSHA256,
			storeTestGateDecisionHash(t, first),
		)
	}
}

func TestGate_BootstrapAlgorithmFixture(t *testing.T) {
	report := gateTestPromotionReport(t)
	if report.ContentSHA256 != gateTestPromotionRawSHA {
		t.Fatalf("raw hash = %s, want %s", report.ContentSHA256, gateTestPromotionRawSHA)
	}
	if err := ValidateRunnerReport(report); err != nil {
		t.Fatalf("ValidateRunnerReport: %v", err)
	}

	decision := Decide(report, gateTestPolicy())
	if decision.Decision != "promote" {
		t.Fatalf("decision = %q, want promote; reasons=%v", decision.Decision, decision.ReasonCodes)
	}
	if decision.BootstrapSeed != gateTestPromotionSeed {
		t.Fatalf("bootstrap seed = %d, want %d", decision.BootstrapSeed, gateTestPromotionSeed)
	}
	metrics := decision.Metrics
	if metrics.CandidateMinusPrev != 0.6400000000000001 ||
		metrics.CandidateMinusPrevLower != 0.5720000000000002 ||
		metrics.CandidateMinusPrevUpper != 0.7080000000000003 {
		t.Fatalf(
			"prev point/CI = %.17g/[%.17g, %.17g], want 0.6400000000000001/[0.5720000000000002, 0.7080000000000003]",
			metrics.CandidateMinusPrev,
			metrics.CandidateMinusPrevLower,
			metrics.CandidateMinusPrevUpper,
		)
	}
	if metrics.CandidateMinusB0 != 0.6400000000000001 ||
		metrics.CandidateMinusB0Lower != 0.5720000000000001 ||
		metrics.CandidateMinusB0Upper != 0.7080000000000001 {
		t.Fatalf(
			"b0 point/CI = %.17g/[%.17g, %.17g], want 0.6400000000000001/[0.5720000000000001, 0.7080000000000001]",
			metrics.CandidateMinusB0,
			metrics.CandidateMinusB0Lower,
			metrics.CandidateMinusB0Upper,
		)
	}

	t.Run("zero seed becomes one", func(t *testing.T) {
		zeroSeed := cloneReport(report)
		zeroSeed.ContentSHA256 = string(make([]byte, 64))
		rejected := Decide(zeroSeed, gateTestPolicy())
		if rejected.BootstrapSeed != 1 {
			t.Fatalf("zero seed decision bootstrap seed = %d, want 1", rejected.BootstrapSeed)
		}
	})
}
