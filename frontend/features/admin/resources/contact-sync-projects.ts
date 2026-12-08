import { adminFetch } from "./payloads";
import type { AdminResource, ApiContext, Project } from "../core/types";

export async function loadProvisionProjects(api: ApiContext): Promise<Project[]> {
  const response = await adminFetch(api, "/api/admin/projects");
  if (!response.ok) throw new Error("Failed to load projects");
  const payload = (await response.json()) as { data?: Project[] };
  return Array.isArray(payload.data) ? payload.data : [];
}

export function provisionProjectLabel(project: Project, teams: AdminResource[]): string {
  const team = teams.find((item) => item.id === project.team_id && item.kind === "teams");
  return team?.name ? `${project.name} (${team.name})` : project.name;
}

export function teamIDForProject(projects: Project[], projectID: string): string {
  return projects.find((project) => project.id === projectID)?.team_id ?? "";
}
