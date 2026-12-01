// Copyright 2026, Dario Casalinuovo. All rights reserved.
'use strict';
(function () {
  var t = null;
  try { t = window.localStorage.getItem('theme'); } catch (e) {}
  if (t !== 'dark' && t !== 'light') {
    t = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }
  document.documentElement.setAttribute('data-bs-theme', t);
})();
