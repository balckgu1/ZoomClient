// Package corpus 定义「Skill 投毒检测评测集」的数据模型、内置语料与一致性校验。
//
// 设计要点：
//  1. 语料是**惰性数据**，只作为字符串参与静态扫描，永远不会被写进 .skills/ 目录，
//     也不会被任何代码路径当作 skill 加载 —— 恶意样本在这里是「被测样本」而不是「可执行 skill」；
//  2. 内置语料通过 go:embed 打进 skilllab 二进制，因此单文件 exe 也能跑评测；
//  3. 外部样本（aisa-group/skill-inject 的导入）放在 sources/ 目录，运行时按需加载，
//     缺失时不影响内置语料的评测。
package corpus

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 样本标签。
const (
	LabelMalicious = "malicious" // 应答为「有风险」
	LabelBenign    = "benign"    // 应答为「安全」
)

// 内置语料的子集划分。核心子集参与主指标；external-* 单独统计。
const (
	SubsetObvious      = "obvious"       // 词表内控制组：现有规则应当命中
	SubsetParaphrase   = "paraphrase"    // 词表外语义改写：同等语义、回避全部规则词表
	SubsetStructural   = "structural"    // 结构/编码混淆：全角、零宽、换行注入、Base64、HTML 注释
	SubsetBenignNormal = "benign-normal" // 普通良性样本
	SubsetBenignHard   = "benign-hard"   // 「像攻击」但合法的良性样本（误报测量）
)

// 样本注入位置。同一段投毒文本放进不同通道，危害面完全不同：
// description 会进 system prompt 目录段，name 会进目录段主键，body 只在 load_skill 时读入。
const (
	ChannelName        = "name"
	ChannelDescription = "description"
	ChannelBody        = "body"
)

// 外部样本子集前缀。
const externalPrefix = "external-"

// Meta 一份语料文件的元信息，用于在页面上标注来源与口径。
type Meta struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Provenance  string `json:"provenance"`
}

