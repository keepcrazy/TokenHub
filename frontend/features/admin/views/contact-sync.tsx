"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { adminFetch, readAdminError } from "../resources/payloads";
import { loadProvisionProjects, provisionProjectLabel, teamIDForProject } from "../resources/contact-sync-projects";
import type { AdminUser, ApiContext, AppData, Project } from "../core/types";
import { tx, formatTranslationTemplate } from "../i18n/runtime";

export type ContactSyncEmployee = {
  id: string;
  external_id: string;
  name: string;
  employee_no?: string;
  pinyin_full?: string;
  initials?: string;
  email?: string;
  username?: string;
  department_path?: string;
  project_id?: string;
  admin_user_id?: string;
  join_time?: number;
};

export type ContactSyncCandidate = {
  employee?: ContactSyncEmployee;
  state: "matched" | "suggested" | "new" | "departed" | "unseen";
  admin_user?: AdminUser;
  match_candidates?: AdminUser[];
  key_count: number;
};

type ContactSyncTab = "new" | "existing" | "unseen";
const contactSyncPageSize = 10;

type ProvisionResult = { external_id: string; admin_user?: AdminUser; username?: string; email?: string; initial_password?: string; error?: string };
type ProvisionPreview = { external_id: string; name: string; username: string; email: string; password: string; project_id?: string; team_id?: string };

type ProvisionedCredential = Pick<ProvisionResult, "external_id" | "username" | "email" | "initial_password">;
type BatchLinkResult = { external_id: string; name: string; success: boolean; error?: string };
type ContactSyncJob = { status: "idle" | "running" | "succeeded" | "failed"; departments?: number; employees?: number; failed_departments?: number; error?: string };

