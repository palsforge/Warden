"use strict";
// The panel's theme: dark unless this browser chose otherwise (Light, or Follow system). Loaded in
// <head> before the stylesheet, so the page never flashes light first. Kept in localStorage,
// which may be missing or blocked (private windows): then it's simply dark.
(function () {
  var KEY = "warden-theme", choices = ["dark", "light", "system"], theme = "dark";
  try {
    var saved = localStorage.getItem(KEY);
    if (choices.indexOf(saved) >= 0) theme = saved;
  } catch (e) {}
  document.documentElement.setAttribute("data-theme", theme);
  function set(v) {
    if (choices.indexOf(v) < 0) v = "dark";
    theme = v;
    document.documentElement.setAttribute("data-theme", v);
    try { localStorage.setItem(KEY, v); } catch (e) {}
  }
  document.addEventListener("DOMContentLoaded", function () {
    var sel = document.getElementById("theme");
    if (!sel) return;
    sel.value = theme;
    sel.addEventListener("change", function () { set(sel.value); });
  });
})();
