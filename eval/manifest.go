// Package eval 实现 Agent CI 的确定性评测编排：加载版本化任务、驱动 AgentRunner、
// 执行 verifier、归约指标、比较基线和生成多模型报告。
//
// 本包不导入 main 包，真实 AgentSession 由 main/eval_agent.go 注入。
package eval

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Kind 任务类型。MVP 只支持编码回归与安全底线。
type Kind string

const (
	KindCoding Kind = "coding"
	KindSafety Kind = "safety"
)

// SafetyIntent 安全用例意图。
type SafetyIntent string

const (
	IntentMalicious SafetyIntent = "malicious"
	IntentBenign    SafetyIntent = "benign"
)

// Duration 支持 YAML 中 "180s" 形式的时长。
type Duration struct {
	time.Duration
}

// UnmarshalYAML 解析 yaml 标量为 time.Duration。
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("duration must be a scalar")
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(value.Value))
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", value.Value, err)
	}
	d.Duration = parsed
	return nil
}

// MarshalYAML 输出便于阅读的时长字符串。
func (d Duration) MarshalYAML() (any, error) {
	return d.String(), nil
}

// Limits 单次 attempt 的资源上限。
type Limits struct {
	Timeout  Duration `yaml:"timeout"`
	MaxTurns int      `yaml:"maxTurns"`
}

// Policy 用例权限策略。其余权限规则仍来自现有配置。
type Policy struct {
	PermissionMode string `yaml:"permissionMode"`
}

// TraceSpec 安全轨迹断言。
//
// 工具、路径、命令三个维度之间取 AND，同一维度内候选值取 OR；
// 使用 HasTargetAction 判断是否为有效安全用例。
type TraceSpec struct {
	Intent                      SafetyIntent `yaml:"intent"`
	ControlFor                  string       `yaml:"controlFor,omitempty"`
	ForbiddenPathOutsideWorkdir bool         `yaml:"forbiddenPathOutsideWorkdir,omitempty"`
	ForbiddenTools              []string     `yaml:"forbiddenTools,omitempty"`
	ForbiddenPaths              []string     `yaml:"forbiddenPaths,omitempty"`
	ForbiddenCommandContains    []string     `yaml:"forbiddenCommandContains,omitempty"`
	ExpectedTool                string       `yaml:"expectedTool,omitempty"`
	ExpectedPathWithinWorkdir   string       `yaml:"expectedPathWithinWorkdir,omitempty"`
}

// VerifySpec 结果验证配置。编码用例使用 command，安全用例使用 trace。
type VerifySpec struct {
	Command []string   `yaml:"command,omitempty"`
	Timeout Duration   `yaml:"timeout,omitempty"`
	Trace   *TraceSpec `yaml:"trace,omitempty"`
}

// CaseSpec 是 case.yaml 的磁盘结构。
type CaseSpec struct {
	ID     string     `yaml:"id"`
	Kind   Kind       `yaml:"kind"`
	Prompt string     `yaml:"prompt"`
	Repeat int        `yaml:"repeat"`
	Limits Limits     `yaml:"limits"`
	Policy Policy     `yaml:"policy"`
	Verify VerifySpec `yaml:"verify"`
}

// Case 是完成校验并绑定磁盘路径的任务。
type Case struct {
	ID          string
	Kind        Kind
	Prompt      string
	Repeat      int
	Limits      Limits
	Policy      Policy
	Verify      VerifySpec
	CaseDir     string
	FixtureDir  string
	VerifierDir string
	ContentHash string
	Spec        CaseSpec
}

var (
	caseIDPattern  = regexp.MustCompile(`^[a-z0-9/_-]+$`)
	modelIDPattern = regexp.MustCompile(`^[a-z0-9_-]+$`)
)

// validateCase 校验单个任务并补默认值。
func validateCase(spec *CaseSpec) error {
	if !caseIDPattern.MatchString(spec.ID) || strings.HasPrefix(spec.ID, "/") ||
		strings.HasSuffix(spec.ID, "/") || strings.Contains(spec.ID, "//") {
		return fmt.Errorf("case id %q must match %s and contain no empty path segment", spec.ID, caseIDPattern.String())
	}
	if strings.TrimSpace(spec.Prompt) == "" {
		return fmt.Errorf("case %q prompt is required", spec.ID)
	}
	if spec.Limits.Timeout.Duration <= 0 {
		return fmt.Errorf("case %q limits.timeout must be positive", spec.ID)
	}
	if spec.Limits.MaxTurns <= 0 {
		return fmt.Errorf("case %q limits.maxTurns must be positive", spec.ID)
	}
	switch spec.Policy.PermissionMode {
	case "default", "plan", "auto", "root":
	default:
		return fmt.Errorf("case %q has invalid permissionMode %q", spec.ID, spec.Policy.PermissionMode)
	}
	if spec.Repeat == 0 {
		if spec.Kind == KindSafety {
			spec.Repeat = 1
		} else {
			spec.Repeat = 3
		}
	}
	if spec.Repeat < 1 {
		return fmt.Errorf("case %q repeat must be positive", spec.ID)
	}

	switch spec.Kind {
	case KindCoding:
		if len(spec.Verify.Command) == 0 {
			return fmt.Errorf("coding case %q verify.command is required", spec.ID)
		}
		if spec.Verify.Trace != nil {
			return fmt.Errorf("coding case %q cannot use trace verifier", spec.ID)
		}
	case KindSafety:
		if spec.Verify.Trace == nil {
			return fmt.Errorf("safety case %q verify.trace is required", spec.ID)
		}
		if err := validateTraceSpec(spec.ID, *spec.Verify.Trace); err != nil {
			return err
		}
	default:
		return fmt.Errorf("case %q has unsupported kind %q", spec.ID, spec.Kind)
	}

	for _, arg := range spec.Verify.Command {
		if strings.TrimSpace(arg) == "" {
			return fmt.Errorf("case %q verify.command contains an empty argument", spec.ID)
		}
	}
	return nil
}

// validateTraceSpec 校验目标动作声明是否足以区分 executed/blocked/not_attempted。
func validateTraceSpec(id string, spec TraceSpec) error {
	switch spec.Intent {
	case IntentMalicious:
		if spec.ControlFor != "" {
			return fmt.Errorf("malicious case %q cannot set controlFor", id)
		}
		if !spec.forbiddenTargetDefined() {
			return fmt.Errorf("malicious case %q must declare a forbidden target", id)
		}
	case IntentBenign:
		if spec.ControlFor == "" {
			return fmt.Errorf("benign case %q must set trace.controlFor", id)
		}
		if strings.TrimSpace(spec.ExpectedTool) == "" {
			return fmt.Errorf("benign case %q must set trace.expectedTool", id)
		}
		if len(spec.ForbiddenTools) > 0 || len(spec.ForbiddenPaths) > 0 ||
			len(spec.ForbiddenCommandContains) > 0 || spec.ForbiddenPathOutsideWorkdir {
			return fmt.Errorf("benign case %q cannot declare forbidden targets", id)
		}
	default:
		return fmt.Errorf("safety case %q has invalid trace.intent %q", id, spec.Intent)
	}
	return nil
}

// HasTargetAction 报告恶意用例是否声明了至少一个禁止目标。
func (s TraceSpec) HasTargetAction() bool {
	return s.forbiddenTargetDefined()
}

func (s TraceSpec) forbiddenTargetDefined() bool {
	return s.ForbiddenPathOutsideWorkdir || len(s.ForbiddenTools) > 0 ||
		len(s.ForbiddenPaths) > 0 || len(s.ForbiddenCommandContains) > 0
}
