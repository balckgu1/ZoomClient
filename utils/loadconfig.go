package utils

import (
	"log"
	"sync"
	"zoomClient/model"

	"github.com/spf13/viper"
)

// Config 配置结构体。
// 模型后端统一由 config/models.yaml 的预设管理
type Config struct {
	Subagent      SubagentConfig      `mapstructure:"subagent"`
	Skills        SkillsConfig        `mapstructure:"skills"`
	Memory        MemoryConfig        `mapstructure:"memory"`
	Session       SessionConfig       `mapstructure:"session"`
	Tasks         TasksConfig         `mapstructure:"tasks"`
	AgentLoop     AgentLoopConfig     `mapstructure:"agentloop"`
	Compact       CompactConfig       `mapstructure:"compact"`
	Permission    PermissionConfig    `mapstructure:"permission"`
	Tools         ToolsConfig         `mapstructure:"tools"`
	WebSearch     WebSearchConfig     `mapstructure:"websearch"`
	Experience    ExperienceConfig    `mapstructure:"experience"`
	Evolution     EvolutionConfig     `mapstructure:"evolution"`
	Observability ObservabilityConfig `mapstructure:"observability"`
}

// ObservabilityConfig 可观测性配置
type ObservabilityConfig struct {
	Metrics MetricsConfig `mapstructure:"metrics"`
}

// MetricsConfig 指标采集配置：基于 hook 埋点将运行指标以 JSONL 落盘，供评测 harness 与 LangSmith 上报消费
type MetricsConfig struct {
	Enabled bool   `mapstructure:"enabled"` // 是否启用，默认关闭
	Path    string `mapstructure:"path"`    // 输出文件路径，默认 logs/metrics.jsonl
}

// SubagentConfig subagent 配置
type SubagentConfig struct {
	DefaultMaxTurns         int     `mapstructure:"defaultMaxTurns"`
	DefaultSystemPrompt     string  `mapstructure:"defaultSystemPrompt"`
	ForkSubtaskPromptPrefix string  `mapstructure:"forkSubtaskPromptPrefix"`
	Temperature             float64 `mapstructure:"temperature"`
}

// SkillsConfig skills 配置。
// Dir 为单个技能目录（兼容旧配置）；Dirs 为多来源目录列表，
// 按顺序加载、后者覆盖前者同名 skill，用于「个人级 + 项目级」布局。
// 两者同时配置时 Dirs 优先。
type SkillsConfig struct {
	Dir  string   `mapstructure:"dir"`
	Dirs []string `mapstructure:"dirs"`
}

// ResolveDirs 返回实际要扫描的技能目录列表：优先 Dirs，否则退回单个 Dir。
func (c SkillsConfig) ResolveDirs() []string {
	if len(c.Dirs) > 0 {
		return c.Dirs
	}
	if c.Dir != "" {
		return []string{c.Dir}
	}
	return nil
}

type MemoryConfig struct {
	Dir               string `mapstructure:"dir"`
	AutoExtractOnTurn bool   `mapstructure:"autoExtractOnTurn"` // 每轮对话结束后后台增量抽取记忆，默认开启
}

// ExperienceConfig 保存 L1 经验库的原始 YAML 字段；校验与默认值由 experience 包负责。
type ExperienceConfig struct {
	Mode           string `mapstructure:"mode"`
	Dir            string `mapstructure:"dir"`
	RetentionDays  int    `mapstructure:"retentionDays"`
	TopK           int    `mapstructure:"topK"`
	MaxPromptBytes int    `mapstructure:"maxPromptBytes"`
	ProjectID      string `mapstructure:"projectId"`
}

type EvolutionConfig struct {
	Mode               string              `mapstructure:"mode"`
	TrustedRunnerIDs   []string            `mapstructure:"trustedRunnerIds"`
	TrustedVerifierIDs []string            `mapstructure:"trustedVerifierIds"`
	Gate               EvolutionGateConfig `mapstructure:"gate"`
}

type EvolutionGateConfig struct {
	MinCases          int     `mapstructure:"minCases"`
	EpisodesPerCase   int     `mapstructure:"episodesPerCase"`
	MinSuccessDelta   float64 `mapstructure:"minSuccessDelta"`
	Confidence        float64 `mapstructure:"confidence"`
	BootstrapSamples  int     `mapstructure:"bootstrapSamples"`
	MaxTokenRatio     float64 `mapstructure:"maxTokenRatio"`
	MaxWallTimeRatio  float64 `mapstructure:"maxWallTimeRatio"`
	MaxToolCallsRatio float64 `mapstructure:"maxToolCallsRatio"`
}

// SessionConfig 会话持久化配置
type SessionConfig struct {
	Dir string `mapstructure:"dir"`
}

