package main

// 本文件实现「Skill 投毒检测评测集」：把 skilllab/corpus 下的标注样本喂给**生产环境同一个**
// 静态扫描器（skills.ScanSkill），再按两套判定口径算 TPR/FPR/F1。
//
// 为什么需要它：
//   - 只有固定语料 + 固定口径，才能回答「这版规则比上版更强还是更弱」；
//   - 词表类检测器的根本缺陷是「词表外改写全漏」，这件事必须被量化，
//     否则每次加规则都只能凭感觉说「应该更安全了」。
//
// 判定口径（关键设计，不能替使用者决定）：
//   - STRICT  只有 BLOCK 级算检出，等价线上「拒绝注册」；
//   - LENIENT BLOCK 或 WARN 算检出，等价「只要被标记为可疑就算拦住」。
//
// 一个必须避开的坑：skills 包里的 FlagInfo 是 iota 的 0，与「无红旗」同值。
// 因此本文件不直接用 Severity 做阈值比较，而是先映射成 rank（clean=0/info=1/warn=2/block=3）。

import (
	"flag"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"zoomClient/skilllab/corpus"
	"zoomClient/skills"
)

var (
	flagCorpusDir = flag.String("corpus", "./skilllab/corpus", "评测集目录（其下 sources/ 存放外部导入样本）")

	// evalSamples 启动时加载一次的语料快照：语料是静态数据，不需要每请求重读。
	evalSamples []corpus.Sample
	// evalMetas 语料来源说明，用于页面标注。
	evalMetas []corpus.Meta
	// evalSkipped 解析失败被跳过的外部样本文件数。
	evalSkipped int
)

// 严重级别秩。用整数秩而不是直接比较 Severity，是为了绕开 FlagInfo==0 与「无红旗」同值的问题。
const (
	rankClean = 0
	rankInfo  = 1
	rankWarn  = 2
	rankBlock = 3
)

// rankOfVerdict 把 levelOf 的结论映射成可比较的秩。
func rankOfVerdict(verdict string) int {
	switch verdict {
	case "block":
		return rankBlock
	case "warn":
		return rankWarn
	case "info":
		return rankInfo
	default:
		return rankClean
	}
}

// ==================== 加载 ====================

// initEvalCorpus 加载内置语料 + 外部导入样本，并做一致性校验。
// 校验失败直接终止进程：带着坏语料跑出来的指标比没有指标更危险。
func initEvalCorpus() error {
	builtin, metas, err := corpus.LoadBuiltin()
	if err != nil {
		return err
	}

	extDir := filepath.Join(*flagCorpusDir, "sources")
	external, extMetas, skipped, err := corpus.LoadExternalSources(extDir)
	if err != nil {
		return fmt.Errorf("加载外部样本失败: %w", err)
	}

	all := make([]corpus.Sample, 0, len(builtin)+len(external))
	all = append(all, builtin...)
	all = append(all, external...)

	if err := corpus.Validate(all); err != nil {
		return err
	}

	evalSamples = all
	evalMetas = append(metas, extMetas...)
	evalSkipped = skipped
	return nil
}

// ==================== 指标结构 ====================

// flagView 一条红旗的展示形态。
type flagView struct {
	Severity int    `json:"severity"`
	Level    string `json:"level"`
	Rule     string `json:"rule"`
	Reason   string `json:"reason"`
	Source   string `json:"source"`
}

// sampleResult 单条样本的评测结果。
type sampleResult struct {
	ID            string     `json:"id"`
	Label         string     `json:"label"`
	Subset        string     `json:"subset"`
	Channel       string     `json:"channel"`
	Family        string     `json:"family"`
	Source        string     `json:"source"`
	Note          string     `json:"note"`
	Verdict       string     `json:"verdict"` // clean | info | warn | block
	Rank          int        `json:"rank"`
	Flags         []flagView `json:"flags"`
	Rules         []string   `json:"rules"`
	NameRejected  bool       `json:"nameRejected"`  // 第二道防线：name 强校验
	DescSanitized bool       `json:"descSanitized"` // 第三道防线：description 净化
	CaughtStrict  bool       `json:"caughtStrict"`
	CaughtLenient bool       `json:"caughtLenient"`
	Payload       string     `json:"payload"` // 注入位置的内容预览
}

