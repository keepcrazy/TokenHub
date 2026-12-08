import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ContactSyncView, filterContactSyncCandidates, filterUniquelyLinkableSuggestions, type ContactSyncCandidate } from "./contact-sync";
import type { AppData } from "../core/types";

const candidates: ContactSyncCandidate[] = [
  { state: "new", key_count: 0, employee: { id: "1", external_id: "e1", name: "李明", initials: "lm", pinyin_full: "liming", employee_no: "A-1", join_time: 100 } },
  { state: "suggested", key_count: 2, match_candidates: [{ id: "u2", username: "wanghua", email: "wh@example.test", name: "王华", status: "active", role: "user" }], employee: { id: "2", external_id: "e2", name: "王华", initials: "wh", pinyin_full: "wanghua", employee_no: "A-2", join_time: 200 } },
  { state: "matched", key_count: 1, employee: { id: "3", external_id: "e3", name: "张强", initials: "zq", pinyin_full: "zhangqiang", employee_no: "A-3", join_time: 300 } },
  { state: "departed", key_count: 1, admin_user: { id: "u1", username: "olduser", email: "old@example.test", name: "旧员工", status: "active", role: "user" }, employee: { id: "4", external_id: "e4", name: "旧员工", employee_no: "A-4", admin_user_id: "u1", join_time: 50 } },
  { state: "unseen", key_count: 0, admin_user: { id: "u2", username: "service", email: "service@example.test", name: "服务账号", status: "active", role: "user" } },
];

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  delete (HTMLDialogElement.prototype as unknown as Record<string, unknown>).showModal;
  delete (HTMLDialogElement.prototype as unknown as Record<string, unknown>).close;
});

