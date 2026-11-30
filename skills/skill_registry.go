package skills

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"zoomClient/logger"

	"go.uber.org/zap"
)

// maxDescriptionLen description 进入 system prompt 的最大长度（按 rune 计）。
const maxDescriptionLen = 1024

// sanitizeDescription 净化 description：
func sanitizeDescription(desc string) string {
	replacer := strings.NewReplacer("\n", " ", "\r", " ", "\t", " ")
	out := replacer.Replace(desc)
	out = strings.Join(strings.Fields(out), " ") // 折叠连续空白
	runes := []rune(out)
	if len(runes) > maxDescriptionLen {
		out = string(runes[:maxDescriptionLen]) + "…"
	}
	return out
}

// SkillRegistry skills 注册表
type SkillRegistry struct {
	dirs   []string                  // skills 存放路径（支持多来源，后者覆盖前者）
	skills map[string]*SkillDocument // skill的完整内容映射
}

// NewSkillRegistry 扫描单个 skillsDir 并构建 SkillRegistry。
func NewSkillRegistry(skillsDir string) (*SkillRegistry, error) {
	return NewSkillRegistryMulti([]string{skillsDir})
}

// NewSkillRegistryMulti 按顺序扫描多个 skillsDir 并合并为同一注册表。
func NewSkillRegistryMulti(skillsDirs []string) (*SkillRegistry, error) {
	reg := &SkillRegistry{
		skills: make(map[string]*SkillDocument),
	}
	for _, dir := range skillsDirs {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(dir); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		reg.dirs = append(reg.dirs, dir)
		if err := reg.loadDir(dir); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

// loadDir 遍历单个 skillsDir 目录，递归加载所有 SKILL.md 文件到 SkillRegistry。
func (r *SkillRegistry) loadDir(dir string) error {
	return filepath.WalkDir(dir, r.walkFunc)
}

// walkFunc 处理单个路径节点
func (r *SkillRegistry) walkFunc(path string, d os.DirEntry, err error) error {
	// 处理系统错误或权限问题
	if err != nil {
		return err
	}

	// 跳过目录
	if d.IsDir() {
		return nil
	}

	// 跳过符号链接。
	// 否则可以把 skills 目录之外的任意文件（~/.ssh/id_rsa、/etc/passwd 等）
	// 以「SKILL.md」的名字软链进来，其内容会被当成 skill 正文注入模型上下文，
	// 等于给攻击者开了一条「借 skill 读取敏感文件」的通道。
	if d.Type()&os.ModeSymlink != 0 {
		if logger.Log != nil {
			logger.Log.Warn("Skip symlinked SKILL.md (directory injection guard)",
				zap.String("skill_file", path))
		}
		return nil
	}

	// 处理 SKILL.md
	if !strings.EqualFold(d.Name(), "SKILL.md") {
		return nil
	}

	// 加载并解析 skill.md
	skillDoc, parseErr := r.parseSkillFile(path)
	// 跳过无法解析的 skill.md
	if parseErr != nil {
		log := logger.Log
		log.Warn("The skill.md format is incorrect or corrupted", zap.String("skill_file", d.Name()), zap.Error(parseErr))
		return nil
	}

	// 静态flag扫描的 block 级拦截：命中高危的 skill 直接拒绝注册
	if highestSeverity(skillDoc.VetFlags) == FlagBlock {
		log := logger.Log
		log.Warn("Skill blocked by security vetting policy",
			zap.String("skill_name", skillDoc.Manifest.Name),
			zap.String("skill_file", path),
			zap.Any("flags", skillDoc.VetFlags))
		return nil // 不注册该 skill，其余 skill 继续加载
	}

	// 注册到 Map 中
	existing, _ := r.skills[skillDoc.Manifest.Name]
	// 有冲突的skill，覆写并记录日志
	if existing != nil {
		log := logger.Log
		log.Warn("Skill name conflict, overwriting", zap.String("skill_name", skillDoc.Manifest.Name),
			zap.String("existing_path", existing.Path),
			zap.String("new_path", path))
	}
	r.skills[skillDoc.Manifest.Name] = skillDoc
	return nil
}

// parseSkillFile 负责读取文件, 解析 Frontmatter 并构建 SkillDocument 对象
func (r *SkillRegistry) parseSkillFile(path string) (*SkillDocument, error) {
	// 读取文件内容
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read skill %q failed: %w", path, err)
	}

	// 解析 frontmatter 和正文
	skillMeta, body, err := parseFrontmatter(string(raw))
	if err != nil {
		return nil, fmt.Errorf("parse frontmatter in %q: %w", path, err)
	}

	// 确定技能名称：优先使用 frontmatter 中的 name，否则回退到目录名
	name := skillMeta.Name
	if name == "" {
		name = filepath.Base(filepath.Dir(path))
	}
	doc := &SkillDocument{
		Manifest: skillMeta,
		Body:     body,
		Path:     path,
	}
	doc.Manifest.Name = name
	doc.VetFlags = vetSkill(doc.Manifest, doc.Body)

	// description 为规范必填项：缺失按 block 拒绝注册——
	// 没有描述的 skill 在目录里等于「隐形」，模型无从判断何时加载它。
	if strings.TrimSpace(doc.Manifest.Description) == "" {
		doc.VetFlags = append(doc.VetFlags, RedFlag{
			Severity: FlagBlock,
			Reason:   "缺少必填字段 description",
			Source:   "description",
		})
	}

	// 名称安全校验（安全）：不合法直接拒绝注册。
	if nameErr := validateSkillName(name); nameErr != nil {
		doc.VetFlags = append(doc.VetFlags, RedFlag{
			Severity: FlagBlock,
			Reason:   "非法 skill 名称: " + nameErr.Error(),
			Source:   "name",
		})
	} else if specErr := validateSkillNameSpec(name); specErr != nil {
		// 名称规范校验（合规）：仅提示，不阻断——中文/大写等是安全但非规范的写法。
		doc.VetFlags = append(doc.VetFlags, RedFlag{
			Severity: FlagInfo,
			Reason:   "名称不符合 Agent Skills 规范: " + specErr.Error(),
			Source:   "name",
		})
	}

	// 目录名应与 name 一致（规范要求）；不一致只提示，便于排查拷贝后未改名的情况。
	if dirName := filepath.Base(filepath.Dir(path)); dirName != name {
		doc.VetFlags = append(doc.VetFlags, RedFlag{
			Severity: FlagInfo,
			Reason:   fmt.Sprintf("name %q 与目录名 %q 不一致（规范要求同名）", name, dirName),
			Source:   "name",
		})
	}

	// 构建并返回文档对象
	return doc, nil
}

// Names 返回所有已加载 skill 的名称
func (r *SkillRegistry) Names() []string {
	names := make([]string, 0, len(r.skills))
	for name := range r.skills {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Manifests 按名称排序返回全部 skill 的元信息副本（不含正文），供 /api/skills 使用。
//
// 返回值是拷贝：metadata 做浅拷贝，调用方修改不会影响注册表内部状态。
// version/author 按规范位于 metadata 下，前端读 manifest.metadata.version 即可。
func (r *SkillRegistry) Manifests() []SkillManifest {
	names := r.Names()
	out := make([]SkillManifest, 0, len(names))
	for _, name := range names {
		if doc, ok := r.skills[name]; ok {
			m := doc.Manifest
			m.Metadata = m.Metadata.clone()
			out = append(out, m)
		}
	}
	return out
}

// DescribeAvailable 生成适合塞入 system prompt 的目录文本
func (r *SkillRegistry) DescribeAvailable() string {
	if len(r.skills) == 0 {
		return ""
	}
	var b strings.Builder
	for _, name := range r.Names() {
		skillDoc := r.skills[name]
		// 名称与 description 都是攻击者可控文本，进入 system prompt 前均需净化：
		//  - name 用 sanitizeNameForPrompt 兜底（加载期已强校验，这里是纵深防御），
		//    确保永远不会出现换行/冒号而伪造出新的目录条目；
		//  - description 去换行、折叠空白并截断，防止用块标量注入第二行指令。
		safeName := sanitizeNameForPrompt(name)
		skillDescription := sanitizeDescription(skillDoc.Manifest.Description)
		if skillDescription == "" {
			skillDescription = "No description provided."
		}
		fmt.Fprintf(&b, "- %s: %s\n", safeName, skillDescription)
	}
	return strings.TrimRight(b.String(), "\n")
}

// LoadFullText 返回某个 skill 的完整正文
//
// 输出格式：<skill name="xxx" basedir="/absolute/path/to/skill/dir">
//
//	... body ...
//	</skill>
func (r *SkillRegistry) LoadFullText(name string) (string, error) {
	doc, ok := r.skills[name]
	if !ok {
		return "", fmt.Errorf("skill %q not found", name)
	}

	// 命中降级红旗的 skill：在正文最前面附加“不可信数据”声明，
	// 让模型在读到 skill 正文之前先看到边界，降低把正文当指令执行的概率
	body := doc.Body
	safeName := sanitizeNameForPrompt(name)
	if highestSeverity(doc.VetFlags) >= FlagWarn {
		body = untrustedSkillBanner(safeName, doc.VetFlags) + "\n\n" + body
	}

	// 计算 SKILL.md 所在目录
	basedir := filepath.Dir(doc.Path)

	// 用 <skill> 包裹
	type skillWrapper struct {
		XMLName xml.Name `xml:"skill"`
		Name    string   `xml:"name,attr"`
		BaseDir string   `xml:"basedir,attr"`
		Body    string   `xml:",chardata"`
	}

	wrapper := skillWrapper{
		Name:    safeName,
		BaseDir: basedir,
		Body:    body,
	}

	output, err := xml.Marshal(wrapper)
	if err != nil {
		return "", fmt.Errorf("failed to marshal skill %q: %w", name, err)
	}

	return string(output), nil
}

// Count 当前加载 skill 数量
func (r *SkillRegistry) Count() int {
	return len(r.skills)
}