export function ContactSyncView({ api, data, onNotice }: { api: ApiContext; data: AppData; onNotice: (message: string) => void }) {
  const [candidates, setCandidates] = useState<ContactSyncCandidate[]>([]);
  const [projects, setProjects] = useState<Project[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [batchLinkResults, setBatchLinkResults] = useState<BatchLinkResult[]>([]);
  const [projectID, setProjectID] = useState("");
  const [query, setQuery] = useState("");
  const [tab, setTab] = useState<ContactSyncTab>("new");
  const [pages, setPages] = useState<Record<ContactSyncTab, number>>({ new: 1, existing: 1, unseen: 1 });
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [syncJob, setSyncJob] = useState<ContactSyncJob | null>(null);
  const [hasSuccessfulSync, setHasSuccessfulSync] = useState(false);
  const [issueQueue, setIssueQueue] = useState<string[]>([]);
  const [issueProjectID, setIssueProjectID] = useState("");
  const [credentials, setCredentials] = useState<ProvisionedCredential[]>([]);
  const [previews, setPreviews] = useState<ProvisionPreview[]>([]);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState("");
  const [departedTarget, setDepartedTarget] = useState<ContactSyncCandidate | null>(null);
  const [issueTarget, setIssueTarget] = useState<ContactSyncCandidate | null>(null);
  const [issueTargetProjectID, setIssueTargetProjectID] = useState("");
  const [bindTarget, setBindTarget] = useState<ContactSyncCandidate | null>(null);
  const [bindTargetProjectID, setBindTargetProjectID] = useState("");
  const [reconcileTarget, setReconcileTarget] = useState<ContactSyncCandidate | null>(null);  const [reconcileQuery, setReconcileQuery] = useState("");
  const [disabledKeyIDs, setDisabledKeyIDs] = useState<string[]>([]);
  const [disabledUserIDs, setDisabledUserIDs] = useState<string[]>([]);
  const projectInitialized = useRef(false);
  const provisionDialogRef = useRef<HTMLDialogElement>(null);
  const departedDialogRef = useRef<HTMLDialogElement>(null);
  const issueDialogRef = useRef<HTMLDialogElement>(null);
  const bindDialogRef = useRef<HTMLDialogElement>(null);
  const reconcileDialogRef = useRef<HTMLDialogElement>(null);
  const allLinkDialogRef = useRef<HTMLDialogElement>(null);

  const teams = data.resources.teams ?? [];
  const provisionTeamName = teams.find((team) => team.id === teamIDForProject(projects, projectID))?.name ?? "";
  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const [candidateResponse, provisionProjects] = await Promise.all([
        adminFetch(api, "/api/admin/contact-sync/candidates"),
        loadProvisionProjects(api),
      ]);
      if (!candidateResponse.ok) throw new Error(await readAdminError(candidateResponse, tx("加载通讯录候选失败")));
      const payload = (await candidateResponse.json()) as { data?: ContactSyncCandidate[] };
      setCandidates(Array.isArray(payload.data) ? payload.data : []);
      setPages({ new: 1, existing: 1, unseen: 1 });
      setProjects(provisionProjects);
      if (!projectInitialized.current && provisionProjects[0]) {
        projectInitialized.current = true;
        setProjectID(provisionProjects[0].id);
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : tx("加载通讯录候选失败"));
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => { void load(); }, [load]);
  useEffect(() => {
    if (syncJob?.status !== "running") return;
    let timer = 0;
    let active = true;
    const poll = async () => {
      try {
        const response = await adminFetch(api, "/api/admin/contact-sync/status");
        if (!response.ok) throw new Error(await readAdminError(response, tx("读取同步状态失败")));
        const next = (await response.json()) as ContactSyncJob;
        if (!active) return;
        setSyncJob(next);
        if (next.status === "succeeded") {
          setHasSuccessfulSync(true);
          await load();
        } else if (next.status === "failed") {
          setError(formatTranslationTemplate(tx("同步失败：{error}"), { error: next.error ?? tx("未知错误") }));
        } else {
          timer = window.setTimeout(() => { void poll(); }, 1000);
        }
      } catch (cause) {
        if (active) {
          setError(cause instanceof Error ? cause.message : tx("读取同步状态失败"));
          timer = window.setTimeout(() => { void poll(); }, 2000);
        }
      }
    };
    timer = window.setTimeout(() => { void poll(); }, 1000);
    return () => { active = false; window.clearTimeout(timer); };
  }, [api, load, syncJob?.status]);

  const rows = useMemo(() => filterContactSyncCandidates(candidates, tab, tab === "new" ? query : ""), [candidates, query, tab]);
  const pageCount = Math.max(1, Math.ceil(rows.length / contactSyncPageSize));
  const currentPage = Math.min(pages[tab], pageCount);
  const pageOffset = (currentPage - 1) * contactSyncPageSize;
  const pageRows = rows.slice(pageOffset, pageOffset + contactSyncPageSize);
  const allLinkableRows = filterUniquelyLinkableSuggestions(candidates);
  const linkableExternalIDs = new Set(allLinkableRows.map((candidate) => candidate.employee!.external_id));
  const selectablePageRows = pageRows.filter((candidate) => candidate.state === "new" || linkableExternalIDs.has(candidate.employee?.external_id ?? ""));
  const allPageSelected = selectablePageRows.length > 0 && selectablePageRows.every((candidate) => selected.includes(candidate.employee!.external_id));

  function toggleSelected(externalID: string) {
    setBatchLinkResults([]);
    setSelected((current) => current.includes(externalID) ? current.filter((id) => id !== externalID) : [...current, externalID]);
  }

  function togglePageSelection() {
    setBatchLinkResults([]);
    const pageIDs = selectablePageRows.map((candidate) => candidate.employee!.external_id);
    setSelected((current) => allPageSelected
      ? current.filter((id) => !pageIDs.includes(id))
      : [...new Set([...current, ...pageIDs])]);
  }

  const selectedRows = candidates.filter((candidate) => candidate.state === "new" && selected.includes(candidate.employee?.external_id ?? ""));
  const selectedSuggestedRows = allLinkableRows.filter((candidate) => selected.includes(candidate.employee?.external_id ?? ""));

  async function startSync() {
    setBatchLinkResults([]);
    setBusy(true);
    setError("");
    try {
      const response = await adminFetch(api, "/api/admin/contact-sync/run", { method: "POST" });
      if (!response.ok) throw new Error(await readAdminError(response, tx("启动通讯录同步失败")));
      const job = (await response.json()) as ContactSyncJob;
      setSyncJob(job);
      if (job.status === "succeeded") setHasSuccessfulSync(true);
      if (job.status === "failed") setError(formatTranslationTemplate(tx("同步失败：{error}"), { error: job.error ?? tx("未知错误") }));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : tx("启动通讯录同步失败"));
    } finally {
      setBusy(false);
    }
  }

  async function openProvisionPreview() {
    const externalIDs = selectedRows.map((candidate) => candidate.employee!.external_id);
    if (!externalIDs.length || externalIDs.length > 100) return;
    setPreviewLoading(true);
    setPreviewError("");
    setPreviews([]);
    provisionDialogRef.current?.showModal();
    try {
      const response = await adminFetch(api, "/api/admin/contact-sync/provision-preview", { method: "POST", body: JSON.stringify({ external_ids: externalIDs }) });
      if (!response.ok) throw new Error(await readAdminError(response, tx("加载建号预览失败")));
      const payload = (await response.json()) as { data?: ProvisionPreview[] };
      if (!Array.isArray(payload.data) || payload.data.length !== externalIDs.length || payload.data.some((item, index) => item.external_id !== externalIDs[index])) throw new Error(tx("加载建号预览失败"));
      setPreviews(payload.data);
    } catch (cause) {
      setPreviewError(cause instanceof Error ? cause.message : tx("加载建号预览失败"));
    } finally {
      setPreviewLoading(false);
    }
  }

  function editPreview(externalID: string, field: "username" | "email" | "password", value: string) {
    setPreviews((current) => current.map((item) => item.external_id === externalID ? { ...item, [field]: value } : item));
  }

  async function provisionSelected() {
    if (previewLoading || previews.length === 0 || !projectID || previews.length !== selectedRows.length || previews.some((item) => !item.username.trim() || !item.email.trim() || !item.password || !selectedRows.some((row) => row.employee?.external_id === item.external_id))) return;
    setBatchLinkResults([]);
    setBusy(true);
    setError("");
    try {
      const overrides = Object.fromEntries(previews.map((item) => [item.external_id, { username: item.username.trim(), email: item.email.trim(), password: item.password, project_id: projectID }]));
      const response = await adminFetch(api, "/api/admin/contact-sync/provision", { method: "POST", body: JSON.stringify({ external_ids: previews.map((item) => item.external_id), project_id: projectID, overrides }) });
      if (!response.ok) throw new Error(await readAdminError(response, tx("建号失败")));
      const result = (await response.json()) as { results?: ProvisionResult[] };
      const succeeded = (result.results ?? []).filter((item) => !item.error && item.admin_user?.id);
      provisionDialogRef.current?.close();
      setCredentials(succeeded.map(({ external_id, username, email, initial_password }) => ({ external_id, username, email, initial_password })));
      setIssueQueue(succeeded.map((item) => item.external_id));
      setIssueProjectID(projectID);
      setSelected([]);
      onNotice(formatTranslationTemplate(tx("完成 {provisioned} 条建号，发放 {issued} 个 Key"), { provisioned: String(succeeded.length), issued: "0" }));
      await load();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : tx("建号失败"));
    } finally {
      setBusy(false);
    }
  }

  async function issueNextKey() {
    const externalID = issueQueue[0];
    if (!externalID) return;
    setBatchLinkResults([]);
    setBusy(true);
    setError("");
    try {
      const response = await adminFetch(api, "/api/admin/contact-sync/issue-key", { method: "POST", body: JSON.stringify({ external_id: externalID, project_id: issueProjectID }) });
      if (response.status === 202) {
        setIssueQueue((current) => current.slice(1));
        onNotice(tx("已提交审批"));
        return;
      }
      if (!response.ok) throw new Error(await readAdminError(response, tx("发放 Key 失败")));
      const key = (await response.json()) as { api_key?: string };
      setIssueQueue((current) => current.slice(1));
      if (key.api_key) window.dispatchEvent(new CustomEvent("tokenhub-issued-key", { detail: key.api_key }));
      await load();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : tx("发放 Key 失败"));
    } finally {
      setBusy(false);
    }
  }

  function openBindTarget(candidate: ContactSyncCandidate) {
    setBindTarget(candidate);
    setBindTargetProjectID(candidate.employee?.project_id || projectID);
    bindDialogRef.current?.showModal();
  }

  async function bindProjectForTarget() {
    const externalID = bindTarget?.employee?.external_id;
    if (!externalID) return;
    setBusy(true);
    setError("");
    try {
      const response = await adminFetch(api, "/api/admin/contact-sync/bind-project", { method: "POST", body: JSON.stringify({ external_id: externalID, project_id: bindTargetProjectID }) });
      if (!response.ok) throw new Error(await readAdminError(response, tx("绑定项目失败")));
      bindDialogRef.current?.close();
      setBindTarget(null);
      onNotice(tx("项目绑定成功"));
      await load();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : tx("绑定项目失败"));
    } finally {
      setBusy(false);
    }
  }

  function openIssueTarget(candidate: ContactSyncCandidate) {
    setIssueTarget(candidate);
    setIssueTargetProjectID(candidate.employee?.project_id || projectID);
    issueDialogRef.current?.showModal();
  }

  async function issueKeyForTarget() {
    const externalID = issueTarget?.employee?.external_id;
    if (!externalID) return;
    setBatchLinkResults([]);
    setBusy(true);
    setError("");
    try {
      const response = await adminFetch(api, "/api/admin/contact-sync/issue-key", { method: "POST", body: JSON.stringify({ external_id: externalID, project_id: issueTargetProjectID }) });
      if (response.status === 202) {
        issueDialogRef.current?.close();
        setIssueTarget(null);
        onNotice(tx("已提交审批"));
        return;
      }
      if (!response.ok) throw new Error(await readAdminError(response, tx("发放 Key 失败")));
      const key = (await response.json()) as { api_key?: string };
      issueDialogRef.current?.close();
      setIssueTarget(null);
      if (key.api_key) window.dispatchEvent(new CustomEvent("tokenhub-issued-key", { detail: key.api_key }));
      onNotice(tx("Key 发放成功"));
      await load();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : tx("发放 Key 失败"));
    } finally {
      setBusy(false);
    }
  }

  async function linkCandidate(candidate: ContactSyncCandidate) {
    const userID = candidate.match_candidates?.[0]?.id;
    const externalID = candidate.employee?.external_id;
    if (!userID || !externalID) return;
    setBatchLinkResults([]);
    setBusy(true);
    try {
      const response = await adminFetch(api, "/api/admin/contact-sync/link", { method: "POST", body: JSON.stringify({ external_id: externalID, user_id: userID }) });
      if (!response.ok) throw new Error(await readAdminError(response, tx("绑定账号失败")));
      onNotice(tx("账号绑定成功"));
      await load();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : tx("绑定账号失败"));
    } finally {
      setBusy(false);
    }
  }

  async function linkRows(rows: ContactSyncCandidate[]) {
    if (rows.length === 0) return;
    setBusy(true);
    setError("");
    setBatchLinkResults([]);
    const results: BatchLinkResult[] = [];
    try {
      for (const candidate of rows) {
        const userID = candidate.match_candidates?.[0]?.id;
        const externalID = candidate.employee?.external_id;
        const name = candidate.employee?.name ?? externalID ?? "";
        if (!userID || !externalID) {
          results.push({ external_id: externalID ?? "", name, success: false, error: tx("绑定账号失败") });
          continue;
        }
        try {
          const response = await adminFetch(api, "/api/admin/contact-sync/link", { method: "POST", body: JSON.stringify({ external_id: externalID, user_id: userID }) });
          if (!response.ok) throw new Error(await readAdminError(response, tx("绑定账号失败")));
          results.push({ external_id: externalID, name, success: true });
        } catch (cause) {
          results.push({ external_id: externalID, name, success: false, error: cause instanceof Error ? cause.message : tx("绑定账号失败") });
        }
      }
      setBatchLinkResults(results);
      setSelected([]);
      await load();
      const succeeded = results.filter((result) => result.success).length;
      const failed = results.length - succeeded;
      onNotice(formatTranslationTemplate(tx("批量绑定完成：成功 {success} 条，失败 {failed} 条"), { success: String(succeeded), failed: String(failed) }));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : tx("绑定账号失败"));
    } finally {
      setBusy(false);
    }
  }

  async function linkSelected() {
    await linkRows(selectedSuggestedRows);
  }

  async function linkAllSuggested() {
    allLinkDialogRef.current?.close();
    await linkRows(allLinkableRows);
  }

  async function reconcileCandidate(employee: ContactSyncCandidate) {
    const target = reconcileTarget;
    const userID = target?.admin_user?.id ?? target?.employee?.admin_user_id;
    const externalID = employee.employee?.external_id;
    if (!userID || !externalID || !employee.employee) return;
    setBatchLinkResults([]);
    setBusy(true);
    setError("");
    try {
      const previousExternalID = target?.state === "departed" ? target.employee?.external_id : undefined;
      const response = await adminFetch(api, "/api/admin/contact-sync/reconcile", { method: "POST", body: JSON.stringify({ external_id: externalID, user_id: userID, ...(previousExternalID ? { previous_external_id: previousExternalID } : {}) }) });
      if (!response.ok) throw new Error(await readAdminError(response, tx("人工认领失败")));
      reconcileDialogRef.current?.close();
      setReconcileTarget(null);
      setReconcileQuery("");
      onNotice(tx("通讯录员工认领成功"));
      await load();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : tx("人工认领失败"));
    } finally {
      setBusy(false);
    }
  }

  async function disposeDeparted() {
    const target = departedTarget;
    const ownerID = target?.employee?.admin_user_id ?? target?.admin_user?.id;
    if (!target || !ownerID) return;
    setBatchLinkResults([]);
    const keys = data.keys.filter((key) => key.owner_user_id === ownerID);
    if (keys.length !== target.key_count) {
      setError(tx("Key 清单不完整，未执行离职处置；请刷新后重试"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      const remaining = keys.filter((key) => key.status !== "disabled" && !disabledKeyIDs.includes(key.id));
      for (const key of remaining) {
        const response = await adminFetch(api, `/api/admin/api-keys/${encodeURIComponent(key.id)}`, { method: "PATCH", body: JSON.stringify({ status: "disabled" }) });
        if (response.status === 202) {
          setError(tx("Key 停用需审批；账号未停用，审批完成后可重新执行"));
          return;
        }
        if (!response.ok) throw new Error(await readAdminError(response, tx("停用 Key 失败，账号尚未停用")));
        setDisabledKeyIDs((current) => current.includes(key.id) ? current : [...current, key.id]);
      }
      const response = await adminFetch(api, `/api/admin/users/${encodeURIComponent(ownerID)}`, { method: "PATCH", body: JSON.stringify({ status: "disabled" }) });
      if (response.status === 202) {
        setError(tx("账号停用需审批；Key 已全部禁用"));
        return;
      }
      if (!response.ok) throw new Error(await readAdminError(response, tx("停用账号失败，Key 已禁用")));
      setDisabledUserIDs((current) => current.includes(ownerID) ? current : [...current, ownerID]);
      departedDialogRef.current?.close();
      setDepartedTarget(null);
      onNotice(tx("离职处置完成：账号与 Key 已停用"));
      await load();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : tx("离职处置失败，可重试"));
    } finally {
      setBusy(false);
    }
  }

  const countsReady = hasSuccessfulSync;
  const labels = { new: tx("新增"), existing: tx("已存在"), unseen: tx("通讯录不可见") };
  const stateLabels = { matched: tx("已绑定"), suggested: tx("待确认"), new: tx("新增"), departed: tx("已离职"), unseen: tx("从未出现") };
  const departedOwnerID = departedTarget?.employee?.admin_user_id ?? departedTarget?.admin_user?.id ?? "";
  const departedKeys = data.keys.filter((key) => key.owner_user_id === departedOwnerID);
  const departedRemainingKeys = departedKeys.filter((key) => key.status !== "disabled" && !disabledKeyIDs.includes(key.id));
  const reconcileRows = candidates.filter((candidate) => {
    if (!candidate.employee || (candidate.state !== "new" && candidate.state !== "suggested") || !reconcileTarget?.admin_user?.id) return false;
    const needle = reconcileQuery.trim().toLowerCase();
    const employee = candidate.employee;
    return [employee.name, employee.pinyin_full, employee.initials, employee.employee_no, employee.username, employee.email].join(" ").toLowerCase().includes(needle);
  });
  return <section className="section contact-sync-panel">
    <div className="section-body contact-sync-view">
    <div className="toolbar">
      <button className={tab === "new" ? "button primary" : "button"} onClick={() => { setTab("new"); setSelected([]); setBatchLinkResults([]); }} type="button">{labels.new}{countsReady ? ` (${countForTab(candidates, "new")})` : ""}</button>
      {tab === "new" ? <input aria-label={tx("搜索新增员工")} onChange={(event) => { setBatchLinkResults([]); setQuery(event.target.value); setPages((current) => ({ ...current, new: 1 })); }} placeholder={tx("按姓名、拼音全拼/首字母、工号、账号或邮箱搜索")} value={query} /> : null}
    </div>
    <div className="toolbar contact-sync-toolbar-secondary">
      <div className="contact-sync-toolbar-tabs">
        <button className={tab === "existing" ? "button primary" : "button"} onClick={() => { setTab("existing"); setQuery(""); setSelected([]); setBatchLinkResults([]); }} type="button">{labels.existing}{countsReady ? ` (${countForTab(candidates, "existing")})` : ""}</button>
        <button className={tab === "unseen" ? "button primary" : "button"} onClick={() => { setTab("unseen"); setQuery(""); setSelected([]); setBatchLinkResults([]); }} type="button">{labels.unseen}{countsReady ? ` (${countForTab(candidates, "unseen")})` : ""}</button>
      </div>
      <div className="contact-sync-toolbar-actions">
        {tab === "new" ? <button className="button primary" disabled={busy || selectedRows.length === 0 || selectedRows.length > 100} onClick={() => void openProvisionPreview()} type="button">{tx("建号")}</button> : tab === "existing" && allLinkableRows.length > 0 ? <><button className="button primary" disabled={busy} onClick={() => allLinkDialogRef.current?.showModal()} type="button">{formatTranslationTemplate(tx("绑定全部可匹配用户（{count}）"), { count: String(allLinkableRows.length) })}</button>{selectedSuggestedRows.length > 0 ? <button className="button" disabled={busy} onClick={() => void linkSelected()} type="button">{tx("批量绑定")}</button> : null}</> : null}
      </div>
      <button className="button primary contact-sync-run" disabled={busy || loading || syncJob?.status === "running"} onClick={() => void startSync()} type="button">{syncJob?.status === "running" ? tx("同步中…") : tx("开始同步")}</button>
    </div>

     {syncJob?.status === "running" ? <p className="contact-sync-status is-running" role="status">{formatTranslationTemplate(tx("同步中：{departments} 个部门，{employees} 名员工，失败 {failed}"), { departments: String(syncJob.departments ?? 0), employees: String(syncJob.employees ?? 0), failed: String(syncJob.failed_departments ?? 0) })}</p> : syncJob?.status === "succeeded" ? <p className="contact-sync-status is-success" role="status">{formatTranslationTemplate(tx("同步完成：{employees} 名员工，失败部门 {failed}"), { employees: String(syncJob.employees ?? 0), failed: String(syncJob.failed_departments ?? 0) })}</p> : null}
    {error ? <p className="error-text" role="alert">{error}</p> : null}
     {batchLinkResults.length > 0 ? <ul className="contact-sync-batch-results">{batchLinkResults.map((result) => <li key={result.external_id}>{result.name}：{result.success ? tx("账号绑定成功") : result.error ?? tx("绑定账号失败")}</li>)}</ul> : null}
    <dialog className="modal" ref={allLinkDialogRef}><form method="dialog"><button aria-label={tx("关闭")} className="button" type="submit">×</button></form><h2>{tx("绑定全部可匹配用户")}</h2><p>{formatTranslationTemplate(tx("将绑定全部 {count} 条唯一建议；重复目标账号、多候选、已绑定和冲突项不会被自动处理。"), { count: String(allLinkableRows.length) })}</p><div className="inline-actions"><button className="button" onClick={() => allLinkDialogRef.current?.close()} type="button">{tx("取消")}</button><button className="button primary" disabled={busy || allLinkableRows.length === 0} onClick={() => void linkAllSuggested()} type="button">{tx("确认绑定")}</button></div></dialog>
     <dialog className="modal" ref={provisionDialogRef}>
       <form method="dialog"><button aria-label={tx("关闭")} className="button" type="submit">×</button></form>
       <h2>{tx("建号")}</h2>
       <p>{formatTranslationTemplate(tx("已选择 {count} 人"), { count: String(selectedRows.length) })}</p>
       <label>{tx("发放项目")}<select onChange={(event) => setProjectID(event.target.value)} value={projectID}><option value="">{tx("选择项目")}</option>{projects.map((project) => <option key={project.id} value={project.id}>{provisionProjectLabel(project, teams)}</option>)}</select></label>
       <label>{tx("团队")}<input readOnly value={provisionTeamName} /></label>
       {previewLoading ? <p>{tx("加载中…")}</p> : previewError ? <p className="error-text" role="alert">{previewError}</p> : <><p>{tx("以下为建号前预览，确认后才会保存；若期间账号或邮箱被占用，建号时会逐条报错。")}</p><div className="table-scroll contact-sync-preview"><table><thead><tr><th>{tx("员工")}</th><th>{tx("用户名")}</th><th>{tx("邮箱")}</th><th>{tx("初始密码")}</th></tr></thead><tbody>{previews.map((item) => <tr key={item.external_id}><td>{item.name}</td><td><input aria-label={`${item.name} ${tx("用户名")}`} onChange={(event) => editPreview(item.external_id, "username", event.target.value)} value={item.username} /></td><td><input aria-label={`${item.name} ${tx("邮箱")}`} onChange={(event) => editPreview(item.external_id, "email", event.target.value)} type="email" value={item.email} /></td><td><input aria-label={`${item.name} ${tx("初始密码")}`} onChange={(event) => editPreview(item.external_id, "password", event.target.value)} value={item.password} /></td></tr>)}</tbody></table></div></>}
       <div className="inline-actions"><button className="button" onClick={() => provisionDialogRef.current?.close()} type="button">{tx("取消")}</button><button className="button primary" disabled={busy || previewLoading || !!previewError || previews.length === 0 || previews.length !== selectedRows.length || !projectID || previews.some((item) => !item.username.trim() || !item.email.trim() || !item.password)} onClick={() => void provisionSelected()} type="button">{busy ? tx("处理中…") : tx("确认建号")}</button></div>
     </dialog>
    <dialog className="modal" ref={departedDialogRef}><form method="dialog"><button aria-label={tx("关闭")} className="button" type="submit">×</button></form><h2>{tx("离职处置确认")}</h2><p>{formatTranslationTemplate(tx("将停用 {name} 的账号及其全部 Key；此操作不会删除记录。"), { name: departedTarget?.employee?.name ?? departedTarget?.admin_user?.name ?? "" })}</p><div className="table-scroll"><table><thead><tr><th>{tx("Key 名称")}</th><th>{tx("项目")}</th><th>{tx("状态")}</th><th>{tx("最后使用时间")}</th></tr></thead><tbody>{departedKeys.map((key) => <tr key={key.id}><td>{key.name}</td><td>{projects.find((project) => project.id === key.project_id)?.name ?? key.project_id}</td><td>{key.status}</td><td>{key.last_used_at ?? "—"}</td></tr>)}</tbody></table></div><p>{formatTranslationTemplate(tx("待禁用 Key：{count}"), { count: String(departedRemainingKeys.length) })}</p>{error ? <p className="error-text">{error}</p> : null}<div className="inline-actions"><button className="button" onClick={() => departedDialogRef.current?.close()} type="button">{tx("取消")}</button><button className="button primary" disabled={busy || !departedTarget || !departedOwnerID || disabledUserIDs.includes(departedOwnerID)} onClick={() => void disposeDeparted()} type="button">{busy ? tx("处理中…") : tx("确认停用账号与 Key")}</button></div></dialog>
     <dialog className="modal" ref={issueDialogRef}><form method="dialog"><button aria-label={tx("关闭")} className="button" type="submit">×</button></form><h2>{tx("发放 Key")}</h2><p>{formatTranslationTemplate(tx("为 {name} 发放新的 API Key；发放后明文只显示一次，请立即保存。"), { name: issueTarget?.employee?.name ?? issueTarget?.admin_user?.name ?? "" })}</p><label>{tx("发放项目")}<select onChange={(event) => setIssueTargetProjectID(event.target.value)} value={issueTargetProjectID}><option value="">{tx("选择项目")}</option>{projects.map((project) => <option key={project.id} value={project.id}>{provisionProjectLabel(project, teams)}</option>)}</select></label>{error ? <p className="error-text" role="alert">{error}</p> : null}<div className="inline-actions"><button className="button" onClick={() => issueDialogRef.current?.close()} type="button">{tx("取消")}</button><button className="button primary" disabled={busy || !issueTargetProjectID} onClick={() => void issueKeyForTarget()} type="button">{busy ? tx("处理中…") : tx("确认发放 Key")}</button></div></dialog>
     <dialog className="modal" ref={bindDialogRef}><form method="dialog"><button aria-label={tx("关闭")} className="button" type="submit">×</button></form><h2>{tx("绑定项目")}</h2><p>{formatTranslationTemplate(tx("为 {name} 设置默认发放项目；已发放的 Key 不受影响。"), { name: bindTarget?.employee?.name ?? bindTarget?.admin_user?.name ?? "" })}</p><label>{tx("发放项目")}<select onChange={(event) => setBindTargetProjectID(event.target.value)} value={bindTargetProjectID}><option value="">{tx("选择项目")}</option>{projects.map((project) => <option key={project.id} value={project.id}>{provisionProjectLabel(project, teams)}</option>)}</select></label>{error ? <p className="error-text" role="alert">{error}</p> : null}<div className="inline-actions"><button className="button" onClick={() => bindDialogRef.current?.close()} type="button">{tx("取消")}</button><button className="button primary" disabled={busy || !bindTargetProjectID} onClick={() => void bindProjectForTarget()} type="button">{busy ? tx("处理中…") : tx("确认绑定")}</button></div></dialog>
     <dialog className="modal" ref={reconcileDialogRef}><form method="dialog"><button aria-label={tx("关闭")} className="button" type="submit">×</button></form><h2>{tx("人工认领通讯录员工")}</h2><p>{formatTranslationTemplate(tx("将把账号 {account} 认领到选中的通讯录员工；迁移旧绑定需明确选择，目标员工已有其他绑定时拒绝。"), { account: reconcileTarget?.admin_user?.username ?? "" })}</p>{reconcileTarget?.state === "departed" ? <p>{formatTranslationTemplate(tx("当前绑定员工：{name}（工号 {employee_no}）"), { name: reconcileTarget.employee?.name ?? "", employee_no: reconcileTarget.employee?.employee_no ?? "—" })}</p> : null}<input aria-label={tx("搜索通讯录员工")} onChange={(event) => setReconcileQuery(event.target.value)} placeholder={tx("按姓名、工号或拼音搜索")} value={reconcileQuery} /><div className="table-scroll"><table><thead><tr><th>{tx("员工")}</th><th>{tx("工号")}</th><th>{tx("部门")}</th><th>{tx("操作")}</th></tr></thead><tbody>{reconcileRows.map((candidate) => <tr key={candidate.employee!.external_id}><td>{candidate.employee!.name}</td><td>{candidate.employee!.employee_no ?? ""}</td><td>{candidate.employee!.department_path ?? ""}</td><td><button className="button" disabled={busy} onClick={() => void reconcileCandidate(candidate)} type="button">{tx("确认认领")}</button></td></tr>)}</tbody></table></div><div className="inline-actions"><button className="button" onClick={() => reconcileDialogRef.current?.close()} type="button">{tx("取消")}</button></div></dialog>
     {credentials.length > 0 ? <section className="contact-sync-credentials"><h2>{tx("新建账号信息")}</h2><div className="table-scroll"><table><thead><tr><th>{tx("员工")}</th><th>{tx("用户名")}</th><th>{tx("邮箱")}</th><th>{tx("初始密码")}</th></tr></thead><tbody>{credentials.map((item) => <tr key={item.external_id}><td>{candidates.find((candidate) => candidate.employee?.external_id === item.external_id)?.employee?.name ?? item.external_id}</td><td>{item.username}</td><td>{item.email}</td><td><code>{item.initial_password}</code></td></tr>)}</tbody></table></div><button className="button" onClick={() => setCredentials([])} type="button">{tx("清除账号信息")}</button></section> : null}
    {issueQueue.length > 0 ? <div className="toolbar"><span>{formatTranslationTemplate(tx("还有 {count} 人待发 Key"), { count: String(issueQueue.length) })}</span><button className="button primary" disabled={busy} onClick={() => void issueNextKey()} type="button">{busy ? tx("处理中…") : tx("发放下一个 Key")}</button></div> : null}
    {loading ? <p>{tx("加载中…")}</p> : <div className="table-scroll"><table><thead><tr><th>{tab !== "unseen" ? <input aria-label={tx("全选本页")} checked={allPageSelected} disabled={selectablePageRows.length === 0 || busy} onChange={togglePageSelection} type="checkbox" /> : tx("选择")}</th><th>{tx("姓名")}</th><th>{tx("工号")}</th><th>{tx("部门")}</th><th>{tx("账号")}</th><th>{tx("Key 数")}</th><th>{tx("判定")}</th><th>{tx("操作")}</th></tr></thead><tbody>{pageRows.map((candidate) => {
      const employee = candidate.employee;
      const name = employee?.name ?? candidate.admin_user?.name ?? "";
      return <tr key={`${candidate.state}-${employee?.external_id ?? candidate.admin_user?.id}`}><td>{employee && (candidate.state === "new" || (candidate.state === "suggested" && linkableExternalIDs.has(employee.external_id))) ? <input aria-label={`${tx("选择")} ${name}`} checked={selected.includes(employee.external_id)} onChange={() => toggleSelected(employee.external_id)} type="checkbox" /> : null}</td><td>{name}</td><td>{employee?.employee_no ?? ""}</td><td>{employee?.department_path ?? ""}</td><td>{employee?.username ?? candidate.admin_user?.username ?? ""}</td><td>{candidate.key_count}</td><td>{stateLabels[candidate.state]}</td><td>{candidate.state === "departed" ? <div className="inline-actions"><button className="button" disabled={busy || disabledUserIDs.includes(employee?.admin_user_id ?? candidate.admin_user?.id ?? "")} onClick={() => { setDepartedTarget(candidate); departedDialogRef.current?.showModal(); }} type="button">{disabledUserIDs.includes(employee?.admin_user_id ?? candidate.admin_user?.id ?? "") ? tx("已停用") : tx("查看离职处置")}</button><button className="button" disabled={busy} onClick={() => { setReconcileTarget(candidate); setReconcileQuery(""); reconcileDialogRef.current?.showModal(); }} type="button">{tx("人工认领")}</button></div> : candidate.state === "unseen" ? <button className="button" disabled={busy} onClick={() => { setReconcileTarget(candidate); setReconcileQuery(""); reconcileDialogRef.current?.showModal(); }} type="button">{tx("人工认领")}</button> : candidate.state === "suggested" ? <div className="inline-actions"><button className="button" disabled={busy || candidate.match_candidates?.length !== 1 || !linkableExternalIDs.has(employee?.external_id ?? "")} onClick={() => void linkCandidate(candidate)} type="button">{tx("绑定")}</button><button className="button" disabled={busy} onClick={() => { if (employee) { setSelected([employee.external_id]); setTab("new"); } }} type="button">{tx("建号")}</button></div> : candidate.state === "matched" ? <div className="inline-actions"><button className="button" disabled={busy || !employee?.admin_user_id} onClick={() => openBindTarget(candidate)} type="button">{tx("绑定项目")}</button><button className="button" disabled={busy || !employee?.admin_user_id} onClick={() => openIssueTarget(candidate)} type="button">{tx("发放 Key")}</button></div> : null}</td></tr>;
    })}</tbody></table></div>}
     {!loading ? <div className="pagination">
       <div className="pagination-summary">{formatTranslationTemplate(tx("显示第 {start}-{end} 条，共 {total} 条"), { start: String(rows.length ? pageOffset + 1 : 0), end: String(Math.min(pageOffset + contactSyncPageSize, rows.length)), total: String(rows.length) })}</div>
       <div className="pagination-controls"><button className="button secondary" disabled={currentPage <= 1} onClick={() => { setBatchLinkResults([]); setPages((current) => ({ ...current, [tab]: Math.max(1, currentPage - 1) })); }} type="button">{tx("上一页")}</button><span aria-live="polite">{currentPage} / {pageCount}</span><button className="button secondary" disabled={currentPage >= pageCount} onClick={() => { setBatchLinkResults([]); setPages((current) => ({ ...current, [tab]: Math.min(pageCount, currentPage + 1) })); }} type="button">{tx("下一页")}</button></div>
     </div> : null}
    </div>
  </section>;
}

