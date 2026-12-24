"""ZoomClient Harbor 适配器的配置渲染单测。

"""

from __future__ import annotations

import re

import yaml

from integrations.harbor.zoomclient_agent import (
    _build_command,
    _model_id,
    _render_config_yaml,
    _render_models_yaml,
)


# ---------------------------------------------------------------- models.yaml


def test_models_yaml_deepseek_uses_env_ref() -> None:
    """deepseek 预设应带官方 base_url，且 api_key 以 ${ENV} 引用而非明文。"""
    data = yaml.safe_load(_render_models_yaml("deepseek/deepseek-flash"))
    preset = data["models"][0]

    assert preset["name"] == "zoomclient"
    assert preset["type"] == "openai"
    assert preset["base_url"] == "https://api.deepseek.com/v1"
    assert preset["api_key"] == "${DEEPSEEK_API_KEY}"
    assert preset["model_name"] == "deepseek-flash"
    assert preset["provider_id"] == "deepseek"


def test_models_yaml_openai_uses_openai_endpoint() -> None:
    data = yaml.safe_load(_render_models_yaml("openai/gpt-4o"))
    preset = data["models"][0]

    assert preset["base_url"] == "https://api.openai.com/v1"
    assert preset["api_key"] == "${OPENAI_API_KEY}"
    assert preset["model_name"] == "gpt-4o"


def test_models_yaml_unknown_provider_has_no_base_url() -> None:
    """未登记 provider 时不应写入空 base_url，避免覆盖客户端默认端点。"""
    data = yaml.safe_load(_render_models_yaml("acme/some-model"))
    preset = data["models"][0]

    assert "base_url" not in preset
    assert preset["api_key"] == "${ACME_API_KEY}"
    assert preset["provider_id"] == "acme"


def test_models_yaml_bare_model_name_defaults_to_deepseek() -> None:
    """不带 provider 前缀时回退 deepseek，模型名保持原样。"""
    data = yaml.safe_load(_render_models_yaml("deepseek-v4-pro"))
    preset = data["models"][0]

    assert preset["provider_id"] == "deepseek"
    assert preset["model_name"] == "deepseek-v4-pro"


def test_model_id_handles_none_and_empty() -> None:
    assert _model_id(None) == "deepseek-flash"
    assert _model_id("") == "deepseek-flash"
    assert _model_id("openai/gpt-4o") == "gpt-4o"


# ---------------------------------------------------------------- config.yaml


def test_config_yaml_parses_and_has_required_sections() -> None:
    """config.yaml 必须是合法 YAML，且包含 ZoomClient 启动必需的分节。"""
    data = yaml.safe_load(_render_config_yaml("/app"))

    for section in (
        "agentloop",
        "tools",
        "permission",
        "memory",
        "session",
        "tasks",
        "skills",
        "compact",
    ):
        assert section in data, f"缺少配置分节: {section}"


def test_config_yaml_permission_is_non_interactive_root() -> None:
    """非交互 root：否则 CLI 挂 StdinAsker，一次 ask 就会永久阻塞。"""
    data = yaml.safe_load(_render_config_yaml("/app"))

    assert data["permission"]["mode"] == "root"
    assert data["permission"]["interactive"] is False


def test_config_yaml_disables_memory_auto_extract() -> None:
    """评测场景显式关闭 per-turn 记忆抽取，避免额外 LLM 调用拖慢并污染统计。"""
    data = yaml.safe_load(_render_config_yaml("/app"))

    assert data["memory"]["autoExtractOnTurn"] is False


def test_config_yaml_writable_dirs_under_work_dir() -> None:
    """所有可写目录必须落在 work_dir 内，且不得是相对路径。"""
    data = yaml.safe_load(_render_config_yaml("/app"))

    dirs = [
        data["memory"]["dir"],
        data["session"]["dir"],
        data["tasks"]["dir"],
        data["compact"]["persistDir"],
    ]
    for path in dirs:
        assert path.startswith("/app/"), f"{path} 未落在 work_dir 下"
        assert not re.match(r"^\.?/", path) or path.startswith("/app/")


def test_config_yaml_numeric_defaults_match_eval_pipeline() -> None:
    """数值默认值应与 eval 单发链路的兜底一致，避免行为漂移。"""
    data = yaml.safe_load(_render_config_yaml("/app"))

    assert data["agentloop"]["maxTurns"] == 300
    assert data["agentloop"]["todoRoundsThreshold"] == 9
    assert data["agentloop"]["maxTools"] == 5
    assert data["tools"]["defaultBashTimeout"] == 120
    assert data["compact"]["persistThreshold"] == 65536
    assert data["compact"]["previewBytes"] == 4096
    assert data["compact"]["keepRecentToolResults"] == 10
    assert "contextLimit" not in data["compact"]


def test_config_yaml_skills_dirs_empty_list() -> None:
    """skills.dirs 显式为空列表，避免扫描容器内不存在的相对目录。"""
    data = yaml.safe_load(_render_config_yaml("/app"))

    assert data["skills"]["dirs"] == []


def test_config_yaml_work_dir_is_parameterized() -> None:
    """work_dir 必须参数化，不能硬编码，才能与 run() 的 -workdir 保持一致。"""
    data = yaml.safe_load(_render_config_yaml("/srv/task"))

    assert data["memory"]["dir"] == "/srv/task/.memory"
    assert data["session"]["dir"] == "/srv/task/.sessions"
    assert data["tasks"]["dir"] == "/srv/task/.tasks"
    assert data["compact"]["persistDir"] == "/srv/task/.task_outputs/tool-results"


def test_build_command_enables_benchmark_budget() -> None:
    """Harbor 任务应显式进入 benchmark，并与 8h/300 轮预算对齐。"""
    command = _build_command("do the task")

    assert "-benchmark" in command
    assert "-timeout 8h" in command
    assert "-max-turns 300" in command
    assert "-permission root" in command
