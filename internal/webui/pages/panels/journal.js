import {addNote, addWithdrawal, readNotes, setNote} from "../data/api.js";
import {at, statusText} from "../data/reading.js";
import {button, byID, checkedInteger, colored, element, options, useButton} from "../data/elements.js";

const topics = {timing: "时序", source: "听源", operator: "译台记录"};

// Exact handoff outputs of the active show, used to point a withdrawal at
// one recorded output and to recover its segment/booth context.
let catalog = new Map();

function entry(item, visit, change) {
  const card = element("article", null, "journal-entry");
  const heading = element("div", null, "journal-header");
  heading.append(
    element("strong", topics[item.topic] ?? item.topic),
    colored(item.state, item.state === "resolved" ? "已复核" : "待复核"),
  );
  const link = button(item.evidence.demand_id + " · " + at(item.evidence.at_ms), () => visit(item.evidence));
  link.className = "time-link";
  const toggle = button(item.state === "resolved" ? "重新列为待复核" : "标为已复核", () => change(item, toggle));
  toggle.className = "soft";
  card.append(heading, link,
    element("p", "记录时状态：" + (statusText[item.evidence.status] ?? item.evidence.status), "muted"),
    element("p", item.text, "journal-text"),
    toggle,
  );
  return card;
}

function withdrawalEntry(item, visitBefore) {
  const hop = catalog.get(item.handoff_id);
  const card = element("article", null, "journal-entry withdrawal-entry");
  const heading = element("div", null, "journal-header");
  heading.append(
    element("strong", "撤回输出 · " + item.handoff_id),
    colored("withdrawn", "已撤回"),
  );
  const facts = [];
  if (hop) {
    facts.push(hop.booth + " · " + hop.from + " → " + hop.to + " · 译出 " + at(hop.voiced_ms));
    facts.push("原讲段 " + hop.segment_id);
  }
  facts.push("生效时刻 " + at(item.effective_at_ms));
  card.append(heading, element("p", facts.join(" · "), "muted"));
  if (item.reason) card.append(element("p", item.reason, "journal-text"));
  const before = Math.max(0, item.effective_at_ms - 1);
  const back = button("回到撤回前复核原链 · " + at(before), () => {
    visitBefore({segment_id: hop?.segment_id ?? "", at_ms: before});
  });
  back.className = "time-link";
  card.append(back);
  return card;
}

export function connectJournal(context, visit, status, onChanged) {
  const form = byID("note-form");
  const host = byID("notes");
  const withdrawalForm = byID("withdrawal-form");
  const withdrawalHost = byID("withdrawals");
  let record = {version: 0, items: [], withdrawals: []};
  let active = "";
  let generation = 0;

  function renderWithdrawals() {
    const select = withdrawalForm.elements.handoff;
    const rows = [...catalog.values()]
      .sort((a, b) => Math.trunc(a.voiced_ms - b.voiced_ms) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
      .map(hop => [hop.id, hop.id + " · " + hop.booth + " " + hop.from + "→" + hop.to + " · " + at(hop.voiced_ms)]);
    options(select, rows, select.value);
    const ordered = [...(record.withdrawals ?? [])].reverse();
    withdrawalHost.replaceChildren(...ordered.map(item => withdrawalEntry(item, visit)));
    if (!ordered.length) {
      withdrawalHost.append(element("p", "还没有登记撤回；登记后正式简报与当前列表将不再交付依赖该输出的成链。", "empty"));
    }
  }

  function render() {
    const filter = byID("notes-filter").value;
    const ordered = record.items.filter(item => !filter || item.state === filter).reverse();
    host.replaceChildren(...ordered.map(item => entry(item, visit, toggle)));
    if (!ordered.length) host.append(element("p", "暂无此状态的复核事项。", "empty"));
    renderWithdrawals();
  }

  async function reload() {
    const show = context().show;
    if (!show) return;
    const current = ++generation;
    const latest = await readNotes(show);
    if (context().show !== show || current !== generation) return;
    active = show;
    record = latest;
    render();
  }

  async function update(action, ok) {
    try {
      const show = context().show;
      if (!active || show !== active) throw new Error("请重读场次复核事项后重试。");
      const current = ++generation;
      const next = await action(show);
      if (active !== show || current !== generation) return;
      record = next;
      render();
      ok();
    } catch (error) {
      if (error.status === 409) {
        await reload();
        status("别处更新了手记，已重读列表。请核对后再操作。");
      } else {
        throw error;
      }
    }
  }

  async function toggle(note, control) {
    const state = note.state === "resolved" ? "open" : "resolved";
    await useButton(control, () => update(
      show => setNote(show, note.id, {version: record.version, state}),
      () => status("复核状态已保存。"),
    ), status);
  }

  function prepare(report, id, handoffs) {
    if (Array.isArray(handoffs)) {
      catalog = new Map(handoffs.map(hop => [hop.id, hop]));
      const effective = withdrawalForm.elements.effective;
      if (report?.as_of_ms !== undefined && effective.value === "") effective.value = report.as_of_ms;
    }
    const select = form.elements.demand;
    options(select, report.results.map(row => [row.demand.id, row.demand.id + " · " + row.origin.id + " → " + row.demand.target]),
      id ?? select.value);
    form.querySelector("button[type=submit]").disabled = !select.options.length;
    renderWithdrawals();
  }

  form.addEventListener("submit", event => {
    event.preventDefault();
    const fields = form.elements;
    const control = form.querySelector("button[type=submit]");
    useButton(control, async () => {
      const atMS = context().report?.as_of_ms;
      if (atMS === undefined || !fields.demand.value) throw new Error("请先回放所需的原讲段。");
      const payload = {
        version: record.version,
        demand_id: fields.demand.value,
        at_ms: atMS,
        topic: fields.topic.value,
        text: fields.text.value,
      };
      await update(show => addNote(show, payload), () => {
        fields.text.value = "";
        status("复核事项已保存。");
      });
    }, status);
  });

  withdrawalForm.addEventListener("submit", event => {
    event.preventDefault();
    const fields = withdrawalForm.elements;
    const control = withdrawalForm.querySelector("button[type=submit]");
    useButton(control, async () => {
      const effectiveMS = checkedInteger(fields.effective);
      if (!fields.handoff.value) throw new Error("请选择要撤回的确切译台输出。");
      const payload = {
        version: record.version,
        handoff_id: fields.handoff.value,
        effective_at_ms: effectiveMS,
        reason: fields.reason.value.trim(),
      };
      let registered = false;
      await update(show => addWithdrawal(show, payload), () => {
        fields.reason.value = "";
        registered = true;
      });
      if (!registered) return;
      // The desk reload clears the status line on success, so refresh the
      // report first and only then write the persistent confirmation.
      if (typeof onChanged === "function") await onChanged();
      status("撤回已登记：" + payload.handoff_id + " 自 " + effectiveMS + " ms 起生效，依赖它的成链已重新裁决。");
    }, status);
  });

  byID("notes-refresh").addEventListener("click", event => useButton(event.currentTarget, reload, status));
  byID("notes-filter").addEventListener("change", render);

  return {prepare, reload};
}