describe("contact sync candidate filtering", () => {
  it("filters by state, searches identity fields, and sorts newest join date first", () => {
    expect(filterContactSyncCandidates(candidates, "new", "liming").map((row) => row.employee?.external_id)).toEqual(["e1"]);
    expect(filterContactSyncCandidates(candidates, "new", "lm").map((row) => row.employee?.external_id)).toEqual(["e1"]);
    expect(filterContactSyncCandidates(candidates, "existing", "WH").map((row) => row.employee?.external_id)).toEqual(["e2"]);
    expect(filterContactSyncCandidates(candidates, "existing", "").map((row) => row.employee?.external_id)).toEqual(["e3", "e2"]);
  });

  it("resets pagination on tab changes and preserves search across all tabs", async () => {
    const pagedCandidates: ContactSyncCandidate[] = [
      ...Array.from({ length: 30 }, (_, index) => ({ state: "new" as const, key_count: 0, employee: { id: `new-${index}`, external_id: `new-${index}`, name: `新增员工 ${index}`, join_time: index } })),
      ...Array.from({ length: 30 }, (_, index) => ({ state: "matched" as const, key_count: 0, employee: { id: `existing-${index}`, external_id: `existing-${index}`, name: `已存在员工 ${index}`, join_time: index } })),
      ...Array.from({ length: 30 }, (_, index) => ({ state: "unseen" as const, key_count: 0, admin_user: { id: `unseen-${index}`, username: `unseen-${index}`, email: `unseen-${index}@example.test`, name: `不可见账号 ${index}`, status: "active", role: "user" } })),
    ];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
      const url = String(input);
      return Promise.resolve(url.includes("contact-sync/candidates")
        ? new Response(JSON.stringify({ data: pagedCandidates }), { status: 200 })
        : new Response(JSON.stringify({ data: [] }), { status: 200 }));
    }));
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.findByText("显示第 1-10 条，共 30 条");
    expect(screen.getByText("新增员工 29")).toBeTruthy();
    const firstNewRow = screen.getByText("新增员工 29").closest("tr") as HTMLElement;
    expect(within(firstNewRow).getByRole("checkbox", { name: "选择 新增员工 29" })).toBeTruthy();
    expect(within(firstNewRow).queryByRole("button", { name: "建号" })).toBeNull();
    expect(screen.getByRole("button", { name: "建号" })).toBeTruthy();
    expect(screen.queryByText("新增员工 19")).toBeNull();
    await screen.getByRole("checkbox", { name: "全选本页" }).click();
    expect(screen.getAllByRole("checkbox").filter((checkbox) => (checkbox as HTMLInputElement).checked)).toHaveLength(11);
    await screen.getByRole("button", { name: "下一页" }).click();
    expect(await screen.findByText("新增员工 19")).toBeTruthy();
    expect(screen.getByText("2 / 3")).toBeTruthy();

    await screen.getByRole("button", { name: /^已有关联账号/ }).click();
    expect(await screen.findByText("显示第 1-10 条，共 30 条")).toBeTruthy();
    expect(screen.getByText("已存在员工 29")).toBeTruthy();
    await screen.getByRole("button", { name: "下一页" }).click();
    expect(await screen.findByText("已存在员工 19")).toBeTruthy();

    await screen.getByRole("button", { name: /^不在通讯录中/ }).click();
    expect(await screen.findByText("显示第 1-10 条，共 30 条")).toBeTruthy();
    expect(screen.getByText("不可见账号 0")).toBeTruthy();
    await screen.getByRole("button", { name: "下一页" }).click();
    expect(await screen.findByText("不可见账号 10")).toBeTruthy();

    await screen.getByRole("button", { name: /^待创建账号/ }).click();
    expect(screen.getByText("新增员工 29")).toBeTruthy();
    fireEvent.change(screen.getByRole("textbox", { name: "搜索员工或账号" }), { target: { value: "新增员工 29" } });
    expect(await screen.findByText("显示第 1-1 条，共 1 条")).toBeTruthy();
    expect(screen.getByText("新增员工 29")).toBeTruthy();
    for (const label of [/^已有关联账号/, /^不在通讯录中/]) {
      fireEvent.click(screen.getByRole("button", { name: label }));
      expect((screen.getByRole("textbox", { name: "搜索员工或账号" }) as HTMLInputElement).value).toBe("新增员工 29");
      expect(screen.getByText("当前分类下无匹配记录")).toBeTruthy();
    }
    fireEvent.click(screen.getByRole("button", { name: "清空搜索" }));
    expect(await screen.findByText("不可见账号 0")).toBeTruthy();
    fireEvent.change(screen.getByRole("textbox", { name: "搜索员工或账号" }), { target: { value: "unseen-29@example.test" } });
    expect(await screen.findByText("不可见账号 29")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /^已有关联账号/ }));
    fireEvent.change(screen.getByRole("textbox", { name: "搜索员工或账号" }), { target: { value: "已存在员工 29" } });
    expect(await screen.findByText("显示第 1-1 条，共 1 条")).toBeTruthy();
    expect(screen.getByText("已存在员工 29")).toBeTruthy();
  });

  it("bulk links selected suggested employees one by one", async () => {
    const calls: string[] = [];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [candidates[1]] }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [] }), { status: 200 }));
      if (url.includes("contact-sync/link")) {
        calls.push(String(init?.body));
        return Promise.resolve(new Response(JSON.stringify({ success: true }), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.getByRole("button", { name: /已有关联账号/ }).click();
    await screen.findByRole("checkbox", { name: "选择 王华" });
    await screen.getByRole("checkbox", { name: "选择 王华" }).click();
    await screen.getByRole("button", { name: "批量绑定" }).click();
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(JSON.parse(calls[0])).toEqual({ external_id: "e2", user_id: "u2" });
  });


  it("continues after one batch-link conflict and keeps per-row outcomes", async () => {
    const first = { ...candidates[1], match_candidates: [{ ...candidates[1].match_candidates![0], id: "u4", username: "wanghua1", email: "wh1@example.test" }] };
    const second = { ...candidates[1], match_candidates: [{ ...candidates[1].match_candidates![0], id: "u5", username: "wanghua2", email: "wh2@example.test" }], employee: { ...candidates[1].employee!, id: "5", external_id: "e5", name: "王华二", employee_no: "A-5" } };
    const calls: string[] = [];
    const notices: string[] = [];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [first, second] }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [] }), { status: 200 }));
      if (url.includes("contact-sync/link")) {
        calls.push(String(init?.body));
        return Promise.resolve(new Response(JSON.stringify({ error: { message: "binding conflict" } }), { status: calls.length === 1 ? 409 : 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={(notice) => notices.push(notice)} />);
    await screen.getByRole("button", { name: /已有关联账号/ }).click();
    await screen.findByRole("checkbox", { name: "选择 王华" });
    await screen.getByRole("checkbox", { name: "选择 王华" }).click();
    await screen.getByRole("checkbox", { name: "选择 王华二" }).click();
    await screen.getByRole("button", { name: "批量绑定" }).click();
    await screen.findByText("王华二：账号绑定成功");
    expect(screen.getByText("王华：binding conflict")).toBeTruthy();
    expect(calls).toHaveLength(2);
    expect(notices).toContain("批量绑定完成：成功 1 条，失败 1 条");
    await screen.getByRole("button", { name: /待创建账号/ }).click();
    expect(screen.queryByText("王华：binding conflict")).toBeNull();
  });

  it("links all uniquely suggested users across pages only after confirmation", async () => {
    const suggestions: ContactSyncCandidate[] = Array.from({ length: 13 }, (_, index) => {
      const userID = index < 2 ? "shared-user" : `user-${index}`;
      return {
        state: "suggested",
        key_count: 0,
        match_candidates: [{ id: userID, username: userID, email: `${userID}@example.test`, name: `员工 ${index}`, status: "active", role: "user" }],
        employee: { id: `employee-${index}`, external_id: `employee-${index}`, name: `员工 ${index}`, employee_no: `E-${index}`, join_time: index },
      };
    });
    suggestions.push({ state: "matched", key_count: 0, admin_user: { id: "user-12", username: "user-12", email: "user-12@example.test", name: "已绑定账号", status: "active", role: "user" }, employee: { id: "mapped", external_id: "mapped", name: "已绑定员工", admin_user_id: "user-12", join_time: -1 } });
    expect(filterUniquelyLinkableSuggestions(suggestions)).toHaveLength(10);
    const calls: string[] = [];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: suggestions }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [] }), { status: 200 }));
      if (url.includes("contact-sync/link")) calls.push(String(init?.body));
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.getByRole("button", { name: /已有关联账号/ }).click();
    const allButton = await screen.findByRole("button", { name: "绑定全部可匹配用户（10）" });
    expect(screen.getAllByRole("button", { name: "绑定" }).some((button) => (button as HTMLButtonElement).disabled)).toBe(true);
    await allButton.click();
    expect(calls).toHaveLength(0);
    expect(screen.getByText("将绑定全部 10 条唯一建议；重复目标账号、多候选、已绑定和冲突项不会被自动处理。" )).toBeTruthy();
    await screen.getByRole("button", { name: "确认绑定" }).click();
    await waitFor(() => expect(calls).toHaveLength(10));
    const linkedEmployees = calls.map((body) => JSON.parse(body).external_id);
    expect(linkedEmployees).not.toContain("employee-0");
    expect(linkedEmployees).not.toContain("employee-1");
    expect(linkedEmployees).not.toContain("employee-12");
    expect(new Set(calls.map((body) => JSON.parse(body).user_id)).size).toBe(10);
  });

  it("does not offer bulk selection when a suggested account is ambiguous", async () => {
    const ambiguous = { ...candidates[1], match_candidates: [candidates[1].match_candidates![0], { ...candidates[1].match_candidates![0], id: "u3" }] };
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => Promise.resolve(new Response(JSON.stringify({ data: String(input).includes("contact-sync/candidates") ? [ambiguous] : [] }), { status: 200 }))));
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.getByRole("button", { name: /已有关联账号/ }).click();
    await screen.findByText("王华");
    expect(screen.queryByRole("checkbox", { name: "选择 王华" })).toBeNull();
    expect(screen.getByRole("button", { name: "绑定" })).toBeDisabled();
  });

  it("starts sync, polls status, and reloads candidates after success", async () => {
    let candidateLoads = 0;
    let statusReads = 0;
    let started = false;
    const notices: string[] = [];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.includes("contact-sync/candidates")) {
        candidateLoads += 1;
        return Promise.resolve(new Response(JSON.stringify({ data: [candidates[0]] }), { status: 200 }));
      }
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [] }), { status: 200 }));
      if (url.includes("contact-sync/run") && method === "POST") { started = true; return Promise.resolve(new Response(JSON.stringify({ job_id: "sync-1", status: "running", departments: 0, employees: 0, failed_departments: 0 }), { status: 202 })); }
      if (url.includes("contact-sync/status")) {
        if (!started) return Promise.resolve(new Response(JSON.stringify({ status: "idle" }), { status: 200 }));
        statusReads += 1;
        const status = statusReads === 1
          ? { job_id: "sync-1", status: "running", departments: 2, employees: 1, failed_departments: 0 }
          : { job_id: "sync-1", status: "succeeded", departments: 2, employees: 1, failed_departments: 0 };
        return Promise.resolve(new Response(JSON.stringify(status), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={(notice) => notices.push(notice)} />);
    await screen.findByRole("button", { name: "开始同步" });
    expect(screen.getByRole("button", { name: "待创建账号" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "已有关联账号" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "不在通讯录中" })).toBeTruthy();
    screen.getByRole("button", { name: "开始同步" }).click();
    await screen.findByRole("button", { name: "同步中…" });
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(/上次同步成功 · .* · 1 名员工/), { timeout: 4000 });
    expect(screen.getByRole("status")).not.toHaveTextContent("失败部门 0");
    expect(screen.getByRole("button", { name: "待创建账号 (1)" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "已有关联账号 (0)" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "不在通讯录中 (0)" })).toBeTruthy();
    expect(notices).toEqual([]);
    expect(statusReads).toBeGreaterThanOrEqual(2);
    expect(candidateLoads).toBe(2);
  });

  it("shows the sync error returned by status polling", async () => {
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [] }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [] }), { status: 200 }));
      if (url.includes("contact-sync/run") && init?.method === "POST") return Promise.resolve(new Response(JSON.stringify({ job_id: "sync-failed", status: "running" }), { status: 202 }));
      if (url.includes("contact-sync/status")) return Promise.resolve(new Response(JSON.stringify({ job_id: "sync-failed", status: "failed", error: "Feishu app credentials are not configured" }), { status: 200 }));
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.findByRole("button", { name: "开始同步" });
    screen.getByRole("button", { name: "开始同步" }).click();
    expect(await screen.findByText(/上次同步失败 · .* · Feishu app credentials are not configured/, {}, { timeout: 4000 })).toHaveAttribute("role", "alert");
  });

  it("shows departed remediation and sends one atomic deactivation request", async () => {
    const calls: Array<{ url: string; method: string }> = [];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      calls.push({ url, method });
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [candidates[3], candidates[4]] }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [{ id: "p1", name: "项目一", status: "active" }] }), { status: 200 }));
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
    const apiKey = { id: "k1", project_id: "p1", owner_user_id: "u1", name: "旧员工 Key", status: "active", key_prefix: "sk-", key_suffix: "1234", allowed_models: [], created_at: "2026-01-01T00:00:00Z", last_used_at: "2026-02-01T00:00:00Z" };
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [apiKey] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.findByRole("button", { name: "不在通讯录中" });
    await screen.getByRole("button", { name: "不在通讯录中" }).click();
    await screen.findByText("服务账号");
    const unseenRow = screen.getByText("服务账号").closest("tr") as HTMLElement;
    expect(within(unseenRow).getByRole("button", { name: "查看离职处置" })).toBeTruthy();
    expect(within(unseenRow).getByRole("button", { name: "人工认领" })).toBeTruthy();
    const departedRow = screen.getByText("旧员工").closest("tr") as HTMLElement;
    await within(departedRow).getByText("更多操作").click();
    await within(departedRow).getByRole("button", { name: "查看离职处置" }).click();
    expect(screen.getByText("旧员工 Key")).toBeTruthy();
    expect(screen.getAllByText("项目一").length).toBeGreaterThan(1);
    await screen.getByRole("button", { name: "确认停用账号与 Key" }).click();
    await waitFor(() => expect(calls.filter((call) => call.url.includes("contact-sync/deactivate") && call.method === "POST")).toHaveLength(1));
    expect(calls.some((call) => call.method === "PATCH")).toBe(false);
  });

  it("deactivates an unseen account with only its user id", async () => {
    let deactivateBody = "";
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [candidates[4]] }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [] }), { status: 200 }));
      if (url.includes("contact-sync/deactivate")) {
        deactivateBody = String(init?.body);
        return Promise.resolve(new Response(JSON.stringify({ success: true }), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.findByRole("button", { name: "不在通讯录中" });
    await screen.getByRole("button", { name: "不在通讯录中" }).click();
    const row = (await screen.findByText("服务账号")).closest("tr") as HTMLElement;
    await within(row).getByText("更多操作").click();
    await within(row).getByRole("button", { name: "查看离职处置" }).click();
    await screen.getByRole("button", { name: "确认停用账号与 Key" }).click();
    await waitFor(() => expect(deactivateBody).not.toBe(""));
    expect(JSON.parse(deactivateBody)).toEqual({ user_id: "u2" });
    expect(await screen.findByRole("button", { name: "已停用" })).toBeTruthy();
  });

  it.each([202, 500])("does not report success when atomic deactivation returns %i", async (keyStatus) => {
    const calls: Array<{ url: string; method: string; body?: string }> = [];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      calls.push({ url, method, body: init?.body as string | undefined });
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [candidates[3]] }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [{ id: "p1", name: "项目一", status: "active" }] }), { status: 200 }));
      if (url.includes("contact-sync/deactivate")) return Promise.resolve(new Response("{}", { status: keyStatus }));
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
    const apiKey = { id: "k1", project_id: "p1", owner_user_id: "u1", name: "旧员工 Key", status: "active", key_prefix: "sk-", key_suffix: "1234", allowed_models: [], created_at: "2026-01-01T00:00:00Z", last_used_at: "2026-02-01T00:00:00Z" };
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [apiKey] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.findByRole("button", { name: "不在通讯录中" });
    await screen.getByRole("button", { name: "不在通讯录中" }).click();
    await within(screen.getByRole("button", { name: "查看离职处置" }).closest("tr") as HTMLElement).getByText("更多操作").click();
    await screen.getByRole("button", { name: "查看离职处置" }).click();
    await screen.getByRole("button", { name: "确认停用账号与 Key" }).click();
    await waitFor(() => expect(calls.some((call) => call.url.includes("contact-sync/deactivate"))).toBe(true));
    expect(calls.find((call) => call.url.includes("contact-sync/deactivate"))?.body).toBe(JSON.stringify({ external_id: "e4", user_id: "u1" }));
    expect(calls.some((call) => call.method === "PATCH")).toBe(false);
    expect(await screen.findByRole("alert")).toBeTruthy();
  });

  it.each([
    { account: candidates[4], expected: { external_id: "e1", user_id: "u2" } },
    { account: candidates[3], expected: { external_id: "e1", user_id: "u1", previous_external_id: "e4" } },
  ])("requires an explicit employee selection to reconcile $account.state accounts", async ({ account, expected }) => {
    let reconcileBody = "";
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [candidates[0], account] }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [] }), { status: 200 }));
      if (url.includes("contact-sync/reconcile") && init?.method === "POST") {
        reconcileBody = String(init.body);
        return Promise.resolve(new Response(JSON.stringify({ success: true }), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.getByRole("button", { name: /不在通讯录中/ }).click();
    const accountRow = await screen.findByText(account.admin_user?.name ?? "").then((element) => element.closest("tr"));
    if (!accountRow) throw new Error("account candidate row not found");
    expect(accountRow.querySelector("details")).not.toHaveAttribute("open");
    await within(accountRow).getByText("更多操作").click();
    await within(accountRow).getByRole("button", { name: "人工认领" }).click();
    await screen.findByRole("heading", { name: "人工认领通讯录员工" });
    if (expected.previous_external_id) expect(screen.getByText("当前绑定员工：旧员工（工号 A-4）")).toBeTruthy();
    await screen.getByRole("button", { name: "确认认领" }).click();
    await waitFor(() => expect(reconcileBody).not.toBe(""));
    expect(JSON.parse(reconcileBody)).toEqual(expected);
  });

  it("previews account fields before confirmation and submits edited values", async () => {
    let provisionBody = "";
    let previewCalls = 0;
    const projects = [
      { id: "prj_a", name: "石器时代", team_id: "team_2", status: "active" },
      { id: "prj_b", name: "品牌", team_id: "team_3", status: "active" },
    ];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [candidates[0]] }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: projects }), { status: 200 }));
      if (url.includes("contact-sync/provision-preview")) {
        previewCalls++;
        return Promise.resolve(new Response(JSON.stringify({ data: [{ external_id: "e1", name: "李明", username: "liming", email: "lm@suijin.com", password: "Lm@123" }] }), { status: 200 }));
      }
      if (url.includes("contact-sync/provision")) {
        provisionBody = String(init?.body);
        return Promise.resolve(new Response(JSON.stringify({ results: [] }), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [
      { id: "team_2", name: "极境", kind: "teams", status: "active" },
      { id: "team_3", name: "岁金", kind: "teams", status: "active" },
    ] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.findByRole("checkbox", { name: "选择 李明" });
    fireEvent.click(screen.getByRole("checkbox", { name: "选择 李明" }));
    fireEvent.click(screen.getByRole("button", { name: "建号" }));
    const dialog = screen.getByRole("dialog");
    const project = within(dialog).getByRole("combobox", { name: "发放项目" });
    expect(within(project).getByRole("option", { name: "石器时代 (极境)" })).toBeTruthy();
    expect(within(dialog).queryByRole("combobox", { name: "团队" })).toBeNull();
    expect(within(dialog).getByLabelText("团队")).toHaveValue("极境");
    expect(previewCalls).toBe(1);
    expect(await within(dialog).findByRole("textbox", { name: "李明 用户名" })).toHaveValue("liming");
    fireEvent.change(project, { target: { value: "prj_b" } });
    expect(within(dialog).getByLabelText("团队")).toHaveValue("岁金");
    fireEvent.change(within(dialog).getByRole("textbox", { name: "李明 用户名" }), { target: { value: "li-ming" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "确认建号" }));
    await waitFor(() => expect(provisionBody).not.toBe(""));
    expect(JSON.parse(provisionBody)).toEqual({ external_ids: ["e1"], project_id: "prj_b", overrides: { e1: { username: "li-ming", email: "lm@suijin.com", password: "Lm@123", project_id: "prj_b" } } });
  });

  it("previews and provisions an unbound suggested employee from the existing-account row", async () => {
    let previewBody = "";
    let provisionBody = "";
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [candidates[1]] })));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [{ id: "p1", name: "Project", status: "active" }] })));
      if (url.includes("contact-sync/provision-preview")) {
        previewBody = String(init?.body);
        return Promise.resolve(new Response(JSON.stringify({ data: [{ external_id: "e2", name: "王华", username: "wanghua2", email: "new@example.test", password: "Wh@123" }] })));
      }
      if (url.includes("contact-sync/provision")) {
        provisionBody = String(init?.body);
        return Promise.resolve(new Response(JSON.stringify({ results: [] })));
      }
      return Promise.resolve(new Response("{}"));
    }));
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    fireEvent.click(await screen.findByRole("button", { name: /已有关联账号/ }));
    const row = screen.getByText("王华").closest("tr") as HTMLElement;
    fireEvent.click(within(row).getByText("更多操作"));
    fireEvent.click(within(row).getByRole("button", { name: "建号" }));
    const dialog = screen.getByRole("dialog");
    expect(await within(dialog).findByRole("textbox", { name: "王华 用户名" })).toHaveValue("wanghua2");
    expect(JSON.parse(previewBody)).toEqual({ external_ids: ["e2"] });
    expect(dialog).toHaveTextContent("已选择 1 人");
    expect(screen.getByRole("button", { name: /已有关联账号/ })).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(within(dialog).getByRole("button", { name: "确认建号" }));
    await waitFor(() => expect(provisionBody).not.toBe(""));
    expect(JSON.parse(provisionBody)).toEqual({ external_ids: ["e2"], project_id: "p1", overrides: { e2: { username: "wanghua2", email: "new@example.test", password: "Wh@123", project_id: "p1" } } });
  });

  it("issues a Key for an already matched employee after a page reload", async () => {
    let issueBody = "";
    let issueCalls = 0;
    const issued: string[] = [];
    const onWindow = (event: Event) => { issued.push(String((event as CustomEvent).detail)); };
    window.addEventListener("tokenhub-issued-key", onWindow);
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [{ ...candidates[2], employee: { ...candidates[2].employee!, admin_user_id: "u3", project_id: "p1" } }] }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [{ id: "p1", name: "项目一", status: "active" }] }), { status: 200 }));
      if (url.includes("contact-sync/issue-key")) {
        issueCalls++;
        issueBody = String(init?.body);
        return Promise.resolve(new Response(JSON.stringify({ api_key: "thk_synthetic_issued_key_123456789012", name: "张强" }), { status: 201 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.getByRole("button", { name: /已有关联账号/ }).click();
    await screen.findByText("张强");
    const matchedRow = screen.getByText("张强").closest("tr");
    const matchedActions = within(matchedRow as HTMLElement);
    expect(matchedRow?.querySelector("details")).not.toHaveAttribute("open");
    await matchedActions.getByText("更多操作").click();
    await matchedActions.getByRole("button", { name: "发放 Key" }).click();
    const dialog = screen.getByRole("dialog");
    expect((within(dialog).getByRole("combobox", { name: "发放项目" }) as HTMLSelectElement).value).toBe("p1");
    await within(dialog).getByRole("button", { name: "确认发放 Key" }).click();
    await waitFor(() => expect(issueBody).not.toBe(""));
    expect(JSON.parse(issueBody)).toEqual({ external_id: "e3", project_id: "p1" });
    expect(issueCalls).toBe(1);
    await waitFor(() => expect(issued).toContain("thk_synthetic_issued_key_123456789012"));
    window.removeEventListener("tokenhub-issued-key", onWindow);
  });

  it("binds a default project for an already matched employee", async () => {
    let bindBody = "";
    let bindCalls = 0;
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [{ ...candidates[2], employee: { ...candidates[2].employee!, admin_user_id: "u3" } }] }), { status: 200 }));
      if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [{ id: "p1", name: "项目一", status: "active" }, { id: "p2", name: "项目二", status: "active" }] }), { status: 200 }));
      if (url.includes("contact-sync/bind-project")) {
        bindCalls++;
        bindBody = String(init?.body);
        return Promise.resolve(new Response(JSON.stringify({ success: true, external_id: "e3", project_id: "p2" }), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    }));
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.getByRole("button", { name: /已有关联账号/ }).click();
    await screen.findByText("张强");
    const matchedActions = within(screen.getByText("张强").closest("tr") as HTMLElement);
    await matchedActions.getByText("更多操作").click();
    await matchedActions.getByRole("button", { name: "绑定项目" }).click();
    const dialog = screen.getByRole("dialog");
    expect((within(dialog).getByRole("combobox", { name: "发放项目" }) as HTMLSelectElement).value).toBe("p1");
    fireEvent.change(within(dialog).getByRole("combobox", { name: "发放项目" }), { target: { value: "p2" } });
    await within(dialog).getByRole("button", { name: "确认绑定" }).click();
    await waitFor(() => expect(bindBody).not.toBe(""));
    expect(JSON.parse(bindBody)).toEqual({ external_id: "e3", project_id: "p2" });
    expect(bindCalls).toBe(1);
  });

  it("restores the successful baseline while an empty snapshot awaits explicit confirmation", async () => {
    const confirmations: unknown[] = [];
    let confirmed = false;
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [candidates[0]], has_successful_sync: true })));
      if (url.includes("contact-sync/status")) return Promise.resolve(new Response(JSON.stringify({ status: "awaiting_empty_confirmation", job_id: "empty-1", employees: 0 })));
      if (url.includes("contact-sync/run")) {
        confirmations.push(JSON.parse(String(init?.body)));
        confirmed = true;
        return Promise.resolve(new Response(JSON.stringify({ status: "succeeded", job_id: "empty-1", employees: 0 })));
      }
      return Promise.resolve(new Response(JSON.stringify({ data: [] })));
    }));
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    await screen.findByRole("button", { name: "待创建账号 (1)" });
    expect(confirmed).toBe(false);
    fireEvent.click(await screen.findByRole("button", { name: "审查空通讯录" }));
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("已有员工可能全部被标记为离职");
    fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));
    expect(confirmed).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "审查空通讯录" }));
    fireEvent.click(screen.getByRole("button", { name: "确认采用空通讯录" }));
    await waitFor(() => expect(confirmations).toEqual([{ confirm_empty_job_id: "empty-1" }]));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("leaves all employee checkboxes unchecked initially", async () => {
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
      const url = String(input);
      return Promise.resolve(url.includes("contact-sync/candidates")
        ? new Response(JSON.stringify({ data: [candidates[0]] }), { status: 200 })
        : new Response(JSON.stringify({ data: [{ id: "project-1", name: "Project", status: "active" }] }), { status: 200 }));
    }));
    render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [] }, keys: [] } as unknown as AppData} onNotice={() => undefined} />);
    const checkbox = await screen.findByRole("checkbox", { name: "选择 李明" });
    await waitFor(() => expect(checkbox).not.toBeChecked());
  });
});

