// Never open a modal automatically, even when a failed build is followed by reload.
const key = 'ck.studio.survey.v1';
const week = 7 * 86400000;
const read = () => { try { return localStorage.getItem(key); } catch { return undefined; } };
const write = value => { try { localStorage.setItem(key, value); } catch { /* Manual feedback still works. */ } };

export function shouldInvite(state, navigation, now) {
  if (navigation !== 'navigate' && navigation !== 'reload') return false;
  return state === 'seen' || (/^\d+$/.test(state) && now >= Number(state));
}

const choices = {
  rating: ['很差', '较差', '一般', '满意', '很满意'],
  device: ['手机', '电脑', '平板', '其他'],
  os: ['Windows', 'macOS', 'Linux', 'Android', '鸿蒙', 'iOS / iPadOS', '其他'],
};
const needs = ['需要', '还不确定', '不需要'];
const mouths = ['M7 17Q12 10 17 17', 'M8 16Q12 13 16 16', 'M8 15H16', 'M8 14Q12 18 16 14', 'M7 14Q12 21 17 14Z'];

function addChoices(field) {
  const name = field.dataset.name;
  const row = document.createElement('div');
  row.className = 'sv-choices';
  (choices[name] || needs).forEach((text, i) => {
    const label = document.createElement('label');
    const input = document.createElement('input');
    input.type = 'radio';
    input.required = true;
    input.name = name;
    input.value = name === 'rating' ? String(i + 1) : text;
    const span = document.createElement('span');
    if (name === 'rating') {
      span.innerHTML = '<svg width="25" height="25" viewBox="0 0 24 24" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><circle cx="12" cy="12" r="10"/><path d="M8.5 9v1m7-1v1' + mouths[i] + '"/></svg>';
    }
    span.append(text);
    label.append(input, span);
    row.append(label);
  });
  field.append(row);
}

async function request(answer) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), answer ? 10000 : 2000);
  try {
    const res = await fetch('/v1/survey', {
      signal: controller.signal, cache: 'no-store',
      ...(answer ? { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(answer) } : {}),
    });
    const data = await res.json();
    if (!res.ok || typeof data.answered !== 'boolean') throw new Error();
    return data.answered;
  } finally { clearTimeout(timeout); }
}

