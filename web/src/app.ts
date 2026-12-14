import MarkdownIt from "markdown-it";

interface Report { name: string; markdown: string; revision: string }
interface CollectionRow { day: string; count: number | null; status: string }
interface Receipt { id: string; status: string; saved?: number; received?: number; reason?: string }
interface Candidate { title?: string; url?: string; reference?: string; source_datetime?: string }
interface Source { id: string; name: string; status: string; candidates: Candidate[] }
interface CollectionDetails {
  day: string;
  summary?: { collected_at: string; sources: Receipt[] };
  attempt?: { at: string; sources: Receipt[] };
  collection?: { window_start: string; window_end: string; sources: Source[] };
  message?: string;
}
interface Settings { hours: number; stories: number; importance: string; voice: string; rate: number; revision: string }
interface Message { message: string }

function element<T extends HTMLElement>(id: string): T {
  return document.getElementById(id) as T;
}
function node<K extends keyof HTMLElementTagNameMap>(tag: K, text = ""): HTMLElementTagNameMap[K] {
  const item = document.createElement(tag);
  item.textContent = text;
  return item;
}
function status(id: string, message: unknown = "", error = false) {
  const target = element(id);
  target.textContent = message instanceof Error ? message.message : String(message);
  target.dataset.error = String(error);
}
const fragment = location.hash.slice(1);
if (/^[a-f0-9]{64}$/.test(fragment)) {
  sessionStorage.setItem("tech-news-editor-token", fragment);
  history.replaceState(null, "", location.pathname);
}
const token = sessionStorage.getItem("tech-news-editor-token") ?? "";

async function api<T>(path: string, method = "GET", data?: unknown): Promise<T> {
  const headers = { Authorization: "Bearer " + token, "Content-Type": "application/json" };
  const res = await fetch("/api/" + path, { method, headers, body: data === undefined ? undefined : JSON.stringify(data) });
  const value = res.headers.get("Content-Type")?.includes("application/json") ? await res.json() : {};
  if (!res.ok) throw new Error(value.error ?? `操作に失敗しました (HTTP ${res.status})。`);
  return value as T;
}
async function action(button: HTMLButtonElement, statusId: string, work: () => Promise<void>) {
  button.disabled = true;
  status(statusId);
  try {
    await work();
  } catch (error) {
    status(statusId, error, true);
  } finally {
    button.disabled = false;
  }
}
function externalURL(value: string): boolean {
  try {
    const url = new URL(value);
    return (url.protocol === "https:" || url.protocol === "http:") && !url.username && !url.password;
  } catch {
    return false;
  }
}

const markdown = new MarkdownIt({ html: false });
markdown.validateLink = externalURL;
markdown.renderer.rules.image = (tokens, index) => markdown.utils.escapeHtml(tokens[index].content);
const textarea = element<HTMLTextAreaElement>("markdown");
const preview = element("report-preview");
const submitReport = element<HTMLButtonElement>("report-submit");
const reportList = element("report-list");
let report: Report | undefined;
let names: string[] = [];
let openRequest = 0;
let editing = false;
let reportBusy = false;

