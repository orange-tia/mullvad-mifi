/* MiFi VPN panel — single-page front-end. Talks only to the JSON API. */
(function () {
  'use strict';
  var $ = function (id) { return document.getElementById(id); };
  var st = null, relays = [], relaysAt = 0, stack = [], query = '', busy = false;

  /* ---------- helpers ---------- */
  function api(path, body) {
    return fetch('api/' + path, {
      method: body === undefined ? 'GET' : 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body)
    }).then(function (r) {
      return r.json().then(function (j) { return { ok: r.ok, j: j }; });
    });
  }
  function action(path, body) {
    return api(path, body).then(function (x) {
      if (x.ok && x.j.state) { render(x.j); return true; }
      toast((x.j && x.j.error) || 'Failed');
      return false;
    }).catch(function () { toast('Panel unreachable'); return false; });
  }
  var toastT;
  function toast(msg) {
    var t = $('toast'); t.textContent = msg; t.hidden = false;
    clearTimeout(toastT); toastT = setTimeout(function () { t.hidden = true; }, 2600);
  }
  // flag emoji are missing in many browsers (Windows, old WebViews): use flag images,
  // falling back to a country-code badge when the image cannot load
  function flag(cc) {
    if (!cc || cc.length !== 2) return '<span class="flag"><span class="gl">🌍</span></span>';
    var c = cc.toUpperCase();
    return '<span class="flag"><img src="https://flagcdn.com/w40/' + cc + '.png" alt="" loading="lazy" ' +
      'onload="this.parentNode.classList.add(\'has\')" onerror="this.remove()"><b>' + c + '</b></span>';
  }
  function countryName(cc) {
    for (var i = 0; i < relays.length; i++) if (relays[i].code === cc) return relays[i].name;
    return cc ? cc.toUpperCase() : '';
  }
  function locText(l) {
    if (!l || !l.country) return 'Any location';
    if (l.hostname) return l.hostname;
    var c = countryName(l.country);
    return l.city ? (l.city + ', ' + c) : c;
  }
  function match(hay) { return !query || hay.toLowerCase().indexOf(query) >= 0; }
  function el(tag, cls, html) {
    var e = document.createElement(tag); if (cls) e.className = cls; if (html) e.innerHTML = html; return e;
  }
  function esc(s) { return String(s).replace(/[&<>"]/g, function (c) { return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]; }); }

  /* ---------- views / tabs ---------- */
  function show(view) {
    ['home', 'location', 'settings'].forEach(function (v) { $('view-' + v).hidden = v !== view; });
    document.querySelectorAll('.tabs button').forEach(function (b) { b.classList.toggle('on', b.dataset.view === view); });
    window.scrollTo(0, 0);
    if (view === 'location') { stack = [{ type: 'countries' }]; query = ''; $('q').value = ''; $('q').blur(); renderList(); }
  }
  document.querySelectorAll('.tabs button').forEach(function (b) {
    b.addEventListener('click', function () { show(b.dataset.view); });
  });
  document.querySelectorAll('[data-go]').forEach(function (b) {
    b.addEventListener('click', function () { show(b.dataset.go); });
  });

  /* ---------- status rendering ---------- */
  var TEXT = {
    connected: ['Secured', 'ok'], connecting: ['Connecting…', 'busy'], error: ['Connection failed', 'bad'],
    disconnected: ['Not connected', 'off'], disconnecting: ['Disconnecting…', 'busy'],
    'daemon-down': ['VPN service is not running', 'bad'], uninstalled: ['Mullvad is not installed', 'bad'], unknown: ['…', 'busy']
  };
  function render(s) {
    st = s;
    var p = $('power'), t = TEXT[s.state] || TEXT.unknown;
    p.className = 'power ' + (s.state === 'connected' ? 'on' : s.lockdown && s.state !== 'connected' ? 'blocked' : t[1]);
    var e = $('state'); e.textContent = s.lockdown && s.state !== 'connected' ? 'Blocked' : t[0]; e.className = 'state ' + (s.lockdown ? 'bad' : t[1]);

    var sub = '';
    if (s.state === 'connected') sub = (s.exit && (s.exit.city ? s.exit.city + ', ' : '') + countryName(s.exit.country)) || 'Via Mullvad';
    else if (s.state === 'error') sub = (s.error || '').replace(/_/g, ' ') + (s.loggedIn ? '' : ' — not logged in');
    else if (s.lockdown) sub = 'Lockdown firewall: all internet blocked';
    else if (s.state === 'disconnected') sub = s.clients ? 'Traffic goes directly over cellular' : 'Router traffic goes directly over cellular';
    else if (s.state === 'connecting' && s.location && s.location.hostname) sub = s.location.hostname;
    $('sub').textContent = sub;

    $('loc').textContent = locText(s.location) + (s.location && s.location.country && !s.location.city && !s.location.hostname ? ' · any server' : '');
    $('exitip').textContent = s.exitIp || '—';
    var srv = (s.server && s.server.hostname) || '';
    $('endpoint').textContent = s.state === 'connected' ? (srv ? srv + ' · ' : '') + (s.endpoint || '') : (s.endpoint || '—');

    $('lockdown').checked = s.lockdown;
    $('autoconnect').checked = s.autoConnect;
    $('clients').checked = s.clients;
    $('acctNum').textContent = s.loggedIn ? s.account : 'Not logged in';
    $('acctExp').textContent = s.loggedIn ? (s.expiry ? 'Paid until ' + s.expiry : '') : 'Enter your Mullvad account number';
    $('acctOut').hidden = !s.loggedIn;
    $('acctForm').hidden = !!s.loggedIn;
    $('ver').textContent = 'v' + s.version;
    $('dae').textContent = s.installed ? (s.daemon ? 'running' : 'stopped (restarting…)') : 'not installed';
  }

  /* ---------- location list ---------- */
  function currentIs(loc) {
    return st && st.location && st.location.country === loc.country && (st.location.city || '') === (loc.city || '') && (st.location.hostname || '') === (loc.hostname || '');
  }
  function item(icon, title, small, sel, cb) {
    var b = el('button', 'item' + (sel ? ' sel' : ''));
    var ic = el('span', 'ic'); ic.innerHTML = icon; b.appendChild(ic);
    var t = el('span', 't', '<b>' + esc(title) + '</b>' + (small ? '<small>' + esc(small) + '</small>' : ''));
    b.appendChild(t);
    if (sel) b.appendChild(el('span', 'mark', '✓')); else b.appendChild(el('span', 'mark'));
    b.addEventListener('click', cb);
    return b;
  }
  function crumbs() {
    var c = $('crumbs'); c.innerHTML = '';
    stack.forEach(function (lv, i) {
      if (i) c.appendChild(el('span', null, '›'));
      var name = lv.type === 'countries' ? 'All' : lv.type === 'cities' ? countryName(lv.co.code) : lv.city.name;
      var b = el('button', null, esc(name));
      b.addEventListener('click', function () { stack = stack.slice(0, i + 1); renderList(); });
      c.appendChild(b);
    });
  }
  function renderList() {
    crumbs();
    var L = $('list'); L.innerHTML = '';
    var top = stack[stack.length - 1], n = 0;
    function add(b) { L.appendChild(b); n++; }
    if (top.type === 'countries') {
      if (!query) add(item('🌍', 'Any location', 'Automatic — fastest server', currentIs({}), function () { pick({ country: '' }); }));
      relays.forEach(function (co) {
        if (query && !match(co.name) && !match(co.code) && !co.cities.some(function (c) { return match(c.name) || c.code === query; })) return;
        if (query) {
          co.cities.forEach(function (c) {
            if (!match(c.name) && !match(co.name)) return;
            add(item(flag(co.code), c.name, co.name, currentIs({ country: co.code, city: c.code }), function () { pick({ country: co.code, city: c.code }); }));
          });
          return;
        }
        var sel = currentIs({ country: co.code });
        add(item(flag(co.code), co.name, co.cities.length + (co.cities.length === 1 ? ' city' : ' cities'), sel, function () {
          if (sel) { pick({ country: co.code }); return; }
          if (co.cities.length === 1) { pick({ country: co.code, city: co.cities[0].code }); return; }
          stack.push({ type: 'cities', co: co }); renderList();
        }));
      });
    } else if (top.type === 'cities') {
      add(item('🌍', 'Entire country', countryName(top.co.code), currentIs({ country: top.co.code }), function () { pick({ country: top.co.code }); }));
      top.co.cities.forEach(function (c) {
        add(item(flag(top.co.code), c.name, c.relays.length + (c.relays.length === 1 ? ' server' : ' servers'), currentIs({ country: top.co.code, city: c.code }), function () {
          if (c.relays.length === 1) { pick({ country: top.co.code, city: c.code }); return; }
          stack.push({ type: 'hosts', co: top.co, city: c }); renderList();
        }));
      });
    } else {
      add(item('🌍', 'Any server', top.city.name, currentIs({ country: top.co.code, city: top.city.code }), function () { pick({ country: top.co.code, city: top.city.code }); }));
      top.city.relays.forEach(function (r) {
        var sm = r.ip + (r.active ? '' : ' · inactive') + (r.owned ? ' · Mullvad-owned' : ' · ' + r.provider);
        add(item(r.active ? '🟢' : '🔴', r.hostname, sm, currentIs({ country: top.co.code, city: top.city.code, hostname: r.hostname }), function () {
          pick({ country: top.co.code, city: top.city.code, hostname: r.hostname });
        }));
      });
    }
    if (!n) L.appendChild(el('div', 'empty', 'No matches'));
  }
  function pick(loc) {
    if (busy) return;
    busy = true;
    action('relay', loc).then(function (ok) {
      busy = false;
      if (ok) {
        if (st && st.state === 'connected') action('reconnect'); else toast('Location updated');
        show('home');
      }
    });
  }
  function loadRelays(force) {
    if (!force && relays.length && Date.now() - relaysAt < 300000) return;
    api('relays').then(function (x) {
      if (x.ok && x.j.length) { relays = x.j; relaysAt = Date.now(); if (!$('view-location').hidden) renderList(); if (opts) fillEntry(); }
      else if (!$('view-location').hidden) { $('list').innerHTML = ''; $('list').appendChild(el('div', 'empty', (x.j && x.j.error) || 'No relay list yet')); }
    });
  }
  $('q').addEventListener('input', function () { query = this.value.trim().toLowerCase(); stack = [{ type: 'countries' }]; renderList(); });

  /* ---------- controls ---------- */
  $('power').addEventListener('click', function () {
    if (busy || !st) return;
    busy = true;
    var was = st.state === 'connected';
    (was ? action('disconnect') : action('connect')).then(function (ok) {
      busy = false;
      if (ok && !was && st && !st.loggedIn) { toast('Log in to your Mullvad account first'); show('settings'); }
    });
  });
  $('reconnect').addEventListener('click', function () { if (!busy) { busy = true; action('reconnect', {}).then(function () { busy = false; }); } });
  function toggle(id, path, key) {
    $(id).addEventListener('change', function () {
      var v = this.checked, self = this;
      api(path, key ? (key === 'on' ? { on: v } : {}) : { on: v }).then(function (x) {
        if (x.ok && x.j.state) render(x.j); else { self.checked = !v; toast((x.j && x.j.error) || 'Failed'); }
      }).catch(function () { self.checked = !v; toast('Panel unreachable'); });
    });
  }
  toggle('lockdown', 'lockdown');
  toggle('autoconnect', 'autoconnect');
  toggle('clients', 'clients');

  /* ---------- advanced options ---------- */
  var opts = null;
  function optErr(msg) { var e = $('optErr'); e.textContent = msg || ''; e.hidden = !msg; }
  function fillEntry() {
    var sel = $('entrySel'), cur = sel.value;
    sel.innerHTML = '<option value="">Automatic</option>';
    relays.forEach(function (co) {
      if (co.cities.some(function (c) { return c.relays.some(function (r) { return r.active; }); }))
        sel.appendChild(new Option(co.name, co.code));
    });
    sel.value = cur;
  }
  function renderOpts(o) {
    opts = o; optErr('');
    document.querySelectorAll('[data-opt]').forEach(function (el) {
      var v = o[el.dataset.opt];
      if (el.type === 'checkbox') el.checked = !!v; else el.value = String(v);
    });
    $('entryRow').hidden = o.multihop !== 'on';
    fillEntry();
    $('entrySel').value = o.entry && o.entry.country || '';
  }
  function loadOpts() {
    api('options', {}).then(function (x) { if (x.ok) renderOpts(x.j); else optErr(x.j && x.j.error || 'Failed to load options'); })
      .catch(function () { optErr('Panel unreachable'); });
  }
  function setOpt(key, value) {
    optErr('Applying…');
    api('options', { key: key, value: value }).then(function (x) {
      if (x.ok) { renderOpts(x.j); toast('Applied' + (st && st.state === 'connected' ? ' — reconnecting' : '')); }
      else { optErr((x.j && x.j.error) || 'Failed'); loadOpts(); }
    }).catch(function () { optErr('Panel unreachable'); });
  }
  document.querySelectorAll('[data-opt]').forEach(function (el) {
    el.addEventListener('change', function () {
      if (!el.value) return;
      setOpt(el.dataset.opt, el.type === 'checkbox' ? (el.checked ? 'on' : 'off') : el.value);
    });
  });
  $('entrySel').addEventListener('change', function () { setOpt('entry_country', this.value); });
  document.querySelectorAll('.tabs button').forEach(function (b) {
    b.addEventListener('click', function () { if (b.dataset.view === 'settings' && !opts) loadOpts(); });
  });
  var le = setInterval(function () { if ($('entrySel').options.length > 1) clearInterval(le); else loadRelays(fillEntry); }, 2000);

  $('acctForm').addEventListener('submit', function (e) {
    e.preventDefault();
    var n = $('acctNumIn').value.replace(/\D/g, '');
    if (n.length < 8) { toast('Enter the full account number'); return; }
    var b = this.querySelector('button'); b.disabled = true; b.textContent = 'Logging in…';
    action('account/login', { number: n }).then(function (ok) {
      b.disabled = false; b.textContent = 'Log in';
      if (ok) { toast(ok && st && st.loggedIn ? 'Logged in' : 'Login failed'); $('acctNumIn').value = ''; }
    });
  });
  $('acctOut').addEventListener('click', function () {
    if (confirm('Log out of the Mullvad account on this router?')) action('account/logout', {});
  });

  $('pwForm').addEventListener('submit', function (e) {
    e.preventDefault();
    api('chpass', { curpass: $('pwCur').value, user: $('pwUser').value, newpass: $('pwNew').value }).then(function (x) {
      toast(x.ok ? 'Password changed' : ((x.j && x.j.error) || 'Failed'));
      if (x.ok) ['pwUser', 'pwCur', 'pwNew'].forEach(function (i) { $(i).value = ''; });
    });
  });
  $('panelOut').addEventListener('click', function () {
    api('logout', {}).then(function () { location.replace('login.html'); });
  });

  /* ---------- polling ---------- */
  function poll() {
    api('status').then(function (x) {
      if (x.ok && x.j.state) render(x.j);
      else if (x.j && x.j.error === 'not authenticated') location.replace('login.html');
    }).catch(function () { /* keep last state */ });
  }
  document.addEventListener('visibilitychange', function () { if (!document.hidden) { poll(); loadRelays(); } });
  poll(); loadRelays();
  setInterval(poll, 1500);
  setInterval(loadRelays, 60000);
  if (location.hash === '#settings') show('settings');
})();
