import type { APIKey } from "../../features/admin/core/types";
import { capture, expect, test } from "./harness";
import { project, user } from "./fixtures/shell";
import type { MockAPI } from "./network";

const departed = {
  state: "departed",
  key_count: 1,
  employee: { id: "employee_departed", external_id: "union_departed", name: "合成离职员工", employee_no: "SYN-01", admin_user_id: "user_departed" },
  admin_user: { ...user, id: "user_departed", username: "synthetic.departed", name: "合成离职员工" },
};
const unseen = {
  state: "unseen",
  key_count: 0,
  admin_user: { ...user, id: "user_unseen", username: "synthetic.unseen", name: "合成从未出现账号" },
};
const key: APIKey = {
  id: "key_departed", project_id: project.id, owner_user_id: "user_departed", name: "合成员工 Key", group: "test",
  key_prefix: "thk_synthetic", key_suffix: "0001", allowed_models: [], status: "active", last_used_at: "2026-01-02T03:04:05Z",
};

function setup(api: MockAPI) {
  api.respond("GET", "/api/admin/contact-sync/candidates", { data: [departed, unseen] });
  api.respond("GET", "/api/admin/api-keys", { data: [key] });
  api.respond("GET", "/api/admin/resources/teams", { data: [] });
  api.respond("GET", "/api/admin/contact-sync/status", { status: "idle" });
  api.respond("POST", "/api/admin/contact-sync/deactivate", { success: true });
}

test("contact-sync shows departed disposition and disables account and keys atomically", async ({ page, api }, testInfo) => {
  setup(api);
  await page.goto("/contact-sync");
  await page.getByRole("button", { name: "不在通讯录中" }).click();

  const unseenRow = page.getByRole("row").filter({ hasText: unseen.admin_user.name });
  await expect(unseenRow).toBeVisible();
  await expect(unseenRow.getByRole("button", { name: "人工认领" })).toBeHidden();
  await capture(page, testInfo, page.locator(".contact-sync-view"), "contact-sync-unified-actions", "不在通讯录中行统一显示更多操作", "viewport");
  await unseenRow.locator("summary").click();
  await expect(unseenRow.getByRole("button", { name: "人工认领" })).toBeVisible();
  await expect(unseenRow.getByRole("button", { name: "查看离职处置" })).toHaveCount(0);

  const departedRow = page.getByRole("row").filter({ hasText: departed.employee.name });
  await expect(departedRow.getByRole("button", { name: "查看离职处置" })).toBeHidden();
  await departedRow.locator("summary").click();
  await departedRow.getByRole("button", { name: "查看离职处置" }).click();
  const dialog = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "离职处置确认" }) });
  await expect(dialog).toContainText(key.name);
  await expect(dialog).toContainText(project.name);
  await expect(dialog).toContainText("active");
  await capture(page, testInfo, dialog, "contact-sync-departed-review", "确认前查看离职员工的 Key 与最后使用信息", "viewport");

  await dialog.getByRole("button", { name: "确认停用账号与 Key" }).click();
  await expect.poll(() => api.calls.filter(call => call.path.endsWith("/deactivate")).map(call => call.body)).toEqual([
    { external_id: departed.employee.external_id, user_id: departed.admin_user.id },
  ]);
  expect(api.calls.filter(call => call.method === "PATCH")).toEqual([]);
});

