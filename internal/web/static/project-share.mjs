const $ = id => document.getElementById(id);
const key = 'ck-share-links-v1';
const validId = id => /^[a-f0-9]{32}$/.test(id);
const url = id => location.origin + '/#share=' + id;
const expiry = item => new Date(item.expires_at).toLocaleString('zh-CN', { hour12: false }) + ' 到期';

async function request(path, data) {
  const res = await fetch('/v1/shares' + path, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(data), cache: 'no-store', signal: AbortSignal.timeout(18000),
  }).catch(() => { throw new Error('分享服务连接失败，请检查网络后重试'); });
  const result = await res.json().catch(() => null);
  if (!res.ok || !result) throw new Error(result?.error || '分享服务暂时不可用，请稍后再试');
  return result;
}

export function setupSharing({ snapshot, importCopy }) {
  const dialog = $('shareDialog'), make = $('makeShare'), review = $('shareReview');
  const duration = [...dialog.querySelectorAll('[name=shareDays]')];
  let busy = false, project, links = [], active;
  function status(msg, error = false) {
    $('shareStatus').textContent = msg;
    $('shareStatus').classList.toggle('error', error);
  }
  function lock(value) {
    busy = value;
    $('closeShare').disabled = value;
    review.disabled = value;
    make.disabled = value || !review.checked;
    for (const input of duration) input.disabled = value;
    $('shareList').inert = value;
  }
  function loadHistory() {
    try {
      const stored = JSON.parse(localStorage.getItem(key) || '[]');
      links = stored.filter(s => validId(s.id) && /^[a-f0-9]{48}$/.test(s.revoke) &&
        Date.parse(s.expires_at) > Date.now());
      if (links.length !== stored.length) saveHistory();
    } catch { /* Keep in-memory links if this browser denies storage. */ }
  }
  function saveHistory() {
    try { localStorage.setItem(key, JSON.stringify(links)); }
    catch { status('此浏览器无法保存撤销记录，请在关闭页面前管理链接。', true); }
  }
  function showLink(item) {
    active = item.id;
    $('shareTitle').textContent = '项目链接';
    $('shareSetup').hidden = true;
    $('shareResult').hidden = false;
    $('shareExpiry').textContent = item.name + ' · ' + expiry(item);
    $('shareURL').value = url(item.id);
    $('copyShare').onclick = () => copy(item);
  }
  async function copy(item) {
    try {
      await navigator.clipboard.writeText(url(item.id));
      status('链接已复制');
    } catch {
      showLink(item);
      $('shareURL').select();
      status('请手动复制已选中的链接');
    }
  }
  function renderHistory() {
    $('shareList').replaceChildren();
    $('shareHistory').hidden = !links.length;
    for (const item of links) {
      const node = $('shareActions').content.cloneNode(true);
      node.querySelector('strong').textContent = item.name;
      node.querySelector('small').textContent = expiry(item);
      const [copyBtn, revoke] = node.querySelectorAll('button');
      copyBtn.onclick = () => copy(item);
      revoke.onclick = async () => {
        if (busy || !confirm('撤销“' + item.name + '”的链接？已保存的副本不会被删除。')) return;
        lock(true);
        try {
          await request('/revoke', { id: item.id, revoke: item.revoke });
          loadHistory();
          links = links.filter(s => s.id !== item.id);
          saveHistory();
          renderHistory();
          if (active === item.id) {
            $('shareURL').value = '';
            $('shareTitle').textContent = '分享已撤销';
            $('shareResult').hidden = true;
          }
          status('此链接已失效');
        } catch (err) { status(err.message, true); }
        finally { lock(false); }
      };
      $('shareList').append(node);
    }
  }
  function open() {
    if (busy) return;
    try {
      project = snapshot();
      $('shareName').textContent = project.name;
      $('shareTarget').textContent = [project.fqbn.split(':').pop(), project.coreVersion,
        project.editorMode === 'blocks' ? '积木' : '代码', Object.keys(project.files).length + ' 个文件'].filter(Boolean).join(' · ');
      $('shareTitle').textContent = '分享项目';
      active = null;
      duration[0].checked = true;
      review.checked = false;
      lock(false);
      $('shareSetup').hidden = false;
      $('shareResult').hidden = true;
      $('shareHistory').open = false;
      status('');
    } catch (err) {
      $('shareSetup').hidden = $('shareResult').hidden = true;
      status(err.message, true);
    }
    loadHistory();
    renderHistory();
    dialog.showModal();
  }
  $('shareProjectBtn').onclick = $('shareProject').onclick = open;
  $('closeShare').onclick = () => dialog.close();
  dialog.oncancel = e => { if (busy) e.preventDefault(); };
  dialog.onclose = () => { project = null; };
  review.onchange = () => { make.disabled = !review.checked || busy; };
  make.onclick = async () => {
    if (busy || !review.checked || !project) return;
    lock(true);
    status('正在创建链接…');
    try {
      const days = Number(duration.find(input => input.checked).value);
      const result = await request('', { days, project });
      const item = { ...result, name: project.name };
      loadHistory();
      links.unshift(item);
      status('');
      saveHistory();
      renderHistory();
      showLink(item);
      $('copyShare').focus();
    } catch (err) { status(err.message, true); }
    finally { lock(false); }
  };

  async function receive() {
    if (busy || !location.hash.startsWith('#share=')) return;
    const id = location.hash.slice(7);
    lock(true);
    $('shareSetup').hidden = $('shareResult').hidden = $('shareHistory').hidden = true;
    $('shareTitle').textContent = '正在打开分享项目';
    status('正在读取项目…');
    if (!dialog.open) dialog.showModal();
    try {
      if (!validId(id)) throw new Error('分享链接不完整，请重新复制');
      const data = await request('/open', { id });
      await importCopy(data);
      const entry = new URL(location.href);
      entry.hash = '';
      entry.searchParams.delete('board');
      entry.searchParams.delete('mode');
      history.replaceState(history.state, '', entry);
      dialog.close();
    } catch (err) {
      $('shareTitle').textContent = '未打开分享项目';
      status(err.message + '。本机项目未替换。', true);
    } finally { lock(false); }
  }
  return { receive };
}
