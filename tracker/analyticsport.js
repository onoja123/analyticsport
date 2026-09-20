/*!
 * AnalyticsPort tracker.
 *
 * Loaded from any host; reports directly to the AnalyticsPort collection
 * endpoint so analytics survive a change of hosting provider.
 *
 * <script defer src="https://cdn.example.com/analyticsport.js"
 *         data-project="prj_..." data-api="https://api.example.com/v1/collect"></script>
 *
 * Optional attributes:
 *   data-mode="cookie"      persist a first-party visitor id in localStorage
 *   data-respect-dnt="true" skip collection when the browser sends Do Not Track
 *   data-auto="false"       do not send the initial page view automatically
 *   data-spa="false"        do not track history-based navigation
 *   data-exclude="/admin/*,/preview/*"  comma-separated path patterns to skip
 */
(function (window, document) {
  'use strict';

  var script = document.currentScript || (function () {
    var all = document.getElementsByTagName('script');
    return all[all.length - 1];
  })();
  if (!script) return;

  var projectId = script.getAttribute('data-project');
  if (!projectId) return;

  var endpoint = script.getAttribute('data-api') ||
    script.src.replace(/\/[^/]*$/, '') + '/v1/collect';

  var mode = script.getAttribute('data-mode') || 'anonymous';
  var respectDnt = script.getAttribute('data-respect-dnt') === 'true';
  var autoTrack = script.getAttribute('data-auto') !== 'false';
  var trackSpa = script.getAttribute('data-spa') !== 'false';
  var exclude = (script.getAttribute('data-exclude') || '')
    .split(',')
    .map(function (pattern) { return pattern.trim(); })
    .filter(Boolean);

  var STORAGE_KEY = 'ap_vid';
  var SESSION_KEY = 'ap_sid';

  function doNotTrack() {
    if (!respectDnt) return false;
    var dnt = window.doNotTrack || navigator.doNotTrack || navigator.msDoNotTrack;
    return dnt === '1' || dnt === 'yes';
  }

  function isLocal() {
    var host = location.hostname;
    return host === 'localhost' || host === '127.0.0.1' || host === '[::1]' ||
      host === '' || location.protocol === 'file:';
  }

  function excluded(path) {
    for (var i = 0; i < exclude.length; i++) {
      var pattern = exclude[i];
      if (pattern === path) return true;
      if (pattern.charAt(pattern.length - 1) === '*' &&
        path.indexOf(pattern.slice(0, -1)) === 0) return true;
    }
    return false;
  }

  function randomId() {
    if (window.crypto && window.crypto.randomUUID) return window.crypto.randomUUID();
    if (window.crypto && window.crypto.getRandomValues) {
      var bytes = new Uint8Array(16);
      window.crypto.getRandomValues(bytes);
      var out = '';
      for (var i = 0; i < bytes.length; i++) {
        out += ('0' + bytes[i].toString(16)).slice(-2);
      }
      return out;
    }
    return String(Date.now()) + Math.random().toString(16).slice(2);
  }

  function storedId(storage, key) {
    if (mode !== 'cookie') return undefined;
    try {
      var existing = storage.getItem(key);
      if (existing) return existing;
      var created = randomId();
      storage.setItem(key, created);
      return created;
    } catch (err) {
      return undefined;
    }
  }

  function timezone() {
    try {
      return Intl.DateTimeFormat().resolvedOptions().timeZone;
    } catch (err) {
      return undefined;
    }
  }

  function send(payload) {
    var body = JSON.stringify(payload);

    if (navigator.sendBeacon) {
      try {
        if (navigator.sendBeacon(endpoint, new Blob([body], { type: 'text/plain;charset=UTF-8' }))) {
          return;
        }
      } catch (err) {  }
    }

    if (window.fetch) {
      window.fetch(endpoint, {
        method: 'POST',
        headers: { 'Content-Type': 'text/plain;charset=UTF-8' },
        body: body,
        keepalive: true,
        credentials: 'omit',
        mode: 'cors'
      }).catch(function () {  });
      return;
    }

    try {
      var request = new XMLHttpRequest();
      request.open('POST', endpoint, true);
      request.setRequestHeader('Content-Type', 'text/plain;charset=UTF-8');
      request.send(body);
    } catch (err) {  }
  }

  var lastPath = null;

  function event(type, name, metadata) {
    if (doNotTrack() || isLocal()) return;

    var path = location.pathname;
    if (excluded(path)) return;

    var payload = {
      project_id: projectId,
      type: type,
      event_id: randomId(),
      timestamp: new Date().toISOString(),
      url: location.href,
      path: path,
      referrer: document.referrer || '',
      language: navigator.language,
      timezone: timezone(),
      screen: { width: window.screen ? window.screen.width : 0, height: window.screen ? window.screen.height : 0 }
    };

    var visitorId = storedId(window.localStorage, STORAGE_KEY);
    if (visitorId) payload.visitor_id = visitorId;
    var sessionId = storedId(window.sessionStorage, SESSION_KEY);
    if (sessionId) payload.session_id = sessionId;

    if (name) payload.name = name;
    if (metadata) payload.metadata = metadata;

    send(payload);
  }

  function pageview() {
    if (location.pathname === lastPath) return;
    lastPath = location.pathname;
    event('page_view');
  }

  function track(name, metadata) {
    if (!name) return;
    event('custom', name, metadata);
  }

  if (trackSpa) {
    var wrap = function (method) {
      var original = window.history[method];
      if (typeof original !== 'function') return;
      window.history[method] = function () {
        var result = original.apply(this, arguments);
        pageview();
        return result;
      };
    };
    wrap('pushState');
    wrap('replaceState');
    window.addEventListener('popstate', pageview);
  }

  var queued = window.analyticsport && window.analyticsport.q;
  window.analyticsport = { track: track, pageview: pageview };
  if (queued && queued.length) {
    for (var i = 0; i < queued.length; i++) {
      track.apply(null, queued[i]);
    }
  }

  if (autoTrack) {
    if (document.readyState === 'complete' || document.readyState === 'interactive') {
      pageview();
    } else {
      document.addEventListener('DOMContentLoaded', pageview);
    }
  }
})(window, document);
