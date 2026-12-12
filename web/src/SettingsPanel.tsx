import { useCallback, useEffect, useState } from "react";
import { KeyRound, Lock, Pencil, Plus, RefreshCw, Trash2, X } from "lucide-react";
import type {
  AgentProfile,
  Board,
  DeployTarget,
  DeployTargetType,
  Skill,
  SkillLibrary,
  SofaAPI,
  VaultInitResult,
  VaultStatus,
} from "./types";

interface SettingsPanelProps {
  api: SofaAPI;
  board: Board | null;
  vaultStatus: VaultStatus | null;
  onRefreshBoard: () => Promise<void>;
  onRefreshVaultStatus: () => Promise<void>;
  theme?: "dark" | "light";
  onThemeChange?: (theme: "dark" | "light") => void;
}

type SettingsTab = "profiles" | "columns" | "targets" | "manager" | "vault";

export function SettingsPanel({
  api,
  board,
  vaultStatus,
  onRefreshBoard,
  onRefreshVaultStatus,
}: SettingsPanelProps) {
  const [tab, setTab] = useState<SettingsTab>("profiles");
  const [error, setError] = useState<string | null>(null);

  const [profiles, setProfiles] = useState<AgentProfile[]>([]);
  const [targets, setTargets] = useState<DeployTarget[]>([]);
  const [libraries, setLibraries] = useState<SkillLibrary[]>([]);
  const [skills, setSkills] = useState<Skill[]>([]);
  const [secrets, setSecrets] = useState<string[]>([]);
  const [ollamaModels, setOllamaModels] = useState<string[]>([]);

  // Vault state
  const [initResult, setInitResult] = useState<VaultInitResult | null>(null);
  const [unsealKey, setUnsealKey] = useState("");
  const [vaultToken, setVaultToken] = useState("");
  const [secretName, setSecretName] = useState("");
  const [secretValue, setSecretValue] = useState("");

  // Skill library form
  const [libLabel, setLibLabel] = useState("");
  const [libPath, setLibPath] = useState("");

  // Agent Profile form
  const [editingProfileId, setEditingProfileId] = useState<string | null>(null);
  const [profName, setProfName] = useState("");
  const [provider, setProvider] = useState("");
  const [model, setModel] = useState("");
  const [baseUrl, setBaseUrl] = useState("");
  const [apiKeySecret, setApiKeySecret] = useState("");
  const [thinkingLevel, setThinkingLevel] = useState("");
  const [tokenBudget, setTokenBudget] = useState(0);
  const [systemPrompt, setSystemPrompt] = useState("");
  const [selectedSkills, setSelectedSkills] = useState<string[]>([]);
  const [skillFilter, setSkillFilter] = useState("");
  const [customSkillPath, setCustomSkillPath] = useState("");
  const [allowedSecrets, setAllowedSecrets] = useState<string[]>([]);

  // Deploy Target form
  const [editingTargetId, setEditingTargetId] = useState<string | null>(null);
  const [targetName, setTargetName] = useState("");
  const [targetType, setTargetType] = useState<DeployTargetType>("ssh");
  const [targetHost, setTargetHost] = useState("");
  const [targetUser, setTargetUser] = useState("");
  const [targetConfig, setTargetConfig] = useState("{}");
  const [targetInstructions, setTargetInstructions] = useState("");
  const [targetConfirm, setTargetConfirm] = useState(true);
  const [targetDefaultRepository, setTargetDefaultRepository] = useState("");
  const [targetSecrets, setTargetSecrets] = useState<string[]>([]);

  // Factory Manager config form
  const [mgrEnabled, setMgrEnabled] = useState(false);
  const [mgrProfileId, setMgrProfileId] = useState("");
  const [mgrIntervalSeconds, setMgrIntervalSeconds] = useState(1800);
  const [mgrCheckOnDone, setMgrCheckOnDone] = useState(true);
  const [mgrSystemPrompt, setMgrSystemPrompt] = useState("");
  const [mgrSavedMsg, setMgrSavedMsg] = useState<string | null>(null);

  const loadAll = useCallback(async () => {
    try {
      const [profs, dts, libs, sks] = await Promise.all([
        api.listAgentProfiles(),
        api.listDeployTargets(),
        api.listSkillLibraries(),
        api.listSkills(),
      ]);
      setProfiles(profs);
      setTargets(dts);
      setLibraries(libs);
      setSkills(sks);
      if (api.getFactoryManager) {
        try {
          const mgr = await api.getFactoryManager();
          setMgrEnabled(mgr.config.enabled);
          setMgrProfileId(mgr.config.agent_profile_id ?? "");
          setMgrIntervalSeconds(mgr.config.interval_seconds);
          setMgrCheckOnDone(mgr.config.check_on_done);
          setMgrSystemPrompt(mgr.config.system_prompt ?? "");
        } catch {
          // Ignore if Factory Manager endpoint unavailable
        }
      }
      if (vaultStatus?.initialized && !vaultStatus.sealed && vaultStatus.authenticated) {
        const secs = await api.listSecrets();
        setSecrets(secs);
      } else {
        setSecrets([]);
      }
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load settings");
    }
  }, [api, vaultStatus]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const toggleItem = (list: string[], value: string): string[] =>
    list.includes(value) ? list.filter((x) => x !== value) : [...list, value];

  const handleInitVault = async () => {
    try {
      const res = await api.initVault();
      setInitResult(res);
      setUnsealKey(res.unseal_key);
      setVaultToken(res.root_token);
      await onRefreshVaultStatus();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Vault init failed");
    }
  };

  const handleUnsealVault = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await api.unsealVault(unsealKey, vaultToken);
      setUnsealKey("");
      setVaultToken("");
      await onRefreshVaultStatus();
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Vault unseal failed");
    }
  };

  const handleSaveSecret = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await api.putSecret(secretName, secretValue);
      setSecretName("");
      setSecretValue("");
      setSecrets(await api.listSecrets());
    } catch (err) {
      setError(err instanceof Error ? err.message : "Save secret failed");
    }
  };

  const handleAddLibrary = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await api.createSkillLibrary(libLabel || libPath, libPath);
      setLibLabel("");
      setLibPath("");
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to add skill library");
    }
  };

  const handleDiscoverModels = async () => {
    try {
      const targetProvider = provider.trim().toLowerCase() || "ollama";
      const models =
        targetProvider === "ollama" || !api.discoverProviderModels
          ? await api.discoverOllamaModels(baseUrl || undefined)
          : await api.discoverProviderModels(targetProvider, baseUrl || undefined);
      setOllamaModels(models);
      if (models.length > 0 && !model) {
        setModel(models[0]);
      }
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Model discovery failed");
    }
  };

  const resetProfileForm = () => {
    setEditingProfileId(null);
    setProfName("");
    setProvider("");
    setModel("");
    setBaseUrl("");
    setApiKeySecret("");
    setThinkingLevel("");
    setTokenBudget(0);
    setSystemPrompt("");
    setSelectedSkills([]);
    setSkillFilter("");
    setCustomSkillPath("");
    setAllowedSecrets([]);
  };

  const handleAddCustomSkillPath = () => {
    const trimmed = customSkillPath.trim();
    if (!trimmed) return;
    setSelectedSkills((cur) => (cur.includes(trimmed) ? cur : [...cur, trimmed]));
    setCustomSkillPath("");
  };

  const skillLabel = (skillPath: string) => {
    const found = skills.find((s) => s.path === skillPath);
    if (found) return found.name;
    const parts = skillPath.replace(/\/+$/, "").split("/");
    return parts[parts.length - 1] || skillPath;
  };

  const startEditProfile = (p: AgentProfile) => {
    setEditingProfileId(p.id);
    setProfName(p.name);
    setProvider(p.provider);
    setModel(p.model);
    setBaseUrl(p.base_url ?? "");
    setApiKeySecret(p.api_key_secret_name ?? "");
    setThinkingLevel(p.thinking_level ?? "");
    setTokenBudget(p.token_budget ?? 0);
    setSystemPrompt(p.system_prompt ?? "");
    setSelectedSkills([...p.selected_skills]);
    setAllowedSecrets([...p.allowed_secrets]);
  };

  const handleSaveProfile = async (e: React.FormEvent) => {
    e.preventDefault();
    const payload = {
      name: profName,
      runner_type: "pi",
      provider,
      model,
      base_url: baseUrl,
      api_key_secret_name: apiKeySecret,
      thinking_level: thinkingLevel,
      token_budget: Number(tokenBudget) || 0,
      system_prompt: systemPrompt,
      selected_skills: selectedSkills,
      allowed_secrets: allowedSecrets,
    };
    try {
      if (editingProfileId) {
        await api.updateAgentProfile(editingProfileId, payload);
      } else {
        await api.createAgentProfile(payload);
      }
      resetProfileForm();
      await loadAll();
      await onRefreshBoard();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save profile");
    }
  };

  const resetTargetForm = () => {
    setEditingTargetId(null);
    setTargetName("");
    setTargetType("ssh");
    setTargetHost("");
    setTargetUser("");
    setTargetConfig("{}");
    setTargetInstructions("");
    setTargetConfirm(true);
    setTargetDefaultRepository("");
    setTargetSecrets([]);
  };

  const startEditTarget = (target: DeployTarget) => {
    setEditingTargetId(target.id);
    setTargetName(target.name);
    setTargetType(target.target_type);
    const config = { ...(target.config ?? {}) };
    setTargetHost(String(config.host ?? ""));
    setTargetUser(String(config.user ?? ""));
    delete config.host;
    delete config.user;
    setTargetConfig(JSON.stringify(config, null, 2));
    setTargetInstructions(target.instructions ?? "");
    setTargetConfirm(target.require_confirmation);
    setTargetDefaultRepository(target.default_repository ?? "");
    setTargetSecrets([...target.allowed_secrets]);
    setError(null);
  };

  const handleSaveTarget = async (e: React.FormEvent) => {
    e.preventDefault();
    let config: Record<string, unknown>;
    try {
      const parsed: unknown = JSON.parse(targetConfig);
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
        throw new Error("Target configuration must be a JSON object");
      }
      config = parsed as Record<string, unknown>;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Target configuration must be valid JSON");
      return;
    }

    const input = {
      name: targetName,
      target_type: targetType,
      config: {
        ...config,
        ...(targetHost.trim() ? { host: targetHost.trim() } : {}),
        ...(targetUser.trim() ? { user: targetUser.trim() } : {}),
      },
      instructions: targetInstructions,
      require_confirmation: targetConfirm,
      allowed_secrets: targetSecrets,
      default_repository: targetDefaultRepository,
    };
    try {
      if (editingTargetId) {
        await api.updateDeployTarget(editingTargetId, input);
      } else {
        await api.createDeployTarget(input);
      }
      resetTargetForm();
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save deploy target");
    }
  };

  const handleDeleteTarget = async (id: string) => {
    try {
      await api.deleteDeployTarget(id);
      if (editingTargetId === id) resetTargetForm();
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete deploy target");
    }
  };

  const handleSaveManagerConfig = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!api.updateFactoryManagerConfig) return;
    try {
      setMgrSavedMsg(null);
      await api.updateFactoryManagerConfig({
        enabled: mgrEnabled,
        agent_profile_id: mgrProfileId || undefined,
        clear_profile: !mgrProfileId,
        interval_seconds: mgrIntervalSeconds,
        check_on_done: mgrCheckOnDone,
        system_prompt: mgrSystemPrompt,
      });
      setMgrSavedMsg("Factory Manager configuration saved.");
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save Factory Manager config");
    }
  };

  const tabs: { key: SettingsTab; label: string }[] = [
    { key: "profiles", label: "Agent Profiles" },
    { key: "columns", label: "Columns" },
    { key: "targets", label: "Deploy Targets" },
    { key: "manager", label: "Factory Manager" },
    { key: "vault", label: "Vault" },
  ];

  return (
    <section aria-label="Settings" className="mx-auto max-w-5xl space-y-6">
      <div role="tablist" className="flex gap-2 border-b border-slate-800 pb-3">
        {tabs.map((t) => (
          <button
            key={t.key}
            role="tab"
            type="button"
            aria-selected={tab === t.key}
            onClick={() => setTab(t.key)}
            className={`rounded-lg px-3 py-1.5 text-sm font-medium transition ${
              tab === t.key
                ? "bg-indigo-600 text-white"
                : "bg-slate-900 text-slate-300 hover:bg-slate-800"
            }`}
          >
            {t.label}
          </button>
        ))}
      </div>

      {error && (
        <div className="rounded-lg border border-rose-500/40 bg-rose-950/50 px-4 py-2 text-sm text-rose-200">
          {error}
        </div>
      )}

      {tab === "profiles" && (
        <div className="space-y-6">
          <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-3">
            <h2 className="text-sm font-semibold text-white">Skill Libraries</h2>
            <form onSubmit={(e) => void handleAddLibrary(e)} className="flex flex-wrap gap-2">
              <input
                aria-label="Skill library label"
                value={libLabel}
                onChange={(e) => setLibLabel(e.target.value)}
                placeholder="Label (optional)"
                className="w-40 rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
              />
              <input
                aria-label="Skill library path"
                required
                value={libPath}
                onChange={(e) => setLibPath(e.target.value)}
                placeholder="/Users/thomaslamirault/.gemini/config/skills"
                className="flex-1 min-w-[260px] rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
              />
              <button
                type="submit"
                className="inline-flex items-center gap-1 rounded-lg bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
              >
                <Plus className="h-4 w-4" />
                Add Library
              </button>
            </form>
            {libraries.length > 0 && (
              <ul className="space-y-1 text-xs text-slate-300">
                {libraries.map((lib) => (
                  <li key={lib.id} className="flex items-center justify-between rounded bg-slate-950/80 px-3 py-1.5">
                    <span>
                      <strong>{lib.label}</strong> — <span className="text-slate-400">{lib.path}</span>
                    </span>
                    <button
                      type="button"
                      onClick={() => void api.deleteSkillLibrary(lib.id).then(loadAll)}
                      className="text-rose-400 hover:text-rose-300"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </div>

          <form
            onSubmit={(e) => void handleSaveProfile(e)}
            className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-3"
          >
            <div className="flex items-center justify-between">
              <h2 className="text-sm font-semibold text-white">
                {editingProfileId ? "Edit Agent Profile" : "New Agent Profile"}
              </h2>
              {editingProfileId && (
                <button
                  type="button"
                  onClick={resetProfileForm}
                  className="text-xs text-slate-400 hover:text-white"
                >
                  Cancel edit
                </button>
              )}
            </div>
            <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
              <div>
                <label htmlFor="prof-name" className="block text-xs text-slate-300">Profile Name</label>
                <input
                  id="prof-name"
                  required
                  value={profName}
                  onChange={(e) => setProfName(e.target.value)}
                  placeholder="Claude-Architect"
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                />
              </div>
              <div>
                <label htmlFor="prof-provider" className="block text-xs text-slate-300">Provider</label>
                <input
                  id="prof-provider"
                  required
                  list="provider-options-list"
                  value={provider}
                  onChange={(e) => setProvider(e.target.value)}
                  placeholder="github-copilot / ollama / anthropic / openai"
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                />
                <datalist id="provider-options-list">
                  <option value="github-copilot" />
                  <option value="ollama" />
                  <option value="openai-codex" />
                  <option value="anthropic" />
                  <option value="openai" />
                  <option value="google" />
                </datalist>
              </div>
              <div>
                <label htmlFor="prof-model" className="block text-xs text-slate-300">Model</label>
                <div className="mt-1 flex gap-1.5">
                  <input
                    id="prof-model"
                    required
                    list="ollama-models-list"
                    value={model}
                    onChange={(e) => setModel(e.target.value)}
                    placeholder="claude-sonnet-4.6 / gpt-5.4 / qwen3-long:latest"
                    className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                  />
                  <datalist id="ollama-models-list">
                    {ollamaModels.map((m) => (
                      <option key={m} value={m} />
                    ))}
                  </datalist>
                  <button
                    type="button"
                    title="Discover available models for this provider"
                    onClick={() => void handleDiscoverModels()}
                    className="rounded-lg border border-slate-700 px-2 text-slate-300 hover:bg-slate-800"
                  >
                    <RefreshCw className="h-4 w-4" />
                  </button>
                </div>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 md:grid-cols-4">
              <div>
                <label htmlFor="prof-base-url" className="block text-xs text-slate-300">Base URL (Ollama)</label>
                <input
                  id="prof-base-url"
                  value={baseUrl}
                  onChange={(e) => setBaseUrl(e.target.value)}
                  placeholder="http://127.0.0.1:11434"
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                />
              </div>
              <div>
                <label htmlFor="prof-api-secret" className="block text-xs text-slate-300">API Key Secret</label>
                <select
                  id="prof-api-secret"
                  value={apiKeySecret}
                  onChange={(e) => setApiKeySecret(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                >
                  <option value="">None</option>
                  {secrets.map((sec) => (
                    <option key={sec} value={sec}>{sec}</option>
                  ))}
                </select>
              </div>
              <div>
                <label htmlFor="prof-thinking" className="block text-xs text-slate-300">Thinking Level</label>
                <select
                  id="prof-thinking"
                  value={thinkingLevel}
                  onChange={(e) => setThinkingLevel(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                >
                  <option value="">Default</option>
                  <option value="off">Off</option>
                  <option value="low">Low</option>
                  <option value="medium">Medium</option>
                  <option value="high">High</option>
                </select>
              </div>
              <div>
                <label htmlFor="prof-budget" className="block text-xs text-slate-300">Token Budget</label>
                <input
                  id="prof-budget"
                  type="number"
                  min={0}
                  value={tokenBudget}
                  onChange={(e) => setTokenBudget(Number(e.target.value))}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                />
              </div>
            </div>


            <div>
              <label htmlFor="prof-sysprompt" className="block text-xs text-slate-300">Additional System Prompt</label>
              <textarea
                id="prof-sysprompt"
                rows={2}
                value={systemPrompt}
                onChange={(e) => setSystemPrompt(e.target.value)}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
              />
            </div>

            <div className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/50 p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-xs font-medium text-slate-200">
                  Skills for this Agent Profile ({selectedSkills.length} selected)
                </span>
                {skills.length > 0 && (
                  <div className="flex items-center gap-2">
                    <input
                      aria-label="Filter skills"
                      value={skillFilter}
                      onChange={(e) => setSkillFilter(e.target.value)}
                      placeholder="Filter skills..."
                      className="w-40 rounded border border-slate-700 bg-slate-900 px-2 py-0.5 text-xs text-white"
                    />
                    <button
                      type="button"
                      onClick={() => setSelectedSkills(skills.map((s) => s.path))}
                      className="text-[11px] text-indigo-300 hover:text-indigo-200"
                    >
                      Select all
                    </button>
                    {selectedSkills.length > 0 && (
                      <button
                        type="button"
                        onClick={() => setSelectedSkills([])}
                        className="text-[11px] text-slate-400 hover:text-slate-200"
                      >
                        Clear
                      </button>
                    )}
                  </div>
                )}
              </div>

              {skills.length === 0 ? (
                <p className="text-xs text-slate-400">
                  No skills discovered from Skill Libraries yet. Add a Skill Library above (e.g.{" "}
                  <code>~/.gemini/config/skills</code>) to browse &amp; pick skills by role (PM, Dev, SRE), or add a skill directory path directly below.
                </p>
              ) : (
                <div className="grid max-h-56 grid-cols-1 gap-1.5 overflow-y-auto sm:grid-cols-2">
                  {skills
                    .filter((sk) => {
                      const q = skillFilter.trim().toLowerCase();
                      if (!q) return true;
                      return (
                        sk.name.toLowerCase().includes(q) ||
                        sk.description.toLowerCase().includes(q) ||
                        sk.path.toLowerCase().includes(q)
                      );
                    })
                    .map((sk) => (
                      <label
                        key={sk.path}
                        className={`flex items-start gap-2 rounded-lg border px-3 py-2 text-xs text-slate-200 cursor-pointer ${
                          selectedSkills.includes(sk.path)
                            ? "border-indigo-500/60 bg-indigo-950/30"
                            : "border-slate-800 bg-slate-950/70"
                        }`}
                      >
                        <input
                          type="checkbox"
                          checked={selectedSkills.includes(sk.path)}
                          onChange={() => setSelectedSkills((cur) => toggleItem(cur, sk.path))}
                          className="mt-0.5"
                        />
                        <span>
                          <strong>{sk.name}</strong>
                          {sk.description && <span className="block text-slate-400">{sk.description}</span>}
                        </span>
                      </label>
                    ))}
                </div>
              )}

              {selectedSkills.filter((p) => !skills.some((s) => s.path === p)).length > 0 && (
                <div className="flex flex-wrap gap-1.5 pt-1">
                  {selectedSkills
                    .filter((p) => !skills.some((s) => s.path === p))
                    .map((customPath) => (
                      <span
                        key={customPath}
                        className="inline-flex items-center gap-1 rounded border border-indigo-500/40 bg-indigo-500/15 px-2 py-0.5 font-mono text-[11px] text-indigo-200"
                      >
                        {customPath}
                        <button
                          type="button"
                          aria-label={`Remove skill ${customPath}`}
                          onClick={() => setSelectedSkills((cur) => cur.filter((x) => x !== customPath))}
                          className="text-indigo-300 hover:text-rose-300"
                        >
                          <X className="h-3 w-3" />
                        </button>
                      </span>
                    ))}
                </div>
              )}

              <div className="flex flex-wrap items-center gap-2 pt-1">
                <input
                  aria-label="Custom skill path"
                  value={customSkillPath}
                  onChange={(e) => setCustomSkillPath(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      handleAddCustomSkillPath();
                    }
                  }}
                  placeholder="Optional custom skill path (e.g. ~/skills/pm/prd)"
                  className="flex-1 min-w-[220px] rounded border border-slate-700 bg-slate-900 px-2.5 py-1 text-xs font-mono text-white"
                />
                <button
                  type="button"
                  onClick={handleAddCustomSkillPath}
                  className="rounded border border-slate-700 bg-slate-800 px-2.5 py-1 text-xs text-slate-200 hover:border-indigo-400 hover:text-white"
                >
                  Add Skill Path
                </button>
              </div>
            </div>

            {secrets.length > 0 && (
              <div>
                <span className="block text-xs font-medium text-slate-300 mb-1">Allowed Vault Secrets</span>
                <div className="flex flex-wrap gap-2">
                  {secrets.map((sec) => (
                    <label
                      key={sec}
                      className="inline-flex items-center gap-1.5 rounded-lg border border-slate-800 bg-slate-950/70 px-2.5 py-1 text-xs text-slate-200"
                    >
                      <input
                        type="checkbox"
                        checked={allowedSecrets.includes(sec)}
                        onChange={() => setAllowedSecrets((cur) => toggleItem(cur, sec))}
                      />
                      {sec}
                    </label>
                  ))}
                </div>
              </div>
            )}

            <div className="flex items-center gap-2">
              <button
                type="submit"
                className="rounded-lg bg-indigo-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
              >
                {editingProfileId ? "Update Profile" : "Create Profile"}
              </button>
              {editingProfileId && (
                <button
                  type="button"
                  onClick={resetProfileForm}
                  className="rounded-lg border border-slate-700 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
                >
                  Cancel
                </button>
              )}
            </div>
          </form>

          <div className="space-y-2">
            {profiles.map((p) => {
              return (
              <div
                key={p.id}
                className="flex items-center justify-between rounded-xl border border-slate-800 bg-slate-900/60 px-4 py-3"
              >
                <div className="space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <p className="text-sm font-semibold text-white">{p.name}</p>
                  </div>
                  <p className="text-xs text-slate-400">
                    {p.provider} / {p.model} · {p.selected_skills.length} skills · {p.allowed_secrets.length} secrets
                  </p>
                  {p.selected_skills.length > 0 && (
                    <div className="flex flex-wrap gap-1 pt-0.5">
                      {p.selected_skills.map((skPath) => (
                        <span
                          key={skPath}
                          title={skPath}
                          className="rounded bg-indigo-500/15 px-1.5 py-0.5 font-mono text-[11px] text-indigo-300"
                        >
                          {skillLabel(skPath)}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    aria-label={`Edit profile ${p.name}`}
                    onClick={() => startEditProfile(p)}
                    className="rounded border border-slate-700 p-1.5 text-slate-300 hover:border-indigo-400 hover:text-white"
                  >
                    <Pencil className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    aria-label={`Delete profile ${p.name}`}
                    onClick={() => {
                      if (editingProfileId === p.id) resetProfileForm();
                      void api.deleteAgentProfile(p.id).then(async () => {
                        await loadAll();
                        await onRefreshBoard();
                      });
                    }}
                    className="rounded border border-slate-700 p-1.5 text-rose-400 hover:border-rose-500/50 hover:text-rose-300"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
              );
            })}
          </div>
        </div>
      )}

      {tab === "columns" && (
        <div className="space-y-3">
          {(board?.columns ?? []).map((col) => (
            <div
              key={col.id}
              className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-2"
            >
              <div className="flex flex-wrap items-center justify-between gap-3">
                <h3 className="text-sm font-semibold text-white">{col.name}</h3>
                <div className="flex flex-wrap items-center gap-3">
                  <label className="text-xs text-slate-300">
                    {col.name} Agent Profile
                    <select
                      aria-label={`${col.name} Agent Profile`}
                      value={col.agent_profile_id ?? ""}
                      onChange={(e) => {
                        const val = e.target.value;
                        void api
                          .updateColumn(col.id, val ? { agent_profile_id: val } : { clear_profile: true })
                          .then(onRefreshBoard);
                      }}
                      className="ml-2 rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1 text-xs text-white"
                    >
                      <option value="">Unassigned</option>
                      {profiles.map((p) => (
                        <option key={p.id} value={p.id}>{p.name}</option>
                      ))}
                    </select>
                  </label>
                  <label className="text-xs text-slate-300">
                    Concurrency
                    <input
                      type="number"
                      min={1}
                      defaultValue={col.max_concurrency}
                      onBlur={(e) =>
                        void api
                          .updateColumn(col.id, { max_concurrency: Number(e.target.value) || 1 })
                          .then(onRefreshBoard)
                      }
                      className="ml-2 w-16 rounded-lg border border-slate-700 bg-slate-950 px-2 py-1 text-xs text-white"
                    />
                  </label>
                  <label className="text-xs text-slate-300">
                    Timeout (s)
                    <input
                      type="number"
                      min={30}
                      defaultValue={col.timeout_seconds}
                      onBlur={(e) =>
                        void api
                          .updateColumn(col.id, { timeout_seconds: Number(e.target.value) || 1800 })
                          .then(onRefreshBoard)
                      }
                      className="ml-2 w-20 rounded-lg border border-slate-700 bg-slate-950 px-2 py-1 text-xs text-white"
                    />
                  </label>
                </div>
              </div>
              <textarea
                aria-label={`${col.name} Stage Prompt`}
                rows={2}
                defaultValue={col.stage_prompt}
                placeholder={`Stage instructions for ${col.name}...`}
                onBlur={(e) =>
                  void api.updateColumn(col.id, { stage_prompt: e.target.value }).then(onRefreshBoard)
                }
                className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-xs text-white"
              />
            </div>
          ))}
        </div>
      )}

      {tab === "targets" && (
        <div className="space-y-6">
          <form
            onSubmit={(e) => void handleSaveTarget(e)}
            className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-3"
          >
            <div className="flex items-center justify-between">
              <h2 className="text-sm font-semibold text-white">
                {editingTargetId ? "Edit Deploy Target" : "New Deploy Target"}
              </h2>
              {editingTargetId && (
                <button
                  type="button"
                  onClick={resetTargetForm}
                  className="text-xs text-slate-400 hover:text-white"
                >
                  Cancel edit
                </button>
              )}
            </div>
            <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
              <div>
                <label htmlFor="dt-name" className="block text-xs text-slate-300">Target Name</label>
                <input
                  id="dt-name"
                  required
                  value={targetName}
                  onChange={(e) => setTargetName(e.target.value)}
                  placeholder="prod-lightsail"
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                />
              </div>
              <div>
                <label htmlFor="dt-type" className="block text-xs text-slate-300">Target Type</label>
                <select
                  id="dt-type"
                  value={targetType}
                  onChange={(e) => setTargetType(e.target.value as DeployTargetType)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                >
                  <option value="ssh">SSH VM</option>
                  <option value="lightsail">AWS Lightsail</option>
                  <option value="docker-host">Docker Host</option>
                  <option value="custom">Custom</option>
                </select>
              </div>
            </div>
            <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
              <div>
                <label htmlFor="dt-host" className="block text-xs text-slate-300">Host</label>
                <input
                  id="dt-host"
                  value={targetHost}
                  onChange={(e) => setTargetHost(e.target.value)}
                  placeholder="10.0.0.5"
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                />
              </div>
              <div>
                <label htmlFor="dt-user" className="block text-xs text-slate-300">User</label>
                <input
                  id="dt-user"
                  value={targetUser}
                  onChange={(e) => setTargetUser(e.target.value)}
                  placeholder="ubuntu"
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                />
              </div>
            </div>
            <div>
              <label htmlFor="dt-config" className="block text-xs text-slate-300">
                Additional Target Configuration (JSON)
              </label>
              <textarea
                id="dt-config"
                required
                rows={3}
                value={targetConfig}
                onChange={(e) => setTargetConfig(e.target.value)}
                placeholder={'{ "region": "eu-west-3" }'}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 font-mono text-xs text-white"
              />
            </div>
            <div>
              <label htmlFor="dt-default-repo" className="block text-xs text-slate-300">
                Default Repository
              </label>
              <input
                id="dt-default-repo"
                value={targetDefaultRepository}
                onChange={(e) => setTargetDefaultRepository(e.target.value)}
                placeholder="https://github.com/owner/repository"
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
              />
            </div>
            <div>
              <label htmlFor="dt-instructions" className="block text-xs text-slate-300">
                Build &amp; Deploy Instructions
              </label>
              <textarea
                id="dt-instructions"
                rows={2}
                value={targetInstructions}
                onChange={(e) => setTargetInstructions(e.target.value)}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
              />
            </div>
            {secrets.length > 0 && (
              <div>
                <span className="block text-xs font-medium text-slate-300 mb-1">Allowed Vault Secrets</span>
                <div className="flex flex-wrap gap-2">
                  {secrets.map((sec) => (
                    <label
                      key={sec}
                      className="inline-flex items-center gap-1.5 rounded-lg border border-slate-800 bg-slate-950/70 px-2.5 py-1 text-xs text-slate-200"
                    >
                      <input
                        type="checkbox"
                        checked={targetSecrets.includes(sec)}
                        onChange={() => setTargetSecrets((cur) => toggleItem(cur, sec))}
                      />
                      {sec}
                    </label>
                  ))}
                </div>
              </div>
            )}
            <div className="flex flex-wrap items-center justify-between gap-3">
              <label className="inline-flex items-center gap-2 text-xs text-slate-300">
                <input
                  type="checkbox"
                  checked={targetConfirm}
                  onChange={(e) => setTargetConfirm(e.target.checked)}
                />
                Require human confirmation before deploy
              </label>
              <button
                type="submit"
                className="rounded-lg bg-indigo-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
              >
                {editingTargetId ? "Update Target" : "Create Target"}
              </button>
            </div>
          </form>

          <div className="space-y-2">
            {targets.map((target) => (
              <div
                key={target.id}
                className="flex items-center justify-between rounded-xl border border-slate-800 bg-slate-900/60 px-4 py-3"
              >
                <div>
                  <p className="text-sm font-semibold text-white">{target.name}</p>
                  <p className="text-xs text-slate-400">
                    {target.target_type} · {target.require_confirmation ? "confirmation required" : "auto-confirm"}
                  </p>
                </div>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    aria-label={`Edit Deploy Target ${target.name}`}
                    onClick={() => startEditTarget(target)}
                    className="rounded border border-slate-700 p-1.5 text-slate-300 hover:border-indigo-400 hover:text-white"
                  >
                    <Pencil className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    aria-label={`Delete Deploy Target ${target.name}`}
                    onClick={() => void handleDeleteTarget(target.id)}
                    className="rounded border border-slate-700 p-1.5 text-rose-400 hover:border-rose-500/50 hover:text-rose-300"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            ))}
            {targets.length === 0 && (
              <p className="text-sm text-slate-400">No Deploy Targets configured yet.</p>
            )}
          </div>
        </div>
      )}

      {tab === "manager" && (
        <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-4">
          <div>
            <h2 className="text-sm font-semibold text-white">Factory Manager</h2>
            <p className="mt-1 text-xs text-slate-400">
              Board-wide consistency supervisor across all Projects, Repositories, Tickets, Git branches/worktrees, and Temporal workflows. Without an Agent Profile, deterministic Go checks still run at zero token cost.
            </p>
          </div>
          {mgrSavedMsg && (
            <div className="rounded-lg border border-emerald-500/40 bg-emerald-950/40 px-3 py-2 text-xs text-emerald-200">
              {mgrSavedMsg}
            </div>
          )}
          <form onSubmit={(e) => void handleSaveManagerConfig(e)} className="space-y-4">
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
              <div>
                <label htmlFor="mgr-profile" className="block text-xs text-slate-300">
                  Assigned Agent Profile
                </label>
                <select
                  id="mgr-profile"
                  value={mgrProfileId}
                  onChange={(e) => setMgrProfileId(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                >
                  <option value="">None (Go deterministic audit only)</option>
                  {profiles.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name} ({p.provider}/{p.model})
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label htmlFor="mgr-interval" className="block text-xs text-slate-300">
                  Periodic Check Interval
                </label>
                <select
                  id="mgr-interval"
                  value={mgrIntervalSeconds}
                  onChange={(e) => setMgrIntervalSeconds(Number(e.target.value))}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                >
                  <option value={0}>Off (Manual / Done only)</option>
                  <option value={300}>Every 5 minutes</option>
                  <option value={900}>Every 15 minutes</option>
                  <option value={1800}>Every 30 minutes</option>
                  <option value={3600}>Every 1 hour</option>
                  <option value={21600}>Every 6 hours</option>
                </select>
              </div>
            </div>

            <div className="flex flex-wrap gap-6 text-xs text-slate-200">
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={mgrEnabled}
                  onChange={(e) => setMgrEnabled(e.target.checked)}
                />
                Enable scheduled periodic checks
              </label>
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={mgrCheckOnDone}
                  onChange={(e) => setMgrCheckOnDone(e.target.checked)}
                />
                Automatically verify branches, Git, DB & Temporal when a Ticket enters Done
              </label>
            </div>

            <div>
              <label htmlFor="mgr-prompt" className="block text-xs text-slate-300">
                Additional Audit Instructions (System Prompt)
              </label>
              <textarea
                id="mgr-prompt"
                rows={4}
                value={mgrSystemPrompt}
                onChange={(e) => setMgrSystemPrompt(e.target.value)}
                placeholder="Optional custom consistency rules (e.g. specific naming conventions, duplicate heuristics, or project priorities)..."
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-white placeholder:text-slate-500"
              />
            </div>

            <button
              type="submit"
              className="rounded-lg bg-indigo-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
            >
              Save Factory Manager Settings
            </button>
          </form>
        </div>
      )}

      {tab === "vault" && (
        <div className="space-y-6">
          <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-3">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2">
                <Lock className="h-4 w-4 text-indigo-400" />
                <h2 className="text-sm font-semibold text-white">OpenBao Vault</h2>
              </div>
              <span className="text-xs text-slate-400">
                {!vaultStatus?.initialized
                  ? "Uninitialized"
                  : vaultStatus.sealed
                    ? "Sealed"
                    : vaultStatus.authenticated
                      ? "Unlocked"
                      : "Token Required"}
              </span>
            </div>

            {!vaultStatus?.initialized && (
              <button
                type="button"
                onClick={() => void handleInitVault()}
                className="rounded-lg bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
              >
                Initialize Vault (Shamir 1-Key)
              </button>
            )}

            {initResult && (
              <div className="rounded-lg border border-amber-500/40 bg-amber-950/40 p-3 text-xs text-amber-200 space-y-1">
                <p className="font-semibold">Save these Vault keys now (shown once):</p>
                <p>Unseal Key: <code className="select-all">{initResult.unseal_key}</code></p>
                <p>Root Token: <code className="select-all">{initResult.root_token}</code></p>
              </div>
            )}

            {(!vaultStatus || vaultStatus.sealed || !vaultStatus.authenticated) && (
              <form onSubmit={(e) => void handleUnsealVault(e)} className="grid grid-cols-1 gap-3 md:grid-cols-3">
                <div>
                  <label htmlFor="vault-unseal-key" className="block text-xs text-slate-300">Unseal Key</label>
                  <input
                    id="vault-unseal-key"
                    type="password"
                    value={unsealKey}
                    onChange={(e) => setUnsealKey(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                  />
                </div>
                <div>
                  <label htmlFor="vault-token" className="block text-xs text-slate-300">Vault Token</label>
                  <input
                    id="vault-token"
                    type="password"
                    value={vaultToken}
                    onChange={(e) => setVaultToken(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                  />
                </div>
                <div className="flex items-end">
                  <button
                    type="submit"
                    className="w-full rounded-lg bg-indigo-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
                  >
                    Unseal Vault
                  </button>
                </div>
              </form>
            )}
          </div>

          {vaultStatus?.initialized && !vaultStatus.sealed && vaultStatus.authenticated && (
            <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-4">
              <h3 className="text-sm font-semibold text-white">Secrets (KV v2)</h3>
              <form onSubmit={(e) => void handleSaveSecret(e)} className="grid grid-cols-1 gap-3 md:grid-cols-3">
                <div>
                  <label htmlFor="secret-name" className="block text-xs text-slate-300">Secret Name</label>
                  <input
                    id="secret-name"
                    required
                    value={secretName}
                    onChange={(e) => setSecretName(e.target.value)}
                    placeholder="anthropic-api-key"
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                  />
                </div>
                <div>
                  <label htmlFor="secret-value" className="block text-xs text-slate-300">Secret Value</label>
                  <input
                    id="secret-value"
                    type="password"
                    required
                    value={secretValue}
                    onChange={(e) => setSecretValue(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                  />
                </div>
                <div className="flex items-end">
                  <button
                    type="submit"
                    className="w-full rounded-lg bg-indigo-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
                  >
                    Save Secret
                  </button>
                </div>
              </form>

              <ul className="space-y-1.5">
                {secrets.map((sec) => (
                  <li
                    key={sec}
                    className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/70 px-3 py-2 text-sm text-slate-200"
                  >
                    <span className="inline-flex items-center gap-2">
                      <KeyRound className="h-3.5 w-3.5 text-indigo-400" />
                      {sec}
                    </span>
                    <button
                      type="button"
                      onClick={() => void api.deleteSecret(sec).then(loadAll)}
                      className="text-rose-400 hover:text-rose-300"
                    >
                      <Trash2 className="h-4 w-4" />
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