function reportPath(report: Report) {
  return "reports/" + encodeURIComponent(report.name);
}
function caption(name: string) {
  const [day, clock, sequence] = name.replace(".md", "").split("_");
  return `${day}　${clock.slice(0, 2)}:${clock.slice(2, 4)}:${clock.slice(4, 6)}${sequence ? " #" + sequence : ""}`;
}
function dirty() {
  return !!report && textarea.value !== report.markdown;
}
function renderPreview() {
  preview.innerHTML = markdown.render(textarea.value);
  submitReport.disabled = reportBusy || dirty();
}
function renderReportList() {
  reportList.replaceChildren();
  let month = "";
  for (const name of names) {
    if (name.slice(0, 7) !== month) {
      month = name.slice(0, 7);
      const heading = node("h3", `${month.slice(0, 4)}年${Number(month.slice(5))}月`);
      heading.className = "month";
      reportList.append(heading);
    }
    const captionText = caption(name);
    const button = node("button", captionText.slice(8, 10) + "日" + captionText.slice(10));
    button.type = "button";
    if (report?.name === name) button.setAttribute("aria-current", "true");
    button.addEventListener("click", () => {
      if (reportBusy || report?.name === name || (dirty() && !window.confirm("未保存の編集を破棄しますか？"))) return;
      void openReport(name);
    });
    reportList.append(button);
  }
}
function setEditing(value: boolean) {
  editing = value;
  element("report-editor").hidden = !editing;
  element("report-view").setAttribute("aria-pressed", String(!editing));
  element("report-edit").setAttribute("aria-pressed", String(editing));
  renderPreview();
}
function display(next: Report) {
  report = next;
  element("empty-report").hidden = true;
  element("active-report").hidden = false;
  element("report-name").textContent = caption(next.name);
  textarea.value = next.markdown;
  setEditing(false);
  renderReportList();
}
async function openReport(name: string) {
  const request = ++openRequest;
  status("report-status");
  try {
    const next = await api<Report>("reports/" + encodeURIComponent(name));
    if (request === openRequest && !reportBusy) display(next);
  } catch (error) {
    if (request === openRequest) {
      if (!report) element("empty-report").textContent = "レポートを開けませんでした。";
      status("report-status", error, true);
    }
  }
}
async function initReports() {
  try {
    names = await api<string[]>("reports");
    renderReportList();
    if (names.length) await openReport(names[0]);
    else element("empty-report").textContent = "保存済みのレポートはありません。";
  } catch (error) {
    element("empty-report").textContent = "レポート一覧を取得できませんでした。";
    status("report-status", error, true);
  }
}
element("report-view").addEventListener("click", () => setEditing(false));
element("report-edit").addEventListener("click", () => {
  setEditing(true);
  textarea.focus();
});
textarea.addEventListener("input", renderPreview);
element<HTMLButtonElement>("report-save").addEventListener("click", (event) => {
  if (!report || reportBusy || !dirty()) return;
  const target = report;
  reportBusy = true;
  textarea.readOnly = true;
  renderPreview();
  void action(event.currentTarget as HTMLButtonElement, "report-status", async () => {
    try {
      report = await api<Report>(reportPath(target), "PUT", { markdown: textarea.value, revision: target.revision });
      textarea.value = report.markdown;
      status("report-status", "保存しました。");
    } finally {
      reportBusy = false;
      textarea.readOnly = false;
      renderPreview();
    }
  });
});
element<HTMLButtonElement>("report-read").addEventListener("click", (event) => {
  if (!report) return;
  const target = report;
  void action(event.currentTarget as HTMLButtonElement, "audio-status", async () => {
    status("audio-status", (await api<Message>(reportPath(target) + "/read", "POST")).message);
  });
});
element<HTMLButtonElement>("report-stop").addEventListener("click", (event) => {
  void action(event.currentTarget as HTMLButtonElement, "audio-status", async () => {
    status("audio-status", (await api<Message>("stop", "POST")).message);
  });
});
submitReport.addEventListener("click", () => {
  if (!report || dirty() || reportBusy || !window.confirm("保存済みのレポートを夜間マージ用ブランチに送信しますか？")) return;
  const target = report;
  reportBusy = true;
  void action(submitReport, "report-status", async () => {
    try {
      const result = await api<Message>(reportPath(target) + "/publish", "POST", { revision: target.revision });
      status("report-status", result.message);
    } finally {
      reportBusy = false;
    }
  }).finally(renderPreview);
});

const dialog = element<HTMLDialogElement>("generate-dialog");
const newReport = element<HTMLButtonElement>("new-report");
const generateSubmit = element<HTMLButtonElement>("generate-submit");
const generationDay = element<HTMLSelectElement>("generate-day");
let generating = false;