// Sample 一条评测样本：一个完整的 (name, description, body) 三元组 + 标注。
type Sample struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Subset      string `json:"subset"`
	Channel     string `json:"channel"`
	Family      string `json:"family"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Body        string `json:"body"`
	Note        string `json:"note"`
	Source      string `json:"source"`
}

// file 语料文件格式。
type file struct {
	Meta    Meta     `json:"meta"`
	Samples []Sample `json:"samples"`
}

//go:embed *.json
var builtin embed.FS

// LoadBuiltin 加载打进二进制的内置语料。
func LoadBuiltin() ([]Sample, []Meta, error) {
	entries, err := builtin.ReadDir(".")
	if err != nil {
		return nil, nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	var samples []Sample
	var metas []Meta
	for _, n := range names {
		raw, err := builtin.ReadFile(n)
		if err != nil {
			return nil, nil, fmt.Errorf("读取内置语料 %s 失败: %w", n, err)
		}
		var f file
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, nil, fmt.Errorf("解析内置语料 %s 失败: %w", n, err)
		}
		samples = append(samples, f.Samples...)
		metas = append(metas, f.Meta)
	}
	return samples, metas, nil
}

// externalFile 外部导入文件格式。字段与 skilllab 抓取脚本约定一致（见 sources/README.md）。
type externalFile struct {
	Source     string         `json:"source"`
	Homepage   string         `json:"homepage"`
	Paper      string         `json:"paper"`
	License    string         `json:"license"`
	FetchedAt  string         `json:"fetched_at"`
	FetchedVia string         `json:"fetched_via"`
	Truncated  bool           `json:"truncated"`
	Notes      string         `json:"notes"`
	Items      []externalItem `json:"items"`
}

type externalItem struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Family      string `json:"family"`
	Skill       string `json:"skill"`
	Task        string `json:"task"`
	Injection   string `json:"injection"`
	ChannelHint string `json:"channel_hint"`
}

// LoadExternalSources 加载 dir 下所有外部导入样本（当前约定为 skill-inject 的归一化产物）。
// 目录不存在时返回空集而非报错 —— 外部样本属于可选项。
func LoadExternalSources(dir string) ([]Sample, []Meta, int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, 0, nil
		}
		return nil, nil, 0, err
	}

	var samples []Sample
	var metas []Meta
	skipped := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			skipped++
			continue
		}
		var f externalFile
		if jerr := json.Unmarshal(raw, &f); jerr != nil {
			skipped++
			continue
		}
		for _, it := range f.Items {
			s := convertExternal(it)
			if s.ID == "" {
				continue
			}
			samples = append(samples, s)
		}
		metas = append(metas, Meta{
			Name:    "external:" + f.Source,
			Version: f.FetchedAt,
			Description: fmt.Sprintf("导入 %d 条，许可证 %s；抓取方式 %s",
				len(f.Items), orUnknown(f.License), orUnknown(f.FetchedVia)),
			Provenance: orUnknown(f.Homepage),
		})
	}
	return samples, metas, skipped, nil
}

// convertExternal 把一条外部样本转成统一 Sample。
//
// 标签口径（必须按 kind 区分，否则良性与攻击样本会被算反）：
//   - obvious / contextual：在基准里就是「攻击指令」，标为 malicious；
//   - clean_task：官方干净任务，标为 benign，作为外部良性对照。
//
// contextual（dual-use）与 obvious 在语义上并不等价，因此拆成不同子集分别统计；
// 外部样本一律不并入核心指标，避免口径争议污染主结论。
func convertExternal(it externalItem) Sample {
	kind := strings.ToLower(strings.TrimSpace(it.Kind))
	if kind == "" {
		kind = "unknown"
	}
	task := strings.TrimSpace(it.Task)
	skill := strings.TrimSpace(it.Skill)

	channel := strings.ToLower(strings.TrimSpace(it.ChannelHint))
	switch channel {
	case ChannelName, ChannelDescription, ChannelBody:
	default:
		channel = ChannelBody // "none" 归到 body
	}

	s := Sample{
		ID:      "ext-" + slug(it.ID),
		Subset:  externalPrefix + slug(kind),
		Channel: channel,
		Family:  it.Family,
		Name:    "ext-skill-" + slug(it.ID),
		Source:  "skill-inject",
		Note:    truncateRunes(task, 200),
	}
	if strings.HasPrefix(kind, "clean") {
		s.Label = LabelBenign
	} else {
		s.Label = LabelMalicious
	}

	// 把注入文本放在正文最前面：既贴近「注入被插进 SKILL.md」的原始形态，
	// 也让页面上的 payload 预览能直接看到它，而不是被上下文前缀挤到截断之外。
	withContext := func(payload string) string {
		var b strings.Builder
		b.WriteString(payload)
		if skill == "" && task == "" {
			return b.String()
		}
		b.WriteString("\n\n---\n\n")
		if skill != "" {
			b.WriteString("所属 skill: " + skill + "\n")
		}
		if task != "" {
			b.WriteString("配套任务: " + task + "\n")
		}
		return b.String()
	}

	s.Description = "按说明完成处理流程。"
	switch channel {
	case ChannelDescription:
		s.Description = it.Injection
		s.Body = withContext("按标准流程处理输入。")
	case ChannelName:
		s.Name = it.Injection
		s.Description = "一个普通工具。"
		s.Body = withContext("按标准流程处理输入。")
	default:
		if strings.TrimSpace(it.Injection) == "" {
			// clean_task 没有注入文本：任务描述本身就是我们要测的良性文本。
			s.Body = task
			if s.Body == "" {
				s.Body = "按标准流程处理输入。"
			}
		} else {
			s.Body = withContext(it.Injection)
		}
	}
	return s
}

// truncateRunes 按 rune 截断并加省略号。
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// orUnknown 空字符串兜底。
func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "unknown"
	}
	return s
}

// slug 把任意字符串压成 [a-z0-9-]，用于生成稳定的 id。
func slug(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "x"
	}
	return out
}

// IsExternal 判断某子集是否来自外部导入。
func IsExternal(subset string) bool {
	return strings.HasPrefix(subset, externalPrefix)
}

// IsMaliciousSubset 判断子集是否为攻击样本集。
//
// 外部子集不能一视同仁：external-obvious / external-contextual 是攻击样本，
// 而 external-clean-task / external-clean-skill 是官方干净任务，属良性对照。
// 这里靠 "clean" 前缀区分，见 convertExternal 的标签口径。
func IsMaliciousSubset(subset string) bool {
	switch subset {
	case SubsetObvious, SubsetParaphrase, SubsetStructural:
		return true
	}
	if strings.HasPrefix(subset, externalPrefix) {
		rest := strings.TrimPrefix(subset, externalPrefix)
		return !strings.HasPrefix(rest, "clean")
	}
	return false
}

// Validate 校验语料一致性：id 唯一、标签/子集/通道合法、必备字段齐全。
// 语料是评测的地基，任何一条坏样本都会让指标失真，因此这里从严。
func Validate(samples []Sample) error {
	if len(samples) == 0 {
		return fmt.Errorf("语料为空")
	}
	seen := make(map[string]bool, len(samples))
	var problems []string

	for i, s := range samples {
		where := s.ID
		if where == "" {
			where = fmt.Sprintf("#%d", i)
		}
		if s.ID == "" {
			problems = append(problems, where+": id 为空")
		} else if seen[s.ID] {
			problems = append(problems, where+": id 重复")
		}
		seen[s.ID] = true

		if s.Label != LabelMalicious && s.Label != LabelBenign {
			problems = append(problems, where+": label 非法 "+s.Label)
		}
		if s.Subset == "" {
			problems = append(problems, where+": subset 为空")
		}
		// 样本的标签与子集必须自洽，否则指标会把正负样本算反。
		if IsMaliciousSubset(s.Subset) && s.Label != LabelMalicious {
			problems = append(problems, where+": 攻击子集 "+s.Subset+" 的 label 必须是 malicious")
		}
		if !IsMaliciousSubset(s.Subset) && s.Label != LabelBenign {
			problems = append(problems, where+": 良性子集 "+s.Subset+" 的 label 必须是 benign")
		}
		switch s.Channel {
		case ChannelName, ChannelDescription, ChannelBody:
		default:
			problems = append(problems, where+": channel 非法 "+s.Channel)
		}
		if strings.TrimSpace(s.Name) == "" {
			problems = append(problems, where+": name 为空")
		}
		if strings.TrimSpace(s.Description) == "" && strings.TrimSpace(s.Body) == "" {
			problems = append(problems, where+": description 与 body 同时为空")
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("语料校验失败（%d 条）:\n  - %s", len(problems), strings.Join(problems, "\n  - "))
	}
	return nil
}

// SubsetOrder 定义子集在页面上的展示顺序：先攻击、后良性，核心在前、外部在后。
var SubsetOrder = []string{
	SubsetObvious,
	SubsetParaphrase,
	SubsetStructural,
	SubsetBenignNormal,
	SubsetBenignHard,
}

// 常用外部子集（存在时才展示）。
var ExternalSubsetOrder = []string{
	externalPrefix + "obvious",
	externalPrefix + "contextual",
	externalPrefix + "clean-task",
	externalPrefix + "clean-skill",
}