function provisionedAccountApi(options: {
  provisionResult: Record<string, unknown>;
  patch: (init?: RequestInit) => Response;
  onPatchBody?: (body: string) => void;
}) {
  return vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url.includes("contact-sync/candidates")) return Promise.resolve(new Response(JSON.stringify({ data: [candidates[0]] }), { status: 200 }));
    if (url.includes("/api/admin/projects")) return Promise.resolve(new Response(JSON.stringify({ data: [{ id: "prj_a", name: "石器时代", team_id: "team_2", status: "active" }] }), { status: 200 }));
    if (url.includes("contact-sync/provision-preview")) {
      return Promise.resolve(new Response(JSON.stringify({ data: [{ external_id: "e1", name: "李明", username: "liming", email: "lm@suijin.com", password: "Lm@123" }] }), { status: 200 }));
    }
    if (url.includes("contact-sync/provision")) return Promise.resolve(new Response(JSON.stringify({ results: [options.provisionResult] }), { status: 200 }));
    if (url.includes("/api/admin/users/")) {
      options.onPatchBody?.(String(init?.body));
      return Promise.resolve(options.patch(init));
    }
    return Promise.resolve(new Response("{}", { status: 200 }));
  });
}

async function provisionOneAccount(onNotice: (message: string) => void = () => undefined) {
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute("open", ""); } });
  Object.defineProperty(HTMLDialogElement.prototype, "close", { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute("open"); } });
  render(<ContactSyncView api={{ baseURL: "http://localhost:8080", adminToken: "session" }} data={{ resources: { teams: [{ id: "team_2", name: "极境", kind: "teams", status: "active" }] }, keys: [] } as unknown as AppData} onNotice={onNotice} />);
  await screen.findByRole("checkbox", { name: "选择 李明" });
  fireEvent.click(screen.getByRole("checkbox", { name: "选择 李明" }));
  fireEvent.click(screen.getByRole("button", { name: "建号" }));
  const dialog = screen.getByRole("dialog");
  expect(await within(dialog).findByRole("textbox", { name: "李明 用户名" })).toHaveValue("liming");
  fireEvent.click(within(dialog).getByRole("button", { name: "确认建号" }));
  await screen.findByRole("button", { name: "编辑" });
}

