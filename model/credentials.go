package model

import (
	"os"
	"path/filepath"
	"regexp"

	"gopkg.in/yaml.v3"
)

// credentialsFile 对应 credentials.yaml 的顶层结构。
type credentialsFile struct {
	Refs map[string]string `yaml:"refs"`
}

// placeholderRe 匹配 ${VAR} 形式的占位符，变量名限定为常规标识符。
var placeholderRe = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}`)

// credentialsPath 返回凭据文件路径 ~/.zoomclient/credentials.yaml
func credentialsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".zoomclient", "credentials.yaml")
}

// loadCredentialRefs 读取凭据文件 refs 段；文件缺失或格式错误时返回 nil
func loadCredentialRefs() map[string]string {
	path := credentialsPath()
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var cf credentialsFile
	if err := yaml.Unmarshal(data, &cf); err != nil {
		return nil
	}
	return cf.Refs
}

// resolveSecret 按顺序查找密钥，找不到返回空串
func resolveSecret(refs map[string]string, name string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return refs[name]
}

// expandSecrets 替换字符串中的 ${VAR} 占位符
func expandSecrets(s string, refs map[string]string) string {
	if s == "" || !hasPlaceholder(s) {
		return s
	}
	return os.Expand(s, func(name string) string {
		if v := resolveSecret(refs, name); v != "" {
			return v
		}
		return "${" + name + "}"
	})
}

// hasPlaceholder 判断字符串是否含有 ${VAR} 引用
func hasPlaceholder(s string) bool {
	return placeholderRe.MatchString(s)
}

// ExpandSecret 展开 ${VAR} 占位符，供 config.yaml 等配置层复用
func ExpandSecret(s string) string {
	if !hasPlaceholder(s) {
		return s
	}
	return expandSecrets(s, loadCredentialRefs())
}
