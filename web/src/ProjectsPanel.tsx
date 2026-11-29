import { useCallback, useEffect, useState } from "react";
import { FolderKanban, KeyRound, Lock, Pencil, Plus, Trash2, X } from "lucide-react";
import type { DeployTarget, Project, SofaAPI, VaultStatus } from "./types";

interface ProjectsPanelProps {
  api: SofaAPI;
  deployTargets: DeployTarget[];
  vaultStatus: VaultStatus | null;
  onProjectsChanged: () => Promise<void>;
  onOpenSettings: () => void;
}

export function ProjectsPanel({
  api,
  deployTargets,
  vaultStatus,
  onProjectsChanged,
  onOpenSettings,
}: ProjectsPanelProps) {
  const [projects, setProjects] = useState<Project[]>([]);
  const [repositoriesRoot, setRepositoriesRoot] = useState("");
  const [settingsSaved, setSettingsSaved] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Create / Edit project form
  const [editingId, setEditingId] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [repository, setRepository] = useState("");
  const [description, setDescription] = useState("");
  const [defaultDeployTargetId, setDefaultDeployTargetId] = useState("");

  // Per-project variable draft inputs: projectId -> { name, value }
  const [varDrafts, setVarDrafts] = useState<Record<string, { name: string; value: string }>>({});

  const vaultUnlocked = Boolean(
    vaultStatus?.initialized && !vaultStatus.sealed && vaultStatus.authenticated,
  );

  const loadAll = useCallback(async () => {
    try {
      const [projs, cfg] = await Promise.all([api.listProjects(), api.getSettings()]);
      setProjects(projs);
      setRepositoriesRoot(cfg.repositories_root ?? "");
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load projects");
    }
  }, [api]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const resetForm = () => {
    setEditingId(null);
    setName("");
    setRepository("");
    setDescription("");
    setDefaultDeployTargetId("");
  };

  const startEdit = (p: Project) => {
    setEditingId(p.id);
    setName(p.name);
    setRepository(p.repository);
    setDescription(p.description);
    setDefaultDeployTargetId(p.default_deploy_target_id ?? "");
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
      if (editingId) {
        await api.updateProject(editingId, {
          name,
          repository,
          description,
          default_deploy_target_id: defaultDeployTargetId || undefined,
          clear_deploy_target: !defaultDeployTargetId,
        });
      } else {
        await api.createProject({
          name,
          repository,
          description,
          default_deploy_target_id: defaultDeployTargetId || undefined,
        });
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
              value={repository}
              onChange={(e) => setRepository(e.target.value)}
              placeholder="~/Workspaces/WorkspaceDev/sofa or https://github.com/owner/repo"
              className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
            />
          </div>
        </div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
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
          <div>
            <label htmlFor="proj-deploy" className="block text-xs text-slate-300">
              Default Deploy Target
            </label>
            <select
              id="proj-deploy"
              value={defaultDeployTargetId}
              onChange={(e) => setDefaultDeployTargetId(e.target.value)}
              className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-white"
            >
              <option value="">None</option>
              {deployTargets.map((dt) => (
                <option key={dt.id} value={dt.id}>
                  {dt.name} ({dt.target_type})
                </option>
              ))}
            </select>
          </div>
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
          No projects configured yet. Create a project above to define a Git repository and Vault variables reusable across tickets.
        </p>
      ) : (
        <div className="space-y-4">
          {projects.map((proj) => {
            const draft = getDraft(proj.id);
            const deployTarget = deployTargets.find((dt) => dt.id === proj.default_deploy_target_id);
            return (
              <article
                key={proj.id}
                className="rounded-xl border border-slate-800 bg-slate-900/60 p-4 space-y-3"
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
                    {deployTarget && (
                      <p className="mt-1 text-[11px] text-slate-400">
                        Default Deploy Target: <span className="text-slate-200">{deployTarget.name}</span>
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