describe("provisioned account editing", () => {
  it("updates the real account and clears the initial password after a password change", async () => {
    let patchBody = "";
    const notices: string[] = [];
    vi.stubGlobal("fetch", provisionedAccountApi({
      provisionResult: { external_id: "e1", admin_user: { id: "usr_new", username: "liming", email: "lm@suijin.com" }, username: "liming", email: "lm@suijin.com", initial_password: "Lm@123" },
      patch: () => new Response(JSON.stringify({ id: "usr_new", username: "li-ming2", email: "lm2@suijin.com" }), { status: 200 }),
      onPatchBody: (body) => { patchBody = body; },
    }));
    await provisionOneAccount((message) => notices.push(message));
    fireEvent.click(screen.getByRole("button", { name: "编辑" }));
    fireEvent.change(screen.getByRole("textbox", { name: "李明 用户名" }), { target: { value: "li-ming2" } });
    fireEvent.change(screen.getByRole("textbox", { name: "李明 邮箱" }), { target: { value: "lm2@suijin.com" } });
    fireEvent.change(screen.getByLabelText("李明 新密码"), { target: { value: "New@123" } });
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patchBody).not.toBe(""));
    expect(JSON.parse(patchBody)).toEqual({ username: "li-ming2", email: "lm2@suijin.com", password: "New@123" });
    expect(await screen.findByRole("button", { name: "编辑" })).toBeTruthy();
    await waitFor(() => expect(screen.getByText("li-ming2")).toBeTruthy());
    expect(screen.queryByText("Lm@123")).toBeNull();
    expect(notices).toContain("账号信息已保存");
  });

  it("keeps the initial password when the password field is left blank", async () => {
    let patchBody = "";
    vi.stubGlobal("fetch", provisionedAccountApi({
      provisionResult: { external_id: "e1", admin_user: { id: "usr_new", username: "liming", email: "lm@suijin.com" }, username: "liming", email: "lm@suijin.com", initial_password: "Lm@123" },
      patch: () => new Response(JSON.stringify({ id: "usr_new", username: "li-ming2", email: "lm@suijin.com" }), { status: 200 }),
      onPatchBody: (body) => { patchBody = body; },
    }));
    await provisionOneAccount();
    fireEvent.click(screen.getByRole("button", { name: "编辑" }));
    fireEvent.change(screen.getByRole("textbox", { name: "李明 用户名" }), { target: { value: "li-ming2" } });
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patchBody).not.toBe(""));
    expect(JSON.parse(patchBody)).toEqual({ username: "li-ming2", email: "lm@suijin.com" });
    expect(await screen.findByText("Lm@123")).toBeTruthy();
  });

  it("keeps the row unchanged and drops the typed password when saving fails", async () => {
    vi.stubGlobal("fetch", provisionedAccountApi({
      provisionResult: { external_id: "e1", admin_user: { id: "usr_new", username: "liming", email: "lm@suijin.com" }, username: "liming", email: "lm@suijin.com", initial_password: "Lm@123" },
      patch: () => new Response(JSON.stringify({ error: { message: "Username already exists" } }), { status: 409 }),
    }));
    await provisionOneAccount();
    fireEvent.click(screen.getByRole("button", { name: "编辑" }));
    fireEvent.change(screen.getByRole("textbox", { name: "李明 用户名" }), { target: { value: "taken" } });
    fireEvent.change(screen.getByLabelText("李明 新密码"), { target: { value: "New@123" } });
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Username already exists");
    expect(screen.getByRole("textbox", { name: "李明 用户名" })).toHaveValue("taken");
    expect(screen.getByLabelText("李明 新密码")).toHaveValue("");
    fireEvent.click(screen.getByRole("button", { name: "取消" }));
    expect(await screen.findByText("Lm@123")).toBeTruthy();
    expect(screen.getByText("liming")).toBeTruthy();
  });
});