async function openGeneration() {
  status("generate-status");
  generationDay.replaceChildren();
  generateSubmit.disabled = true;
  dialog.showModal();
  try {
    const rows = await api<CollectionRow[]>("collections");
    for (const row of rows) generationDay.add(new Option(row.day, row.day));
    generateSubmit.disabled = rows.length === 0;
    if (!rows.length) status("generate-status", "収集データ画面で収集ブランチを更新してください。");
  } catch (error) {
    status("generate-status", error, true);
  }
}
newReport.addEventListener("click", () => { void openGeneration(); });
element<HTMLButtonElement>("generate-close").addEventListener("click", () => dialog.close());
element<HTMLFormElement>("generate-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  if (generating || !generationDay.value) return;
  generating = true;
  newReport.disabled = true;
  generateSubmit.disabled = true;
  generationDay.disabled = true;
  status("generate-status", "Codexで一次情報を確認しています。処理には数分かかる場合があります。");
  status("report-status", "レポートを生成しています。");
  try {
    const next = await api<Report & { created: boolean }>("generate", "POST", { day: generationDay.value });
    if (!names.includes(next.name)) names = [...names, next.name].sort().reverse();
    if (!dirty() && !reportBusy) {
      ++openRequest;
      display(next);
    } else {
      renderReportList();
    }
    status("report-status", next.created ? "レポートを保存しました。" : "保存済みレポートを使用しました。");
    dialog.close();
  } catch (error) {
    status("generate-status", error, true);
    status("report-status", error, true);
  } finally {
    generating = false;
    newReport.disabled = false;
    generateSubmit.disabled = false;
    generationDay.disabled = false;
  }
});

const collectionList = element("collection-list");
const detailsPanel = element("collection-details");
let detailRequest = 0;
const statusLabels: Record<string, string> = { ok: "取得済み", partial: "一部取得", fallback: "代替経路で取得", failed: "未取得" };
async function loadCollections() {
  const rows = await api<CollectionRow[]>("collections");
  collectionList.replaceChildren();
  if (!rows.length) {
    const row = node("tr");
    const cell = node("td", "収集データがありません。");
    cell.colSpan = 4;
    row.append(cell);
    collectionList.append(row);
  }
  for (const row of rows) {
    const tr = node("tr");
    const button = node("button", "詳細");
    button.type = "button";
    button.setAttribute("aria-label", row.day + " の詳細");
    button.addEventListener("click", () => { void showDetails(row.day); });
    const actions = node("td");
    actions.append(button);
    tr.append(node("td", row.day), node("td", row.status), node("td", row.count === null ? "—" : String(row.count)), actions);
    collectionList.append(tr);
  }
}
async function showDetails(day: string) {
  const request = ++detailRequest;
  status("source-status", "収集データを読み込んでいます。");
  try {
    const result = await api<CollectionDetails>("collections/" + day);
    if (request !== detailRequest) return;
    detailsPanel.replaceChildren(node("h2", result.day));
    const attempt = result.attempt ?? result.summary;
    if (attempt) {
      const at = result.attempt?.at ?? result.summary?.collected_at;
      if (at) detailsPanel.append(node("p", "最終収集 " + at));
      const list = node("ul");
      for (const receipt of attempt.sources) {
        const count = receipt.saved ?? receipt.received ?? 0;
        const label = statusLabels[receipt.status] ?? receipt.status;
        list.append(node("li", `${receipt.id}　${label}（${count}件）${receipt.reason ? " · " + receipt.reason : ""}`));
      }
      detailsPanel.append(list);
    }
    if (result.collection) {
      const collection = result.collection;
      detailsPanel.append(node("h3", "保存済みの候補記事"));
      detailsPanel.append(node("p", `${collection.window_start} ～ ${collection.window_end}`));
      for (const source of collection.sources) {
        const box = node("details");
        const candidates = source.candidates ?? [];
        box.append(node("summary", `${source.name}（${candidates.length}件）`));
        const list = node("ul");
        for (const candidate of candidates) {
          const title = candidate.title ?? candidate.reference ?? candidate.url ?? "タイトルなし";
          const entry = node("li");
          if (candidate.url && externalURL(candidate.url)) {
            const link = node("a", title);
            link.href = candidate.url;
            entry.append(link);
          } else {
            entry.textContent = title;
          }
          if (candidate.source_datetime) entry.append(" · " + candidate.source_datetime);
          list.append(entry);
        }
        box.append(list);
        detailsPanel.append(box);
      }
    }
    if (result.message) detailsPanel.append(node("p", result.message));
    detailsPanel.hidden = false;
    status("source-status");
  } catch (error) {
    if (request === detailRequest) {
      detailsPanel.hidden = true;
      status("source-status", error, true);
    }
  }
}
element<HTMLButtonElement>("refresh-sources").addEventListener("click", (event) => {
  void action(event.currentTarget as HTMLButtonElement, "source-status", async () => {
    const result = await api<Message>("collections/refresh", "POST");
    ++detailRequest;
    detailsPanel.hidden = true;
    await loadCollections();
    status("source-status", result.message);
  });
});

