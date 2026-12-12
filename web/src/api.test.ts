import { afterEach, describe, expect, it, vi } from "vitest";
import { httpSofaAPI } from "./api";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("httpSofaAPI deploy targets", () => {
  it("updates a target with PATCH, an encoded id, and the supplied body", async () => {
    const updated = {
      id: "prod/blue",
      name: "Production",
      target_type: "ssh",
      config: { host: "example.com" },
      instructions: "Deploy safely",
      require_confirmation: true,
      allowed_secrets: [],
      default_repository: "",
    };
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => updated,
    });
    vi.stubGlobal("fetch", fetchMock);
    const input = { name: "Production", config: { host: "example.com" } };

    await expect(httpSofaAPI.updateDeployTarget("prod/blue", input)).resolves.toEqual(updated);

    expect(fetchMock).toHaveBeenCalledWith("/api/deploy-targets/prod%2Fblue", {
      headers: { "Content-Type": "application/json" },
      method: "PATCH",
      body: JSON.stringify(input),
    });
  });
});
