import { useCallback, useEffect, useState } from "react";
import { FolderKanban, GitBranch, KeyRound, Lock, Pencil, Plus, Trash2, X } from "lucide-react";
import type {
  AgentProfile,
  DeployTarget,
  Project,
  ProjectDeploymentConfig,
  SofaAPI,
  Stage,
  TransitionGate,
  TransitionGateMode,
  VaultStatus,
} from "./types";

interface ProjectsPanelProps {
  api: SofaAPI;
  vaultStatus: VaultStatus | null;
  onProjectsChanged: () => Promise<void>;
  onOpenSettings: () => void;
}

const GATE_BOUNDARIES: { from: Stage; to: Stage; label: string; defaultHint: string }[] = [
  {
    from: "design",
    to: "implement",
    label: "Design → Implement",
    defaultHint: "Default: design.md is complete with clear requirements and no blocking open questions",
  },
  {
    from: "implement",
    to: "test",
    label: "Implement → Test",
    defaultHint: "Default: implementation.md exists and addresses the design without unresolved errors",
  },
  {
    from: "test",
    to: "deploy",
    label: "Test → Deploy",
    defaultHint: "Default: all automated tests pass (0 failures) and functional coverage is satisfied",
  },
  {
    from: "deploy",
    to: "done",
    label: "Deploy → Done",
    defaultHint: "Default: deploy-report.md confirms clean deployment with no critical issues",
  },
];

const FALLBACK_STAGES: { value: Stage; label: string }[] = [
  { value: "draft", label: "Draft" },
  { value: "design", label: "Design" },
  { value: "implement", label: "Implement" },
  { value: "test", label: "Test" },
  { value: "deploy", label: "Deploy" },
];

function defaultGate(): TransitionGate {
  return {
    mode: "human",
    agent_profile_id: null,
    fallback_stage: "draft",
    confidence_threshold: 0.75,
    criteria: "",
    deploy_target_id: null,
  };
}

function buildGateMap(proj: Project): Record<string, TransitionGate> {
  const out: Record<string, TransitionGate> = {};
  for (const b of GATE_BOUNDARIES) {
    const existing = proj.transition_gates?.[b.from];
    out[b.from] = existing
      ? {
          mode: existing.mode || "human",
          agent_profile_id: existing.agent_profile_id ?? null,
          fallback_stage: existing.fallback_stage || "draft",
          confidence_threshold: existing.confidence_threshold || 0.75,
          criteria: existing.criteria ?? "",
          deploy_target_id: b.from === "test" ? existing.deploy_target_id ?? null : null,
        }
      : defaultGate();
  }
  return out;
}

