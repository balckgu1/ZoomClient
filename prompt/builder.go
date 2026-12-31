// Package prompt builds system prompts and their deterministic base fingerprints.
package prompt

import (
	"strings"
	"zoomClient/skills"
)

// SystemPromptBuilder 系统提示词构建器
type SystemPromptBuilder struct {
	skillRegistry     *skills.SkillRegistry
	memoryDir         string
	model             string
	workDir           string
	profile           string
	evolutionGuidance *evolutionGuidanceState
}

// NewSystemPromptBuilder 构造 Builder，通过构造函数注入所有外部依赖。
func NewSystemPromptBuilder(skillRegistry *skills.SkillRegistry,
	memoryDir string, model string, workDir string) *SystemPromptBuilder {
	return &SystemPromptBuilder{
		skillRegistry: skillRegistry,
		memoryDir:     memoryDir,
		model:         model,
		workDir:       workDir,
	}
}

// Build 按序调用各 build 方法，收集非空段，用 "\n\n" 拼接返回最终的 system prompt。
func (b *SystemPromptBuilder) Build() string {
	parts := []string{
		b.buildCore(),
		b.buildWorkFlow(),
		b.buildCommunication(),
		b.buildToolProtocol(),
		b.buildEvolutionGuidance(),
		b.buildSafety(),
		b.buildSkills(),
		b.buildMemory(),
		b.buildCompaction(),
		b.buildClaudeMD(),
		b.buildDynamic(),
	}

	var nonEmpty []string
	for _, p := range parts {
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	return strings.Join(nonEmpty, "\n\n")
}

// Profile 标识系统提示词的使用场景。
const (
	ProfileHeadless  = "headless"
	ProfileBenchmark = "benchmark"
)

// SetProfile 设置提示词 profile；空字符串保持默认交互式行为。
func (b *SystemPromptBuilder) SetProfile(profile string) {
	b.profile = profile
}

// UpdateModel 热更新 Builder 使用的模型名
func (b *SystemPromptBuilder) UpdateModel(model string) {
	b.model = model
}

// UpdateWorkDir 热更新 Builder 使用的工作目录
func (b *SystemPromptBuilder) UpdateWorkDir(workDir string) {
	b.workDir = workDir
}