function setup() {
  const byID = id => document.getElementById('survey' + id);
  const dialog = byID('Dialog');
  if (!dialog?.showModal) return;
  const button = byID('Btn'), form = byID('Form'), alert = byID('Alert');
  const next = byID('Next'), back = byID('Back'), skip = byID('Skip');
  const first = byID('Experience'), second = byID('Features'), title = byID('Title');
  const scroll = form.querySelector('.sv-scroll');
  let busy = false, done = read() === 'done', serverAnswered = null, formTouched = false;
  form.querySelectorAll('fieldset').forEach(addChoices);
  button.hidden = false;

  function closeConflictingOverlays() {
    document.getElementById('libReqModal')?.classList.add('hidden');
    document.getElementById('usbDiagModal')?.classList.add('hidden');
    document.getElementById('optionsDrawer')?.classList.remove('open');
    document.getElementById('portPopover')?.classList.add('hidden');
    document.getElementById('queuePopover')?.classList.add('hidden');
    document.getElementById('mobileMorePopover')?.classList.add('hidden');
  }

  function page(features) {
    first.hidden = skip.hidden = features;
    second.hidden = back.hidden = !features;
    byID('Step').textContent = features ? '2 / 2' : '1 / 2';
    title.textContent = features ? '你希望我们优先做哪些功能？' : '聊聊你的使用体验';
    byID('Intro').textContent = features ? '按你的实际需要选择，暂时没想好也没关系。' : '大约 30 秒，帮我们选出最值得改进的功能。';
    next.textContent = features ? '提交反馈' : '下一步 →';
    alert.textContent = '';
    scroll.scrollTop = 0;
    title.focus();
  }

  function showContact() {
    form.hidden = true;
    const thanks = byID('Thanks');
    thanks.hidden = false;
    const heading = thanks.querySelector('h2');
    heading.id = 'surveyThanksTitle';
    dialog.setAttribute('aria-labelledby', heading.id);
    dialog.removeAttribute('aria-describedby');
    if (!dialog.open) dialog.showModal();
    heading.focus();
  }

  function complete(thank) {
    done = true;
    button.classList.remove('invited');
    button.querySelector('span').textContent = '联系反馈';
    if (read() !== 'done') write('done');
    if (thank && dialog.open) showContact();
    else if (dialog.open) dialog.close();
  }

  function dismiss() {
    if (!done && read() !== 'done') write(String(Date.now() + week));
    dialog.close();
  }

  function open() {
    if (done || busy || read() === 'done') return;
    closeConflictingOverlays();
    // Reserve the quiet period even if the tab is closed without clicking Skip.
    write(String(Date.now() + week));
    form.hidden = false;
    byID('Thanks').hidden = true;
    dialog.setAttribute('aria-labelledby', 'surveyTitle');
    dialog.setAttribute('aria-describedby', 'surveyIntro');
    formTouched = false;
    if (!dialog.open) dialog.showModal();
    page(false);
  }

  byID('Close').onclick = skip.onclick = byID('Return').onclick = dismiss;
  back.onclick = () => page(false);
  dialog.addEventListener('cancel', e => { e.preventDefault(); dismiss(); });
  dialog.addEventListener('click', e => { if (e.target === dialog) dismiss(); });
  dialog.addEventListener('keydown', e => e.stopPropagation());
  window.addEventListener('storage', e => {
    if (e.key === key && e.newValue === 'done' && !done) complete(false);
  });
  const model = byID('Model');
  const details = { boards: byID('ModelWrap'), blocks: byID('BlocksWrap'), simulation: byID('SimWrap') };
  form.onchange = e => {
    formTouched = true;
    alert.textContent = '';
    const wrap = details[e.target.name];
    if (!wrap) return;
    const reveal = e.target.value === '需要';
    wrap.hidden = !reveal;
    wrap.querySelector('input').disabled = !reveal;
    model.required = !details.boards.hidden;
    if (reveal) wrap.scrollIntoView({ block: 'nearest' });
  };
  for (const preset of dialog.querySelectorAll('.sv-presets button')) {
    preset.onclick = () => {
      model.value = preset.textContent;
      alert.textContent = '';
      model.focus();
    };
  }
  const checkModel = () => {
    if (!model.required || model.value.trim()) return true;
    alert.textContent = '请填写想用的开发板，也可以直接选一个系列。';
    model.focus();
    return false;
  };
  form.onsubmit = async e => {
    e.preventDefault();
    if (busy || done) return;
    const current = first.hidden ? second : first;
    if (current === second && !checkModel()) return;
    const missing = [...current.querySelectorAll('fieldset')].find(f => !f.querySelector(':checked'));
    if (missing) {
      alert.textContent = '请回答「' + missing.querySelector('legend').firstChild.textContent + '」';
      missing.scrollIntoView({ block: 'nearest' });
      missing.querySelector('input').focus({ preventScroll: true });
      return;
    }
    if (current === first) { page(true); return; }
    const answer = Object.fromEntries(new FormData(form));
    answer.rating = Number(answer.rating);
    if (answer.boards !== '需要') delete answer.board_model;
    else answer.board_model = model.value.trim();
    // Keep the existing searchable dashboard and CSV format. Never submit
    // hidden answers or silently truncate the user's free-form feedback.
    const notes = [];
    for (const [key, label, input] of [['blocks', '积木', byID('Blocks')], ['simulation', '仿真', byID('Sim')]]) {
      if (answer[key] === '需要' && input.value.trim()) notes.push(label + '：' + input.value.trim());
    }
    if (answer.suggestion.trim()) notes.push(answer.suggestion.trim());
    answer.suggestion = notes.join('\n');
    const excess = [...answer.suggestion].length - 500;
    if (excess > 0) {
      alert.textContent = '具体需求和建议合计超过 500 字，请精简 ' + excess + ' 字。';
      byID('Suggestion').focus();
      return;
    }
    busy = next.disabled = back.disabled = true;
    next.textContent = '提交中…';
    alert.textContent = '';
    try {
      if (!await request(answer)) throw new Error();
      complete(true);
    } catch {
      alert.textContent = '提交未确认，已保留填写内容，请稍后重试。';
    } finally {
      busy = next.disabled = back.disabled = false;
      next.textContent = '提交反馈';
    }
  };

  const state = read();
  const nav = performance.getEntriesByType?.('navigation')[0]?.type || 'navigate';
  button.onclick = () => {
    button.classList.remove('invited');
    if (busy) return;
    closeConflictingOverlays();
    if (done || read() === 'done' || serverAnswered === true) { showContact(); return; }
    // Open synchronously on click (0ms latency, eliminates race/invisible-modal glitches after closing other modals).
    open();
    if (serverAnswered === null) {
      request().then(answered => {
        serverAnswered = answered;
        if (answered && !busy && !formTouched) {
          complete(false);
          if (dialog.open) showContact();
        }
      }).catch(() => {});
    }
  };
  if (done) { complete(false); return; }
  if (state === null) write('seen');
  document.addEventListener('studio:success', () => {
    if (done || dialog.open || document.hidden || !shouldInvite(read(), nav, Date.now())) return;
    button.classList.add('invited');
    button.title = '首次成功，欢迎反馈使用体验';
    write(String(Date.now() + week));
  });
  // Silently prefetch survey status in background so manual clicks stay instant.
  if (window.self === window.top && !document.hidden) {
    request().then(answered => {
      serverAnswered = answered;
      if (answered && !busy && !dialog.open) complete(false);
    }).catch(() => {});
  }
}

if (typeof document !== 'undefined') setup();