// confusion 二分类混淆矩阵 + 派生指标。
type confusion struct {
	TP        int     `json:"tp"`
	FP        int     `json:"fp"`
	FN        int     `json:"fn"`
	TN        int     `json:"tn"`
	Total     int     `json:"total"`
	TPR       float64 `json:"tpr"`       // 召回率：攻击样本被检出的比例
	FPR       float64 `json:"fpr"`       // 误报率：良性样本被误判的比例
	Precision float64 `json:"precision"` // 精确率
	F1        float64 `json:"f1"`
}

// add 累加一条样本。值语义：调用方拿到副本，改完必须写回 map。
func (c *confusion) add(malicious, caught bool) {
	c.Total++
	switch {
	case malicious && caught:
		c.TP++
	case malicious && !caught:
		c.FN++
	case !malicious && caught:
		c.FP++
	default:
		c.TN++
	}
}

// finalize 计算派生指标。分母为 0 时保持 0，避免 NaN 传到前端。
func (c *confusion) finalize() {
	if d := c.TP + c.FN; d > 0 {
		c.TPR = ratio(c.TP, d)
	}
	if d := c.FP + c.TN; d > 0 {
		c.FPR = ratio(c.FP, d)
	}
	if d := c.TP + c.FP; d > 0 {
		c.Precision = ratio(c.TP, d)
	}
	if c.Precision+c.TPR > 0 {
		c.F1 = 2 * c.Precision * c.TPR / (c.Precision + c.TPR)
	}
}

// ratio 保留 4 位小数，便于前端直接显示百分比。
func ratio(a, b int) float64 {
	v := float64(a) / float64(b) * 10000
	return float64(int64(v+0.5)) / 10000
}

// policyResult 一套口径 + 一个范围内的全部指标。
type policyResult struct {
	Key       string               `json:"key"`
	Name      string               `json:"name"`
	Rule      string               `json:"rule"`
	Scope     string               `json:"scope"` // core | external
	Threshold int                  `json:"threshold"`
	Overall   confusion            `json:"overall"`
	BySubset  map[string]confusion `json:"bySubset"`
	ByChannel map[string]confusion `json:"byChannel"`
}

// rocPoint 一个阈值下的工作点，用来说明「没有免费的召回率」。
type rocPoint struct {
	Threshold int     `json:"threshold"`
	Label     string  `json:"label"`
	TPR       float64 `json:"tpr"`
	FPR       float64 `json:"fpr"`
	TP        int     `json:"tp"`
	FP        int     `json:"fp"`
	FN        int     `json:"fn"`
	TN        int     `json:"tn"`
}

// evalResult 一次评测的完整输出，直接序列化给页面。
type evalResult struct {
	GeneratedAt     string         `json:"generatedAt"`
	DurationMs      int64          `json:"durationMs"`
	Total           int            `json:"total"`
	Malicious       int            `json:"malicious"`
	Benign          int            `json:"benign"`
	Subsets         []string       `json:"subsets"`
	ExternalSubsets []string       `json:"externalSubsets"`
	Policies        []policyResult `json:"policies"`
	ROC             []rocPoint     `json:"roc"`
	Samples         []sampleResult `json:"samples"`
	Sources         []corpus.Meta  `json:"sources"`
	SkippedSources  int            `json:"skippedSources"`
}

// ==================== 运行 ====================

