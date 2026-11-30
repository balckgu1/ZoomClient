package skills

import (
	"fmt"

	"go.yaml.in/yaml/v3"
)

// Metadata 是 frontmatter 的 metadata 映射，规范要求 string→string。
type Metadata map[string]string

// SkillManifest 是 SKILL.md 的 YAML frontmatter
type SkillManifest struct {
	Name          string   `yaml:"name" json:"name"`
	Description   string   `yaml:"description" json:"description"`
	License       string   `yaml:"license,omitempty" json:"license,omitempty"`
	Compatibility string   `yaml:"compatibility,omitempty" json:"compatibility,omitempty"`
	Metadata      Metadata `yaml:"metadata,omitempty" json:"metadata,omitempty"`
	AllowedTools  string   `yaml:"allowed-tools,omitempty" json:"allowedTools,omitempty"`
}

// SkillDocument skill 完整内容
type SkillDocument struct {
	Manifest SkillManifest // 元信息
	Body     string        // SKILL.md 去掉 frontmatter 后的正文
	Path     string        // 源文件路径
	VetFlags []RedFlag     // 静态扫描结果（为空则表示未命中任何flag）
}

// UnmarshalYAML 先按 any 接收，再逐项转字符串。
func (m *Metadata) UnmarshalYAML(node *yaml.Node) error {
	var raw map[string]any
	if err := node.Decode(&raw); err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil // 空/缺失时保持 nil，便于 omitempty 与 nil 判定
	}
	out := make(Metadata, len(raw))
	for k, v := range raw {
		if v == nil {
			continue
		}
		out[k] = fmt.Sprint(v)
	}
	*m = out
	return nil
}

// clone 返回 metadata 的浅拷贝；nil 保持 nil。
func (m Metadata) clone() Metadata {
	if m == nil {
		return nil
	}
	out := make(Metadata, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
