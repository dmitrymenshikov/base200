/* Base200 admin — small vanilla helpers. No framework, no CDN. */
(function () {
  'use strict';

  document.addEventListener('DOMContentLoaded', function () {
    initBurger();
    initConfirm();
    initSslIssueDialog();
    initSiteDatabasesDialog();
    initSubmitState();
    initSlug();
    initDefaultAliases();
    initGeneratedPasswords();
    initSelectAll();
    initPolicyForm();
    initSchedulePicker();
    initAutoSubmit();
    initSiteSizes();
    initJobPolling();
    initAutoRefresh();
    initSysLoad();
    initEolConfirm();
    initFeatureDialog();
    initNavGroups();
    initPasswordReveal();
    initThemeToggle();
  });

  // Theme is a CSS token switch: apply it to <html> immediately, then persist
  // per-user preference in the background (POST /theme). Without JS the form
  // still works as a normal POST + redirect.
  function initThemeToggle() {
    var form = document.querySelector('[data-theme-toggle]');
    if (!form) return;
    var button = form.querySelector('[data-theme-toggle-button]');
    var field = form.querySelector('input[name="theme"]');
    if (!button || !field) return;

    function apply(theme) {
      document.documentElement.setAttribute('data-theme', theme);
      field.value = theme === 'dark' ? 'light' : 'dark';
      var label = theme === 'dark' ? 'Включить светлую тему' : 'Включить тёмную тему';
      button.setAttribute('title', label);
      button.setAttribute('aria-label', label);
    }

    form.addEventListener('submit', function (event) {
      event.preventDefault();
      var current = document.documentElement.getAttribute('data-theme') === 'light' ? 'light' : 'dark';
      var next = current === 'dark' ? 'light' : 'dark';
      apply(next);
      var body = new FormData(form);
      body.set('theme', next);
      fetch(form.action, {
        method: 'POST',
        body: body,
        credentials: 'same-origin',
        headers: { Accept: 'application/json' }
      }).catch(function () { /* the visual switch stays; next page load uses server value */ });
    });
  }

  // Toggle a password field between masked and visible without any request.
  function initPasswordReveal() {
    document.querySelectorAll('[data-reveal-password]').forEach(function (button) {
      button.addEventListener('click', function () {
        var input = document.getElementById(button.getAttribute('data-reveal-password'));
        if (!input) return;
        var show = input.type === 'password';
        input.type = show ? 'text' : 'password';
        button.textContent = show ? 'Скрыть' : 'Показать';
      });
    });
  }

  // Each site feature has its own settings dialog. The dialogs live inside the
  // features form, so submitting one sends the whole feature map (the core
  // replaces it with PUT) and a native POST handles CSRF and the redirect.
  function initFeatureDialog() {
    document.addEventListener('click', function (event) {
      if (!(event.target instanceof Element)) return;
      var open = event.target.closest('[data-feature-open]');
      if (open) {
        var key = open.getAttribute('data-feature-open');
        var dialog = document.getElementById('feature-dialog-' + key);
        if (!dialog) return;
        var main = document.querySelector('input[data-feature-toggle="' + key + '"]');
        var toggle = dialog.querySelector('[data-feature-enabled]');
        if (main && toggle) toggle.checked = main.checked;
        dialog.showModal();
        if (toggle) toggle.focus();
        return;
      }
      var close = event.target.closest('[data-feature-close]');
      if (close) {
        var owner = close.closest('dialog');
        if (owner) owner.close();
        return;
      }
      // Clicking the backdrop targets the dialog element itself.
      if (event.target instanceof HTMLDialogElement) event.target.close();
    });
    document.addEventListener('change', function (event) {
      var input = event.target;
      if (!(input instanceof HTMLInputElement)) return;
      if (!input.matches('[data-feature-enabled]')) return;
      var key = input.getAttribute('data-feature-enabled');
      var main = document.querySelector('input[name="features[' + key + ']"][value="1"]');
      if (main) main.checked = input.checked;
    });
  }

  // EOL PHP versions are no longer supported by upstream and need an explicit
  // acknowledgement. The checkbox is hidden until such a version is selected.
  function initEolConfirm() {
    var select = document.getElementById('f-php_version');
    var field = document.querySelector('[data-eol-confirm]');
    if (!select || !field) return;
    var checkbox = field.querySelector('input[type="checkbox"]');
    function update() {
      var option = select.selectedOptions ? select.selectedOptions[0] : null;
      var eol = !!(option && option.getAttribute('data-eol') === '1');
      field.hidden = !eol;
      if (checkbox) {
        checkbox.required = eol;
        if (!eol) checkbox.checked = false;
      }
    }
    select.addEventListener('change', update);
    update();
  }

  // Sidebar groups use native <details>; remember which ones the operator
  // collapsed and always expand the group containing the current page.
  function initNavGroups() {
    var nav = document.querySelector('[data-nav-groups]');
    if (!nav) return;
    var groups = Array.prototype.slice.call(nav.querySelectorAll('details[data-group]'));
    if (!groups.length) return;
    var key = 'base200.nav.groups';
    var stored = {};
    try { stored = JSON.parse(localStorage.getItem(key) || '{}') || {}; } catch (e) { stored = {}; }
    var applying = true;

    groups.forEach(function (group) {
      var name = group.getAttribute('data-group');
      if (Object.prototype.hasOwnProperty.call(stored, name)) {
        group.open = !!stored[name];
      }
    });
    var active = nav.querySelector('a.is-active');
    if (active && active.closest) {
      var owner = active.closest('details[data-group]');
      if (owner) owner.open = true;
    }
    groups.forEach(function (group) {
      group.addEventListener('toggle', function () {
        if (applying) return;
        var next = {};
        groups.forEach(function (g) { next[g.getAttribute('data-group')] = g.open; });
        try { localStorage.setItem(key, JSON.stringify(next)); } catch (e) { /* storage disabled */ }
      });
    });
    window.setTimeout(function () { applying = false; }, 0);
  }

  // Header CPU/RAM indicators. The first values are already rendered by Symfony
  // from the shared snapshot; fetch once immediately to refresh them, then
  // poll every 5 seconds and back off to 30 seconds on failures.
  function initSysLoad() {
    var root = document.querySelector('[data-sysload]');
    if (!root) return;
    var cpu = root.querySelector('[data-sysload-cpu]');
    var memory = root.querySelector('[data-sysload-memory]');
    var cpuLine = root.querySelector('[data-sysload-cpu-line]');
    var memoryLine = root.querySelector('[data-sysload-memory-line]');
    var diskLine = root.querySelector('[data-sysload-disk-line]');
    var diskValue = root.querySelector('[data-sysload-disk]');
    var cpuSmall = root.querySelector('[data-sysload-cpu-small]');
    var memorySmall = root.querySelector('[data-sysload-memory-small]');
    var diskSmall = root.querySelector('[data-sysload-disk-small]');
    var busy = false;
    var failures = 0;

    function text(node, value) {
      if (node) node.textContent = value;
    }
    function percent(value) {
      return (Math.round(value * 10) / 10).toFixed(1) + '%';
    }
    // Show used/total in one unit, e.g. "5.7/8.0 ГБ".
    function ratio(used, total) {
      if (!total || total <= 0) return '—';
      var units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
      var i = 0;
      var value = total;
      while (value >= 1024 && i < units.length - 1) { value /= 1024; i++; }
      var scale = Math.pow(1024, i);
      return (used / scale).toFixed(1) + '/' + value.toFixed(1) + ' ' + units[i];
    }
    function schedule() {
      return failures === 0 ? 5000 : Math.min(30000, 5000 * Math.pow(2, failures));
    }
    function tick() {
      if (busy || document.hidden) {
        window.setTimeout(tick, 5000);
        return;
      }
      busy = true;
      fetch('/metrics/live', { credentials: 'same-origin', cache: 'no-store' })
        .then(function (response) {
          if (!response.ok) throw new Error('metrics unavailable');
          return response.json();
        })
        .then(function (data) {
          if (!data || !data.ok) throw new Error('metrics unavailable');
          failures = 0;
          root.classList.remove('is-down');
          text(cpu, percent(data.cpu || 0));
          text(memory, ratio(data.memory_used || 0, data.memory_total || 0));
          text(diskValue, ratio(data.disk_used || 0, data.disk_total || 0));
          text(cpuSmall, percent(data.cpu || 0));
          text(memorySmall, ratio(data.memory_used || 0, data.memory_total || 0));
          text(diskSmall, ratio(data.disk_used || 0, data.disk_total || 0));
          var chart = data.chart || {};
          if (cpuLine) cpuLine.setAttribute('points', chart.cpu || '');
          if (memoryLine) memoryLine.setAttribute('points', chart.memory || '');
          if (diskLine) diskLine.setAttribute('points', chart.disk || '');
        })
        .catch(function () {
          failures += 1;
          // Keep the server-rendered (possibly slightly stale) values: showing
          // dashes on one failed poll is what made the panel look dead.
          root.classList.add('is-down');
        })
        .then(function () {
          busy = false;
          window.setTimeout(tick, schedule());
        });
    }
    tick();
  }

  // Backup list pages with queued/running records reload periodically so the
  // per-site and per-database statuses update without manual refreshes.
  function initAutoRefresh() {
    var el = document.querySelector('[data-auto-refresh]');
    if (!el) return;
    var delay = parseInt(el.getAttribute('data-auto-refresh') || '5000', 10);
    if (!delay || delay < 1000) delay = 5000;
    window.setTimeout(function () {
      window.location.reload();
    }, delay);
  }

  // Active jobs are polled in place: no location.reload(), no lost form state.
  function initJobPolling() {
    var banner = document.querySelector('[data-job-poll]');
    if (!banner || !banner.getAttribute('data-job-url')) return;
    var url = banner.getAttribute('data-job-url');
    var failures = 0;
    var labels = {
      queued: 'в очереди', running: 'выполняется', done: 'готов',
      failed: 'ошибка', cancelled: 'отменено'
    };

    function update(jobs) {
      var active = 0;
      jobs.forEach(function (job) {
        var generic = banner.querySelector('[data-job-status]');
        var byId = document.querySelector('[data-job-status="' + String(job.id).replace(/[^0-9]/g, '') + '"]');
        var byName = job.name ? document.querySelector('[data-job-status="' + job.name.replace(/[^A-Za-z0-9_.:-]/g, '') + '"]') : null;
        var target = byId || byName || generic;
        if (target) target.textContent = labels[job.status] || job.status;
        var progress = job.name ? document.querySelector('[data-job-progress="' + job.name.replace(/[^A-Za-z0-9_.:-]/g, '') + '"]') : null;
        if (progress && job.progress) progress.textContent = 'Задание #' + job.id + ': ' + job.progress;
        if (job.status === 'queued' || job.status === 'running') active++;
      });
      if (active === 0) {
        var generic = banner.querySelector('[data-job-status]');
        if (generic) generic.textContent = 'Операция завершена. Обновите список, чтобы увидеть результат.';
        banner.classList.add('is-settled');
        return true;
      }
      return false;
    }

    function poll() {
      if (document.hidden) {
        window.setTimeout(poll, 5000);
        return;
      }
      fetch(url, { credentials: 'same-origin', cache: 'no-store' })
        .then(function (response) {
          if (!response.ok) throw new Error('jobs unavailable');
          return response.json();
        })
        .then(function (data) {
          failures = 0;
          if (update(data.jobs || [])) return;
          window.setTimeout(poll, 5000);
        })
        .catch(function () {
          failures += 1;
          window.setTimeout(poll, Math.min(30000, 5000 * Math.pow(2, failures)));
        });
    }
    window.setTimeout(poll, 5000);
  }

  function initBurger() {
    var button = document.querySelector('[data-burger]');
    var shell = document.querySelector('.adm');
    var scrim = document.querySelector('[data-burger-close]');
    if (!button || !shell) return;
    var mobile = window.matchMedia('(max-width: 900px)');
    var stateKey = 'base200.nav.collapsed';
    var stored = false;
    try { stored = localStorage.getItem(stateKey) === '1'; } catch (e) { stored = false; }
    if (stored && !mobile.matches) shell.classList.add('is-nav-collapsed');

    function sync() {
      var visible = mobile.matches
        ? shell.classList.contains('is-nav-open')
        : !shell.classList.contains('is-nav-collapsed');
      button.setAttribute('aria-expanded', visible ? 'true' : 'false');
      button.setAttribute('aria-label', visible ? 'Скрыть меню' : 'Показать меню');
    }
    function close() {
      shell.classList.remove('is-nav-open');
      sync();
    }
    sync();
    button.addEventListener('click', function () {
      if (mobile.matches) {
        var open = shell.classList.toggle('is-nav-open');
        if (open) shell.classList.remove('is-nav-collapsed');
      } else {
        var collapsed = shell.classList.toggle('is-nav-collapsed');
        try { localStorage.setItem(stateKey, collapsed ? '1' : '0'); } catch (e) { /* storage disabled */ }
      }
      sync();
    });
    if (scrim) scrim.addEventListener('click', close);
    document.addEventListener('keydown', function (event) {
      if (event.key === 'Escape') close();
    });
    mobile.addEventListener('change', function () {
      shell.classList.remove('is-nav-open');
      shell.classList.remove('is-nav-collapsed');
      if (!mobile.matches && stored) shell.classList.add('is-nav-collapsed');
      sync();
    });
  }

  // Confirmations are a real dialog: keyboard accessible, dismissible with
  // Escape, with an explicit cancel/accept instead of window.confirm().
  function initConfirm() {
    var dialog = document.getElementById('confirm-dialog');
    var titleNode = document.getElementById('confirm-title');
    var messageNode = document.getElementById('confirm-message');
    var accept = dialog ? dialog.querySelector('[data-confirm-accept]') : null;
    var cancel = dialog ? dialog.querySelector('[data-confirm-cancel]') : null;
    var pending = null;

    function confirmMessage(form) {
      var child = form.querySelector('[data-confirm]');
      var message = form.getAttribute('data-confirm') || (child ? child.getAttribute('data-confirm') : '');
      var disableMessage = form.getAttribute('data-confirm-disable');
      var toggle = form.querySelector('input[type="checkbox"][name="is_active"]');
      if (disableMessage && toggle && toggle.getAttribute('data-initial') === '1' && !toggle.checked) {
        message = disableMessage;
      }
      return message;
    }

    // Browsers without <dialog> keep the old blocking prompt as a fallback.
    if (!dialog || typeof dialog.showModal !== 'function') {
      document.addEventListener('submit', function (event) {
        var form = event.target;
        if (!(form instanceof HTMLFormElement)) return;
        if (form.dataset.confirmBypass === '1') { delete form.dataset.confirmBypass; return; }
        var message = confirmMessage(form);
        if (message && !window.confirm(message)) event.preventDefault();
      });
      return;
    }

    function dismiss() {
      pending = null;
      if (dialog.open) dialog.close();
    }

    document.addEventListener('submit', function (event) {
      var form = event.target;
      if (!(form instanceof HTMLFormElement)) return;
      if (form.dataset.confirmBypass === '1') { delete form.dataset.confirmBypass; return; }
      var message = confirmMessage(form);
      if (!message) return;
      event.preventDefault();
      pending = form;
      var danger = !!form.querySelector('.btn--danger');
      if (titleNode) titleNode.textContent = form.getAttribute('data-confirm-title') || (danger ? 'Подтвердите действие' : 'Подтверждение');
      if (messageNode) messageNode.textContent = message;
      accept.className = 'btn ' + (danger ? 'btn--danger' : 'btn--primary');
      accept.textContent = 'Подтвердить';
      dialog.showModal();
      accept.focus();
    });

    accept.addEventListener('click', function () {
      var form = pending;
      dismiss();
      if (!form) return;
      form.dataset.confirmBypass = '1';
      if (typeof form.requestSubmit === 'function') form.requestSubmit();
      else form.submit();
    });
    if (cancel) cancel.addEventListener('click', dismiss);
    dialog.addEventListener('cancel', dismiss);
    dialog.addEventListener('close', function () { pending = null; });
    // Clicking the backdrop is the same as cancelling.
    dialog.addEventListener('click', function (event) {
      if (event.target === dialog) dismiss();
    });
  }

  // SSL issuance starts from a single toolbar button; the dialog asks which
  // site (or the panel domain) the certificate is for and keeps submit
  // disabled until a choice is made.
  function initSslIssueDialog() {
    var dialog = document.getElementById('ssl-issue-dialog');
    if (!dialog) return;
    var open = document.querySelector('[data-ssl-issue-open]');
    var form = dialog.querySelector('[data-ssl-issue-form]');
    var submit = dialog.querySelector('[data-ssl-issue-submit]');
    var cancel = dialog.querySelector('[data-ssl-issue-cancel]');
    var search = form.querySelector('[data-ssl-issue-search]');
    var items = form.querySelectorAll('[data-ssl-issue-item]');
    var empty = form.querySelector('[data-ssl-issue-empty]');
    if (!open || !form || !submit) return;

    function syncSubmit() {
      submit.disabled = !form.querySelector('[data-ssl-issue-choice]:checked');
    }

    function applyFilter() {
      var query = search ? search.value.trim().toLowerCase() : '';
      var visible = 0;
      items.forEach(function (item) {
        var match = query === '' || (item.getAttribute('data-ssl-issue-domain') || '').indexOf(query) !== -1;
        item.hidden = !match;
        if (match) visible++;
      });
      if (empty) empty.hidden = visible > 0;
      if (search) {
        var selected = form.querySelector('[data-ssl-issue-item] [data-ssl-issue-choice]:checked');
        if (selected && selected.closest('[data-ssl-issue-item]').hidden) {
          selected.checked = false;
          syncSubmit();
        }
      }
    }

    function close() {
      if (typeof dialog.close === 'function') dialog.close();
      else dialog.removeAttribute('open');
    }

    open.addEventListener('click', function () {
      form.reset();
      if (search) search.value = '';
      applyFilter();
      syncSubmit();
      if (typeof dialog.showModal === 'function') dialog.showModal();
      else dialog.setAttribute('open', '');
      if (search) search.focus();
      else {
        var first = form.querySelector('[data-ssl-issue-choice]:not(:disabled)');
        if (first) first.focus();
      }
    });
    if (search) search.addEventListener('input', applyFilter);
    form.addEventListener('change', function (event) {
      if (!(event.target instanceof Element)) return;
      if (event.target.matches('[data-ssl-issue-choice]')) syncSubmit();
    });
    if (cancel) cancel.addEventListener('click', close);
    dialog.addEventListener('click', function (event) {
      if (event.target === dialog) close();
    });
  }

  // Attach/detach existing databases directly from the site page.
  function initSiteDatabasesDialog() {
    var dialog = document.getElementById('site-databases-dialog');
    if (!dialog) return;
    var open = document.querySelector('[data-site-databases-open]');
    var cancel = dialog.querySelector('[data-site-databases-cancel]');
    function close() {
      if (typeof dialog.close === 'function') dialog.close();
      else dialog.removeAttribute('open');
    }
    if (open) {
      open.addEventListener('click', function () {
        if (typeof dialog.showModal === 'function') dialog.showModal();
        else dialog.setAttribute('open', '');
      });
    }
    if (cancel) cancel.addEventListener('click', close);
    dialog.addEventListener('click', function (event) {
      if (event.target === dialog) close();
    });
  }

  // Disable the clicked button while a POST is in flight and expose the busy
  // state to assistive technology. Navigation replaces the page on success.
  function initSubmitState() {
    document.addEventListener('submit', function (event) {
      if (event.defaultPrevented) return;
      var form = event.target;
      if (!(form instanceof HTMLFormElement) || !form.hasAttribute('data-submit-state')) return;
      var button = event.submitter && form.contains(event.submitter) && event.submitter.hasAttribute('data-submit-button')
        ? event.submitter : form.querySelector('[data-submit-button]');
      if (!button) return;
      button.setAttribute('aria-busy', 'true');
      button.disabled = true;
      window.setTimeout(function () {
        button.removeAttribute('aria-busy');
        button.disabled = false;
      }, 15000);
    });
  }

  // Site directory name is derived from the domain - the operator never
  // types a slug. Mirrors sites.ValidateName (2..32, lowercase, no "--").
  function slugify(value) {
    value = String(value || '').trim().toLowerCase();
    // Match the server: Cyrillic/IDN domains become punycode before slugging.
    if (/[^\x00-\x7f]/.test(value)) {
      try { value = new URL('http://' + value).hostname.toLowerCase(); } catch (e) { /* keep */ }
    }
    var slug = value.replace(/[^a-z0-9]+/g, '-');
    while (slug.indexOf('--') !== -1) slug = slug.replace(/--/g, '-');
    slug = slug.replace(/^-+|-+$/g, '').slice(0, 32).replace(/-+$/g, '');
    if (slug.length < 2) slug = slug ? 'site-' + slug : 'site';
    return slug;
  }

  function initSlug() {
    var source = document.querySelector('[data-slug-source]');
    var target = document.querySelector('[data-slug-target]');
    var preview = document.querySelector('[data-slug-preview]');
    if (!source || !target) return;
    var sync = function () {
      // On edit the slug is already stored: never rename a live directory.
      // On create always regenerate, so a stale value cannot survive a retry.
      if (target.dataset.slugMode === 'edit' && target.value) {
        if (preview) preview.textContent = target.value;
        return;
      }
      var next = slugify(source.value);
      target.value = next;
      if (preview) preview.textContent = next || '—';
    };
    source.addEventListener('input', sync);
    source.addEventListener('change', sync);
    source.addEventListener('blur', sync);
    sync();
  }

  // A new site gets www.<domain> as an alias automatically; the operator can
  // remove or edit it and the field then stops being overwritten.
  function initDefaultAliases() {
    var source = document.querySelector('[data-slug-source]');
    if (!source || !source.form) return;
    var aliases = source.form.querySelector('[name="aliases"]');
    var slug = source.form.querySelector('[data-slug-target]');
    if (!aliases || (slug && slug.dataset.slugMode !== 'create')) return;
    var auto = '';
    var touched = aliases.value !== '';
    function desired() {
      var domain = source.value.trim().toLowerCase();
      if (!domain || domain.indexOf('www.') === 0) return '';
      return 'www.' + domain;
    }
    function sync() {
      if (touched || aliases.value !== auto) return;
      var next = desired();
      aliases.value = next;
      auto = next;
    }
    aliases.addEventListener('input', function () {
      touched = aliases.value !== auto;
    });
    source.addEventListener('input', sync);
    source.addEventListener('change', sync);
    source.addEventListener('blur', sync);
    sync();
  }

  function initGeneratedPasswords() {
    document.querySelectorAll('[data-generate-for]').forEach(function (button) {
      button.addEventListener('click', function () {
        var input = document.getElementById(button.getAttribute('data-generate-for'));
        if (!input) return;
        var alphabet = 'abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789!@#$%&*';
        var bytes = new Uint32Array(16);
        if (window.crypto && window.crypto.getRandomValues) {
          window.crypto.getRandomValues(bytes);
        } else {
          for (var j = 0; j < bytes.length; j++) bytes[j] = Math.floor(Math.random() * 0xffffffff);
        }
        var out = '';
        for (var i = 0; i < bytes.length; i++) out += alphabet[bytes[i] % alphabet.length];
        input.value = out;
      });
    });
  }

  // Site disk sizes are measured on demand: the list renders immediately and
  // each card fills its own value as soon as the helper answers.
  function initSiteSizes() {
    var items = document.querySelectorAll('[data-site-size]');
    if (!items.length) return;
    function formatSize(bytes) {
      var units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
      var value = Number(bytes) || 0;
      var i = 0;
      while (value >= 1024 && i < units.length - 1) { value /= 1024; i++; }
      return i > 0 ? value.toFixed(1).replace('.', ',') + ' ' + units[i] : Math.round(value) + ' ' + units[i];
    }
    items.forEach(function (node) {
      var url = node.getAttribute('data-site-size-url');
      if (!url) return;
      fetch(url, { credentials: 'same-origin', cache: 'no-store' })
        .then(function (response) {
          if (!response.ok) throw new Error('usage unavailable');
          return response.json();
        })
        .then(function (data) {
          if (!data || !data.ok) throw new Error('usage unavailable');
          node.textContent = formatSize(data.bytes);
        })
        .catch(function () { /* keep the placeholder */ });
    });
  }

  // "Select all" toggles every enabled checkbox in its multi-choice field and
  // tracks the partial state as individual rows are changed.
  function initSelectAll() {
    document.querySelectorAll('[data-check-all]').forEach(function (toggle) {
      var name = toggle.getAttribute('data-check-all');
      var field = toggle.closest('.field');
      if (!field || !name) return;
      var boxes = Array.prototype.slice.call(field.querySelectorAll('input[type="checkbox"][name="' + name + '[]"]'));
      if (!boxes.length) return;
      function active() {
        return boxes.filter(function (box) { return !box.disabled; });
      }
      function sync() {
        var enabled = active();
        var checked = enabled.filter(function (box) { return box.checked; }).length;
        toggle.disabled = enabled.length === 0;
        toggle.checked = enabled.length > 0 && checked === enabled.length;
        toggle.indeterminate = checked > 0 && checked < enabled.length;
        var label = toggle.closest('.check');
        if (label) label.classList.toggle('is-disabled', toggle.disabled);
      }
      toggle.addEventListener('change', function () {
        var target = toggle.checked;
        var changed = [];
        active().forEach(function (box) {
          if (box.checked === target) return;
          box.checked = target;
          changed.push(box);
        });
        sync();
        changed.forEach(function (box) {
          box.dispatchEvent(new Event('change', { bubbles: true }));
        });
      });
      boxes.forEach(function (box) { box.addEventListener('change', sync); });
      field.addEventListener('b200-selection-sync', sync);
      sync();
    });
  }

  // Backup policy form: for an admin the site/database choices are locked
  // until an owner is chosen, then only that owner's records stay enabled
  // (admin-owned policies may span all users). Save stays disabled until the
  // name, owner and at least one target are present.
  function initPolicyForm() {
    var form = document.querySelector('[data-policy-form]');
    if (!form) return;
    var ownerSelect = form.querySelector('#f-owner_id');
    var nameInput = form.querySelector('#f-name');
    var submit = form.querySelector('[data-submit-button]');
    var adminIds = (form.getAttribute('data-admin-ids') || '').split(',').filter(function (id) { return id !== ''; });
    var siteBoxes = Array.prototype.slice.call(form.querySelectorAll('input[name="site_ids[]"]'));
    var dbBoxes = Array.prototype.slice.call(form.querySelectorAll('input[name="db_ids[]"]'));
    var allBoxes = siteBoxes.concat(dbBoxes);
    var targetFields = [];
    allBoxes.forEach(function (box) {
      var field = box.closest('.field');
      if (field && targetFields.indexOf(field) === -1) targetFields.push(field);
    });

    function updateSubmit() {
      var valid = !!nameInput && nameInput.value.trim() !== '';
      if (ownerSelect) valid = valid && ownerSelect.value !== '';
      var hasTarget = allBoxes.some(function (box) { return !box.disabled && box.checked; });
      valid = valid && hasTarget;
      if (submit) submit.disabled = !valid;
    }

    function applyOwner() {
      var owner = ownerSelect ? ownerSelect.value : '';
      var unrestricted = !ownerSelect || adminIds.indexOf(owner) !== -1;
      allBoxes.forEach(function (box) {
        var allowed = unrestricted || (owner !== '' && box.getAttribute('data-owner') === owner);
        box.disabled = !allowed;
        if (!allowed) box.checked = false;
        var label = box.closest('.check');
        if (label) label.classList.toggle('is-disabled', !allowed);
      });
      targetFields.forEach(function (field) {
        field.dispatchEvent(new Event('b200-selection-sync'));
      });
      updateSubmit();
    }

    if (ownerSelect) ownerSelect.addEventListener('change', applyOwner);
    if (nameInput) {
      nameInput.addEventListener('input', updateSubmit);
      nameInput.addEventListener('change', updateSubmit);
    }
    allBoxes.forEach(function (box) { box.addEventListener('change', updateSubmit); });
    form.addEventListener('change', updateSubmit);
    applyOwner();
  }

  // Backup schedule: preset dropdown writes the hidden cron value, "Свое"
  // opens a dialog with minute/hour/day/month/weekday selects.
  function initSchedulePicker() {
    var picker = document.querySelector('[data-schedule]');
    var dialog = document.getElementById('schedule-dialog');
    if (!picker || !dialog) return;
    var select = picker.querySelector('[data-schedule-preset]');
    var valueInput = picker.querySelector('[data-schedule-value]');
    var labelNode = picker.querySelector('[data-schedule-label]');
    var codeNode = picker.querySelector('[data-schedule-code]');
    var editButton = picker.querySelector('[data-schedule-edit]');
    var minute = dialog.querySelector('[data-schedule-minute]');
    var hour = dialog.querySelector('[data-schedule-hour]');
    var dom = dialog.querySelector('[data-schedule-dom]');
    var month = dialog.querySelector('[data-schedule-month]');
    var dow = dialog.querySelector('[data-schedule-dow]');
    var preview = dialog.querySelector('[data-schedule-preview]');
    var apply = dialog.querySelector('[data-schedule-apply]');
    var cancel = dialog.querySelector('[data-schedule-cancel]');
    if (!select || !valueInput || !minute || !hour || !dom || !month || !dow || !apply || !cancel) return;
    var presets = {
      yearly: '0 4 1 1 *',
      monthly: '0 4 1 * *',
      weekly: '0 4 * * 1',
      daily: '0 4 * * *'
    };
    var labels = {
      yearly: 'Ежегодно',
      monthly: 'Ежемесячно',
      weekly: 'Еженедельно',
      daily: 'Ежедневно',
      custom: 'Свое'
    };
    var lastPreset = select.value === 'custom' ? 'custom' : select.value;

    function setSelect(node, value, fallback) {
      var next = String(value);
      var found = false;
      for (var i = 0; i < node.options.length; i++) {
        if (node.options[i].value === next) { found = true; break; }
      }
      node.value = found ? next : fallback;
    }
    function expression() {
      return [minute.value, hour.value, dom.value, month.value, dow.value].join(' ');
    }
    function updatePreview() {
      if (preview) preview.textContent = expression();
    }
    function fill(value) {
      var parts = String(value || '').trim().split(/\s+/);
      if (parts.length !== 5) parts = ['0', '4', '*', '*', '*'];
      setSelect(minute, parts[0], '0');
      setSelect(hour, parts[1], '4');
      setSelect(dom, parts[2], '*');
      setSelect(month, parts[3], '*');
      setSelect(dow, parts[4], '*');
      updatePreview();
    }
    function syncEditButton() {
      if (editButton) editButton.hidden = select.value !== 'custom';
    }
    function openDialog() {
      fill(valueInput.value);
      if (typeof dialog.showModal === 'function') dialog.showModal();
      else dialog.setAttribute('open', '');
      minute.focus();
    }
    function closeDialog() {
      if (typeof dialog.close === 'function') dialog.close();
      else dialog.removeAttribute('open');
    }
    function applyValue() {
      valueInput.value = expression();
      if (codeNode) codeNode.textContent = valueInput.value;
      if (labelNode) labelNode.textContent = labels.custom;
    }
    function revertSelection() {
      if (lastPreset !== 'custom') select.value = lastPreset;
      syncEditButton();
    }

    select.addEventListener('change', function () {
      if (select.value !== 'custom') {
        lastPreset = select.value;
        valueInput.value = presets[select.value] || presets.daily;
        if (codeNode) codeNode.textContent = valueInput.value;
        if (labelNode) labelNode.textContent = labels[select.value] || select.value;
        syncEditButton();
        return;
      }
      syncEditButton();
      openDialog();
    });
    if (editButton) editButton.addEventListener('click', openDialog);
    [minute, hour, dom, month, dow].forEach(function (node) {
      node.addEventListener('change', updatePreview);
    });
    apply.addEventListener('click', function () {
      lastPreset = 'custom';
      applyValue();
      syncEditButton();
      closeDialog();
    });
    cancel.addEventListener('click', function () {
      revertSelection();
      closeDialog();
    });
    dialog.addEventListener('cancel', function () {
      revertSelection();
    });
    dialog.addEventListener('click', function (event) {
      if (event.target === dialog) {
        revertSelection();
        closeDialog();
      }
    });
    syncEditButton();
  }

  // Parent selectors submit on change, including the empty option that
  // resets the filter. No duplicate "Показать" button.
  function initAutoSubmit() {
    document.querySelectorAll('select[data-auto-submit]').forEach(function (select) {
      select.addEventListener('change', function () {
        if (select.form) select.form.submit();
      });
    });
  }
})();