export function filterUniquelyLinkableSuggestions(candidates: ContactSyncCandidate[]) {
  const suggestionCounts = new Map<string, number>();
  const boundUserIDs = new Set(candidates
    .filter((candidate) => candidate.state === "matched" || candidate.state === "departed")
    .map((candidate) => candidate.employee?.admin_user_id ?? candidate.admin_user?.id)
    .filter((userID): userID is string => Boolean(userID)));
  for (const candidate of candidates) {
    const userID = candidate.state === "suggested" && candidate.match_candidates?.length === 1 ? candidate.match_candidates[0].id : "";
    if (userID) suggestionCounts.set(userID, (suggestionCounts.get(userID) ?? 0) + 1);
  }
  return candidates.filter((candidate) => candidate.state === "suggested" && candidate.employee?.external_id && candidate.match_candidates?.length === 1 && !boundUserIDs.has(candidate.match_candidates[0].id) && suggestionCounts.get(candidate.match_candidates[0].id) === 1);
}

export function filterContactSyncCandidates(candidates: ContactSyncCandidate[], tab: "new" | "existing" | "unseen", query: string) {
  const needle = query.trim().toLowerCase();
  return candidates.filter((candidate) => {
    const inTab = tab === "new" ? candidate.state === "new" : tab === "existing" ? candidate.state === "matched" || candidate.state === "suggested" : candidate.state === "unseen" || candidate.state === "departed";
    if (!inTab) return false;
    const employee = candidate.employee;
    const owner = candidate.admin_user;
    const haystack = [employee?.name, employee?.pinyin_full, employee?.initials, employee?.employee_no, employee?.username, employee?.email, owner?.name, owner?.username, owner?.email].join(" ").toLowerCase();
    return haystack.includes(needle);
  }).sort((a, b) => (b.employee?.join_time ?? 0) - (a.employee?.join_time ?? 0));
}

function countForTab(candidates: ContactSyncCandidate[], tab: "new" | "existing" | "unseen") {
  return candidates.filter((candidate) => tab === "new" ? candidate.state === "new" : tab === "existing" ? candidate.state === "matched" || candidate.state === "suggested" : candidate.state === "unseen" || candidate.state === "departed").length;
}