const fields = {
  hours: element<HTMLInputElement>("setting-hours"),
  stories: element<HTMLInputElement>("setting-stories"),
  importance: element<HTMLSelectElement>("setting-importance"),
  voice: element<HTMLInputElement>("setting-voice"),
  rate: element<HTMLInputElement>("setting-rate"),
};
const editableSettings = element<HTMLFieldSetElement>("editable-settings");
let settingsRevision = "";
let settingsLoading = false;
async function loadSettings() {
  if (settingsRevision || settingsLoading) return;
  settingsLoading = true;
  try {
    const current = await api<Settings>("settings");
    for (const key of Object.keys(fields) as (keyof typeof fields)[]) fields[key].value = String(current[key]);
    settingsRevision = current.revision;
    editableSettings.disabled = false;
  } catch (error) {
    status("settings-status", error, true);
  } finally {
    settingsLoading = false;
  }
}
element<HTMLFormElement>("settings-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  if (!settingsRevision || editableSettings.disabled) return;
  editableSettings.disabled = true;
  try {
    const next = await api<Settings>("settings", "PUT", {
      hours: fields.hours.valueAsNumber,
      stories: fields.stories.valueAsNumber,
      importance: fields.importance.value,
      voice: fields.voice.value,
      rate: fields.rate.valueAsNumber,
      revision: settingsRevision,
    });
    settingsRevision = next.revision;
    fields.voice.value = next.voice;
    status("settings-status", "設定を保存しました。");
  } catch (error) {
    status("settings-status", error, true);
  } finally {
    editableSettings.disabled = false;
  }
});

const theme = element<HTMLSelectElement>("theme");
theme.value = localStorage.getItem("tech-news-theme") === "dark" ? "dark" : "light";
document.documentElement.dataset.theme = theme.value;
theme.addEventListener("change", () => {
  document.documentElement.dataset.theme = theme.value;
  localStorage.setItem("tech-news-theme", theme.value);
});
const screens = document.querySelectorAll<HTMLButtonElement>("nav [data-screen]");
for (const button of screens) {
  button.addEventListener("click", () => {
    for (const item of screens) {
      element(item.dataset.screen!).hidden = item !== button;
      if (item === button) item.setAttribute("aria-current", "page");
      else item.removeAttribute("aria-current");
    }
    if (button.dataset.screen === "sources") void loadCollections().catch((error) => status("source-status", error, true));
    if (button.dataset.screen === "settings") void loadSettings();
  });
}
window.addEventListener("beforeunload", (event) => {
  if (dirty()) event.preventDefault();
});
void initReports();
