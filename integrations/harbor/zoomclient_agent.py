"""ZoomClient 的 Harbor Installed agent 适配器。

把预编译的 ZoomClient Linux 二进制安装进任务容器，用非交互单发模式
（``zoomclient -prompt ...``）执行 Harbor 下发的任务指令。

先在本机运行 build_linux.sh 交叉编译，产物放到
assets/zoomclient-linux-amd64。容器内无需 Go 工具链。

通过 --ae 注入环境变量（如 DEEPSEEK_API_KEY），
configure() 生成引用该变量的 config/models.yaml。
"""

from __future__ import annotations

import shlex
from pathlib import Path

from harbor.agents.installed.base import BaseInstalledAgent, with_prompt_template
from harbor.environments.base import BaseEnvironment
from harbor.models.agent.context import AgentContext

# 预编译 Linux 二进制（由 build_linux.sh 生成）。
_BINARY_PATH = Path(__file__).parent / "assets" / "zoomclient-linux-amd64"
_BINARY_DEST = "/usr/local/bin/zoomclient"
_CONFIG_DIR = "/opt/zoomclient/config"
# 容器内任务工作目录，与 run() 传给 -workdir 的值保持一致。
_WORK_DIR = "/app"

# 各 provider 的 (API key 环境变量, 默认 base_url)。type 统一用 openai 兼容协议。
_PROVIDERS: dict[str, tuple[str, str]] = {
    "deepseek": ("DEEPSEEK_API_KEY", "https://api.deepseek.com/v1"),
    "openai": ("OPENAI_API_KEY", "https://api.openai.com/v1"),
}


def _provider_of(model_name: str | None) -> str:
    """从 'provider/model' 形式的模型名中取 provider，缺省 deepseek。"""
    if model_name and "/" in model_name:
        return model_name.split("/", 1)[0].strip().lower()
    return "deepseek"


def _model_id(model_name: str | None) -> str:
    if model_name and "/" in model_name:
        return model_name.split("/", 1)[1]
    # DeepSeek 官方合法模型名为 deepseek-flash / deepseek-v4-pro。
    return model_name or "deepseek-flash"


def _render_models_yaml(model_name: str | None) -> str:
    """生成 models.yaml：api_key 以 ${ENV} 引用，避免密钥落明文。"""
    provider = _provider_of(model_name)
    key_env, base_url = _PROVIDERS.get(provider, (f"{provider.upper()}_API_KEY", ""))
    base_url_line = f"    base_url: {base_url}\n" if base_url else ""
    return (
        "models:\n"
        "  - name: zoomclient\n"
        "    type: openai\n"
        f"{base_url_line}"
        f"    api_key: ${{{key_env}}}\n"
        f"    model_name: {_model_id(model_name)}\n"
        f"    provider_id: {provider}\n"
    )


def _render_config_yaml(work_dir: str) -> str:
    """生成 ZoomClient 主配置的最小可用版本。

    - permission：非交互 + root，避免 CLI 的 StdinAsker 在无人应答时阻塞；
    - memory.autoExtractOnTurn：评测场景显式关闭，避免每轮额外调 LLM 抽取记忆，
      既污染 token 统计也拖慢评测；
    - 可写目录全部落到 work_dir 下，容器内以 root 运行无权限问题。
    """
    return (
        "agentloop:\n"
        "  maxTurns: 300\n"
        "  todoRoundsThreshold: 9\n"
        "  maxTools: 5\n"
        "  maxLLMRetries: 3\n"
        "tools:\n"
        "  defaultBashTimeout: 120\n"
        "permission:\n"
        "  mode: root\n"
        "  interactive: false\n"
        "memory:\n"
        f"  dir: {work_dir}/.memory\n"
        "  autoExtractOnTurn: false\n"
        "session:\n"
        f"  dir: {work_dir}/.sessions\n"
        "tasks:\n"
        f"  dir: {work_dir}/.tasks\n"
        "skills:\n"
        "  dirs: []\n"
        "compact:\n"
        "  persistThreshold: 65536\n"
        "  previewBytes: 4096\n"
        "  keepRecentToolResults: 10\n"
        f"  persistDir: {work_dir}/.task_outputs/tool-results\n"
    )


class ZoomClientAgent(BaseInstalledAgent):
    """ZoomClient Installed agent：容器内安装 CLI 并单发执行。"""

    @staticmethod
    def name() -> str:
        return "zoomclient"

    async def install(self, environment: BaseEnvironment) -> None:
        if not _BINARY_PATH.is_file():
            raise RuntimeError(
                f"未找到预编译二进制 {_BINARY_PATH}，请先运行 build_linux.sh 生成。"
            )
        await self.exec_as_root(environment, command="mkdir -p /usr/local/bin")
        await environment.upload_file(_BINARY_PATH, _BINARY_DEST)
        await self.exec_as_root(environment, command=f"chmod +x {_BINARY_DEST}")

    async def configure(self, environment: BaseEnvironment) -> None:
        """生成 config.yaml 与引用环境变量的 models.yaml，密钥不落明文。

        ZoomClient 启动时必须读到 <config-dir>/config.yaml，而仓库里的 config/config.yaml 被 .gitignore 排除、
        不会进入容器，因此这里显式生成一份最小可用配置。
        """
        await self.exec_as_root(environment, command=f"mkdir -p {_CONFIG_DIR}")
        await self._upload_config_text(
            environment,
            content=_render_models_yaml(self.model_name),
            remote_path=f"{_CONFIG_DIR}/models.yaml",
            filename="models.yaml",
        )
        await self._upload_config_text(
            environment,
            content=_render_config_yaml(_WORK_DIR),
            remote_path=f"{_CONFIG_DIR}/config.yaml",
            filename="config.yaml",
        )

    @with_prompt_template
    async def run(
        self,
        instruction: str,
        environment: BaseEnvironment,
        context: AgentContext,
    ) -> None:
        await self.exec_as_agent(environment, command=_build_command(instruction))


def _build_command(instruction: str) -> str:
    """构造 benchmark 单发命令；预算与 Harbor 的 8h agent timeout 对齐。"""
    return (
        f"{_BINARY_DEST} "
        f"-prompt {shlex.quote(instruction)} "
        "-m zoomclient "
        f"-config-dir {_CONFIG_DIR} "
        f"-workdir {_WORK_DIR} "
        "-permission root "
        "-benchmark "
        "-timeout 8h "
        "-max-turns 300"
    )