test("contact-sync runs using only synthetic API fixtures", async ({ page, api }, testInfo) => {
  let candidateLoads = 0;
  let statusReads = 0;
  let started = false;
  const employee = { id: "employee_sync", external_id: "union_sync", name: "本地合成员工", employee_no: "SYN-SYNC", join_time: 3 };
  api.define("GET", "/api/admin/contact-sync/candidates", () => {
    candidateLoads += 1;
    return { json: { data: [{ state: "new", key_count: 0, employee }] } };
  });
  api.respond("GET", "/api/admin/api-keys", { data: [] });
  api.respond("GET", "/api/admin/resources/teams", { data: [] });
  api.define("POST", "/api/admin/contact-sync/run", () => {
    started = true;
    return { status: 202, json: { job_id: "synthetic-sync-1", status: "running", departments: 0, employees: 0, failed_departments: 0 } };
  });
  api.define("GET", "/api/admin/contact-sync/status", () => {
    if (!started) return { json: { status: "idle" } };
    statusReads += 1;
    return { json: statusReads === 1
      ? { job_id: "synthetic-sync-1", status: "running", departments: 2, employees: 1, failed_departments: 0 }
      : { job_id: "synthetic-sync-1", status: "succeeded", departments: 2, employees: 1, failed_departments: 0 } };
  });

  await page.goto("/contact-sync");
  for (const width of [375, 768, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    await expect(page.getByRole("heading", { name: "通讯录同步", exact: true })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath(`contact-sync-${width}.png`), animations: "disabled" });
    const pageWidth = await page.evaluate(() => ({ viewport: window.innerWidth, document: document.documentElement.scrollWidth }));
    expect(pageWidth.document).toBeLessThanOrEqual(pageWidth.viewport);
    if (width === 375) {
      const targetHeights = await page.locator(".contact-sync-toolbar .button, .contact-sync-tab").evaluateAll((buttons) => buttons.map((button) => button.getBoundingClientRect().height));
      expect(targetHeights.length).toBeGreaterThan(0);
      expect(targetHeights.every((height) => height >= 44)).toBe(true);
    }
  }
  await page.setViewportSize({ width: 1280, height: 900 });
  await expect(page.getByRole("button", { name: "开始同步" })).toBeVisible();
  await capture(page, testInfo, page.locator(".contact-sync-view"), "contact-sync-start", "通讯录页顶部提供同步触发入口", "viewport");
  await page.getByRole("button", { name: "开始同步" }).click();
  await expect(page.getByRole("button", { name: "同步中…" })).toBeVisible();
  await expect(page.getByRole("status")).toContainText("2 个部门");
  await expect(page.getByText("同步完成：1 名员工，失败部门 0")).toBeVisible({ timeout: 5000 });
  await expect(page.locator(".status-line.success")).toHaveCount(0);
  await capture(page, testInfo, page.locator(".contact-sync-view"), "contact-sync-complete", "同步结果以内嵌状态显示，不遮挡工作区", "viewport");
  expect(candidateLoads).toBe(2);
  expect(statusReads).toBeGreaterThanOrEqual(2);
  expect(api.calls.filter(call => call.path.startsWith("/api/admin/contact-sync/")).map(call => [call.method, call.path])).toContainEqual(["POST", "/api/admin/contact-sync/run"]);
  api.assertClean();
});

test("contact-sync restores an empty snapshot and requires explicit confirmation", async ({ page, api }, testInfo) => {
  let confirmed = false;
  api.define("GET", "/api/admin/contact-sync/candidates", () => ({ json: { data: [departed], has_successful_sync: true } }));
  api.respond("GET", "/api/admin/contact-sync/status", { status: "awaiting_empty_confirmation", job_id: "empty-synthetic", employees: 0 });
  api.respond("GET", "/api/admin/api-keys", { data: [key] });
  api.respond("GET", "/api/admin/resources/teams", { data: [] });
  api.define("POST", "/api/admin/contact-sync/run", request => {
    expect(request.body).toEqual({ confirm_empty_job_id: "empty-synthetic" });
    confirmed = true;
    return { json: { status: "succeeded", job_id: "empty-synthetic", employees: 0, failed_departments: 0 } };
  });
  await page.goto("/contact-sync");
  await expect(page.getByRole("button", { name: "不在通讯录中 (1)", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "审查空通讯录" }).click();
  const dialog = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "确认空通讯录" }) });
  await expect(dialog).toContainText("已有员工可能全部被标记为离职");
  await capture(page, testInfo, dialog, "contact-sync-empty-confirmation", "空通讯录需要确认后才能改变离职判断基准", "viewport");
  expect(confirmed).toBe(false);
  await dialog.getByRole("button", { name: "取消", exact: true }).click();
  await page.setViewportSize({ width: 375, height: 900 });
  await page.getByRole("button", { name: "审查空通讯录" }).click();
  await expect(dialog).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(375);
  await capture(page, testInfo, dialog, "contact-sync-empty-confirmation-mobile", "移动端空通讯录确认", "viewport");
  await dialog.getByRole("button", { name: "确认采用空通讯录" }).click();
  await expect(dialog).toBeHidden();
  expect(confirmed).toBe(true);
  expect(api.calls.filter(call => call.path.endsWith("/run"))).toHaveLength(1);
  api.assertClean();
});

