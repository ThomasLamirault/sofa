import { afterEach, describe, expect, it, vi } from "vitest";
import { httpSofaAPI } from "./api";
import type { DeployTarget } from "./types";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("httpSofaAPI Deploy Targets", () => {
  it("lists, creates, updates, and deletes targets through the deploy-target API", async () => {
    const target: DeployTarget = {
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
      id: "target-1",
      name: "Production",
      target_type: "ssh",
      config: { host: "deploy.example.test" },
      instructions: "Deploy with compose",
      require_confirmation: true,
      allowed_secrets: ["deploy-key"],
      default_repository: "https://example.test/repo",
    };
    const updated = { ...target, name: "Production updated" };
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce({ ok: true, status: 200, json: async () => [target] })
      .mockResolvedValueOnce({ ok: true, status: 200, json: async () => target })
      .mockResolvedValueOnce({ ok: true, status: 200, json: async () => updated })
      .mockResolvedValueOnce({ ok: true, status: 204 });
    vi.stubGlobal("fetch", fetchMock);

    await expect(httpSofaAPI.listDeployTargets()).resolves.toEqual([target]);
    await expect(httpSofaAPI.createDeployTarget(target)).resolves.toEqual(target);
    await expect(httpSofaAPI.updateDeployTarget(target.id, { name: updated.name })).resolves.toEqual(updated);
    await expect(httpSofaAPI.deleteDeployTarget(target.id)).resolves.toBeUndefined();

    expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method ?? "GET"])).toEqual([
      ["/api/deploy-targets", "GET"],
      ["/api/deploy-targets", "POST"],
      ["/api/deploy-targets/target-1", "PATCH"],
      ["/api/deploy-targets/target-1", "DELETE"],
    ]);
  });

  it("lists configured deploy targets from the deploy-targets endpoint", async () => {
    const targets = [{ id: "target-1", name: "Production" }];
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => targets,
    });
    vi.stubGlobal("fetch", fetchMock);

    await expect(httpSofaAPI.listDeployTargets()).resolves.toEqual(targets);
    expect(fetchMock).toHaveBeenCalledWith("/api/deploy-targets", {
      headers: { "Content-Type": "application/json" },
    });
  });
});

describe("httpSofaAPI factory manager", () => {
  it("updates Factory Manager config with PATCH and the supplied body", async () => {
    const updated = {
      enabled: true,
      interval_seconds: 900,
      check_on_done: true,
      system_prompt: "",
      updated_at: "2026-12-12T12:00:00Z",
    };
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => updated,
    });
    vi.stubGlobal("fetch", fetchMock);
    const input = { enabled: true, interval_seconds: 900 };

    await expect(httpSofaAPI.updateFactoryManagerConfig!(input)).resolves.toEqual(updated);

    expect(fetchMock).toHaveBeenCalledWith("/api/manager/config", {
      headers: { "Content-Type": "application/json" },
      method: "PATCH",
      body: JSON.stringify(input),
    });
  });
});
