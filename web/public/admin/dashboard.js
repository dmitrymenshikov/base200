/* Dashboard interactions: chart readout on hover/keyboard, activity tabs and
   a refresh action. Period switching is a normal server-side link so each
   period shows real data from the core, not preloaded mock series. */
(function () {
  'use strict';
  if (document.body.getAttribute('data-screen') !== 'dashboard') return;

  function one(sel, root) { return (root || document).querySelector(sel); }
  function all(sel, root) { return Array.prototype.slice.call((root || document).querySelectorAll(sel)); }
  function dec(n) { return String(n).replace('.', ','); }
  function visible(el, on) {
    if (!el) return;
    if (on) el.removeAttribute('hidden'); else el.setAttribute('hidden', '');
  }

  var chart = one('.dash-chart');
  if (chart) {
    var group = one('.chart-series', chart);
    var svg = one('.dash-svg', chart);
    var plot = one('.dash-chart__plot', chart);
    var tooltip = one('[data-dash-tooltip]', chart);
    var crosshair = one('.dash-crosshair', chart);
    var dots = {
      cpu: one('.dash-cursor--cpu', chart),
      mem: one('.dash-cursor--mem', chart),
      disk: one('.dash-cursor--disk', chart)
    };
    var hit = one('.dash-hit', chart);
    var cursor = -1;

    function values(line) {
      return line ? (line.getAttribute('data-values') || '').split(',').map(Number) : [];
    }
    function hideReadout() {
      cursor = -1;
      visible(tooltip, false);
      visible(crosshair, false);
      Object.keys(dots).forEach(function (k) { visible(dots[k], false); });
    }
    function showReadout(index) {
      if (!group) return;
      var times = (group.getAttribute('data-times') || '').split('|');
      var data = {
        cpu: values(one('.chart-line--cpu', group)),
        mem: values(one('.chart-line--mem', group)),
        disk: values(one('.chart-line--disk', group))
      };
      var n = times.length;
      if (n < 2) return;
      cursor = Math.max(0, Math.min(n - 1, index));
      var x = cursor * 600 / (n - 1);

      if (crosshair) {
        crosshair.setAttribute('x1', x);
        crosshair.setAttribute('x2', x);
        visible(crosshair, true);
      }
      Object.keys(dots).forEach(function (k) {
        if (!dots[k] || !data[k][cursor]) return;
        dots[k].setAttribute('cx', x);
        dots[k].setAttribute('cy', 150 - data[k][cursor] * 1.4);
        visible(dots[k], true);
      });

      if (tooltip) {
        tooltip.textContent = '';
        var head = document.createElement('div');
        head.className = 'dash-tooltip__time';
        head.textContent = times[cursor];
        tooltip.appendChild(head);
        [['cpu', 'CPU'], ['mem', 'Память'], ['disk', 'Диск']].forEach(function (pair) {
          var row = document.createElement('div');
          row.className = 'dash-tooltip__row' + (pair[0] === 'cpu' ? '' : ' dash-tooltip__row--' + pair[0]);
          var key = document.createElement('i');
          var name = document.createElement('span');
          var val = document.createElement('b');
          name.textContent = pair[1];
          val.textContent = dec(data[pair[0]][cursor]) + '%';
          row.appendChild(key);
          row.appendChild(name);
          row.appendChild(val);
          tooltip.appendChild(row);
        });
        visible(tooltip, true);
        var px = 34 + x / 600 * svg.getBoundingClientRect().width;
        tooltip.style.left = Math.max(4, Math.min(plot.clientWidth - tooltip.offsetWidth - 4, px + 12)) + 'px';
      }
    }

    if (hit) {
      hit.addEventListener('pointermove', function (ev) {
        var n = (group && group.getAttribute('data-times') || '').split('|').length;
        var rect = svg.getBoundingClientRect();
        var ratio = Math.max(0, Math.min(1, (ev.clientX - rect.left) / rect.width));
        showReadout(Math.round(ratio * (n - 1)));
      });
      hit.addEventListener('pointerleave', hideReadout);
      hit.addEventListener('focus', function () {
        var n = (group && group.getAttribute('data-times') || '').split('|').length;
        if (n > 1) showReadout(n - 1);
      });
      hit.addEventListener('blur', hideReadout);
      hit.addEventListener('keydown', function (ev) {
        if (ev.key !== 'ArrowLeft' && ev.key !== 'ArrowRight') return;
        ev.preventDefault();
        var n = (group && group.getAttribute('data-times') || '').split('|').length;
        showReadout((cursor < 0 ? n - 1 : cursor) + (ev.key === 'ArrowLeft' ? -1 : 1));
      });
    }
  }

  var activity = one('[data-dash-switch]');
  if (activity) {
    var tabs = all('[data-tab]', activity);
    var panels = all('[data-dash-panel]', activity);
    tabs.forEach(function (tab) {
      tab.addEventListener('click', function () {
        var target = tab.getAttribute('data-tab');
        tabs.forEach(function (t) {
          var on = t === tab;
          t.classList.toggle('is-active', on);
          t.setAttribute('aria-selected', on ? 'true' : 'false');
        });
        panels.forEach(function (p) { visible(p, p.getAttribute('data-dash-panel') === target); });
      });
    });
  }

  // Acknowledging is stored for the operator in panel.db. The next render
  // turns these items into a compact row; only new issues get the big banner.
  var dismiss = one('[data-dash-dismiss]');
  if (dismiss) {
    dismiss.addEventListener('click', function () {
      if (dismiss.hasAttribute('aria-busy')) return;
      dismiss.setAttribute('aria-busy', 'true');
      var body = new FormData();
      body.append('_token', dismiss.getAttribute('data-csrf') || '');
      fetch('/dashboard/attention/dismiss', {
        method: 'POST', credentials: 'same-origin', body: body,
      }).then(function (response) {
        if (response.ok) window.location.reload();
        else dismiss.removeAttribute('aria-busy');
      }).catch(function () {
        dismiss.removeAttribute('aria-busy');
      });
    });
  }

  // The server reboot button is a normal CSRF-protected POST form; admin.js
  // shows the shared confirmation dialog for it. No refresh handler here.
})();