test("contact-sync lets an unseen account claim a different-name directory employee", async ({ page, api }, testInfo) => {
  const employee = { id: "employee_huang_rong", external_id: "union_huang_rong", name: "黄容", employee_no: "SYN-HR" };
  const account = { state: "unseen", key_count: 0, admin_user: { ...user, id: "user_huang_rong", username: "synthetic.huang", name: "黄蓉" } };
  api.respond("GET", "/api/admin/contact-sync/candidates", { data: [{ state: "new", key_count: 0, employee }, account] });
  api.respond("GET", "/api/admin/api-keys", { data: [] });
  api.respond("GET", "/api/admin/resources/teams", { data: [] });
  api.respond("GET", "/api/admin/contact-sync/status", { status: "idle" });
  api.respond("POST", "/api/admin/contact-sync/reconcile", { data: { success: true, external_id: employee.external_id, admin_user_id: account.admin_user.id } });

  await page.goto("/contact-sync");
  await page.getByRole("button", { name: "不在通讯录中" }).click();
  const unseenRow = page.getByRole("row").filter({ hasText: account.admin_user.name });
  await unseenRow.locator("summary").click();
  await unseenRow.getByRole("button", { name: "人工认领" }).click();
  const dialog = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "人工认领通讯录员工" }) });
  await expect(dialog).toContainText(account.admin_user.username);
  const employeeRow = dialog.getByRole("row").filter({ hasText: employee.name });
  await capture(page, testInfo, dialog, "contact-sync-reconcile-review", "核对姓名不同的账号与通讯录员工后确认人工认领", "viewport");
  await employeeRow.getByRole("button", { name: "确认认领" }).click();
  await expect.poll(() => api.calls.filter(call => call.path.endsWith("/reconcile")).map(call => call.body)).toEqual([
    { external_id: employee.external_id, user_id: account.admin_user.id },
  ]);
  api.assertClean();
});

test("contact-sync reissues a Key for an already matched employee", async ({ page, api }, testInfo) => {
  const employee = { id: "employee_matched", external_id: "union_matched", name: "合成已绑定员工", employee_no: "SYN-03", admin_user_id: "user_matched", project_id: project.id, join_time: 2 };
  api.respond("GET", "/api/admin/contact-sync/candidates", { data: [{ state: "matched", key_count: 0, employee }] });
  api.respond("GET", "/api/admin/api-keys", { data: [] });
  api.respond("GET", "/api/admin/resources/teams", { data: [] });
  api.respond("GET", "/api/admin/contact-sync/status", { status: "idle" });
  api.define("POST", "/api/admin/contact-sync/issue-key", request => {
    expect(request.body).toEqual({ external_id: employee.external_id, project_id: project.id });
    return { status: 201, json: { id: "key_matched", api_key: "thk_synthetic_matched_key_123456789012", name: employee.name, project_id: project.id, owner_user_id: employee.admin_user_id, plain_text_visible_once: true } };
  });

  await page.goto("/contact-sync");
  await page.getByRole("button", { name: "已有关联账号" }).click();
  const row = page.getByRole("row").filter({ hasText: employee.name });
  await expect(row.getByRole("button", { name: "绑定项目" })).toBeHidden();
  await expect(row.getByRole("button", { name: "发放 Key" })).toBeHidden();
  await capture(page, testInfo, row, "contact-sync-matched-row", "已绑定员工行仅显示更多操作入口", "viewport");
  const more = row.locator("summary");
  await more.focus();
  await page.keyboard.press("Enter");
  await expect(row.getByRole("button", { name: "绑定项目" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(more).toBeFocused();
  await expect(row.getByRole("button", { name: "发放 Key" })).toBeHidden();
  await more.click();
  await capture(page, testInfo, row, "contact-sync-more-actions", "更多操作展开后保留项目绑定与补发 Key", "viewport");
  await row.getByRole("button", { name: "发放 Key" }).click();
  await expect(row.locator("details")).not.toHaveAttribute("open");
  const dialog = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "发放 Key" }) });
  await expect(dialog.getByRole("combobox", { name: "发放项目" })).toHaveValue(project.id);
  await capture(page, testInfo, dialog, "contact-sync-issue-key", "建号后仍可为已绑定员工补发 Key", "viewport");
  await dialog.getByRole("button", { name: "确认发放 Key" }).click();
  const keyDialog = page.getByRole("dialog", { name: "使用 API Key" });
  await expect(keyDialog.getByRole("textbox", { name: "完整 Key" })).toHaveValue("thk_synthetic_matched_key_123456789012");
  api.assertClean();
});

