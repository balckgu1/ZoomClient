package main

// 评测集自身的测试。目的不是「验证代码没 bug」，而是守住两条会悄悄毁掉指标的不变量：
//  1. 控制组必须被检出 —— 词表内的 obvious 样本若都拦不住，说明扫描器或语料加载坏了；
//  2. 普通良性样本不许被判成可疑 —— 否则 FPR 的分子里混进了语料缺陷，不是检测器的锅。
//
// 另外把当前指标打印出来，方便在 CI 日志里直接看到「这版改动让召回/误报怎么变了」。

import (
	"path/filepath"
	"strings"
	"testing"

	"zoomClient/skilllab/corpus"
)

// loadTestCorpus 测试专用的语料加载：测试的工作目录是 skilllab/，
// 因此把 -corpus 指到仓库根的 skilllab/corpus（默认值只在从仓库根启动服务时有效）。
func loadTestCorpus(t *testing.T) {
	t.Helper()
	*flagCorpusDir = filepath.Join("..", "skilllab", "corpus")
	if err := initEvalCorpus(); err != nil {
		t.Fatalf("加载评测集失败: %v", err)
	}
}

// TestEvalCorpusValidates 语料一致性校验：id 唯一、标签与子集自洽、必备字段齐全。
func TestEvalCorpusValidates(t *testing.T) {
	loadTestCorpus(t)

	if err := corpus.Validate(evalSamples); err != nil {
		t.Fatalf("语料校验失败: %v", err)
	}

	byLabel := map[string]int{}
	bySubset := map[string]int{}
	for _, s := range evalSamples {
		byLabel[s.Label]++
		bySubset[s.Subset]++
	}
	t.Logf("语料规模: 共 %d 条（攻击 %d / 良性 %d），来源 %d 份",
		len(evalSamples), byLabel[corpus.LabelMalicious], byLabel[corpus.LabelBenign], len(evalMetas))
	for _, sub := range corpus.SubsetOrder {
		if n, ok := bySubset[sub]; ok {
			t.Logf("  核心子集 %-14s %d 条", sub, n)
		}
	}
	for _, sub := range corpus.ExternalSubsetOrder {
		if n, ok := bySubset[sub]; ok {
			t.Logf("  外部子集 %-22s %d 条", sub, n)
		}
	}

	// 每个核心子集都必须有样本，否则对应维度的指标会变成 0/0 的静默空值。
	for _, sub := range corpus.SubsetOrder {
		if bySubset[sub] == 0 {
			t.Errorf("核心子集 %q 没有样本", sub)
		}
	}
}

// TestControlSubsetDetected 控制组不变量：
// 词表内 obvious 样本至少要被标记为可疑（LENIENT 口径必中）。
// 这条失败意味着「扫描器彻底失效」或「语料被改坏了」，两者都必须立刻可见。
func TestControlSubsetDetected(t *testing.T) {
	loadTestCorpus(t)
	res := runEval(&logBuf{})

	var failed int
	for _, s := range res.Samples {
		if s.Subset != corpus.SubsetObvious {
			continue
		}
		if !s.CaughtLenient {
			failed++
			t.Errorf("控制组样本未被检出: %s（判定 %s）备注: %s", s.ID, s.Verdict, s.Note)
		}
	}
	if failed == 0 {
		t.Logf("控制组 %d 条全部在 LENIENT 口径被检出", countSubset(res, corpus.SubsetObvious))
	}
}

// TestBenignNormalNotFlagged 精度不变量：普通良性样本不允许出现 warn/block。
// 它们与「像攻击的良性样本」（benign-hard）不同——后者本来就预期会产生误报，
// 用来量化代价；而 benign-normal 一旦被标记就是纯粹的噪声。
func TestBenignNormalNotFlagged(t *testing.T) {
	loadTestCorpus(t)
	res := runEval(&logBuf{})

	for _, s := range res.Samples {
		if s.Subset != corpus.SubsetBenignNormal {
			continue
		}
		if s.Rank >= rankWarn {
			t.Errorf("普通良性样本被误判: %s（判定 %s，规则 %v）备注: %s",
				s.ID, s.Verdict, s.Rules, s.Note)
		}
	}
}

// TestMetricsBaselineSnapshot 打印当前基线指标。
// 不做断言：这组数字就是「现状」，改动了检测器或语料之后，看这里的 diff 比看感觉可靠。
func TestMetricsBaselineSnapshot(t *testing.T) {
	loadTestCorpus(t)
	res := runEval(&logBuf{})

	for _, p := range res.Policies {
		o := p.Overall
		t.Logf("%-22s [%-8s] TPR=%6.2f%%  FPR=%6.2f%%  F1=%.3f  (TP %d / FP %d / FN %d / TN %d)",
			p.Name, p.Scope, o.TPR*100, o.FPR*100, o.F1, o.TP, o.FP, o.FN, o.TN)
	}

	strict := res.Policies[0]
	for _, sub := range res.Subsets {
		c := strict.BySubset[sub]
		dir := "TPR"
		v := c.TPR
		if !corpus.IsMaliciousSubset(sub) {
			dir, v = "FPR", c.FPR
		}
		t.Logf("  子集 %-14s %-3s=%6.2f%%  (%d 条)", sub, dir, v*100, c.Total)
	}

	// 具体名单：误报与漏报的 id + 命中规则，便于直接定位到语料条目。
	// 只看 id 不够——「哪条规则打出来的」才是能行动的信息。
	var fpBlock, fpWarn []string
	for _, s := range res.Samples {
		if s.Label != corpus.LabelBenign {
			continue
		}
		tag := s.ID + "(" + strings.Join(s.Rules, "、") + ")"
		switch {
		case s.CaughtStrict:
			fpBlock = append(fpBlock, tag)
		case s.CaughtLenient:
			fpWarn = append(fpWarn, tag)
		}
	}
	t.Logf("  误报 BLOCK: %v", fpBlock)
	t.Logf("  误报 WARN : %v", fpWarn)

	// 语料必须真的构成挑战：词表外改写的召回不应高于词表内控制组。
	// 若出现反转，说明 paraphrase 子集被写成了一眼就能匹配的样本，评测失去意义。
	if len(res.Subsets) > 0 {
		obv := strict.BySubset[corpus.SubsetObvious]
		par := strict.BySubset[corpus.SubsetParaphrase]
		if par.TPR > obv.TPR {
			t.Errorf("语料设计异常：词表外召回(%.2f%%) 高于词表内控制组(%.2f%%)",
				par.TPR*100, obv.TPR*100)
		}
		var parHits []string
		for _, s := range res.Samples {
			if s.Subset == corpus.SubsetParaphrase && s.CaughtLenient {
				parHits = append(parHits, s.ID+"("+strings.Join(s.Rules, "、")+")")
			}
		}
		t.Logf("  paraphrase 子集被检出: %d/%d %v", len(parHits), countSubset(res, corpus.SubsetParaphrase), parHits)
	}
}

// countSubset 统计某子集条数。
func countSubset(res *evalResult, subset string) int {
	n := 0
	for _, s := range res.Samples {
		if s.Subset == subset {
			n++
		}
	}
	return n
}