export function ProjectsPanel({
  api,
  vaultStatus,
  onProjectsChanged,
  onOpenSettings,
}: ProjectsPanelProps) {
  const [projects, setProjects] = useState<Project[]>([]);
  const [agentProfiles, setAgentProfiles] = useState<AgentProfile[]>([]);
  const [deployTargets, setDeployTargets] = useState<DeployTarget[]>([]);
  const [secrets, setSecrets] = useState<string[]>([]);
  const [repositoriesRoot, setRepositoriesRoot] = useState("");
  const [settingsSaved, setSettingsSaved] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Create / Edit project form
  const [editingId, setEditingId] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [repository, setRepository] = useState("");
  const [description, setDescription] = useState("");
  const [deploymentEnabled, setDeploymentEnabled] = useState(false);
  const [deploymentType, setDeploymentType] = useState<ProjectDeploymentConfig["target_type"]>("ssh");
  const [deploymentHost, setDeploymentHost] = useState("");
  const [deploymentUser, setDeploymentUser] = useState("");
  const [deploymentConfigJSON, setDeploymentConfigJSON] = useState("{}");
  const [deploymentInstructions, setDeploymentInstructions] = useState("");
  const [deploymentSecrets, setDeploymentSecrets] = useState<string[]>([]);
  const [deploymentConfirmation, setDeploymentConfirmation] = useState(true);

  // Per-project variable draft inputs: projectId -> { name, value }
  const [varDrafts, setVarDrafts] = useState<Record<string, { name: string; value: string }>>({});
  // Per-project transition gate drafts: projectId -> stage -> TransitionGate
  const [gateDrafts, setGateDrafts] = useState<Record<string, Record<string, TransitionGate>>>({});
  const [gatesSavedId, setGatesSavedId] = useState<string | null>(null);

  const vaultUnlocked = Boolean(
    vaultStatus?.initialized && !vaultStatus.sealed && vaultStatus.authenticated,
  );

  const loadAll = useCallback(async () => {
    try {
      const [projs, cfg, profiles, targets] = await Promise.all([
        api.listProjects(),
        api.getSettings(),
        api.listAgentProfiles(),
        api.listDeployTargets(),
      ]);
      setProjects(projs);
      setAgentProfiles(profiles);
      setDeployTargets(targets);
      setRepositoriesRoot(cfg.repositories_root ?? "");
      if (vaultUnlocked) {
        setSecrets(await api.listSecrets());
      } else {
        setSecrets([]);
      }
      setGateDrafts((prev) => {
        const next: Record<string, Record<string, TransitionGate>> = {};
        for (const p of projs) {
          next[p.id] = prev[p.id] ?? buildGateMap(p);
        }
        return next;
      });
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load projects");
    }
  }, [api, vaultUnlocked]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const resetForm = () => {
    setEditingId(null);
    setName("");
    setRepository("");
    setDescription("");
    setDeploymentEnabled(false);
    setDeploymentType("ssh");
    setDeploymentHost("");
    setDeploymentUser("");
    setDeploymentConfigJSON("{}");
    setDeploymentInstructions("");
    setDeploymentSecrets([]);
    setDeploymentConfirmation(true);
  };

  const startEdit = (p: Project) => {
    setEditingId(p.id);
    setName(p.name);
    setRepository(p.repository);
    setDescription(p.description);
    const config = p.deployment_config;
    setDeploymentEnabled(Boolean(config));
    setDeploymentType(config?.target_type ?? "ssh");
    setDeploymentHost(String(config?.config.host ?? ""));
    setDeploymentUser(String(config?.config.user ?? ""));
    const extras = { ...(config?.config ?? {}) };
    delete extras.host;
    delete extras.user;
    setDeploymentConfigJSON(JSON.stringify(extras, null, 2));
    setDeploymentInstructions(config?.instructions ?? "");
    setDeploymentSecrets(config?.allowed_secrets ?? []);
    setDeploymentConfirmation(config?.require_confirmation ?? true);
  };

  const handleSaveRepositoriesRoot = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      const updated = await api.updateSettings({ repositories_root: repositoriesRoot });
      setRepositoriesRoot(updated.repositories_root);
      setSettingsSaved(true);
      setTimeout(() => setSettingsSaved(false), 2000);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save repositories root");
    }
  };

  const handleSubmitProject = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      let deployment_config: ProjectDeploymentConfig | undefined;
      if (deploymentEnabled) {
        let config: Record<string, unknown>;
        try {
          const parsed: unknown = JSON.parse(deploymentConfigJSON || "{}");
          if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
            setError("Connection config must be a JSON object.");
            return;
          }
          config = parsed as Record<string, unknown>;
        } catch {
          setError("Connection config must be valid JSON.");
          return;
        }
        if (deploymentHost.trim()) config.host = deploymentHost.trim();
        if (deploymentUser.trim()) config.user = deploymentUser.trim();
        deployment_config = {
          target_type: deploymentType,
          config,
          instructions: deploymentInstructions,
          allowed_secrets: deploymentSecrets,
          require_confirmation: deploymentConfirmation,
        };
      }
      if (editingId) {
        await api.updateProject(editingId, {
          name,
          repository,
          description,
          deployment_config,
          clear_deployment: !deploymentEnabled,
        });
      } else {
        await api.createProject({ name, repository, description, deployment_config });
      }
      resetForm();
      await loadAll();
      await onProjectsChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save project");
    }
  };

  const handleDeleteProject = async (id: string) => {
    try {
      await api.deleteProject(id);
      if (editingId === id) resetForm();
      await loadAll();
      await onProjectsChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete project");
    }
  };

  const getDraft = (projectId: string) => varDrafts[projectId] ?? { name: "", value: "" };

  const setDraft = (projectId: string, patch: Partial<{ name: string; value: string }>) => {
    setVarDrafts((prev) => ({
      ...prev,
      [projectId]: { ...(prev[projectId] ?? { name: "", value: "" }), ...patch },
    }));
  };

  const updateGateDraft = (projectId: string, stage: Stage, patch: Partial<TransitionGate>) => {
    setGateDrafts((prev) => {
      const projMap = prev[projectId] ?? {};
      const current = projMap[stage] ?? defaultGate();
      return {
        ...prev,
        [projectId]: {
          ...projMap,
          [stage]: { ...current, ...patch },
        },
      };
    });
  };

  const handleSaveGates = async (proj: Project) => {
    const draftMap = gateDrafts[proj.id] ?? buildGateMap(proj);
    const payload: Partial<Record<Stage, TransitionGate>> = {};
    for (const b of GATE_BOUNDARIES) {
      const g = draftMap[b.from] ?? defaultGate();
      if (g.mode === "agent_profile" && !g.agent_profile_id) {
        setError(`Select an Agent Profile for ${b.label} or switch mode to Human/Laya.`);
        return;
      }
      payload[b.from] = {
        mode: g.mode,
        agent_profile_id: g.mode === "agent_profile" ? g.agent_profile_id : null,
        fallback_stage: g.fallback_stage || "draft",
        confidence_threshold: Number(g.confidence_threshold) || 0.75,
        criteria: g.criteria ?? "",
        ...(b.from === "test" ? { deploy_target_id: g.deploy_target_id || null } : {}),
      };
    }
    try {
      const updated = await api.updateProject(proj.id, { transition_gates: payload });
      setProjects((prev) => prev.map((p) => (p.id === proj.id ? updated : p)));
      setGateDrafts((prev) => ({ ...prev, [proj.id]: buildGateMap(updated) }));
      setGatesSavedId(proj.id);
      setTimeout(() => setGatesSavedId((cur) => (cur === proj.id ? null : cur)), 2000);
      setError(null);
      await onProjectsChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save transition gates");
    }
  };

  const handleSaveVariable = async (e: React.FormEvent, projectId: string) => {
    e.preventDefault();
    const draft = getDraft(projectId);
    const varName = draft.name.trim();
    if (!varName || !draft.value) return;
    try {
      const updated = await api.putProjectVariable(projectId, varName, draft.value);
      setProjects((prev) => prev.map((p) => (p.id === projectId ? updated : p)));
      setDraft(projectId, { name: "", value: "" });
      setError(null);
      await onProjectsChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save variable in Vault");
    }
  };

  const handleDeleteVariable = async (projectId: string, varName: string) => {
    try {
      const updated = await api.deleteProjectVariable(projectId, varName);
      setProjects((prev) => prev.map((p) => (p.id === projectId ? updated : p)));
      setError(null);
      await onProjectsChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete variable");
    }
  };

  return (
    <section aria-label="Projects" className="mx-auto max-w-5xl space-y-6">
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <FolderKanban className="h-5 w-5 text-indigo-400" />
          <h2 className="text-base font-semibold text-white">Projects</h2>
        </div>
        <span className="text-xs text-slate-400">{projects.length} configured</span>
      </div>

      {error && (
        <div className="rounded-lg border border-rose-500/40 bg-rose-950/50 px-4 py-2 text-sm text-rose-200">
          {error}
        </div>
      )}

      <div className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-2">
        <h3 className="text-sm font-semibold text-white">Repositories Root (Remote Clones)</h3>
        <p className="text-xs text-slate-400">
          Local directory where remote Git repositories (GitHub/HTTPS/SSH) are cloned before creating per-ticket worktrees. Local paths on projects (e.g. <code>~/Workspaces/my-repo</code>) are used directly.
        </p>
        <form onSubmit={(e) => void handleSaveRepositoriesRoot(e)} className="flex flex-wrap items-center gap-2">
          <input
            aria-label="Repositories Root"
            value={repositoriesRoot}
            onChange={(e) => setRepositoriesRoot(e.target.value)}
            placeholder="~/Workspaces/WorkspaceDev (default: ~/.sofa/repositories)"
            className="flex-1 min-w-[260px] rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
          />
          <button
            type="submit"
            className="rounded-lg bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
          >
            Save Path
          </button>
          {settingsSaved && <span className="text-xs text-emerald-400">Saved</span>}
        </form>
      </div>

      <form
        onSubmit={(e) => void handleSubmitProject(e)}
        className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-3"
      >
        <div className="flex items-center justify-between">
          <h3 className="text-sm font-semibold text-white">
            {editingId ? "Edit Project" : "New Project"}
          </h3>
          {editingId && (
            <button
              type="button"
              onClick={resetForm}
              className="text-xs text-slate-400 hover:text-white"
            >
              Cancel edit
            </button>
          )}
        </div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label htmlFor="proj-name" className="block text-xs text-slate-300">
              Project Name
            </label>
            <input
              id="proj-name"
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="SoFa App"
              className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
            />
          </div>
          <div>
            <label htmlFor="proj-repo" className="block text-xs text-slate-300">
              Project Repository
            </label>
            <input
              id="proj-repo"
              list="proj-repo-options"
              value={repository}
              onChange={(e) => setRepository(e.target.value)}
              placeholder="~/Workspaces/WorkspaceDev/sofa or https://github.com/owner/repo"
              className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
            />
            <datalist id="proj-repo-options">
              {Array.from(
                new Set(projects.map((p) => p.repository).filter(Boolean)),
              ).map((repo) => (
                <option key={repo} value={repo} />
              ))}
            </datalist>
          </div>
        </div>
        <div>
          <label htmlFor="proj-desc" className="block text-xs text-slate-300">
            Project Description (shared with AI agents)
          </label>
          <input
            id="proj-desc"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            placeholder="Stack, test commands, deployment conventions..."
            className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
          />
        </div>
        <div className="space-y-3 rounded-lg border border-slate-800 bg-slate-950/40 p-3">
          <label className="inline-flex items-center gap-2 text-sm font-medium text-slate-200">
            <input
              type="checkbox"
              checked={deploymentEnabled}
              onChange={(e) => setDeploymentEnabled(e.target.checked)}
            />
            Configure deployment for this project (optional)
          </label>
          {deploymentEnabled && (
            <div className="space-y-3">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <label className="block text-xs text-slate-300">
                  Deployment Type
                  <select
                    aria-label="Deployment Type"
                    value={deploymentType}
                    onChange={(e) => setDeploymentType(e.target.value as ProjectDeploymentConfig["target_type"])}
                    className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
                  >
                    <option value="ssh">SSH VM</option>
                    <option value="lightsail">AWS Lightsail</option>
                    <option value="docker-host">Docker Host</option>
                    <option value="custom">Custom</option>
                  </select>
                </label>
                <div className="grid grid-cols-2 gap-2">
                  <label className="block text-xs text-slate-300">
                    Host
                    <input value={deploymentHost} onChange={(e) => setDeploymentHost(e.target.value)} placeholder="10.0.0.5" className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white" />
                  </label>
                  <label className="block text-xs text-slate-300">
                    User
                    <input value={deploymentUser} onChange={(e) => setDeploymentUser(e.target.value)} placeholder="ubuntu" className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white" />
                  </label>
                </div>
              </div>
              <label className="block text-xs text-slate-300">
                Additional Connection Config (JSON)
                <textarea aria-label="Additional Connection Config" rows={3} value={deploymentConfigJSON} onChange={(e) => setDeploymentConfigJSON(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 font-mono text-xs text-white" />
                <span className="mt-1 block text-[11px] text-slate-500">Do not enter secret values here; authorize Vault secret names below.</span>
              </label>
              <label className="block text-xs text-slate-300">
                Build &amp; Deploy Instructions
                <textarea value={deploymentInstructions} onChange={(e) => setDeploymentInstructions(e.target.value)} rows={3} className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white" />
              </label>
              <div>
                <span className="block text-xs font-medium text-slate-300 mb-1">Allowed Vault Secret Names</span>
                {secrets.length === 0 ? (
                  <p className="text-[11px] text-slate-500">Unlock Vault and add secrets in Settings before authorizing them here.</p>
                ) : (
                  <div className="flex flex-wrap gap-2">
                    {secrets.map((secret) => (
                      <label key={secret} className="inline-flex items-center gap-1.5 rounded-lg border border-slate-800 bg-slate-950/70 px-2.5 py-1 text-xs text-slate-200">
                        <input type="checkbox" checked={deploymentSecrets.includes(secret)} onChange={() => setDeploymentSecrets((cur) => cur.includes(secret) ? cur.filter((s) => s !== secret) : [...cur, secret])} />
                        {secret}
                      </label>
                    ))}
                  </div>
                )}
              </div>
              <label className="inline-flex items-center gap-2 text-xs text-slate-300">
                <input type="checkbox" checked={deploymentConfirmation} onChange={(e) => setDeploymentConfirmation(e.target.checked)} />
                Require human confirmation before deployment
              </label>
            </div>
          )}
        </div>
        <button
          type="submit"
          className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
        >
          <Plus className="h-4 w-4" />
          {editingId ? "Update Project" : "Create Project"}
        </button>
      </form>

      {projects.length === 0 ? (
        <p className="rounded-xl border border-slate-800 bg-slate-900/50 p-6 text-sm text-slate-400">
          No projects configured yet. Create a project above to define a Git repository, Vault variables, and workflow Transition Gates.
        </p>
      ) : (
        <div className="space-y-4">
          {projects.map((proj) => {
            const draft = getDraft(proj.id);
            const projGates = gateDrafts[proj.id] ?? buildGateMap(proj);

            return (
              <article
                key={proj.id}
                className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-4"
              >
                <div className="flex items-start justify-between gap-3">
                  <div>
                    <h3 className="text-sm font-semibold text-white">{proj.name}</h3>
                    {proj.repository && (
                      <p className="mt-0.5 font-mono text-xs text-indigo-300">{proj.repository}</p>
                    )}
                    {proj.description && (
                      <p className="mt-1 text-xs text-slate-400">{proj.description}</p>
                    )}
                    {proj.deployment_config && (
                      <p className="mt-1 text-[11px] text-slate-400">
                        Deployment: <span className="text-slate-200">{proj.deployment_config.target_type}</span>
                        {proj.deployment_config.require_confirmation && " · confirmation required"}
                        {proj.deployment_config.allowed_secrets.length > 0 && ` · ${proj.deployment_config.allowed_secrets.length} Vault secrets allowed`}
                      </p>
                    )}
                  </div>
                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      aria-label={`Edit project ${proj.name}`}
                      onClick={() => startEdit(proj)}
                      className="rounded border border-slate-700 p-1.5 text-slate-300 hover:border-indigo-400 hover:text-white"
                    >
                      <Pencil className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      aria-label={`Delete project ${proj.name}`}
                      onClick={() => void handleDeleteProject(proj.id)}
                      className="rounded border border-slate-700 p-1.5 text-slate-400 hover:border-rose-500/50 hover:text-rose-300"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>

                {/* Transition Gates */}
                <div className="border-t border-slate-800 pt-3 space-y-2.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="inline-flex items-center gap-1.5 text-xs font-medium text-slate-300">
                      <GitBranch className="h-3.5 w-3.5 text-indigo-400" />
                      Workflow Transition Gates
                    </span>
                    <span className="text-[11px] text-slate-500">
                      Evaluated when a Stage Run reaches ready · Draft → Design stays manual
                    </span>
                  </div>

                  <div className="space-y-2">
                    {GATE_BOUNDARIES.map((b) => {
                      const g = projGates[b.from] ?? defaultGate();
                      return (
                        <div
                          key={b.from}
                          className="rounded-lg border border-slate-800 bg-slate-950/60 p-2.5 space-y-2"
                        >
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="w-36 shrink-0 text-xs font-medium text-slate-200">
                              {b.label}
                            </span>
                            <select
                              aria-label={`${proj.name} ${b.label} mode`}
                              value={g.mode}
                              onChange={(e) =>
                                updateGateDraft(proj.id, b.from, {
                                  mode: e.target.value as TransitionGateMode,
                                })
                              }
                              className="rounded border border-slate-700 bg-slate-900 px-2 py-1 text-xs text-white"
                            >
                              <option value="human">Human (Manual)</option>
                              <option value="laya">Laya (ONNX System 1)</option>
                              <option value="agent_profile">Agent Profile (LLM)</option>
                            </select>

                            {b.from === "test" && (
                              <label className="inline-flex items-center gap-1 text-[11px] text-slate-400">
                                Deploy Target
                                <select
                                  aria-label={`${proj.name} ${b.label} deploy target`}
                                  value={g.deploy_target_id ?? ""}
                                  onChange={(e) =>
                                    updateGateDraft(proj.id, b.from, {
                                      deploy_target_id: e.target.value || null,
                                    })
                                  }
                                  className="rounded border border-slate-700 bg-slate-900 px-2 py-1 text-xs text-white"
                                >
                                  <option value="">None</option>
                                  {deployTargets.map((target) => (
                                    <option key={target.id} value={target.id}>
                                      {target.name}
                                    </option>
                                  ))}
                                </select>
                              </label>
                            )}

                            {g.mode === "agent_profile" && (
                              <select
                                aria-label={`${proj.name} ${b.label} agent profile`}
                                value={g.agent_profile_id ?? ""}
                                onChange={(e) =>
                                  updateGateDraft(proj.id, b.from, {
                                    agent_profile_id: e.target.value || null,
                                  })
                                }
                                className="rounded border border-slate-700 bg-slate-900 px-2 py-1 text-xs text-white"
                              >
                                <option value="">Select Agent Profile...</option>
                                {agentProfiles.map((ap) => (
                                  <option key={ap.id} value={ap.id}>
                                    {ap.name} ({ap.provider}/{ap.model})
                                  </option>
                                ))}
                              </select>
                            )}

                            {g.mode !== "human" && (
                              <>
                                <label className="inline-flex items-center gap-1 text-[11px] text-slate-400">
                                  Fallback
                                  <select
                                    aria-label={`${proj.name} ${b.label} fallback`}
                                    value={g.fallback_stage}
                                    onChange={(e) =>
                                      updateGateDraft(proj.id, b.from, {
                                        fallback_stage: e.target.value as Stage,
                                      })
                                    }
                                    className="rounded border border-slate-700 bg-slate-900 px-2 py-1 text-xs text-white"
                                  >
                                    {FALLBACK_STAGES.map((fs) => (
                                      <option key={fs.value} value={fs.value}>
                                        {fs.label}
                                      </option>
                                    ))}
                                  </select>
                                </label>
                                <label className="inline-flex items-center gap-1 text-[11px] text-slate-400">
                                  Min confidence
                                  <input
                                    aria-label={`${proj.name} ${b.label} confidence`}
                                    type="number"
                                    min={0.5}
                                    max={1}
                                    step={0.05}
                                    value={g.confidence_threshold}
                                    onChange={(e) =>
                                      updateGateDraft(proj.id, b.from, {
                                        confidence_threshold: Number(e.target.value),
                                      })
                                    }
                                    className="w-16 rounded border border-slate-700 bg-slate-900 px-2 py-1 text-xs font-mono text-white"
                                  />
                                </label>
                              </>
                            )}
                          </div>

                          {g.mode !== "human" && (
                            <input
                              aria-label={`${proj.name} ${b.label} criteria`}
                              value={g.criteria}
                              onChange={(e) =>
                                updateGateDraft(proj.id, b.from, { criteria: e.target.value })
                              }
                              placeholder={b.defaultHint}
                              className="w-full rounded border border-slate-800 bg-slate-900 px-2.5 py-1 text-xs text-slate-200 placeholder:text-slate-500"
                            />
                          )}
                        </div>
                      );
                    })}
                  </div>

                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      onClick={() => void handleSaveGates(proj)}
                      className="rounded-lg bg-indigo-600 px-3 py-1 text-xs font-medium text-white hover:bg-indigo-500"
                    >
                      Save Transition Gates
                    </button>
                    {gatesSavedId === proj.id && (
                      <span className="text-xs text-emerald-400">Transition gates saved</span>
                    )}
                  </div>
                </div>

                {/* Project Variables */}
                <div className="border-t border-slate-800 pt-3 space-y-2">
                  <div className="flex items-center justify-between">
                    <span className="inline-flex items-center gap-1.5 text-xs font-medium text-slate-300">
                      <KeyRound className="h-3.5 w-3.5 text-amber-400" />
                      Project Variables (stored in OpenBao Vault)
                    </span>
                    <span className="text-[11px] text-slate-500">
                      Injected as env vars &amp; redacted from PTY logs
                    </span>
                  </div>

                  {proj.variable_names.length > 0 && (
                    <div className="flex flex-wrap gap-1.5">
                      {proj.variable_names.map((varName) => (
                        <span
                          key={varName}
                          className="inline-flex items-center gap-1 rounded-md border border-slate-700 bg-slate-950 px-2 py-0.5 font-mono text-xs text-amber-200"
                        >
                          {varName}
                          <button
                            type="button"
                            aria-label={`Delete variable ${varName}`}
                            onClick={() => void handleDeleteVariable(proj.id, varName)}
                            className="text-slate-400 hover:text-rose-400"
                          >
                            <X className="h-3 w-3" />
                          </button>
                        </span>
                      ))}
                    </div>
                  )}

                  {!vaultUnlocked ? (
                    <div className="flex items-center justify-between rounded-lg border border-amber-500/30 bg-amber-950/30 px-3 py-2 text-xs text-amber-200">
                      <span className="inline-flex items-center gap-1.5">
                        <Lock className="h-3.5 w-3.5" />
                        Unlock OpenBao Vault in Settings to add or update project variables.
                      </span>
                      <button
                        type="button"
                        onClick={onOpenSettings}
                        className="rounded border border-amber-400/40 px-2 py-0.5 text-xs font-medium text-amber-100 hover:bg-amber-900/40"
                      >
                        Open Vault Settings
                      </button>
                    </div>
                  ) : (
                    <form
                      onSubmit={(e) => void handleSaveVariable(e, proj.id)}
                      className="flex flex-wrap items-center gap-2"
                    >
                      <input
                        aria-label={`Variable name for ${proj.name}`}
                        value={draft.name}
                        onChange={(e) => setDraft(proj.id, { name: e.target.value })}
                        placeholder="STAGING_API_KEY"
                        className="w-48 rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1 text-xs font-mono text-white"
                      />
                      <input
                        aria-label={`Variable value for ${proj.name}`}
                        type="password"
                        value={draft.value}
                        onChange={(e) => setDraft(proj.id, { value: e.target.value })}
                        placeholder="Secret value..."
                        className="flex-1 min-w-[200px] rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1 text-xs font-mono text-white"
                      />
                      <button
                        type="submit"
                        className="rounded-lg bg-slate-800 border border-slate-700 px-3 py-1 text-xs font-medium text-slate-200 hover:border-indigo-400 hover:text-white"
                      >
                        Save Variable
                      </button>
                    </form>
                  )}
                </div>
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}