test("contact-sync provisions a selected employee and displays the issued key once", async ({ page, api }, testInfo) => {
  const employee = {
    id: "employee_new", external_id: "union_new", name: "合成新员工", employee_no: "SYN-02",
    pinyin_full: "hechengxinyuangong", initials: "hcxxyg", join_time: 1,
  };
  api.respond("GET", "/api/admin/contact-sync/candidates", { data: [{ state: "new", key_count: 0, employee }] });
  api.respond("GET", "/api/admin/api-keys", { data: [] });
  api.respond("GET", "/api/admin/resources/teams", { data: [{ id: "team_ui", name: "UI Review Team" }] });
  api.respond("GET", "/api/admin/contact-sync/status", { status: "idle" });
  api.respond("POST", "/api/admin/contact-sync/provision-preview", { data: [{ external_id: employee.external_id, name: employee.name, username: "synthetic.new", email: "synthetic@suijin.com", password: "Synthetic@123" }] });
  api.respond("POST", "/api/admin/contact-sync/provision", {
    success: 1, failed: 0,
    results: [{ external_id: employee.external_id, admin_user: { ...user, id: "user_new", username: "synthetic.new" }, username: "synthetic.new", email: "synthetic@suijin.com", initial_password: "Synthetic@123" }],
  });
  api.define("POST", "/api/admin/contact-sync/issue-key", request => {
    expect(request.body).toEqual({ external_id: employee.external_id, project_id: project.id });
    return { status: 201, json: { id: "key_new", api_key: "thk_synthetic_contact_sync_key_123456789012", name: employee.name, project_id: project.id, owner_user_id: "user_new", plain_text_visible_once: true } };
  });

  await page.goto("/contact-sync");
  const row = page.getByRole("row").filter({ hasText: employee.name });
  await row.getByRole("checkbox", { name: "选择 合成新员工" }).check();
  await page.getByRole("button", { name: "建号", exact: true }).click();
  const provisionDialog = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "建号" }) });
  await expect(provisionDialog).toContainText(project.name);
  await expect(provisionDialog.getByLabel("团队")).toHaveValue("UI Review Team");
  await capture(page, testInfo, provisionDialog, "contact-sync-provision-review", "核对合成员工和项目后确认建号", "viewport");
  await provisionDialog.getByRole("button", { name: "确认建号" }).click();
  await page.getByRole("button", { name: "发放下一个 Key" }).click();

  const keyDialog = page.getByRole("dialog", { name: "使用 API Key" });
  await expect(keyDialog.getByRole("textbox", { name: "完整 Key" })).toHaveValue("thk_synthetic_contact_sync_key_123456789012");
  await keyDialog.locator(".api-key-access-footer button").click();
  await expect(keyDialog).not.toBeVisible();
  expect(api.calls.filter(call => call.method === "POST").map(call => [call.path, call.body])).toEqual([
    ["/api/admin/contact-sync/provision-preview", { external_ids: [employee.external_id] }],
    ["/api/admin/contact-sync/provision", { external_ids: [employee.external_id], project_id: project.id, overrides: { [employee.external_id]: { username: "synthetic.new", email: "synthetic@suijin.com", password: "Synthetic@123", project_id: project.id } } }],
    ["/api/admin/contact-sync/issue-key", { external_id: employee.external_id, project_id: project.id }],
  ]);
});


test("contact-sync keeps search visible and preserves queries across categories", async ({ page, api }, testInfo) => {
  setup(api);
  await page.goto("/contact-sync");
  const search = page.getByRole("textbox", { name: "搜索员工或账号" });
  await search.fill("synthetic.unseen");
  for (const name of ["已有关联账号", "不在通讯录中"]) {
    await page.getByRole("button", { name, exact: true }).click();
    await expect(search).toBeVisible();
    await expect(search).toHaveValue("synthetic.unseen");
  }
  await expect(page.getByRole("row").filter({ hasText: unseen.admin_user.name })).toBeVisible();
  await search.fill("no-such-account");
  await expect(page.getByText("当前分类下无匹配记录")).toBeVisible();
  await capture(page, testInfo, page.locator(".contact-sync-view"), "contact-sync-search-empty", "三个分类共用搜索框，无结果时可清空搜索", "viewport");
  await page.getByRole("button", { name: "清空搜索", exact: true }).click();
  await expect(search).toHaveValue("");
  await expect(page.getByRole("row").filter({ hasText: unseen.admin_user.name })).toBeVisible();
  api.assertClean();
});
