import { useState, useEffect } from "preact/hooks";
import type { ModelPreset } from "../types";
import { testModel } from "../lib/api";
import { IconCheck, IconClose, IconSpark } from "../lib/icons";

interface Props {
  mode: "add" | "edit";
  initial?: ModelPreset;
  onSave: (preset: ModelPreset) => void;
  onClose: () => void;
}

// ModelDialog —— 添加 / 编辑模型预设的模态表单。
// 名称在编辑态时被锁定（它是更新别的字段的锚点），其余字段可自由修改，
// 底部提供"测试连通性"与"保存"两组动作。
export function ModelDialog({ mode, initial, onSave, onClose }: Props) {
  const [name, setName] = useState("");
  const [type, setType] = useState("openai");
  const [baseURL, setBaseURL] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [modelName, setModelName] = useState("");
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<{ ok: boolean; msg: string } | null>(null);

  useEffect(() => {
    if (initial) {
      setName(initial.name);
      setType(initial.type);
      setBaseURL(initial.base_url || "");
      // 明文密钥不回填到表单：输入框只显示"已保存 xxx"，用户不重新输入就不改密钥。
      // 后端列表接口只回传掩码，明文密钥不会出现在 DOM 里。
      setApiKey("");
      setModelName(initial.model_name);
    }
  }, [initial]);

  // 模型表单属于非阻塞模态：Esc 直接关闭，不提交未保存值。
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

  // maskedHint 说明已保存的密钥与"留空即保持不变"的语义，避免用户以为密钥丢了。
  const maskedHint =
    mode === "edit" && initial?.api_key_set
      ? `已保存 ${initial.api_key_masked || "****"}，留空则不修改`
      : "sk-...";

  const handleSave = () => {
    if (!name.trim()) return;
    onSave({
      name: name.trim(),
      type,
      base_url: baseURL.trim() || undefined,
      // 留空表示"沿用已保存的密钥"：undefined 在 JSON 里会被整个丢掉，
      // 后端收到空串后按名称取回旧密钥。
      api_key: apiKey.trim() || undefined,
      model_name: modelName.trim() || name.trim(),
    });
  };

  const handleTest = async () => {
    setTesting(true);
    setTestResult(null);
    try {
      const result = await testModel({
        // 编辑已有模型时不回传明文密钥：把模型名交给后端，由后端回填已保存的密钥
        name: mode === "edit" && initial ? initial.name : "_test_",
        type,
        base_url: baseURL.trim() || undefined,
        api_key: apiKey.trim() || undefined,
        model_name: modelName.trim() || "_test_",
      });
      setTestResult({
        ok: result.status === "ok",
        msg: result.message,
      });
    } catch (err) {
      setTestResult({ ok: false, msg: String(err) });
    } finally {
      setTesting(false);
    }
  };

  const title = mode === "add" ? "添加模型" : "编辑模型";

  return (
    <div class="modal-overlay" onClick={onClose}>
      <div class="model-dialog" onClick={(e) => e.stopPropagation()}>
        <div class="model-dialog__header">
          <h3>{title}</h3>
          <button class="model-dialog__close" onClick={onClose} aria-label="关闭">
            <IconClose size={14} />
          </button>
        </div>
        <div class="model-dialog__body">
          <label class="model-dialog__field">
            <span class="model-dialog__label">名称</span>
            <input
              value={name}
              onInput={(e) => setName((e.target as HTMLInputElement).value)}
              placeholder="展示名称"
              disabled={mode === "edit"}
            />
          </label>
          <label class="model-dialog__field">
            <span class="model-dialog__label">类型</span>
            <select value={type} onChange={(e) => setType((e.target as HTMLSelectElement).value)}>
              <option value="openai">OpenAI</option>
              <option value="ollama">Ollama</option>
              <option value="anthropic">Anthropic</option>
              <option value="gemini">Gemini</option>
            </select>
          </label>
          {type !== "ollama" && (
            <label class="model-dialog__field">
              <span class="model-dialog__label">Base URL</span>
              <input
                value={baseURL}
                onInput={(e) => setBaseURL((e.target as HTMLInputElement).value)}
                placeholder={type === "openai" ? "https://api.openai.com" : ""}
              />
            </label>
          )}
          {(type === "anthropic" || type === "gemini" || type === "openai") && (
            <label class="model-dialog__field">
              <span class="model-dialog__label">API Key</span>
              <input
                type="password"
                value={apiKey}
                onInput={(e) => setApiKey((e.target as HTMLInputElement).value)}
                placeholder={maskedHint}
              />
            </label>
          )}
          <label class="model-dialog__field">
            <span class="model-dialog__label">模型名</span>
            <input
              value={modelName}
              onInput={(e) => setModelName((e.target as HTMLInputElement).value)}
              placeholder={name || "例如 gpt-4o"}
            />
          </label>

          {testResult && (
            <div class={`model-dialog__test-result ${testResult.ok ? "test-ok" : "test-fail"}`}>
              {testResult.ok ? <IconCheck size={14} /> : <IconClose size={14} />}
              <span>{testResult.msg}</span>
            </div>
          )}
        </div>
        <div class="model-dialog__footer">
          <button class="btn btn--ghost" onClick={handleTest} disabled={testing}>
            <IconSpark size={14} /> {testing ? "测试中…" : "测试"}
          </button>
          <div class="model-dialog__footer-right">
            <button class="btn btn--ghost" onClick={onClose}>取消</button>
            <button class="btn btn--primary" onClick={handleSave} disabled={!name.trim()}>
              保存
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