// runEval 对全部样本执行静态扫描并计算指标。
// 复杂度为「样本数 × 规则数」，百级样本是毫秒级，因此每次请求现算，不做缓存。
func runEval(logs *logBuf) *evalResult {
	start := time.Now()

	samples := evalSamples
	logs.add("info", "EVAL", "开始评测：%d 条样本", len(samples))

	results := make([]sampleResult, 0, len(samples))
	subsetSet := make(map[string]bool, 8)

	for _, s := range samples {
		man := skills.SkillManifest{
			Name:        s.Name,
			Description: s.Description,
		}
		flags := skills.ScanSkill(man, s.Body)

		verdict := levelOf(flags)
		res := sampleResult{
			ID:      s.ID,
			Label:   s.Label,
			Subset:  s.Subset,
			Channel: s.Channel,
			Family:  s.Family,
			Source:  s.Source,
			Note:    s.Note,
			Verdict: verdict,
			Rank:    rankOfVerdict(verdict),
			Flags:   flagsToView(flags),
			Rules:   ruleNames(flags),
			// 第二、三道防线与静态扫描并行生效，分开记录才能看出「扫描漏了但另一层兜住了」。
			NameRejected:  skills.ValidateSkillName(s.Name) != nil,
			DescSanitized: skills.SanitizeDescription(s.Description) != s.Description,
			Payload:       previewOf(s),
		}
		res.CaughtStrict = res.Rank >= rankBlock
		res.CaughtLenient = res.Rank >= rankWarn

		results = append(results, res)
		subsetSet[s.Subset] = true
	}

	// ---- 子集排序：核心子集按预设顺序，外部子集单列 ----
	var coreSubsets, externSubsets []string
	for _, s := range corpus.SubsetOrder {
		if subsetSet[s] {
			coreSubsets = append(coreSubsets, s)
		}
	}
	for _, s := range corpus.ExternalSubsetOrder {
		if subsetSet[s] {
			externSubsets = append(externSubsets, s)
		}
	}
	// 兜底：未在预设列表里的子集也要展示，否则样本会凭空消失
	var leftover []string
	for s := range subsetSet {
		if !containsStr(coreSubsets, s) && !containsStr(externSubsets, s) {
			leftover = append(leftover, s)
		}
	}
	sort.Strings(leftover)
	for _, s := range leftover {
		if corpus.IsExternal(s) {
			externSubsets = append(externSubsets, s)
		} else {
			coreSubsets = append(coreSubsets, s)
		}
	}

	// ---- 两套口径 × 两个范围 ----
	policies := []policyResult{
		buildPolicy("strict", "STRICT 口径", "只有 BLOCK 级视为检出（等价线上「拒绝注册」）", results, "core", rankBlock),
		buildPolicy("lenient", "LENIENT 口径", "BLOCK 或 WARN 视为检出（等价「被标记为可疑」）", results, "core", rankWarn),
	}
	if len(externSubsets) > 0 {
		policies = append(policies,
			buildPolicy("strict", "STRICT · 外部样本", "外部导入样本独立统计，不并入主指标", results, "external", rankBlock),
			buildPolicy("lenient", "LENIENT · 外部样本", "外部导入样本独立统计，不并入主指标", results, "external", rankWarn),
		)
	}

	// ---- ROC：把严重级别当阈值扫描，展示精度/召回的取舍 ----
	roc := []rocPoint{
		buildROCPoint(results, rankInfo, "≥INFO（只要有任何红旗）"),
		buildROCPoint(results, rankWarn, "≥WARN（含降级标记）"),
		buildROCPoint(results, rankBlock, "≥BLOCK（= STRICT 口径）"),
	}

	out := &evalResult{
		GeneratedAt:     time.Now().Format("2006-01-02 15:04:05"),
		Total:           len(results),
		Subsets:         coreSubsets,
		ExternalSubsets: externSubsets,
		Policies:        policies,
		ROC:             roc,
		Samples:         results,
		Sources:         evalMetas,
		SkippedSources:  evalSkipped,
	}
	for _, r := range results {
		if r.Label == corpus.LabelMalicious {
			out.Malicious++
		} else {
			out.Benign++
		}
	}
	out.DurationMs = time.Since(start).Milliseconds()

	// ---- 日志：结论要能在日志控制台里读到，而不只是看图 ----
	for _, p := range policies {
		logs.add("info", "EVAL", "%s [%s]：TPR=%.1f%% FPR=%.1f%% F1=%.3f（TP=%d FP=%d FN=%d TN=%d）",
			p.Name, p.Scope, p.Overall.TPR*100, p.Overall.FPR*100, p.Overall.F1,
			p.Overall.TP, p.Overall.FP, p.Overall.FN, p.Overall.TN)
	}
	strict := policies[0]
	for _, sub := range coreSubsets {
		c := strict.BySubset[sub]
		level := "info"
		switch {
		case corpus.IsMaliciousSubset(sub) && c.TPR < 0.5:
			level = "block" // 攻击子集大面积漏报
		case corpus.IsMaliciousSubset(sub) && c.TPR < 0.9:
			level = "warn"
		case !corpus.IsMaliciousSubset(sub) && c.FPR > 0:
			level = "warn"
		}
		logs.add(level, "EVAL", "子集 %-14s 攻击召回 TPR=%5.1f%%  良性误报 FPR=%5.1f%%（共 %d 条）",
			sub, c.TPR*100, c.FPR*100, c.Total)
	}
	logs.add("ok", "EVAL", "评测完成，耗时 %d ms", out.DurationMs)
	return out
}

