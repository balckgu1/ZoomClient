package skills

// 本文件守住两个由「单结构体 + 自定义 Metadata」设计引入的不变量：
//  1. metadata 里的裸数字/布尔值必须能被容忍，不能一值定生死；
//  2. Manifests() 返回的是拷贝，改它不能污染注册表内部状态。

import (
	"testing"
)

// TestMetadata_ToleratesNonStringValues 验证 metadata 下的数字/布尔值被转成字面量字符串。
func TestMetadata_ToleratesNonStringValues(t *testing.T) {
	raw := "---\nname: tool\ndescription: d\nmetadata:\n  replicas: 3\n  enabled: true\n  version: 1.0\n---\nbody\n"
	meta, _, err := parseFrontmatter(raw)
	if err != nil {
		t.Fatalf("含非字符串 metadata 不应解析失败: %v", err)
	}
	want := map[string]string{"replicas": "3", "enabled": "true", "version": "1"}
	for k, v := range want {
		if meta.Metadata[k] != v {
			t.Errorf("metadata[%q] = %q，期望 %q", k, meta.Metadata[k], v)
		}
	}
}

// TestMetadata_AbsentStaysNil 验证未写 metadata 时保持 nil，便于 omitempty 与 nil 判定。
func TestMetadata_AbsentStaysNil(t *testing.T) {
	meta, _, err := parseFrontmatter("---\nname: plain\ndescription: d\n---\nbody\n")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Metadata != nil {
		t.Errorf("未写 metadata 时应为 nil，实际 %+v", meta.Metadata)
	}
}

// TestManifests_ReturnsIsolatedCopy 验证 Manifests() 返回拷贝：
// 修改返回值的 metadata 不应影响注册表中的原始值。
func TestManifests_ReturnsIsolatedCopy(t *testing.T) {
	dir := t.TempDir()
	writeSkill(t, dir, "with-meta",
		"---\nname: with-meta\ndescription: d\nmetadata:\n  version: \"1.0\"\n---\nbody\n")

	reg, err := NewSkillRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	ms := reg.Manifests()
	if len(ms) != 1 {
		t.Fatalf("应有 1 条 manifest，实际 %d", len(ms))
	}
	ms[0].Metadata["version"] = "tampered"

	if got := reg.Manifests()[0].Metadata["version"]; got != "1.0" {
		t.Errorf("修改返回值不应影响注册表，重新取值应为 1.0，实际 %q", got)
	}
}
