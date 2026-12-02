import { afterEach, describe, expect, it, vi } from "vitest";
import { loadProvisionProjects, provisionProjectLabel, teamIDForProject } from "./contact-sync-projects";
import type { Project } from "../core/types";

const projects: Project[] = [
  { id: "prj_a", name: "洛江", team_id: "team_extreme", status: "active" },
  { id: "prj_b", name: "Ai", status: "active" },
];

afterEach(() => vi.unstubAllGlobals());

describe("contact sync project helpers", () => {
  it("loads the project list from the admin API", async () => {
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({ data: projects }), { status: 200 }));
    vi.stubGlobal("fetch", fetch);
    const result = await loadProvisionProjects({ baseURL: "http://localhost:8080/", adminToken: "session" });
    expect(result).toEqual(projects);
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("http://localhost:8080/api/admin/projects");
    expect(new Headers(init?.headers).get("authorization")).toBe("Bearer session");
  });

  it("labels a project with its team name without exposing team IDs", () => {
    expect(provisionProjectLabel(projects[0], [{ id: "team_extreme", name: "极境", kind: "teams", status: "active" }])).toBe("洛江 (极境)");
    expect(provisionProjectLabel(projects[0], [])).toBe("洛江");
    expect(provisionProjectLabel(projects[1], [])).toBe("Ai");
  });

  it("fills team ID from the selected project", () => {
    expect(teamIDForProject(projects, "prj_a")).toBe("team_extreme");
    expect(teamIDForProject(projects, "prj_b")).toBe("");
    expect(teamIDForProject(projects, "missing")).toBe("");
  });

});