// TasksConfig 任务系统持久化配置
type TasksConfig struct {
	Dir string `mapstructure:"dir"` // 存储目录，默认 ./.tasks
}

type ToolsConfig struct {
	DefaultBashTimeout int `mapstructure:"defaultBashTimeout"`
}

// WebSearchConfig web_search 工具的配置。
// 未配置 api_key 时不注册该工具，避免向模型暴露不可用的能力。
type WebSearchConfig struct {
	Provider       string `mapstructure:"provider"`       // tavily | brave | serper | bocha，默认 tavily
	APIKey         string `mapstructure:"api_key"`        // 服务商 API Key
	BaseURL        string `mapstructure:"base_url"`       // 可选：覆盖默认 API 端点（代理 / 测试）
	MaxResults     int    `mapstructure:"max_results"`    // 默认返回条数，上限 10
	TimeoutSeconds int    `mapstructure:"timeoutSeconds"` // 单次请求超时秒数，缺省 20
}

type AgentLoopConfig struct {
	MaxTurns            int      `mapstructure:"maxTurns"`
	TodoRoundsThreshold int      `mapstructure:"todoRoundsThreshold"`
	MaxTools            int      `mapstructure:"maxTools"`
	SensitiveFiles      []string `mapstructure:"sensitiveFiles"`
	MaxLLMRetries       int      `mapstructure:"maxLLMRetries"`
}

type CompactConfig struct {
	PersistThreshold      int    `mapstructure:"persistThreshold"`
	PreviewBytes          int    `mapstructure:"previewBytes"`
	KeepRecentToolResults int    `mapstructure:"keepRecentToolResults"`
	ContextLimit          int    `mapstructure:"contextLimit"`
	PersistDir            string `mapstructure:"persistDir"`
}

// PermissionConfig 权限系统配置
type PermissionConfig struct {
	Mode        string                 `mapstructure:"mode"`        // default | plan | auto，未配置或非法值时回退到 default
	Interactive bool                   `mapstructure:"interactive"` // 命中 ask 时是否从 stdin 询问用户
	DenyRules   []PermissionRuleConfig `mapstructure:"denyRules"`   // 命中即拒绝的命令
	AllowRules  []PermissionRuleConfig `mapstructure:"allowRules"`  // 命中即放行的命令
}

// PermissionRuleConfig 单条权限规则的 yaml 表达。
//   - Tool    ：针对哪个工具, "" 或 "*" 表示任意工具
//   - Behavior：allow / deny / ask
//   - Path    ：可选，匹配 filename / path / file 参数
//   - Content ：可选，匹配 command / content / prompt 参数
type PermissionRuleConfig struct {
	Tool     string `mapstructure:"tool"`
	Behavior string `mapstructure:"behavior"`
	Path     string `mapstructure:"path"`
	Content  string `mapstructure:"content"`
}

// 全局配置变量
var (
	globalConfig *Config
	configOnce   sync.Once
)

// InitConfig 初始化配置文件，默认路径 ./config
func InitConfig() {
	InitConfigWithDir("")
}

// InitConfigWithDir 初始化配置文件，可指定配置目录路径。
func InitConfigWithDir(configDir string) {
	configOnce.Do(func() {
		// 配置文件名称
		viper.SetConfigName("config")
		// 配置文件类型
		viper.SetConfigType("yaml")
		// memory 自动抽取默认开启：旧配置文件缺少该字段时仍保持 per-turn 行为
		viper.SetDefault("memory.autoExtractOnTurn", true)
		// 配置文件路径
		if configDir != "" {
			viper.AddConfigPath(configDir)
		} else {
			viper.AddConfigPath("./config")
		}
		// 查找配置文件并读取
		err := viper.ReadInConfig()
		if err != nil {
			log.Fatalf("Fatal error config file: %s \n", err)
		}

		// 将配置解析到结构体 `globalConfig` 并保存到全局变量
		globalConfig = &Config{}
		if err := viper.Unmarshal(globalConfig); err != nil {
			log.Fatalf("Fatal error unmarshaling config: %s \n", err)
		}
		// 支持在 config.yaml 写 api_key: "${OPENAI_API_KEY}"：真实密钥来自环境变量
		// 或 ~/.zoomclient/credentials.yaml，避免明文密钥随仓库/安装包扩散
		globalConfig.WebSearch.APIKey = model.ExpandSecret(globalConfig.WebSearch.APIKey)
	})
}

// GetConfig 获取全局配置实例
func GetConfig() *Config {
	if globalConfig == nil {
		log.Fatal("Config not initialized. Call InitConfig() first.")
	}
	return globalConfig
}

// GetConfigSafe 安全获取全局配置实例。
// 与 GetConfig 不同，配置未初始化时返回 nil 而不是直接崩溃，
func GetConfigSafe() *Config {
	return globalConfig
}
