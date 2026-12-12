import { afterEach, describe, expect, it, vi } from "vitest";
import { httpSofaAPI } from "./api";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("httpSofaAPI deploy targets", () => {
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