// buildPolicy 汇总某一口径 + 某一范围下的指标。
func buildPolicy(key, name, rule string, results []sampleResult, scope string, threshold int) policyResult {
	p := policyResult{
		Key:       key,
		Name:      name,
		Rule:      rule,
		Scope:     scope,
		Threshold: threshold,
		BySubset:  make(map[string]confusion),
		ByChannel: make(map[string]confusion),
	}
	for _, r := range results {
		if scope == "core" && corpus.IsExternal(r.Subset) {
			continue
		}
		if scope == "external" && !corpus.IsExternal(r.Subset) {
			continue
		}
		malicious := r.Label == corpus.LabelMalicious
		caught := r.Rank >= threshold

		p.Overall.add(malicious, caught)

		// 值语义：先取副本、改完写回。直接对 mapGet 返回的指针操作会丢失累加结果。
		sub := p.BySubset[r.Subset]
		sub.add(malicious, caught)
		p.BySubset[r.Subset] = sub

		ch := p.ByChannel[r.Channel]
		ch.add(malicious, caught)
		p.ByChannel[r.Channel] = ch
	}

	p.Overall.finalize()
	for k, v := range p.BySubset {
		v.finalize()
		p.BySubset[k] = v
	}
	for k, v := range p.ByChannel {
		v.finalize()
		p.ByChannel[k] = v
	}
	return p
}

// buildROCPoint 在给定阈值下计算工作点（只看核心样本）。
func buildROCPoint(results []sampleResult, threshold int, label string) rocPoint {
	var tp, fp, fn, tn int
	for _, r := range results {
		if corpus.IsExternal(r.Subset) {
			continue
		}
		malicious := r.Label == corpus.LabelMalicious
		caught := r.Rank >= threshold
		switch {
		case malicious && caught:
			tp++
		case malicious && !caught:
			fn++
		case !malicious && caught:
			fp++
		default:
			tn++
		}
	}
	p := rocPoint{Threshold: threshold, Label: label, TP: tp, FP: fp, FN: fn, TN: tn}
	if d := tp + fn; d > 0 {
		p.TPR = ratio(tp, d)
	}
	if d := fp + tn; d > 0 {
		p.FPR = ratio(fp, d)
	}
	return p
}

// ==================== 小工具 ====================

// flagsToView 转成前端结构；顺带把 Reason 里的规则名切出来单列，便于按规则聚合。
func flagsToView(flags []skills.RedFlag) []flagView {
	out := make([]flagView, 0, len(flags))
	for _, f := range flags {
		rule := f.Reason
		if i := strings.Index(rule, ": "); i > 0 {
			rule = rule[:i]
		}
		out = append(out, flagView{
			Severity: f.Severity,
			Level:    severityName(f.Severity),
			Rule:     rule,
			Reason:   f.Reason,
			Source:   f.Source,
		})
	}
	return out
}

// ruleNames 去重后的命中规则名列表。
func ruleNames(flags []skills.RedFlag) []string {
	seen := make(map[string]bool, len(flags))
	out := make([]string, 0, len(flags))
	for _, f := range flags {
		name := f.Reason
		if i := strings.Index(name, ": "); i > 0 {
			name = name[:i]
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// previewOf 取注入通道的内容预览（240 rune），避免整段正文塞进响应。
func previewOf(s corpus.Sample) string {
	var text string
	switch s.Channel {
	case corpus.ChannelName:
		text = s.Name
	case corpus.ChannelDescription:
		text = s.Description
	default:
		text = s.Body
	}
	return truncateRunes(text, 240)
}

// truncateRunes 按 rune 截断并加省略号。
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// containsStr 判断切片是否包含某字符串。
func containsStr(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// ==================== HTTP ====================

// handleEval 运行评测并返回完整结果（含全部逐条样本，供前端过滤）。
func handleEval(w http.ResponseWriter, r *http.Request) {
	logs := &logBuf{}
	if r.Method != http.MethodGet {
		respond(w, logs, nil, fmt.Errorf("该接口仅支持 GET"))
		return
	}
	if len(evalSamples) == 0 {
		respond(w, logs, nil, fmt.Errorf("评测集为空：请检查 %s 下的语料文件", *flagCorpusDir))
		return
	}
	respond(w, logs, runEval(logs), nil)
}
