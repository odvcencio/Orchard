(function () {
  'use strict';

  function esc(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
  }

  // ── Graph Calm Toast Notifications (replaces jarring window.alert) ─────────
  function showToast(msg, variant) {
    var stack = document.getElementById('orchard-toast-stack');
    if (!stack) {
      stack = document.createElement('div');
      stack.id = 'orchard-toast-stack';
      stack.className = 'toast-stack';
      document.body.appendChild(stack);
    }
    var el = document.createElement('div');
    el.className = 'toast toast-' + (variant || 'info');
    el.textContent = msg;
    stack.appendChild(el);
    setTimeout(function () {
      el.style.opacity = '0';
      el.style.transition = 'opacity 180ms ease';
      setTimeout(function () { if (el.parentNode) el.parentNode.removeChild(el); }, 190);
    }, 3000);
  }

  // ── Theme (Light / Dark / System) ──────────────────────────────────────────
  function applyTheme(mode) {
    var root = document.documentElement;
    var dark = mode === 'dark' || (mode === 'system' && window.matchMedia('(prefers-color-scheme: dark)').matches);
    root.classList.toggle('dark', dark);
    root.dataset.theme = mode;
    root.style.colorScheme = dark ? 'dark' : 'light';
    try { localStorage.setItem('orchard_theme', mode); } catch (e) {}
    syncThemeLabels();
  }

  function syncThemeLabels() {
    var dark = document.documentElement.classList.contains('dark');
    document.querySelectorAll('[data-theme-label]').forEach(function (el) {
      el.textContent = dark ? 'Light' : 'Dark';
    });
  }

  function initTheme() {
    var saved = 'system';
    try { saved = localStorage.getItem('orchard_theme') || 'system'; } catch (e) {}
    applyTheme(saved);
  }

  // ── Active Tab Switcher + URL Query Persistence ────────────────────────────
  function activateTab(grp, target, updateURL) {
    var urlParam = '';
    document.querySelectorAll('[data-tab-group="' + grp + '"]').forEach(function (b) {
      var active = b.dataset.tabTarget === target;
      b.classList.toggle('btn-primary', active);
      b.classList.toggle('active', active);
      if (active && b.dataset.urlParam) urlParam = b.dataset.urlParam;
    });
    document.querySelectorAll('[data-tab-panel="' + grp + '"]').forEach(function (p) {
      p.style.display = p.dataset.tabId === target ? '' : 'none';
    });
    if (updateURL && urlParam && window.history && window.history.replaceState) {
      try {
        var u = new URL(window.location.href);
        u.searchParams.set(urlParam, target);
        window.history.replaceState(null, '', u.pathname + u.search + u.hash);
      } catch (e) {}
    }
  }

  function restoreTabsFromURL() {
    try {
      var params = new URLSearchParams(window.location.search);
      var tab = params.get('tab');
      if (tab && document.querySelector('[data-tab-group="pr-workbench"][data-tab-target="' + tab + '"]')) {
        activateTab('pr-workbench', tab, false);
      }
      var diff = params.get('diff');
      if (diff) {
        document.querySelectorAll('[data-url-param="diff"][data-tab-target="' + diff + '"]').forEach(function (b) {
          activateTab(b.dataset.tabGroup, diff, false);
        });
      }
    } catch (e) {}
  }

  // ── Context-Aware Command Palette (Ctrl+K) + Keyboard Shortcuts (?) ────────
  function getActiveRepoBase() {
    var banner = document.querySelector('[data-repo-base]');
    return banner ? (banner.dataset.repoBase || '') : '';
  }

  function initCmdPalette() {
    var backdrop = document.getElementById('orchard-cmd-backdrop');
    var input = document.getElementById('orchard-cmd-input');
    var list = document.getElementById('orchard-cmd-list');
    if (!backdrop || !input || !list || backdrop.dataset.bound === '1') return;
    backdrop.dataset.bound = '1';

    var selectedIdx = 0;

    function buildItems(rawQuery) {
      var term = (rawQuery || '').trim();
      var lower = term.toLowerCase();
      var repoBase = getActiveRepoBase();
      var items = [];
      if (repoBase) {
        var slug = repoBase.replace(/^\//, '');
        items.push(
          { title: slug + ' · Code Browser', sub: 'g c', href: repoBase },
          { title: slug + ' · Pull Requests', sub: 'g p', href: repoBase + '/pulls' },
          { title: slug + ' · Issues', sub: 'g i', href: repoBase + '/issues' },
          { title: slug + ' · Live Agents Relay', sub: 'g a', href: repoBase + '/agents' },
          { title: slug + ' · 3D Call Graph', sub: 'g g', href: repoBase + '/graph/main' },
          { title: slug + ' · Branches', sub: 'g b', href: repoBase + '/branches' },
          { title: slug + ' · Commits', sub: repoBase + '/commits', href: repoBase + '/commits' },
          { title: slug + ' · Create New File', sub: repoBase + '/new', href: repoBase + '/new' },
          { title: slug + ' · Settings & PQC', sub: 'g s', href: repoBase + '/settings' }
        );
      }
      var isHosted = !!document.querySelector('[data-hosted-mode="true"]');
      items.push(
        { title: 'Global Search', sub: '/search', href: '/search' },
        { title: 'Explore Repositories', sub: '/explore', href: '/explore' },
        { title: 'Dashboard', sub: '/dashboard', href: '/dashboard' },
        { title: 'New Repository', sub: '/new', href: '/new' },
        { title: 'Bespoke Grammar Playground', sub: '/docs/languages', href: '/docs/languages' },
        { title: 'PQC Security & Signing Keys', sub: '/settings#pqc', href: '/settings#pqc' },
        { title: 'MCP & Agent Coordination Docs', sub: '/docs/mcp', href: '/docs/mcp' }
      );
      if (isHosted) {
        items.push({ title: 'Pricing & Plans', sub: '/pricing', href: '/pricing' });
      }
      items.push(
        { title: 'Documentation', sub: '/docs', href: '/docs' },
        { title: isHosted ? 'Account Settings & Quotas' : 'Account & Security Settings', sub: '/settings', href: '/settings' },
        { title: 'Toggle Light / Dark Theme', sub: 'theme', action: 'theme' },
        { title: 'Keyboard Shortcuts', sub: '?', action: 'shortcuts' }
      );
      var filtered = items.filter(function (it) {
        return !lower || it.title.toLowerCase().includes(lower) || it.sub.toLowerCase().includes(lower);
      });
      if (term) {
        filtered.push({ title: 'Search Orchard for "' + term + '"', sub: '/search?q=' + term, href: '/search?q=' + encodeURIComponent(term) });
      }
      return filtered;
    }

    function render(q) {
      var items = buildItems(q);
      if (selectedIdx >= items.length) selectedIdx = 0;
      if (selectedIdx < 0) selectedIdx = Math.max(0, items.length - 1);
      list.innerHTML = items.map(function (it, idx) {
        return '<div class="cmd-item' + (idx === selectedIdx ? ' selected' : '') + '" data-cmd-href="' + esc(it.href || '') + '" data-cmd-action="' + esc(it.action || '') + '">' +
          '<span>' + esc(it.title) + '</span><span class="cmd-item-sub">' + esc(it.sub) + '</span></div>';
      }).join('');
      var activeEl = list.querySelector('.cmd-item.selected');
      if (activeEl && activeEl.scrollIntoView) activeEl.scrollIntoView({ block: 'nearest' });
    }

    function open() {
      backdrop.classList.add('open');
      input.value = '';
      selectedIdx = 0;
      render('');
      setTimeout(function () { input.focus(); }, 15);
    }
    function close() { backdrop.classList.remove('open'); }
    function toggleShortcuts(force) {
      var sc = document.getElementById('orchard-shortcuts-backdrop');
      if (!sc) return;
      if (typeof force === 'boolean') sc.classList.toggle('open', force);
      else sc.classList.toggle('open');
    }

    window.__orchardOpenCmd = open;
    window.__orchardToggleShortcuts = toggleShortcuts;

    input.addEventListener('input', function () { selectedIdx = 0; render(input.value); });
    backdrop.addEventListener('click', function (e) { if (e.target === backdrop) close(); });
    list.addEventListener('mouseover', function (e) {
      var item = e.target.closest('.cmd-item');
      if (!item) return;
      var siblings = Array.prototype.slice.call(list.querySelectorAll('.cmd-item'));
      var idx = siblings.indexOf(item);
      if (idx >= 0 && idx !== selectedIdx) {
        selectedIdx = idx;
        siblings.forEach(function (el, i) { el.classList.toggle('selected', i === selectedIdx); });
      }
    });
    list.addEventListener('click', function (e) {
      var item = e.target.closest('.cmd-item');
      if (!item) return;
      if (item.dataset.cmdAction === 'theme') {
        var next = document.documentElement.classList.contains('dark') ? 'light' : 'dark';
        applyTheme(next);
        showToast('Switched to ' + next + ' mode', 'info');
        close();
        return;
      }
      if (item.dataset.cmdAction === 'shortcuts') {
        close();
        toggleShortcuts(true);
        return;
      }
      if (item.dataset.cmdHref) {
        window.location.href = item.dataset.cmdHref;
        close();
      }
    });

    var pendingChord = '';
    var chordTimer = null;

    document.addEventListener('keydown', function (e) {
      var tag = (e.target && e.target.tagName) ? e.target.tagName.toLowerCase() : '';
      var isEditable = tag === 'input' || tag === 'textarea' || tag === 'select' || (e.target && e.target.isContentEditable);

      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        toggleShortcuts(false);
        backdrop.classList.contains('open') ? close() : open();
        return;
      }
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's') {
        var edForm = document.querySelector('[data-orchard-form="file-commit"]');
        if (edForm) {
          e.preventDefault();
          edForm.requestSubmit ? edForm.requestSubmit() : edForm.dispatchEvent(new Event('submit', { cancelable: true, bubbles: true }));
          return;
        }
      }
      if (backdrop.classList.contains('open')) {
        if (e.key === 'Escape') { close(); return; }
        if (e.key === 'ArrowDown') { e.preventDefault(); selectedIdx++; render(input.value); return; }
        if (e.key === 'ArrowUp') { e.preventDefault(); selectedIdx--; render(input.value); return; }
        if (e.key === 'Enter') {
          e.preventDefault();
          var sel = list.querySelector('.cmd-item.selected');
          if (sel) sel.click();
          return;
        }
        return;
      }
      if (e.key === 'Escape') {
        toggleShortcuts(false);
        return;
      }
      if (isEditable || e.metaKey || e.ctrlKey || e.altKey) return;

      if (e.key === '?') {
        e.preventDefault();
        toggleShortcuts();
        return;
      }
      if (e.key === '/') {
        e.preventDefault();
        var searchBox = document.querySelector('main input[type="search"]');
        if (searchBox) searchBox.focus();
        else window.location.href = '/search';
        return;
      }
      var repoBase = getActiveRepoBase();
      if (repoBase) {
        var k = e.key.toLowerCase();
        if (pendingChord === 'g') {
          pendingChord = '';
          clearTimeout(chordTimer);
          var map = { c: '', p: '/pulls', i: '/issues', a: '/agents', g: '/graph/main', b: '/branches', s: '/settings' };
          if (Object.prototype.hasOwnProperty.call(map, k)) {
            e.preventDefault();
            window.location.href = repoBase + map[k];
          }
          return;
        }
        if (k === 'g') {
          pendingChord = 'g';
          clearTimeout(chordTimer);
          chordTimer = setTimeout(function () { pendingChord = ''; }, 900);
        }
      }
    });
  }

  // ── Code Viewer Line Selection (#L10 and Shift-Click #L10-L24) ─────────────
  var anchorLine = 0;
  function highlightLineRangeFromHash() {
    document.querySelectorAll('tr.code-row-selected').forEach(function (tr) { tr.classList.remove('code-row-selected'); });
    var m = /^#L(\d+)(?:-L(\d+))?$/.exec(window.location.hash || '');
    if (!m) return;
    var a = parseInt(m[1], 10), b = m[2] ? parseInt(m[2], 10) : a;
    var lo = Math.min(a, b), hi = Math.max(a, b);
    for (var ln = lo; ln <= hi; ln++) {
      var row = document.getElementById('L' + ln);
      if (row) row.classList.add('code-row-selected');
    }
    var first = document.getElementById('L' + lo);
    if (first && first.scrollIntoView) first.scrollIntoView({ block: 'center', behavior: 'smooth' });
  }

  // ── Highlight ranges -> HTML helper (used by Grammar Playground & Editor) ──
  function captureToClass(cap) {
    if (!cap) return '';
    var root = cap.split('.')[0];
    if (root === 'keyword' || root === 'conditional' || root === 'repeat' || root === 'include') return 'tok-keyword';
    if (root === 'string' || root === 'character') return 'tok-string';
    if (root === 'comment') return 'tok-comment';
    if (root === 'function' || root === 'method' || root === 'constructor') return 'tok-function';
    if (root === 'type') return 'tok-type';
    if (root === 'number' || root === 'float' || root === 'boolean') return 'tok-number';
    if (root === 'operator') return 'tok-operator';
    if (root === 'constant') return 'tok-constant';
    if (root === 'tag') return 'tok-tag';
    if (root === 'attribute') return 'tok-attribute';
    if (root === 'property' || root === 'field') return 'tok-property';
    if (root === 'variable' || root === 'parameter') return 'tok-variable';
    return '';
  }

  function renderHighlightedHTML(source, ranges) {
    if (!source) return '';
    if (!ranges || !ranges.length) return esc(source);
    var enc = new TextEncoder();
    var dec = new TextDecoder();
    var bytes = enc.encode(source);
    var sorted = ranges.slice().sort(function (a, b) { return a.start_byte - b.start_byte || b.end_byte - a.end_byte; });
    var out = '';
    var pos = 0;
    for (var i = 0; i < sorted.length; i++) {
      var r = sorted[i];
      if (r.start_byte < pos || r.end_byte <= r.start_byte || r.end_byte > bytes.length) continue;
      if (r.start_byte > pos) out += esc(dec.decode(bytes.slice(pos, r.start_byte)));
      var cls = captureToClass(r.capture);
      var chunk = esc(dec.decode(bytes.slice(r.start_byte, r.end_byte)));
      out += cls ? '<span class="' + cls + '" title="' + esc(r.capture) + '">' + chunk + '</span>' : chunk;
      pos = r.end_byte;
    }
    if (pos < bytes.length) out += esc(dec.decode(bytes.slice(pos)));
    return out;
  }

  function refreshEditorHighlight(owner, repo) {
    var pathInput = document.getElementById('editor-path-input');
    var ta = document.getElementById('editor-source-input');
    var out = document.getElementById('editor-highlight-preview');
    if (!ta || !out) return;
    var filename = (pathInput ? pathInput.value : '') || 'file.txt';
    fetch('/api/v1/repos/' + owner + '/' + repo + '/highlight', {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ filename: filename, source: ta.value })
    }).then(function (r) { return r.json(); })
      .then(function (d) {
        out.innerHTML = renderHighlightedHTML(ta.value, d.highlights || []);
      }).catch(function () {});
  }

  // ── Global delegated click / input / submit handlers (survive GoSX SPA!) ───
  document.addEventListener('click', function (e) {
    var scBg = document.getElementById('orchard-shortcuts-backdrop');
    if (scBg && e.target === scBg) { scBg.classList.remove('open'); return; }

    var themeBtn = e.target.closest('[data-action="toggle-theme"]');
    if (themeBtn) {
      var next = document.documentElement.classList.contains('dark') ? 'light' : 'dark';
      applyTheme(next);
      showToast('Theme: ' + next, 'info');
      return;
    }
    var cmdBtn = e.target.closest('[data-action="open-cmd"]');
    if (cmdBtn && window.__orchardOpenCmd) {
      window.__orchardOpenCmd();
      return;
    }
    var scBtn = e.target.closest('[data-action="toggle-shortcuts"]');
    if (scBtn && window.__orchardToggleShortcuts) {
      window.__orchardToggleShortcuts();
      return;
    }
    var collapseBtn = e.target.closest('[data-action="toggle-all-diffs"]');
    if (collapseBtn) {
      var collapse = collapseBtn.dataset.collapsed !== 'true';
      document.querySelectorAll('details.diff-file-details').forEach(function (d) { d.open = !collapse; });
      collapseBtn.dataset.collapsed = collapse ? 'true' : 'false';
      collapseBtn.textContent = collapse ? 'Expand All' : 'Collapse All';
      return;
    }
    var copyBtn = e.target.closest('[data-copy]');
    if (copyBtn) {
      var val = copyBtn.dataset.copy;
      if (val && navigator.clipboard) {
        navigator.clipboard.writeText(val).then(function () {
          var prev = copyBtn.textContent;
          copyBtn.textContent = 'Copied';
          showToast('Copied to clipboard', 'success');
          setTimeout(function () { copyBtn.textContent = prev; }, 1400);
        });
      }
      return;
    }
    var tabBtn = e.target.closest('[data-tab-group]');
    if (tabBtn) {
      activateTab(tabBtn.dataset.tabGroup, tabBtn.dataset.tabTarget, true);
      return;
    }
    var jumpPill = e.target.closest('[data-diff-jump-idx]');
    if (jumpPill) {
      e.preventDefault();
      var idx = jumpPill.dataset.diffJumpIdx;
      var splitPanel = document.querySelector('[data-tab-id="split"]');
      var isSplit = splitPanel && splitPanel.style.display !== 'none';
      var unifiedPanel = document.querySelector('[data-tab-id="unified"]');
      if (!isSplit && unifiedPanel && unifiedPanel.style.display === 'none') {
        var grpBtn = document.querySelector('[data-tab-target="unified"]');
        if (grpBtn) activateTab(grpBtn.dataset.tabGroup, 'unified', true);
      }
      var targetEl = document.getElementById((isSplit ? 'diff-s-' : 'diff-u-') + idx);
      if (targetEl) {
        if (targetEl.tagName === 'DETAILS') targetEl.open = true;
        targetEl.scrollIntoView({ behavior: 'smooth', block: 'start' });
      }
      return;
    }
    var inlineBtn = e.target.closest('[data-inline-comment-file]');
    if (inlineBtn) {
      e.preventDefault();
      var fpath = inlineBtn.dataset.inlineCommentFile;
      var lnum = inlineBtn.dataset.inlineCommentLine;
      activateTab('pr-workbench', 'conversation', true);
      var fIn = document.getElementById('pr-comment-file');
      var lIn = document.getElementById('pr-comment-line');
      var bIn = document.getElementById('pr-comment-body');
      var card = document.getElementById('pr-inline-comment-card');
      if (fIn) fIn.value = fpath;
      if (lIn) lIn.value = lnum;
      if (card) card.scrollIntoView({ behavior: 'smooth', block: 'center' });
      if (bIn) setTimeout(function () { bIn.focus(); }, 180);
      showToast('Commenting on ' + fpath + ':' + lnum, 'info');
      return;
    }
    var lnLink = e.target.closest('.code-ln a');
    if (lnLink && lnLink.getAttribute('href') && lnLink.getAttribute('href').startsWith('#L')) {
      var clickedLn = parseInt(lnLink.getAttribute('href').slice(2), 10);
      if (e.shiftKey && anchorLine > 0 && clickedLn > 0) {
        e.preventDefault();
        var lo = Math.min(anchorLine, clickedLn), hi = Math.max(anchorLine, clickedLn);
        var hash = '#L' + lo + '-L' + hi;
        window.history.replaceState(null, '', window.location.pathname + window.location.search + hash);
        highlightLineRangeFromHash();
        if (navigator.clipboard) {
          navigator.clipboard.writeText(window.location.href).then(function () {
            showToast('Selected L' + lo + '–L' + hi + ' (permalink copied)', 'success');
          }).catch(function () {});
        }
        return;
      }
      anchorLine = clickedLn;
      setTimeout(highlightLineRangeFromHash, 10);
      return;
    }
    var starBtn = e.target.closest('[data-star-repo]');
    if (starBtn) {
      var repoPath = starBtn.dataset.starRepo;
      var starred = starBtn.dataset.starred === 'true';
      fetch('/api/v1/repos/' + repoPath + '/star', { method: starred ? 'DELETE' : 'PUT', credentials: 'same-origin' })
        .then(function (r) {
          if (r.ok) { showToast(starred ? 'Removed star' : 'Starred ' + repoPath, 'success'); setTimeout(function () { window.location.reload(); }, 350); }
          else showToast('Sign in to star repositories.', 'error');
        });
      return;
    }
    var rescanBtn = e.target.closest('[data-grammar-rescan]');
    if (rescanBtn) {
      var rp = rescanBtn.dataset.grammarRescan;
      rescanBtn.disabled = true;
      rescanBtn.textContent = 'Scanning...';
      fetch('/api/v1/repos/' + rp + '/grammar-rescan', { method: 'POST', credentials: 'same-origin' })
        .then(function (r) { return r.json().then(function (d) { return { ok: r.ok, d: d }; }); })
        .then(function (res) {
          if (res.ok) { showToast('Bespoke grammars rescanned', 'success'); window.location.reload(); }
          else { showToast(res.d.error || 'Rescan failed', 'error'); rescanBtn.disabled = false; rescanBtn.textContent = 'Rescan Grammars'; }
        });
      return;
    }
    var logoutBtn = e.target.closest('[data-action="logout"]');
    if (logoutBtn) {
      logoutBtn.disabled = true;
      fetch('/api/v1/auth/logout', { method: 'POST', credentials: 'same-origin' })
        .then(function (r) {
          if (r.ok || r.status === 401) {
            window.location.href = '/';
          } else {
            showToast('Sign out failed (HTTP ' + r.status + ') — please try again', 'error');
            logoutBtn.disabled = false;
          }
        })
        .catch(function () {
          showToast('Sign out failed — check your connection and try again', 'error');
          logoutBtn.disabled = false;
        });
      return;
    }
    var delBtn = e.target.closest('[data-delete-endpoint]');
    if (delBtn) {
      if (delBtn.dataset.confirm && !window.confirm(delBtn.dataset.confirm)) return;
      delBtn.disabled = true;
      fetch(delBtn.dataset.deleteEndpoint, { method: 'DELETE', credentials: 'same-origin' })
        .then(function (r) {
          if (r.ok) {
            showToast('Deleted successfully', 'success');
            if (delBtn.dataset.redirect) window.location.href = delBtn.dataset.redirect;
            else window.location.reload();
          } else {
            return r.json().catch(function () { return {}; }).then(function (d) {
              showToast(d.error || ('Delete failed (HTTP ' + r.status + ')'), 'error');
              delBtn.disabled = false;
            });
          }
        });
      return;
    }
    var putBtn = e.target.closest('[data-put-endpoint]');
    if (putBtn) {
      putBtn.disabled = true;
      fetch(putBtn.dataset.putEndpoint, { method: 'PUT', credentials: 'same-origin' })
        .then(function (r) {
          if (r.ok) { showToast('Updated', 'success'); window.location.reload(); }
          else { showToast('Action failed (HTTP ' + r.status + ')', 'error'); putBtn.disabled = false; }
        });
      return;
    }
    var postBtn = e.target.closest('[data-post-endpoint]');
    if (postBtn) {
      postBtn.disabled = true;
      var origLabel = postBtn.textContent;
      postBtn.textContent = 'Running...';
      fetch(postBtn.dataset.postEndpoint, { method: 'POST', credentials: 'same-origin' })
        .then(function (r) {
          if (r.ok) {
            postBtn.textContent = 'Done';
            showToast('Triggered successfully', 'success');
            setTimeout(function () { postBtn.textContent = origLabel; postBtn.disabled = false; }, 1200);
          } else {
            showToast('Request failed (HTTP ' + r.status + ')', 'error');
            postBtn.textContent = origLabel;
            postBtn.disabled = false;
          }
        });
      return;
    }
    var mobBtn = e.target.closest('[data-action="toggle-mobile-nav"]');
    if (mobBtn) {
      var drawer = document.getElementById('orchard-mobile-drawer');
      if (drawer) {
        var open = !drawer.classList.contains('open');
        drawer.classList.toggle('open', open);
        drawer.setAttribute('aria-hidden', open ? 'false' : 'true');
        mobBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
      }
      return;
    }
    if (e.target.closest('#orchard-mobile-drawer a')) {
      var d2 = document.getElementById('orchard-mobile-drawer');
      if (d2) { d2.classList.remove('open'); d2.setAttribute('aria-hidden', 'true'); }
      var mb2 = document.querySelector('[data-action="toggle-mobile-nav"]');
      if (mb2) mb2.setAttribute('aria-expanded', 'false');
    }
    var pkLoginBtn = e.target.closest('[data-action="login-passkey"]');
    if (pkLoginBtn) {
      loginWebAuthnPasskey(pkLoginBtn);
      return;
    }
    var pkBtn = e.target.closest('[data-action="register-passkey"]');
    if (pkBtn) {
      enrollWebAuthnPasskey(pkBtn);
      return;
    }
    var prevBtn = e.target.closest('[data-editor-highlight]');
    if (prevBtn) {
      refreshEditorHighlight(prevBtn.dataset.owner, prevBtn.dataset.repo);
      return;
    }
  }, true);

  // Instant File Tree Filter + Auto-Debounced Live Bespoke Syntax Preview
  var editorHighlightTimer = null;
  document.addEventListener('input', function (e) {
    var filterIn = e.target.closest('[data-tree-filter]');
    if (filterIn) {
      var q = filterIn.value.trim().toLowerCase();
      document.querySelectorAll('[data-tree-entry]').forEach(function (li) {
        li.style.display = (!q || li.dataset.treeEntry.includes(q)) ? '' : 'none';
      });
      return;
    }
    if (e.target && (e.target.id === 'editor-source-input' || e.target.id === 'editor-path-input')) {
      var form = e.target.closest('[data-live-editor="1"]');
      if (form) {
        clearTimeout(editorHighlightTimer);
        editorHighlightTimer = setTimeout(function () {
          refreshEditorHighlight(form.dataset.owner, form.dataset.repo);
        }, 350);
      }
    }
  });

  function b64urlToBuf(s) {
    var pad = '='.repeat((4 - (s.length % 4)) % 4);
    var bin = atob(s.replace(/-/g, '+').replace(/_/g, '/') + pad);
    var out = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out.buffer;
  }
  function bufToB64url(buf) {
    var bytes = new Uint8Array(buf);
    var bin = '';
    for (var i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
    return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }
  function loginWebAuthnPasskey(btn) {
    var st = document.getElementById('passkey-login-status');
    function show(msg, isErr) {
      if (!st) { showToast(msg, isErr ? 'error' : 'info'); return; }
      st.textContent = msg;
      st.className = 'alert ' + (isErr ? 'alert-error' : 'alert-info');
      st.style.display = '';
    }
    if (!window.PublicKeyCredential || !navigator.credentials) {
      show('Passkeys are not supported in this browser context (requires HTTPS or localhost).', true);
      return;
    }
    var username = '';
    if (btn.dataset.useUsername === '1') {
      var inp = document.getElementById('passkey-login-username');
      username = inp ? inp.value.trim() : '';
      if (!username) { show('Enter your username to continue.', true); if (inp) inp.focus(); return; }
    }
    var returnTo = btn.dataset.returnTo || '/dashboard';
    btn.disabled = true;
    show('Waiting for your passkey...', false);
    fetch('/api/v1/auth/webauthn/login/begin', {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(username ? { username: username } : {})
    })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (d) { return { ok: r.ok, d: d }; }); })
      .then(function (res) {
        if (!res.ok) throw new Error(res.d.error || 'Could not start passkey sign-in');
        var pk = res.d.options.publicKey;
        pk.challenge = b64urlToBuf(pk.challenge);
        if (pk.allowCredentials) {
          pk.allowCredentials = pk.allowCredentials.map(function (c) { c.id = b64urlToBuf(c.id); return c; });
        }
        return navigator.credentials.get({ publicKey: pk }).then(function (cred) {
          return { session_id: res.d.session_id, cred: cred };
        });
      })
      .then(function (pair) {
        var c = pair.cred;
        var resp = {
          authenticatorData: bufToB64url(c.response.authenticatorData),
          clientDataJSON: bufToB64url(c.response.clientDataJSON),
          signature: bufToB64url(c.response.signature)
        };
        if (c.response.userHandle && c.response.userHandle.byteLength > 0) {
          resp.userHandle = bufToB64url(c.response.userHandle);
        }
        return fetch('/api/v1/auth/webauthn/login/finish', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            session_id: pair.session_id,
            credential: { id: c.id, rawId: bufToB64url(c.rawId), type: c.type, response: resp }
          })
        }).then(function (r) { return r.json().catch(function () { return {}; }).then(function (d) { return { ok: r.ok, d: d }; }); });
      })
      .then(function (fin) {
        if (!fin.ok) throw new Error(fin.d.error || 'Passkey verification failed');
        showToast('Signed in with passkey', 'success');
        window.location.href = returnTo;
      })
      .catch(function (err) {
        var msg = (err && err.name === 'NotAllowedError') ? 'Passkey prompt cancelled.' : (err && err.message ? err.message : 'Passkey sign-in failed');
        show(msg, true);
        btn.disabled = false;
      });
  }

  function autoVerifyMagicLink() {
    var card = document.getElementById('magic-verify-card');
    if (!card || card.dataset.verified === '1') return;
    card.dataset.verified = '1';
    var token = card.dataset.magicToken || '';
    var returnTo = card.dataset.returnTo || '/dashboard';
    var st = document.getElementById('magic-verify-status');
    if (!token) return;
    fetch('/api/v1/auth/magic/verify', {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ token: token })
    })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (d) { return { ok: r.ok, d: d }; }); })
      .then(function (res) {
        if (!res.ok) {
          if (st) { st.className = 'alert alert-error'; st.textContent = res.d.error || 'This sign-in link is invalid or expired.'; }
          return;
        }
        if (st) { st.className = 'alert alert-success'; st.textContent = 'Signed in! Redirecting...'; }
        window.location.href = returnTo;
      })
      .catch(function () {
        if (st) { st.className = 'alert alert-error'; st.textContent = 'Network error verifying sign-in link.'; }
      });
  }

  function enrollWebAuthnPasskey(btn) {
    var st = document.getElementById('passkey-status');
    function show(msg, isErr) {
      if (!st) return;
      st.textContent = msg;
      st.className = 'alert ' + (isErr ? 'alert-error' : 'alert-success');
      st.style.display = '';
    }
    if (!window.PublicKeyCredential || !navigator.credentials) {
      show('WebAuthn Passkeys are not supported in this browser context (requires HTTPS or localhost).', true);
      return;
    }
    btn.disabled = true;
    show('Starting WebAuthn passkey ceremony...', false);
    fetch('/api/v1/auth/webauthn/register/begin', { method: 'POST', credentials: 'same-origin' })
      .then(function (r) { return r.json().then(function (d) { return { ok: r.ok, d: d }; }); })
      .then(function (res) {
        if (!res.ok) throw new Error(res.d.error || 'WebAuthn not available');
        var pk = res.d.options.publicKey;
        pk.challenge = b64urlToBuf(pk.challenge);
        pk.user.id = b64urlToBuf(pk.user.id);
        if (pk.excludeCredentials) {
          pk.excludeCredentials = pk.excludeCredentials.map(function (c) { c.id = b64urlToBuf(c.id); return c; });
        }
        return navigator.credentials.create({ publicKey: pk }).then(function (cred) {
          return { session_id: res.d.session_id, cred: cred };
        });
      })
      .then(function (pair) {
        var c = pair.cred;
        var body = {
          session_id: pair.session_id,
          credential: {
            id: c.id,
            rawId: bufToB64url(c.rawId),
            type: c.type,
            response: {
              attestationObject: bufToB64url(c.response.attestationObject),
              clientDataJSON: bufToB64url(c.response.clientDataJSON)
            }
          }
        };
        return fetch('/api/v1/auth/webauthn/register/finish', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(body)
        }).then(function (r) { return r.json().catch(function () { return {}; }).then(function (d) { return { ok: r.ok, d: d }; }); });
      })
      .then(function (fin) {
        if (!fin.ok) throw new Error(fin.d.error || 'Passkey verification failed');
        show('Passkey enrolled successfully!', false);
        showToast('Passkey enrolled', 'success');
        setTimeout(function () { window.location.reload(); }, 600);
      })
      .catch(function (err) {
        show('Passkey enrollment: ' + err.message, true);
        btn.disabled = false;
      });
  }

  // ── AJAX Form Submissions (capture phase so GoSX nav never hijacks) ────────
  document.addEventListener('submit', function (e) {
    var form = e.target.closest('[data-orchard-form]');
    if (!form) return;
    e.preventDefault();
    e.stopPropagation();
    if (e.stopImmediatePropagation) e.stopImmediatePropagation();
    var kind = form.dataset.orchardForm;
    var statusEl = form.querySelector('[data-form-status]');
    function setStatus(msg, isErr) {
      if (!statusEl) return;
      statusEl.textContent = msg;
      statusEl.className = 'alert ' + (isErr ? 'alert-error' : 'alert-success');
      statusEl.style.display = msg ? '' : 'none';
    }

    if (kind === 'grammar-preview') {
      var fmt = form.querySelector('[name="format"]').value;
      var grammar = form.querySelector('[name="grammar"]').value;
      var highlights = form.querySelector('[name="highlights"]').value;
      var source = form.querySelector('[name="source"]').value;
      var outEl = document.getElementById('grammar-preview-output');
      var metaEl = document.getElementById('grammar-preview-meta');
      setStatus('Compiling custom grammar...', false);
      fetch('/api/v1/grammars/preview', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ format: fmt, grammar: grammar, highlights: highlights, source: source })
      }).then(function (r) { return r.json().then(function (d) { return { ok: r.ok, d: d }; }); })
        .then(function (res) {
          if (!res.ok) { setStatus(res.d.error || 'Grammar compile error', true); return; }
          setStatus('Compiled "' + res.d.language + '" in ' + res.d.compile_ms + 'ms (' + res.d.highlights.length + ' syntax tokens' + (res.d.auto_generated_query ? ', auto-synthesized highlights.scm' : '') + ').', false);
          if (outEl) outEl.innerHTML = renderHighlightedHTML(source, res.d.highlights);
          if (metaEl) metaEl.textContent = res.d.highlight_query || '';
        }).catch(function (err) { setStatus('Request failed: ' + err, true); });
      return;
    }

    if (kind === 'semantic-search') {
      var owner = form.dataset.owner, repo = form.dataset.repo, ref = form.dataset.ref || 'main';
      var q = form.querySelector('[name="q"]').value.trim();
      var resEl = document.getElementById('codeintel-results');
      if (!q) return;
      if (resEl) resEl.innerHTML = '<div class="alert alert-info">Searching repository...</div>';
      fetch('/api/v1/repos/' + owner + '/' + repo + '/semantic/' + encodeURIComponent(ref) + '?q=' + encodeURIComponent(q) + '&top=12', { credentials: 'same-origin' })
        .then(function (r) { return r.json().then(function (d) { return { ok: r.ok, status: r.status, d: d }; }); })
        .then(function (res) {
          if (!res.ok) { if (resEl) resEl.innerHTML = '<div class="alert alert-warning">' + esc((res.d && res.d.error) || ('HTTP ' + res.status)) + '</div>'; return; }
          var hits = Array.isArray(res.d) ? res.d : ((res.d && (res.d.hits || res.d.results)) || []);
          if (!hits.length) { if (resEl) resEl.innerHTML = '<div class="alert">No semantic matches for "' + esc(q) + '".</div>'; return; }
          if (resEl) resEl.innerHTML = hits.map(function (h) {
            var p = h.file || h.path || '';
            var line = h.start_line || h.line || 1;
            return '<div class="card card-padded" style="margin-bottom:0.6rem"><div class="row-between">' +
              '<a class="mono" style="color:var(--primary);font-weight:600" href="/' + esc(owner) + '/' + esc(repo) + '/code/' + esc(p) + '?ref=' + encodeURIComponent(ref) + '#L' + line + '">' + esc(p) + ':' + line + '</a>' +
              '<span class="badge badge-primary">' + esc(h.name || h.kind || 'match') + ' · ' + Number(h.score || 0).toFixed(3) + '</span></div>' +
              (h.signature ? '<div class="mono" style="font-size:0.78rem;color:var(--muted-fg);margin-top:0.35rem">' + esc(h.signature) + '</div>' : '') +
              '</div>';
          }).join('');
        });
      return;
    }

    if (kind === 'context-pack') {
      var o2 = form.dataset.owner, r2 = form.dataset.repo, rf2 = form.dataset.ref || 'main';
      var query = form.querySelector('[name="query"]').value.trim();
      var budget = parseInt(form.querySelector('[name="budget"]').value || '4000', 10);
      var out = document.getElementById('context-pack-output');
      if (!query) return;
      if (out) out.innerHTML = '<div class="alert alert-info">Building context bundle...</div>';
      fetch('/api/v1/repos/' + o2 + '/' + r2 + '/context/' + encodeURIComponent(rf2), {
        method: 'POST', credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ query: query, budget_tokens: budget })
      }).then(function (r) { return r.json().then(function (d) { return { ok: r.ok, d: d }; }); })
        .then(function (res) {
          if (!res.ok) { if (out) out.innerHTML = '<div class="alert alert-warning">' + esc((res.d && res.d.error) || 'Context packing failed') + '</div>'; return; }
          var txt = JSON.stringify(res.d, null, 2);
          var used = (res.d && (res.d.budget_used != null ? res.d.budget_used : res.d.used_tokens)) || 0;
          var cap = (res.d && res.d.budget_tokens) || budget;
          if (out) out.innerHTML = '<div class="row-between" style="margin-bottom:0.5rem"><span class="badge badge-success">Packed ' + used + ' / ' + cap + ' tokens</span>' +
            '<button type="button" class="btn btn-sm" data-copy="' + esc(txt) + '">Copy Bundle JSON</button></div>' +
            '<pre class="mono" style="max-height:280px;overflow:auto;font-size:0.76rem;padding:0.75rem;background:var(--code-bg);border:1px solid var(--border);border-radius:8px">' + esc(txt) + '</pre>';
        });
      return;
    }

    if (kind === 'structural-grep') {
      var o3 = form.dataset.owner, r3 = form.dataset.repo, rf3 = form.dataset.ref || 'main';
      var pattern = form.querySelector('[name="pattern"]').value.trim();
      var lang = form.querySelector('[name="language"]').value.trim();
      var out3 = document.getElementById('grep-results');
      if (!pattern) return;
      fetch('/api/v1/repos/' + o3 + '/' + r3 + '/grep/' + encodeURIComponent(rf3), {
        method: 'POST', credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ pattern: pattern, language: lang })
      }).then(function (r) { return r.json().then(function (d) { return { ok: r.ok, d: d }; }); })
        .then(function (res) {
          if (!res.ok) { if (out3) out3.innerHTML = '<div class="alert alert-error">' + esc((res.d && res.d.error) || 'Search failed') + '</div>'; return; }
          var matches = Array.isArray(res.d) ? res.d : ((res.d && (res.d.results || res.d.matches)) || []);
          if (!matches.length) { if (out3) out3.innerHTML = '<div class="alert">No structural AST matches found.</div>'; return; }
          if (out3) out3.innerHTML = matches.slice(0, 30).map(function (m) {
            var p = m.file || m.path || '';
            var line = m.start_line || m.line || 1;
            var snippet = m.matched_code || m.text || m.match || '';
            return '<div class="card card-padded" style="margin-bottom:0.5rem"><a class="mono" style="color:var(--primary);font-weight:600" href="/' + esc(o3) + '/' + esc(r3) + '/code/' + esc(p) + '?ref=' + encodeURIComponent(rf3) + '#L' + line + '">' + esc(p) + ':' + line + '</a><pre class="mono" style="margin:0.35rem 0 0;font-size:0.78rem">' + esc(snippet) + '</pre></div>';
          }).join('');
        });
      return;
    }

    if (kind === 'pqc-keygen') {
      var outEl2 = document.getElementById('pqc-keygen-output');
      var keyName = (form.querySelector('[name="name"]') || {}).value || '';
      if (outEl2) outEl2.innerHTML = '<div class="alert alert-info">Generating NIST FIPS 204 Hybrid Ed25519 + ML-DSA-65 keypair...</div>';
      fetch(form.dataset.endpoint || '/api/v1/user/pqc-keys/generate', {
        method: 'POST', credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: keyName })
      }).then(function (r) { return r.json().then(function (d) { return { ok: r.ok, d: d }; }); })
        .then(function (res) {
          if (!res.ok) { if (outEl2) outEl2.innerHTML = '<div class="alert alert-error">' + esc(res.d.error || 'Keygen failed') + '</div>'; return; }
          showToast('Generated & registered ML-DSA-65 PQC key', 'success');
          if (outEl2) {
            outEl2.innerHTML =
              '<div class="alert alert-success" style="margin-bottom:0.65rem">' +
              '<strong>Registered PQC Key (' + esc(res.d.fingerprint) + ')!</strong> Save this private PEM once to <code>~/.graft/id_pqc</code> (<code>chmod 600</code>):' +
              '</div>' +
              '<div class="row-between" style="margin-bottom:0.4rem"><span class="badge badge-pqc">' + esc(res.d.algorithm) + '</span>' +
              '<button type="button" class="btn btn-sm btn-primary" data-copy="' + esc(res.d.private_key_pem) + '">Copy Private PEM</button></div>' +
              '<pre class="mono" style="max-height:220px;overflow:auto;padding:0.8rem;background:var(--code-bg);border:1px solid var(--border);border-radius:8px;font-size:0.74rem">' + esc(res.d.private_key_pem) + '</pre>';
          }
        }).catch(function (err) {
          if (outEl2) outEl2.innerHTML = '<div class="alert alert-error">Error: ' + esc(err) + '</div>';
        });
      return;
    }

    if (kind === 'file-commit') {
      var endpoint2 = form.dataset.endpoint;
      var actionMode = form.dataset.actionMode || 'edit';
      var branch = (form.querySelector('[name="branch"]') || {}).value || 'main';
      var filePath = (form.querySelector('[name="path"]') || {}).value || '';
      var content = (form.querySelector('[name="content"]') || {}).value || '';
      var message = (form.querySelector('[name="message"]') || {}).value || ('Update ' + filePath);
      var bytes = new TextEncoder().encode(content);
      var bin = '';
      for (var bi = 0; bi < bytes.length; bi++) bin += String.fromCharCode(bytes[bi]);
      var b64 = btoa(bin);
      setStatus('Committing ' + filePath + ' to ' + branch + '...', false);
      fetch(endpoint2, {
        method: 'POST', credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          branch: branch,
          message: message,
          changes: [{ path: filePath, content: b64, action: actionMode }]
        })
      }).then(function (r) { return r.json().catch(function () { return {}; }).then(function (d) { return { ok: r.ok, status: r.status, d: d }; }); })
        .then(function (res) {
          if (!res.ok) { setStatus(res.d.error || ('Commit failed (HTTP ' + res.status + ')'), true); return; }
          showToast('Committed ' + filePath, 'success');
          setStatus('Commit queued (' + (res.d.job_id || 'ok') + '). Redirecting...', false);
          var redir = (form.dataset.redirectBase || '') + filePath + '?ref=' + encodeURIComponent(branch);
          setTimeout(function () { window.location.href = redir; }, 650);
        }).catch(function (err) { setStatus('Network error: ' + err, true); });
      return;
    }

    if (kind === 'magic-request') {
      var emInput = form.querySelector('[name="email"]');
      var emailVal = emInput ? emInput.value.trim() : '';
      var retTo = form.dataset.returnTo || '/dashboard';
      if (!emailVal) { setStatus('Please enter your email or username.', true); return; }
      setStatus('Sending sign-in link...', false);
      fetch('/api/v1/auth/magic/request', {
        method: 'POST', credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ email: emailVal })
      }).then(function (r) { return r.json().catch(function () { return {}; }).then(function (d) { return { ok: r.ok, d: d }; }); })
        .then(function (res) {
          if (!res.ok) { setStatus(res.d.error || 'Could not send sign-in link.', true); return; }
          if (res.d.token) {
            setStatus('Link verified — signing you in...', false);
            fetch('/api/v1/auth/magic/verify', {
              method: 'POST', credentials: 'same-origin',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ token: res.d.token })
            }).then(function (vr) {
              if (vr.ok) { window.location.href = retTo; }
              else { setStatus('Sign-in link generated, please try again.', true); }
            });
            return;
          }
          setStatus('Check your inbox — we sent a sign-in link if an account exists for ' + emailVal + '.', false);
          showToast('Sign-in link sent', 'success');
        }).catch(function (err) { setStatus('Network error: ' + err, true); });
      return;
    }

    if (kind === 'signup') {
      var uInp = form.querySelector('[name="username"]');
      var eInp = form.querySelector('[name="email"]');
      var uname = uInp ? uInp.value.trim() : '';
      var uemail = eInp ? eInp.value.trim() : '';
      var redir2 = form.dataset.redirect || '/dashboard';
      setStatus('Creating your account...', false);
      fetch('/api/v1/auth/register', {
        method: 'POST', credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username: uname, email: uemail })
      }).then(function (r) { return r.json().catch(function () { return {}; }).then(function (d) { return { ok: r.ok, d: d }; }); })
        .then(function (res) {
          if (!res.ok) { setStatus(res.d.error || 'Registration failed.', true); return; }
          if (res.d.token) {
            showToast('Account created', 'success');
            window.location.href = redir2;
            return;
          }
          if (res.d.magic_token) {
            fetch('/api/v1/auth/magic/verify', {
              method: 'POST', credentials: 'same-origin',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ token: res.d.magic_token })
            }).then(function (vr) {
              if (vr.ok) { window.location.href = redir2; }
              else { setStatus('Account created! Check your inbox for your confirmation link.', false); }
            });
            return;
          }
          setStatus('Account created! Check ' + uemail + ' for your confirmation link to finish signing in.', false);
          showToast('Check your inbox to confirm', 'success');
        }).catch(function (err) { setStatus('Network error: ' + err, true); });
      return;
    }

    if (kind === 'json-api') {
      var method = form.dataset.method || 'POST';
      var endpoint = form.dataset.endpoint;
      var redirect = form.dataset.redirect || '';
      var payload = {};
      form.querySelectorAll('input[type="checkbox"][name$=":bool"]').forEach(function (cb) {
        payload[cb.name.slice(0, -5)] = !!cb.checked;
      });
      new FormData(form).forEach(function (v, k) {
        if (k.endsWith(':bool')) payload[k.slice(0, -5)] = (v === 'on' || v === 'true');
        else if (k.endsWith(':int')) { var num = parseInt(v, 10); if (!isNaN(num)) payload[k.slice(0, -4)] = num; }
        else if (k.endsWith(':csv')) payload[k.slice(0, -4)] = String(v).split(',').map(function (s) { return s.trim(); }).filter(Boolean);
        else {
          var fieldEl = form.querySelector('[name="' + k + '"]');
          if (v !== '' || !(fieldEl && fieldEl.placeholder && fieldEl.placeholder.includes('optional'))) payload[k] = v;
        }
      });
      setStatus('Submitting...', false);
      fetch(endpoint, {
        method: method, credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      }).then(function (r) { return r.json().catch(function () { return {}; }).then(function (d) { return { ok: r.ok, status: r.status, d: d }; }); })
        .then(function (res) {
          if (!res.ok) {
            setStatus(res.d.error || ('Request failed (HTTP ' + res.status + ')'), true);
            showToast(res.d.error || ('Error HTTP ' + res.status), 'error');
            return;
          }
          if (res.d.token) {
            setStatus('Created! Copy token now (shown once): ' + res.d.token, false);
            showToast('Token minted — copy it now!', 'success');
            return;
          }
          if (res.d.magic_link) {
            setStatus('Magic link generated: ' + res.d.magic_link, false);
            return;
          }
          setStatus(res.d.message || 'Saved successfully.', false);
          showToast(res.d.message || 'Saved', 'success');
          if (redirect === 'reload') setTimeout(function () { window.location.reload(); }, 400);
          else if (redirect) setTimeout(function () { window.location.href = redirect; }, 400);
        }).catch(function (err) { setStatus('Network error: ' + err, true); });
    }
  }, true);

  // ── Live SSE for Agents Coordination tab (auto-reconnects on SPA swaps!) ───
  var activeSSE = null;
  var activeSSEUrl = '';
  function initAgentsSSE() {
    var el = document.querySelector('[data-coord-sse]');
    if (!el || typeof EventSource === 'undefined') {
      if (activeSSE) { activeSSE.close(); activeSSE = null; activeSSEUrl = ''; }
      return;
    }
    var url = el.dataset.coordSse;
    if (activeSSE && activeSSEUrl === url) return;
    if (activeSSE) activeSSE.close();
    activeSSEUrl = url;
    var logEl = document.getElementById('coord-live-log');
    var es = new EventSource(url);
    activeSSE = es;
    es.onmessage = function (ev) {
      if (!logEl) return;
      var row = document.createElement('div');
      row.className = 'mono';
      row.style.cssText = 'font-size:0.78rem;padding:0.35rem 0;border-bottom:1px solid var(--border)';
      row.textContent = new Date().toLocaleTimeString() + '  ' + ev.data;
      logEl.prepend(row);
    };
    es.addEventListener('coord.feed_updated', function () {
      var badge = document.getElementById('coord-sse-status');
      if (badge) badge.textContent = 'Live update received — refresh to inspect tip';
      showToast('Agent coordination feed updated', 'info');
    });
  }

  // ── 1:1 Ambient Hero Constellation (driven via GoSX Scene3D commands) ──────
  var activeAmbientStop = null;
  function initHeroAmbientGraph() {
    var mount = document.getElementById('orchard-hero-ambient');
    if (!mount) {
      if (activeAmbientStop) { activeAmbientStop(); activeAmbientStop = null; }
      return;
    }
    if (mount.dataset.ambientBound === '1') return;
    if (window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    mount.dataset.ambientBound = '1';
    if (activeAmbientStop) { activeAmbientStop(); activeAmbientStop = null; }

    var isMobile = window.innerWidth < 768;
    var cfg = {
      width: 10.8, height: 6.3, depth: 5.8,
      networkNodes: isMobile ? 48 : 84, edgeDistance: 3.4, maxEdges: isMobile ? 110 : 240,
      nodeSpeed: 0.017, particleCount: isMobile ? 160 : 360, particleSpeed: 0.008,
      sparkCount: isMobile ? 30 : 65, sparkSpeed: 0.0045,
      rootRotationX: 0.12, rootRotationY: 0.20, pointerRotation: 0.12,
      minFrameMs: 1000 / (isMobile ? 28 : 36)
    };
    var edgeDistSq = cfg.edgeDistance * cfg.edgeDistance;
    var pExtX = cfg.width * 1.35, pExtY = cfg.height * 1.4, pExtZ = cfg.depth * 1.85;
    var sExtX = cfg.width * 1.1, sExtY = cfg.height * 1.15, sExtZ = cfg.depth * 1.2;

    function rand(a, b) { return a + Math.random() * (b - a); }
    function wrap(v, lo, hi) {
      var r = hi - lo;
      if (v < lo) return hi - ((lo - v) % r);
      if (v > hi) return lo + ((v - hi) % r);
      return v;
    }
    function clamp(v, lo, hi) { return v < lo ? lo : (v > hi ? hi : v); }

    function hslToRgb(h, s, l) {
      h = ((h % 360) + 360) % 360; s /= 100; l /= 100;
      var c = (1 - Math.abs(2 * l - 1)) * s, x = c * (1 - Math.abs(((h / 60) % 2) - 1)), m = l - c / 2;
      var r = 0, g = 0, b = 0;
      if (h < 60) { r = c; g = x; } else if (h < 120) { r = x; g = c; }
      else if (h < 180) { g = c; b = x; } else if (h < 240) { g = x; b = c; }
      else if (h < 300) { r = x; b = c; } else { r = c; b = x; }
      return [Math.round((r + m) * 255), Math.round((g + m) * 255), Math.round((b + m) * 255)];
    }
    function parseHslVar(name, fallback) {
      var raw = getComputedStyle(document.documentElement).getPropertyValue(name).trim() || fallback;
      var m = raw.match(/([\d.]+)\s+([\d.]+)%\s+([\d.]+)%/);
      if (!m) m = fallback.match(/([\d.]+)\s+([\d.]+)%\s+([\d.]+)%/);
      return hslToRgb(parseFloat(m[1]), parseFloat(m[2]), parseFloat(m[3]));
    }
    function rgbHex(c) {
      return '#' + ((1 << 24) + (c[0] << 16) + (c[1] << 8) + c[2]).toString(16).slice(1);
    }
    function lerpHex(a, b, t) {
      return rgbHex([
        Math.round(a[0] + (b[0] - a[0]) * t),
        Math.round(a[1] + (b[1] - a[1]) * t),
        Math.round(a[2] + (b[2] - a[2]) * t)
      ]);
    }
    function lerp3Hex(a, b, c, t) {
      var t1 = 0.35 + t * 0.5, t2 = t * 0.4;
      var m0 = a[0] + (b[0] - a[0]) * t1, m1 = a[1] + (b[1] - a[1]) * t1, m2 = a[2] + (b[2] - a[2]) * t1;
      return rgbHex([
        Math.round(m0 + (c[0] - m0) * t2),
        Math.round(m1 + (c[1] - m1) * t2),
        Math.round(m2 + (c[2] - m2) * t2)
      ]);
    }

    var nodePos = new Array(cfg.networkNodes * 3);
    var nodeVel = new Array(cfg.networkNodes);
    var nodeMix = new Array(cfg.networkNodes);
    var i;
    for (i = 0; i < cfg.networkNodes; i++) {
      nodePos[i * 3] = rand(-cfg.width, cfg.width);
      nodePos[i * 3 + 1] = rand(-cfg.height, cfg.height);
      nodePos[i * 3 + 2] = rand(-cfg.depth, cfg.depth);
      nodeMix[i] = Math.random();
      nodeVel[i] = [rand(-cfg.nodeSpeed, cfg.nodeSpeed), rand(-cfg.nodeSpeed * 0.7, cfg.nodeSpeed * 0.7), rand(-cfg.nodeSpeed * 0.38, cfg.nodeSpeed * 0.38)];
    }

    var partPos = new Array(cfg.particleCount * 3);
    var partVel = new Array(cfg.particleCount);
    var partMix = new Array(cfg.particleCount);
    for (i = 0; i < cfg.particleCount; i++) {
      partPos[i * 3] = rand(-pExtX, pExtX);
      partPos[i * 3 + 1] = rand(-pExtY, pExtY);
      partPos[i * 3 + 2] = rand(-pExtZ, pExtZ);
      partMix[i] = Math.random();
      partVel[i] = [rand(-cfg.particleSpeed, cfg.particleSpeed), rand(-cfg.particleSpeed * 0.9, cfg.particleSpeed * 0.9), rand(-cfg.particleSpeed * 0.45, cfg.particleSpeed * 0.45)];
    }

    var sparkPos = new Array(cfg.sparkCount * 3);
    var sparkVel = new Array(cfg.sparkCount);
    var sparkMix = new Array(cfg.sparkCount);
    for (i = 0; i < cfg.sparkCount; i++) {
      sparkPos[i * 3] = rand(-sExtX, sExtX);
      sparkPos[i * 3 + 1] = rand(-sExtY, sExtY);
      sparkPos[i * 3 + 2] = rand(-sExtZ, sExtZ);
      sparkMix[i] = Math.random();
      sparkVel[i] = [rand(-cfg.sparkSpeed, cfg.sparkSpeed), rand(-cfg.sparkSpeed * 0.75, cfg.sparkSpeed * 0.75), rand(-cfg.sparkSpeed * 0.5, cfg.sparkSpeed * 0.5)];
    }

    var palette = {};
    function refreshPalette() {
      var dark = document.documentElement.classList.contains('dark');
      var nC = parseHslVar('--hero-graph-node', dark ? '196 90% 58%' : '198 98% 38%');
      var eC = parseHslVar('--hero-graph-edge', dark ? '186 63% 51%' : '188 74% 36%');
      var aC = parseHslVar('--hero-accent', dark ? '212 88% 62%' : '209 88% 54%');
      var pS = parseHslVar('--hero-particle-shadow', dark ? '186 60% 44%' : '214 34% 72%');
      var pB = parseHslVar('--hero-particle-base', dark ? '196 90% 62%' : '205 84% 44%');
      var pH = parseHslVar('--hero-particle-highlight', dark ? '212 98% 76%' : '191 78% 54%');
      var sp = parseHslVar('--hero-particle-spark', dark ? '205 100% 82%' : '209 92% 64%');

      var nColors = new Array(cfg.networkNodes);
      for (var k = 0; k < cfg.networkNodes; k++) nColors[k] = lerpHex(nC, aC, nodeMix[k]);
      var pColors = new Array(cfg.particleCount);
      for (k = 0; k < cfg.particleCount; k++) pColors[k] = lerp3Hex(pS, pB, pH, partMix[k]);
      var sColors = new Array(cfg.sparkCount);
      for (k = 0; k < cfg.sparkCount; k++) sColors[k] = lerpHex(pB, sp, sparkMix[k]);

      palette = {
        dark: dark,
        blend: dark ? 'additive' : 'alpha',
        edgeColor: rgbHex(eC),
        edgeOpacity: dark ? 0.24 : 0.28,
        nodeColors: nColors,
        nodeSize: dark ? 0.16 : 0.21,
        nodeOpacity: dark ? 0.78 : 0.95,
        partColors: pColors,
        partSize: dark ? 0.075 : 0.10,
        partOpacity: dark ? 0.52 : 0.42,
        sparkColors: sColors,
        sparkSize: dark ? 0.24 : 0.32,
        sparkOpacity: dark ? 0.90 : 0.72
      };
    }
    refreshPalette();

    var hero = mount.closest('.hero-section') || document.body;
    var pointerTargetX = 0, pointerTargetY = 0, pointerX = 0, pointerY = 0;
    function onPointerMove(ev) {
      var rect = hero.getBoundingClientRect();
      if (!rect.width || !rect.height) return;
      pointerTargetX = ((ev.clientX - rect.left) / rect.width - 0.5) * 2;
      pointerTargetY = ((ev.clientY - rect.top) / rect.height - 0.5) * 2;
    }
    function onPointerLeave() { pointerTargetX = 0; pointerTargetY = 0; }
    hero.addEventListener('pointermove', onPointerMove, { passive: true });
    hero.addEventListener('pointerleave', onPointerLeave, { passive: true });

    var themeObs = new MutationObserver(refreshPalette);
    themeObs.observe(document.documentElement, { attributes: true, attributeFilter: ['class', 'data-theme'] });

    var rev = 0, time = 0, lastTs = 0, raf = 0, running = true, inFlight = false;
    function onApplied() { inFlight = false; }
    mount.addEventListener('gosx:scene3d:commands-applied', onApplied);

    function step(ts) {
      if (!running || !mount.isConnected) { cleanup(); return; }
      if (document.hidden) { raf = 0; return; }
      if (!mount.querySelector('canvas') || inFlight || (lastTs && ts - lastTs < cfg.minFrameMs)) {
        raf = requestAnimationFrame(step);
        return;
      }
      lastTs = ts;
      time += 0.0085;
      pointerX += (pointerTargetX - pointerX) * 0.045;
      pointerY += (pointerTargetY - pointerY) * 0.045;
      var rotY = Math.sin(time * 0.16) * cfg.rootRotationY + pointerX * cfg.pointerRotation;
      var rotX = Math.cos(time * 0.11) * cfg.rootRotationX - pointerY * cfg.pointerRotation * 0.82;

      var linePts = new Array(cfg.networkNodes);
      for (var i = 0; i < cfg.networkNodes; i++) {
        var idx = i * 3, v = nodeVel[i], ph = nodeMix[i] * 6.283185;
        nodePos[idx] += v[0] + Math.sin(time * 0.9 + ph) * 0.0014;
        nodePos[idx + 1] += v[1] + Math.cos(time * 0.72 + ph) * 0.0011;
        nodePos[idx + 2] += v[2] + Math.sin(time * 0.61 + ph) * 0.0008;
        if (Math.abs(nodePos[idx]) > cfg.width) { v[0] *= -1; nodePos[idx] = clamp(nodePos[idx], -cfg.width, cfg.width); }
        if (Math.abs(nodePos[idx + 1]) > cfg.height) { v[1] *= -1; nodePos[idx + 1] = clamp(nodePos[idx + 1], -cfg.height, cfg.height); }
        if (Math.abs(nodePos[idx + 2]) > cfg.depth) { v[2] *= -1; nodePos[idx + 2] = clamp(nodePos[idx + 2], -cfg.depth, cfg.depth); }
        linePts[i] = { x: nodePos[idx], y: nodePos[idx + 1], z: nodePos[idx + 2] };
      }

      var segs = [];
      for (i = 0; i < cfg.networkNodes && segs.length < cfg.maxEdges; i++) {
        var i3 = i * 3;
        for (var j = i + 1; j < cfg.networkNodes && segs.length < cfg.maxEdges; j++) {
          var j3 = j * 3;
          var dx = nodePos[i3] - nodePos[j3], dy = nodePos[i3 + 1] - nodePos[j3 + 1], dz = nodePos[i3 + 2] - nodePos[j3 + 2];
          if (dx * dx + dy * dy + dz * dz <= edgeDistSq) segs.push([i, j]);
        }
      }

      for (i = 0; i < cfg.particleCount; i++) {
        var p3 = i * 3, pv = partVel[i], pph = partMix[i] * 6.283185;
        partPos[p3] = wrap(partPos[p3] + pv[0] + Math.sin(time * 0.85 + pph) * 0.0008, -pExtX, pExtX);
        partPos[p3 + 1] = wrap(partPos[p3 + 1] + pv[1] + Math.cos(time * 0.7 + pph) * 0.0006, -pExtY, pExtY);
        partPos[p3 + 2] = wrap(partPos[p3 + 2] + pv[2] + Math.sin(time * 0.55 + pph) * 0.0011, -pExtZ, pExtZ);
      }

      for (i = 0; i < cfg.sparkCount; i++) {
        var s3 = i * 3, sv = sparkVel[i], sph = sparkMix[i] * 6.283185;
        sparkPos[s3] = wrap(sparkPos[s3] + sv[0] + Math.cos(time * 0.62 + sph) * 0.0009, -sExtX, sExtX);
        sparkPos[s3 + 1] = wrap(sparkPos[s3 + 1] + sv[1] + Math.sin(time * 0.57 + sph) * 0.0008, -sExtY, sExtY);
        sparkPos[s3 + 2] = wrap(sparkPos[s3 + 2] + sv[2] + Math.sin(time * 0.78 + sph) * 0.0014, -sExtZ, sExtZ);
      }

      inFlight = true;
      rev += 1;
      mount.dispatchEvent(new CustomEvent('gosx:scene3d:commands', {
        detail: {
          revision: rev,
          commands: [
            { kind: 1, objectId: 'ambient-graph-edges' },
            {
              kind: 0,
              objectId: 'ambient-graph-edges',
              data: {
                geometry: 'lines',
                props: {
                  id: 'ambient-graph-edges',
                  kind: 'lines',
                  points: linePts,
                  lineSegments: segs,
                  materialKind: 'line',
                  color: palette.edgeColor,
                  opacity: palette.edgeOpacity,
                  blendMode: 'alpha',
                  renderPass: 'alpha',
                  depthWrite: false,
                  rotationX: rotX,
                  rotationY: rotY
                }
              }
            },
            {
              kind: 6,
              data: {
                points: [
                  {
                    id: 'ambient-graph-nodes',
                    count: cfg.networkNodes,
                    positions: nodePos,
                    colors: palette.nodeColors,
                    size: palette.nodeSize,
                    minPixelSize: 2.5,
                    maxPixelSize: 6.5,
                    style: 'focus',
                    opacity: palette.nodeOpacity,
                    blendMode: palette.blend,
                    depthWrite: false,
                    attenuation: true,
                    rotationX: rotX,
                    rotationY: rotY
                  },
                  {
                    id: 'ambient-dust-field',
                    count: cfg.particleCount,
                    positions: partPos,
                    colors: palette.partColors,
                    size: palette.partSize,
                    minPixelSize: 1.4,
                    maxPixelSize: 3.8,
                    style: 'glow',
                    opacity: palette.partOpacity,
                    blendMode: palette.blend,
                    depthWrite: false,
                    attenuation: true,
                    rotationX: rotX,
                    rotationY: rotY
                  },
                  {
                    id: 'ambient-highlight-sparks',
                    count: cfg.sparkCount,
                    positions: sparkPos,
                    colors: palette.sparkColors,
                    size: palette.sparkSize,
                    minPixelSize: 2.8,
                    maxPixelSize: 7.5,
                    style: 'glow',
                    opacity: palette.sparkOpacity,
                    blendMode: palette.blend,
                    depthWrite: false,
                    attenuation: true,
                    rotationX: rotX,
                    rotationY: rotY
                  }
                ],
                computeParticles: [],
                waterSystems: []
              }
            }
          ]
        }
      }));
      // Safety unlock in case initial mount hasn't attached the command listener yet.
      setTimeout(function () { inFlight = false; }, 120);
      raf = requestAnimationFrame(step);
    }

    function onVis() {
      if (!running) return;
      if (document.hidden) { if (raf) { cancelAnimationFrame(raf); raf = 0; } }
      else if (!raf) { lastTs = 0; raf = requestAnimationFrame(step); }
    }
    document.addEventListener('visibilitychange', onVis);

    function cleanup() {
      running = false;
      if (raf) { cancelAnimationFrame(raf); raf = 0; }
      document.removeEventListener('visibilitychange', onVis);
      hero.removeEventListener('pointermove', onPointerMove);
      hero.removeEventListener('pointerleave', onPointerLeave);
      mount.removeEventListener('gosx:scene3d:commands-applied', onApplied);
      themeObs.disconnect();
      delete mount.dataset.ambientBound;
    }
    activeAmbientStop = cleanup;
    raf = requestAnimationFrame(step);
  }

  // ── SPA Navigation Lifecycle Sync ──────────────────────────────────────────
  function onRouteHydrate() {
    var drawer = document.getElementById('orchard-mobile-drawer');
    if (drawer) { drawer.classList.remove('open'); drawer.setAttribute('aria-hidden', 'true'); }
    var mobBtn = document.querySelector('[data-action="toggle-mobile-nav"]');
    if (mobBtn) mobBtn.setAttribute('aria-expanded', 'false');
    syncThemeLabels();
    initCmdPalette();
    restoreTabsFromURL();
    highlightLineRangeFromHash();
    autoVerifyMagicLink();
    initAgentsSSE();
    initHeroAmbientGraph();
  }

  var hydrateScheduled = false;
  if (typeof MutationObserver !== 'undefined') {
    var mo = new MutationObserver(function () {
      if (hydrateScheduled) return;
      hydrateScheduled = true;
      requestAnimationFrame(function () {
        hydrateScheduled = false;
        onRouteHydrate();
      });
    });
    mo.observe(document.body, { childList: true, subtree: false });
  }
  window.addEventListener('popstate', onRouteHydrate);
  window.addEventListener('hashchange', highlightLineRangeFromHash);

  initTheme();
  onRouteHydrate();
})();
