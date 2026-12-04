(function () {
  'use strict';

  // ── DOM ──────────────────────────────────────────────
  const $ = (id) => document.getElementById(id);

  const el = {
    loginView: $('login-view'),
    appView: $('app-view'),
    loginForm: $('login-form'),
    loginPassword: $('login-password'),
    loginBtn: $('login-btn'),
    loginError: $('login-error'),

    srcType: $('src-type'), srcUser: $('src-user'), srcPass: $('src-pass'),
    dstType: $('dst-type'), dstUser: $('dst-user'), dstPass: $('dst-pass'),

    repoRows: $('repo-rows'),

    optMirror: $('opt-mirror'), optForce: $('opt-force'), optTags: $('opt-tags'),
    optNotes: $('opt-notes'), optLfs: $('opt-lfs'), optCache: $('opt-cache'),

    btnPrecheck: $('btn-precheck'), btnSync: $('btn-sync'), btnLogout: $('btn-logout'),
    formError: $('form-error'),

    jobList: $('job-list'), jobCount: $('job-count'), jobEmpty: $('job-empty'),
    jobDot: $('job-dot'), jobTitle: $('job-title'), jobMeta: $('job-meta'),
    progressFill: $('progress-fill'), logView: $('log-view'),
    btnCancel: $('btn-cancel'), autoScroll: $('auto-scroll'),
  };

  const state = {
    jobs: [],
    rows: [],           // 表单里的仓库行（仅存于内存，含密码，不落盘）
    currentId: null,
    es: null,
    lastSeq: 0,
    autoScroll: true,
    pollTimer: null,
    reconnectTimer: null,
  };

  const MAX_ROWS = 60;

  const STATUS_TEXT = {
    queued: '排队中',
    running: '同步中',
    success: '成功',
    failed: '失败',
    canceled: '已取消',
    interrupted: '已中断',
  };

  // ── 工具 ─────────────────────────────────────────────
  function escapeHtml(s) {
    return String(s === undefined || s === null ? '' : s).replace(/[&<>"']/g, (c) => ({
      '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
    }[c]));
  }

  function repoName(url) {
    if (!url) return '';
    let u = String(url).trim().replace(/\/+$/, '').replace(/\.git$/, '');
    const m = u.match(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\/([^/]+)(\/.*)?$/);
    if (m) return (m[2] || '').replace(/^\//, '') || m[1];
    const scp = u.match(/^[^@]+@[^:]+:(.+)$/);
    if (scp) return scp[1].replace(/^\//, '');
    return u;
  }

  function fmtTime(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return '';
    const p = (n) => String(n).padStart(2, '0');
    const now = new Date();
    const sameDay = d.toDateString() === now.toDateString();
    const hm = p(d.getHours()) + ':' + p(d.getMinutes());
    return sameDay ? hm : (p(d.getMonth() + 1) + '/' + p(d.getDate()) + ' ' + hm);
  }

  function fmtDuration(ms) {
    if (!ms || ms < 0) return '';
    const s = Math.round(ms / 1000);
    if (s < 60) return s + ' 秒';
    const m = Math.floor(s / 60);
    const rest = s % 60;
    if (m < 60) return m + ' 分 ' + rest + ' 秒';
    const h = Math.floor(m / 60);
    return h + ' 时 ' + (m % 60) + ' 分';
  }

  function setText(node, text) {
    if (node) node.textContent = text || '';
  }

  let flashTimer = 0;
  function setError(msg) {
    el.formError.classList.remove('ok');
    el.formError.textContent = msg || '';
  }
  function flash(msg) {
    el.formError.classList.add('ok');
    el.formError.textContent = msg || '';
    clearTimeout(flashTimer);
    flashTimer = setTimeout(function () {
      el.formError.classList.remove('ok');
      el.formError.textContent = '';
    }, 3200);
  }

  async function api(path, opts) {
    const options = Object.assign({ credentials: 'same-origin', headers: { 'Content-Type': 'application/json' } }, opts || {});
    const res = await fetch(path, options);
    const text = await res.text();
    let data = null;
    if (text) {
      try { data = JSON.parse(text); } catch (e) { data = null; }
    }
    if (res.status === 401 && path.indexOf('/api/login') !== 0) {
      showLogin();
      throw new Error('登录已过期，请重新登录');
    }
    if (!res.ok) {
      throw new Error((data && data.error) || ('请求失败 (' + res.status + ')'));
    }
    return data;
  }

  // ── 视图切换 ─────────────────────────────────────────
  function showLogin() {
    stopPolling();
    closeStream();
    state.jobs = [];
    state.currentId = null;
    el.appView.classList.add('hidden');
    el.loginView.classList.remove('hidden');
    setTimeout(() => el.loginPassword.focus(), 60);
  }

  async function enterApp() {
    el.loginView.classList.add('hidden');
    el.appView.classList.remove('hidden');
    setError('');
    await refreshJobs();
    startPolling();
    if (!state.currentId && state.jobs.length) {
      selectJob(state.jobs[0].id);
    }
  }

  // ── 仓库行 ───────────────────────────────────────────
  const FORM_KEY = 'syncgit.form.v3';

  // 一行 = 一对地址；账号密码在顶部统一填写
  const ROW_TPL =
    '<div class="repo-row">' +
      '<input class="input" data-k="srcUrl" placeholder="源仓库地址，如 https://gitea.example.com/owner/repo.git" spellcheck="false" autocomplete="off" />' +
      '<div class="thin-arrow">' +
        '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">' +
          '<path d="M5 12h13M13 6l6 6-6 6"/>' +
        '</svg>' +
      '</div>' +
      '<input class="input" data-k="dstUrl" placeholder="目标仓库地址，如 https://gitlab.example.com/group/repo.git" spellcheck="false" autocomplete="off" />' +
      '<button type="button" class="row-add" title="再加一行仓库">' +
        '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round">' +
          '<path d="M12 5v14M5 12h14"/>' +
        '</svg>' +
      '</button>' +
      '<button type="button" class="row-del" title="移除这一行">✕</button>' +
    '</div>' +
    '<p class="row-note"></p>';

  function collectOptions() {
    return {
      mirror: el.optMirror.checked,
      force: el.optForce.checked,
      tags: el.optTags.checked,
      notes: el.optNotes.checked,
      lfs: el.optLfs.checked,
      useCache: el.optCache.checked,
    };
  }

  function createRow(data) {
    const wrap = document.createElement('div');
    wrap.className = 'row-wrap';
    wrap.innerHTML = ROW_TPL;

    const q = function (k) { return wrap.querySelector('[data-k="' + k + '"]'); };
    const row = {
      wrap: wrap,
      srcUrl: q('srcUrl'),
      dstUrl: q('dstUrl'),
      note: wrap.querySelector('.row-note'),
      del: wrap.querySelector('.row-del'),
    };

    const d = data || {};
    row.srcUrl.value = d.srcUrl || '';
    row.dstUrl.value = d.dstUrl || '';

    [row.srcUrl, row.dstUrl].forEach(function (node) {
      node.addEventListener('input', updateSummary);
      node.addEventListener('change', function () { saveForm(); updateSummary(); });
      node.addEventListener('keydown', function (e) {
        if (e.key === 'Enter') { e.preventDefault(); addRow(rowIndexOf(row) + 1, null, true); }
      });
    });

    return row;
  }

  function rowFilled(row) {
    return row.srcUrl.value.trim() !== '' || row.dstUrl.value.trim() !== '';
  }

  function rowIndexOf(row) {
    return state.rows.indexOf(row);
  }

  function updateSummary() {
    let filled = 0;
    const only = state.rows.length <= 1;
    state.rows.forEach(function (row) {
      row.del.classList.toggle('off', only);
      if (rowFilled(row)) filled++;
    });
    const label = el.btnSync.querySelector('.btn-label');
    if (label) label.textContent = filled > 1 ? '同步全部 (' + filled + ')' : '开始同步';
  }

  function addRow(at, data, focus) {
    if (state.rows.length >= MAX_ROWS) {
      setError('最多 ' + MAX_ROWS + ' 行仓库，请先同步一批');
      return null;
    }
    const idx = typeof at === 'number' ? Math.max(0, Math.min(at, state.rows.length)) : state.rows.length;
    const row = createRow(data);
    if (idx >= state.rows.length) el.repoRows.appendChild(row.wrap);
    else el.repoRows.insertBefore(row.wrap, state.rows[idx].wrap);
    state.rows.splice(idx, 0, row);

    updateSummary();
    saveForm();
    setError('');
    if (focus) {
      row.wrap.scrollIntoView({ block: 'nearest' });
      row.srcUrl.focus();
    }
    return row;
  }

  function removeRow(idx) {
    if (idx < 0 || idx >= state.rows.length || state.rows.length <= 1) return;
    const row = state.rows[idx];
    row.wrap.remove();
    state.rows.splice(idx, 1);
    updateSummary();
    saveForm();
    setError('');
  }

  function collectCreds() {
    return {
      source: { type: el.srcType.value, username: el.srcUser.value.trim() },
      sourcePassword: el.srcPass.value,
      target: { type: el.dstType.value, username: el.dstUser.value.trim() },
      targetPassword: el.dstPass.value,
    };
  }

  function saveForm() {
    const data = {
      creds: {
        source: { type: el.srcType.value, username: el.srcUser.value.trim() },
        target: { type: el.dstType.value, username: el.dstUser.value.trim() },
      },
      rows: state.rows.map(function (row) {
        return { srcUrl: row.srcUrl.value.trim(), dstUrl: row.dstUrl.value.trim() };
      }),
      options: collectOptions(),
    };
    try { localStorage.setItem(FORM_KEY, JSON.stringify(data)); } catch (e) { /* ignore */ }
  }

  function readForm(key) {
    try { return JSON.parse(localStorage.getItem(key) || 'null'); } catch (e) { return null; }
  }

  function loadForm() {
    let f = readForm(FORM_KEY);

    // 兼容旧版：v2 每行带自己的账号，v1 是单行表单
    if (!f || !f.rows) {
      const v2 = readForm('syncgit.form.v2');
      if (v2 && v2.rows && v2.rows.length) {
        const first = v2.rows[0] || {};
        f = {
          creds: { source: first.source, target: first.target },
          rows: v2.rows.map(function (r) {
            return { srcUrl: (r.source || {}).url || '', dstUrl: (r.target || {}).url || '' };
          }),
          options: v2.options,
        };
      }
    }
    if (!f || !f.rows) {
      const v1 = readForm('syncgit.form.v1');
      if (v1) {
        f = {
          creds: { source: v1.source, target: v1.target },
          rows: [{ srcUrl: (v1.source || {}).url || '', dstUrl: (v1.target || {}).url || '' }],
          options: v1.options,
        };
      }
    }

    if (f && f.creds) {
      if (f.creds.source) {
        el.srcType.value = f.creds.source.type || 'gitea';
        el.srcUser.value = f.creds.source.username || '';
      }
      if (f.creds.target) {
        el.dstType.value = f.creds.target.type || 'gitlab';
        el.dstUser.value = f.creds.target.username || '';
      }
    }
    if (f && f.options) {
      el.optMirror.checked = !!f.options.mirror;
      el.optForce.checked = !!f.options.force;
      el.optTags.checked = !!f.options.tags;
      el.optNotes.checked = !!f.options.notes;
      el.optLfs.checked = !!f.options.lfs;
      el.optCache.checked = !!f.options.useCache;
    }

    if (!f || !f.rows || !f.rows.length) {
      addRow(0, null, false);
      return;
    }
    f.rows.slice(0, MAX_ROWS).forEach(function (r) { addRow(state.rows.length, r, false); });
    updateSummary();
  }

  // ── 连接预检 ─────────────────────────────────────────
  // 逐行测试，结果写回该行下方的提示
  async function runPrecheck() {
    const rows = state.rows.filter(rowFilled);
    if (!rows.length) {
      setError('请先填写至少一行仓库地址');
      return;
    }
    const c = collectCreds();
    el.btnPrecheck.disabled = true;
    const old = el.btnPrecheck.textContent;
    el.btnPrecheck.textContent = '测试中…';
    setError('');
    let bad = 0;

    for (let i = 0; i < rows.length; i++) {
      const row = rows[i];
      row.note.className = 'row-note';
      row.note.textContent = '检测中…';
      try {
        const res = await api('/api/precheck', {
          method: 'POST',
          body: JSON.stringify({
            side: 'both',
            source: { type: c.source.type, url: row.srcUrl.value.trim(), username: c.source.username },
            sourcePassword: c.sourcePassword,
            target: { type: c.target.type, url: row.dstUrl.value.trim(), username: c.target.username },
            targetPassword: c.targetPassword,
          }),
        });
        const s = res && res.source;
        const t = res && res.target;
        const ok = !!(s && s.ok) && !!(t && t.ok);
        row.note.className = 'row-note' + (ok ? ' ok' : '');
        row.note.textContent = describePrecheck('源', s) + ' · ' + describePrecheck('目标', t);
        if (!ok) bad++;
      } catch (err) {
        row.note.className = 'row-note';
        row.note.textContent = '✕ ' + err.message;
        bad++;
      }
    }

    el.btnPrecheck.disabled = false;
    el.btnPrecheck.textContent = old;
    if (bad) setError(bad + ' 行仓库连接异常，详见各行提示');
    else flash(rows.length > 1 ? '全部 ' + rows.length + ' 行仓库连接正常' : '连接正常');
  }

  function describePrecheck(label, r) {
    if (!r) return label + ' 未检测';
    if (!r.ok) return '✕ ' + label + '：' + (r.error || '连接失败');
    const bits = ['✓ ' + label, r.branches + ' 分支', r.tags + ' 标签'];
    if (r.head) bits.push('默认 ' + r.head);
    return bits.join(' ');
  }

  // ── 收集要提交的仓库 ──────────────────────────────────
  function buildItems() {
    const c = collectCreds();
    const opts = collectOptions();
    const items = [];
    const indexes = [];
    const errors = [];

    state.rows.forEach(function (row, i) {
      row.note.className = 'row-note';
      row.note.textContent = '';

      const src = row.srcUrl.value.trim();
      const dst = row.dstUrl.value.trim();
      if (!src && !dst) return; // 空行忽略

      if (!src) { errors.push('第 ' + (i + 1) + ' 行缺少源仓库地址'); row.note.textContent = '✕ 缺少源仓库地址'; return; }
      if (!dst) { errors.push('第 ' + (i + 1) + ' 行缺少目标仓库地址'); row.note.textContent = '✕ 缺少目标仓库地址'; return; }
      if (src.toLowerCase() === dst.toLowerCase()) {
        errors.push('第 ' + (i + 1) + ' 行源仓库与目标仓库地址相同');
        row.note.textContent = '✕ 源仓库与目标仓库地址相同';
        return;
      }

      items.push({
        source: { type: c.source.type, url: src, username: c.source.username },
        sourcePassword: c.sourcePassword,
        target: { type: c.target.type, url: dst, username: c.target.username },
        targetPassword: c.targetPassword,
        options: opts,
      });
      indexes.push(i);
    });

    return { items: items, indexes: indexes, errors: errors };
  }

  // ── 任务操作 ─────────────────────────────────────────
  async function startSync() {
    const built = buildItems();

    if (!built.items.length && !built.errors.length) {
      setError('请填写源仓库和目标仓库地址');
      return;
    }
    if (built.errors.length) {
      setError(built.errors.join('；'));
      return;
    }

    el.btnSync.disabled = true;
    const label = el.btnSync.querySelector('.btn-label');
    const normalLabel = label ? label.textContent : '';
    if (label) label.textContent = '提交中…';
    setError('');

    try {
      const res = await api('/api/jobs/batch', { method: 'POST', body: JSON.stringify({ items: built.items }) });
      saveForm();

      const jobs = (res && res.jobs) || [];
      const errs = (res && res.errors) || [];

      // 后端逐条错误定位到对应的行
      errs.forEach(function (e) {
        const row = state.rows[built.indexes[e.index]];
        if (row) row.note.textContent = '✕ ' + e.error;
      });

      if (jobs.length) {
        selectJob(jobs[0].id);
        await refreshJobs();
      }

      if (errs.length) {
        setError(errs.length + ' 组未能提交，请按行内提示修正后重试');
      } else if (jobs.length === 1) {
        flash('已提交同步任务');
      } else if (jobs.length > 1) {
        flash('已提交 ' + jobs.length + ' 个任务，按顺序排队执行');
      }
    } catch (err) {
      setError(err.message);
    } finally {
      el.btnSync.disabled = false;
      if (label) label.textContent = normalLabel;
      updateSummary();
    }
  }

  let refreshing = false;
  async function refreshJobs() {
    if (refreshing) return;
    refreshing = true;
    try {
      const data = await api('/api/jobs');
      state.jobs = (data && data.jobs) || [];
      renderJobs();
      if (state.currentId) {
        const job = state.jobs.find((j) => j.id === state.currentId);
        if (job) updateDetail(job);
      } else if (state.jobs.length) {
        selectJob(state.jobs[0].id);
      }
    } catch (err) {
      // 轮询失败静默处理，避免打断界面
    } finally {
      refreshing = false;
    }
  }

  let jobsSig = '';
  function renderJobs() {
    const sig = state.jobs.map((j) => j.id + ':' + j.status).join('|') + '#' + (state.currentId || '');
    if (sig === jobsSig) return;
    jobsSig = sig;

    setText(el.jobCount, String(state.jobs.length));
    el.jobEmpty.classList.toggle('hidden', state.jobs.length > 0);

    // 排队任务按创建时间算出执行位次
    const queuedOrder = state.jobs
      .filter(function (j) { return j.status === 'queued'; })
      .sort(function (a, b) { return new Date(a.createdAt) - new Date(b.createdAt); })
      .map(function (j) { return j.id; });

    el.jobList.innerHTML = state.jobs.map(function (j) {
      const src = repoName(j.source.url) || j.source.url;
      const dst = repoName(j.target.url) || j.target.url;
      const active = j.id === state.currentId ? ' active' : '';
      let sub = '→ ' + dst + ' · ' + fmtTime(j.createdAt) + ' · ' + (STATUS_TEXT[j.status] || j.status);
      if (j.status === 'queued') {
        const pos = queuedOrder.indexOf(j.id) + 1;
        if (pos > 0) sub += ' · 第 ' + pos + ' 位';
      }
      return '<li class="job-item' + active + '" data-id="' + escapeHtml(j.id) + '">' +
        '<span class="status-dot ' + escapeHtml(j.status) + '"></span>' +
        '<div class="ji-main">' +
        '<div class="ji-title">' + escapeHtml(src) + '</div>' +
        '<div class="ji-sub">' + escapeHtml(sub) + '</div>' +
        '</div></li>';
    }).join('');
  }

  function updateDetail(job) {
    el.jobDot.className = 'status-dot ' + job.status;
    const src = repoName(job.source.url) || job.source.url;
    const dst = repoName(job.target.url) || job.target.url;
    setText(el.jobTitle, src + '  →  ' + dst);

    const parts = ['<span>状态 <b>' + (STATUS_TEXT[job.status] || job.status) + '</b></span>'];
    if (job.stage) parts.push('<span>' + escapeHtml(job.stage) + '</span>');
    if (job.durationMs) parts.push('<span>耗时 <b>' + fmtDuration(job.durationMs) + '</b></span>');
    if (job.stats && (job.stats.branches || job.stats.tags)) {
      parts.push('<span>分支 <b>' + job.stats.branches + '</b> · 标签 <b>' + job.stats.tags + '</b></span>');
    }
    if (job.error) {
      const short = job.error.length > 120 ? job.error.slice(0, 120) + '…' : job.error;
      parts.push('<span class="err" title="' + escapeHtml(job.error) + '" style="color:var(--red);max-width:460px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">' + escapeHtml(short) + '</span>');
    }
    el.jobMeta.innerHTML = parts.join('');

    el.progressFill.style.width = Math.max(0, Math.min(100, job.progress || 0)) + '%';
    const running = job.status === 'running' || job.status === 'queued';
    el.btnCancel.classList.toggle('hidden', !running);
  }

  function selectJob(id) {
    if (state.currentId === id) return;
    state.currentId = id;
    jobsSig = '';
    renderJobs();
    const job = state.jobs.find((j) => j.id === id);
    if (job) updateDetail(job);
    connectStream(id, 0, true);
  }

  async function cancelJob() {
    if (!state.currentId) return;
    if (!window.confirm('确定要终止当前同步任务吗？已拉取的内容会保留在缓存中，下次可继续。')) return;
    el.btnCancel.disabled = true;
    try {
      await api('/api/jobs/' + state.currentId + '/cancel', { method: 'POST' });
      refreshJobs();
    } catch (err) {
      setError(err.message);
    } finally {
      el.btnCancel.disabled = false;
    }
  }

  // ── 日志流 ───────────────────────────────────────────
  let pendingLines = [];
  let rafId = 0;

  function buildLine(line) {
    const div = document.createElement('div');
    div.className = 'log-line ' + (line.level || 'info');
    const t = document.createElement('span');
    t.className = 'lt';
    t.textContent = line.time || '';
    const x = document.createElement('span');
    x.className = 'lx';
    x.textContent = line.text || '';
    div.appendChild(t);
    div.appendChild(x);
    return div;
  }

  function flushLogs() {
    rafId = 0;
    if (!pendingLines.length) return;
    const frag = document.createDocumentFragment();
    for (let i = 0; i < pendingLines.length; i++) frag.appendChild(buildLine(pendingLines[i]));
    pendingLines = [];

    const empty = el.logView.querySelector('.empty');
    if (empty) empty.remove();
    el.logView.appendChild(frag);
    while (el.logView.childElementCount > 2500) {
      el.logView.removeChild(el.logView.firstElementChild);
    }
    if (state.autoScroll) el.logView.scrollTop = el.logView.scrollHeight;
  }

  function queueLog(line) {
    pendingLines.push(line);
    if (!rafId) rafId = requestAnimationFrame(flushLogs);
  }

  function closeStream() {
    if (state.reconnectTimer) {
      clearTimeout(state.reconnectTimer);
      state.reconnectTimer = null;
    }
    if (state.es) {
      try { state.es.close(); } catch (e) { /* ignore */ }
      state.es = null;
    }
  }

  function connectStream(id, since, clear) {
    closeStream();
    if (clear) {
      pendingLines = [];
      el.logView.innerHTML = '<p class="empty">正在连接日志流…</p>';
    }
    state.lastSeq = since || 0;

    const es = new EventSource('/api/jobs/' + id + '/logs?since=' + (since || 0));
    state.es = es;

    es.onmessage = function (ev) {
      let line;
      try { line = JSON.parse(ev.data); } catch (e) { return; }
      if (line.seq <= state.lastSeq) return;
      state.lastSeq = line.seq;
      queueLog(line);
    };

    es.addEventListener('end', function () {
      try { es.close(); } catch (e) { /* ignore */ }
      if (state.es === es) state.es = null;
      flushLogs();
    });

    es.onopen = function () {
      const empty = el.logView.querySelector('.empty');
      if (empty) empty.remove();
    };

    es.onerror = function () {
      try { es.close(); } catch (e) { /* ignore */ }
      if (state.es === es) state.es = null;
      scheduleReconnect(id);
    };
  }

  function scheduleReconnect(id) {
    if (state.reconnectTimer) clearTimeout(state.reconnectTimer);
    state.reconnectTimer = setTimeout(function () {
      state.reconnectTimer = null;
      if (state.currentId !== id || state.es) return;
      const job = state.jobs.find((j) => j.id === id);
      if (job && (job.status === 'running' || job.status === 'queued')) {
        connectStream(id, state.lastSeq, false);
      }
    }, 2500);
  }

  // ── 轮询 ─────────────────────────────────────────────
  function startPolling() {
    stopPolling();
    state.pollTimer = setInterval(refreshJobs, 2000);
  }
  function stopPolling() {
    if (state.pollTimer) {
      clearInterval(state.pollTimer);
      state.pollTimer = null;
    }
  }

  // ── 事件绑定 ─────────────────────────────────────────
  function bindEvents() {
    el.loginForm.addEventListener('submit', async function (e) {
      e.preventDefault();
      const pw = el.loginPassword.value;
      if (!pw) { setText(el.loginError, '请输入管理密码'); return; }
      el.loginBtn.disabled = true;
      setText(el.loginError, '');
      try {
        await api('/api/login', { method: 'POST', body: JSON.stringify({ password: pw }) });
        el.loginPassword.value = '';
        await enterApp();
      } catch (err) {
        setText(el.loginError, err.message || '登录失败');
      } finally {
        el.loginBtn.disabled = false;
      }
    });

    el.btnLogout.addEventListener('click', async function () {
      try { await api('/api/logout', { method: 'POST', body: '{}' }); } catch (e) { /* ignore */ }
      showLogin();
    });

    el.btnPrecheck.addEventListener('click', runPrecheck);
    el.btnSync.addEventListener('click', startSync);
    el.btnCancel.addEventListener('click', cancelJob);

    el.autoScroll.addEventListener('change', function () {
      state.autoScroll = el.autoScroll.checked;
      if (state.autoScroll) el.logView.scrollTop = el.logView.scrollHeight;
    });

    el.jobList.addEventListener('click', function (e) {
      const li = e.target.closest ? e.target.closest('.job-item') : null;
      if (li && li.dataset.id) selectJob(li.dataset.id);
    });

    // 行内的 ＋ / 移除
    el.repoRows.addEventListener('click', function (e) {
      const wrap = e.target.closest ? e.target.closest('.row-wrap') : null;
      if (!wrap) return;
      const idx = state.rows.findIndex(function (r) { return r.wrap === wrap; });
      if (idx < 0) return;

      if (e.target.closest('.row-add')) {
        addRow(idx + 1, null, true);
        return;
      }
      if (e.target.closest('.row-del')) {
        removeRow(idx);
      }
    });

    // 共用账号区的密码显示切换
    document.querySelectorAll('.eye').forEach(function (btn) {
      btn.addEventListener('click', function () {
        const input = document.getElementById(btn.dataset.eye);
        if (!input) return;
        const show = input.type === 'password';
        input.type = show ? 'text' : 'password';
        btn.textContent = show ? '隐藏' : '显示';
      });
    });

    // 账号 / 选项变更即保存（密码不落盘）
    [el.srcType, el.srcUser, el.dstType, el.dstUser].forEach(function (node) {
      node.addEventListener('change', saveForm);
      node.addEventListener('blur', saveForm);
    });
    [el.optMirror, el.optForce, el.optTags, el.optNotes, el.optLfs, el.optCache].forEach(function (node) {
      node.addEventListener('change', saveForm);
    });

    // 账号区回车：填完密码直接开始同步
    [el.srcPass, el.dstPass].forEach(function (node) {
      node.addEventListener('keydown', function (e) {
        if (e.key === 'Enter') { e.preventDefault(); startSync(); }
      });
    });

    // 页面隐藏时暂停轮询，降低开销
    document.addEventListener('visibilitychange', function () {
      if (document.hidden) {
        stopPolling();
      } else if (!el.appView.classList.contains('hidden')) {
        refreshJobs();
        startPolling();
      }
    });
  }

  // ── 启动 ─────────────────────────────────────────────
  async function init() {
    bindEvents();
    loadForm();
    state.autoScroll = el.autoScroll.checked;
    updateSummary();
    try {
      const s = await api('/api/session');
      if (s && s.authed) {
        await enterApp();
      } else {
        showLogin();
      }
    } catch (e) {
      showLogin();
    }
  }

  init();
})();
