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
  await expect(unseenRow.getByRole("button", { name: "查看离职处置" })).toBeVisible();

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

test("contact-sync disables an unseen account with its user id only", async ({ page, api }) => {
  setup(api);
  await page.goto("/contact-sync");
  await page.getByRole("button", { name: "不在通讯录中" }).click();

  const unseenRow = page.getByRole("row").filter({ hasText: unseen.admin_user.name });
  await unseenRow.locator("summary").click();
  await unseenRow.getByRole("button", { name: "查看离职处置" }).click();
  const dialog = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "离职处置确认" }) });
  await expect(dialog).toContainText(unseen.admin_user.name);
  await dialog.getByRole("button", { name: "确认停用账号与 Key" }).click();
  await expect.poll(() => api.calls.filter(call => call.path.endsWith("/deactivate")).map(call => call.body)).toEqual([
    { user_id: unseen.admin_user.id },
  ]);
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
    if (!started) return { json: { status: "failed", finished_at: "2026-04-15T04:45:52Z", error: "Synthetic directory error" } };
    statusReads += 1;
    return { json: statusReads === 1
      ? { job_id: "synthetic-sync-1", status: "running", departments: 2, employees: 1, failed_departments: 0 }
      : { job_id: "synthetic-sync-1", status: "succeeded", finished_at: "2026-04-15T04:50:23Z", departments: 2, employees: 1, failed_departments: 0 } };
  });

  await page.goto("/contact-sync");
  await expect(page.getByText(/上次同步失败 · .* · Synthetic directory error/)).toBeVisible();
  await page.reload();
  const failed = page.locator(".contact-sync-heading-status.is-failed");
  const failureTime = await page.evaluate(() => new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium", timeStyle: "medium" }).format(new Date("2026-04-15T04:45:52Z")));
  await expect(failed).toHaveText(`上次同步失败 · ${failureTime} · Synthetic directory error`);
  await expect(page.locator(".contact-sync-heading .contact-sync-heading-status.is-failed")).toHaveCount(1);
  for (const width of [375, 768, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    await expect(page.getByRole("heading", { name: "通讯录同步", exact: true })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath(`contact-sync-${width}.png`), animations: "disabled" });
    const pageWidth = await page.evaluate(() => ({ viewport: window.innerWidth, document: document.documentElement.scrollWidth }));
    expect(pageWidth.document).toBeLessThanOrEqual(pageWidth.viewport);
    const heading = await page.locator(".contact-sync-heading").boundingBox();
    const status = await failed.boundingBox();
    const intro = await page.locator(".contact-sync-heading > div p").boundingBox();
    expect(status!.x).toBeGreaterThanOrEqual(heading!.x);
    expect(status!.x + status!.width).toBeLessThanOrEqual(heading!.x + heading!.width);
    if (width === 375) expect(status!.y).toBeGreaterThanOrEqual(intro!.y + intro!.height);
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
  await expect(failed).toHaveCount(0);
  const successTime = await page.evaluate(() => new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium", timeStyle: "medium" }).format(new Date("2026-04-15T04:50:23Z")));
  const succeeded = page.locator(".contact-sync-heading-status.is-success");
  await expect(succeeded).toHaveText(`上次同步成功 · ${successTime} · 1 名员工`, { timeout: 5000 });
  await expect(page.locator(".contact-sync-heading .contact-sync-heading-status.is-success")).toHaveCount(1);
  await expect(page.locator(".contact-sync-view > .contact-sync-status")).toHaveCount(0);
  await expect(page.locator(".status-line.success")).toHaveCount(0);
  await capture(page, testInfo, page.locator(".contact-sync-view"), "contact-sync-complete", "同步结果在标题区内展示，不遮挡搜索与表格", "viewport");
  await expect.poll(() => candidateLoads).toBe(3);
  expect(statusReads).toBeGreaterThanOrEqual(2);
  await page.reload();
  await expect(succeeded).toHaveText(`上次同步成功 · ${successTime} · 1 名员工`);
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
  const menu = row.locator(".contact-sync-actions-menu");
  for (const width of [375, 768, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    await more.scrollIntoViewIfNeeded();
    const rowHeight = await row.evaluate(element => element.getBoundingClientRect().height);
    await more.click();
    await expect(menu).toBeVisible();
    expect(await row.evaluate(element => element.getBoundingClientRect().height)).toBe(rowHeight);
    const bounds = await menu.boundingBox();
    expect(bounds).not.toBeNull();
    expect(bounds!.x).toBeGreaterThanOrEqual(0);
    expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(width);
    expect(bounds!.y + bounds!.height).toBeLessThanOrEqual(900);
    const bind = await row.getByRole("button", { name: "绑定项目" }).boundingBox();
    const issue = await row.getByRole("button", { name: "发放 Key" }).boundingBox();
    expect(issue!.y).toBeGreaterThanOrEqual(bind!.y + bind!.height);
    expect(Math.abs(issue!.x - bind!.x)).toBeLessThan(1);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    await capture(page, testInfo, page.locator(".contact-sync-view"), `contact-sync-dropdown-${width}`, "操作纵向下拉且不超出视口", "viewport");
    await page.getByRole("heading", { name: "通讯录同步", exact: true }).click();
    await expect(menu).toBeHidden();
  }
  await page.setViewportSize({ width: 1280, height: 380 });
  await more.evaluate(element => { element.style.position = "fixed"; element.style.bottom = "16px"; });
  await more.click();
  await expect(menu).toBeVisible();
  const triggerBounds = await more.boundingBox();
  const menuBounds = await menu.boundingBox();
  expect(menuBounds!.y + menuBounds!.height).toBeLessThanOrEqual(triggerBounds!.y);
  await page.keyboard.press("Escape");
  await expect(more).toBeFocused();
  await more.evaluate(element => { element.style.removeProperty("position"); element.style.removeProperty("bottom"); });
  await page.setViewportSize({ width: 1280, height: 900 });
  await more.click();
  await page.keyboard.press("Tab");
  await expect(row.getByRole("button", { name: "绑定项目" })).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(row.getByRole("button", { name: "发放 Key" })).toBeFocused();
  await capture(page, testInfo, page.locator(".contact-sync-view"), "contact-sync-more-actions", "更多操作纵向展开，不改变表格行高", "viewport");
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

test("contact-sync provisions a suggested employee without switching tabs", async ({ page, api }) => {
  const employee = { id: "employee_suggested", external_id: "union_suggested", name: "合成待确认员工", employee_no: "SYN-SUG" };
  const suggested = { state: "suggested", key_count: 0, employee, match_candidates: [{ ...user, id: "user_suggested", name: employee.name }] };
  api.respond("GET", "/api/admin/contact-sync/candidates", { data: [suggested] });
  api.respond("GET", "/api/admin/api-keys", { data: [] });
  api.respond("GET", "/api/admin/resources/teams", { data: [] });
  api.respond("GET", "/api/admin/contact-sync/status", { status: "idle" });
  api.define("POST", "/api/admin/contact-sync/provision-preview", request => {
    expect(request.body).toEqual({ external_ids: [employee.external_id] });
    return { json: { data: [{ external_id: employee.external_id, name: employee.name, username: "synthetic.second", email: "second@example.test", password: "Synthetic@123" }] } };
  });
  api.define("POST", "/api/admin/contact-sync/provision", request => {
    expect(request.body).toEqual({ external_ids: [employee.external_id], project_id: project.id, overrides: { [employee.external_id]: { username: "synthetic.second", email: "second@example.test", password: "Synthetic@123", project_id: project.id } } });
    return { json: { results: [] } };
  });

  await page.goto("/contact-sync");
  const existingTab = page.getByRole("button", { name: "已有关联账号", exact: true });
  await existingTab.click();
  const row = page.getByRole("row").filter({ hasText: employee.name });
  await row.locator("summary").click();
  await row.getByRole("button", { name: "建号" }).click();
  const dialog = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "建号" }) });
  await expect(dialog).toContainText("已选择 1 人");
  await expect(dialog.getByRole("textbox", { name: `${employee.name} 用户名` })).toHaveValue("synthetic.second");
  await expect(existingTab).toHaveAttribute("aria-pressed", "true");
  await dialog.getByRole("button", { name: "确认建号" }).click();
  await expect(dialog).not.toBeVisible();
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
  const provisionButton = page.getByRole("button", { name: "建号", exact: true });
  await expect(provisionButton).toBeDisabled();
  await expect(provisionButton).toHaveCSS("cursor", "default");
  const row = page.getByRole("row").filter({ hasText: employee.name });
  await row.getByRole("checkbox", { name: "选择 合成新员工" }).check();
  await expect(provisionButton).toBeEnabled();
  await expect(provisionButton).toHaveCSS("cursor", "pointer");
  await provisionButton.click();
  const provisionDialog = page.getByRole("dialog").filter({ has: page.getByRole("heading", { name: "建号" }) });
  await expect(provisionDialog).toContainText(project.name);
  const teamField = provisionDialog.getByLabel("团队");
  await expect(teamField).toHaveValue("UI Review Team");
  await teamField.focus();
  await expect(teamField).toHaveCSS("outline-style", "none");
  await expect(teamField).toHaveCSS("box-shadow", /0px 0px 0px 3px/);
  await expect(teamField).toHaveCSS("border-radius", "11px");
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
