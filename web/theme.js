"use strict";

/*
 * Theme switching (dark by default, light optional).
 *
 * This file is loaded synchronously in <head> before the stylesheet so the
 * data-theme attribute is already on <html> at first paint; no flash of the
 * wrong theme. The choice is stored per browser in localStorage.
 */
(function () {
  const STORAGE_KEY = "claude2api_theme";
  const THEMES = ["dark", "light"];

  function stored() {
    try {
      const value = localStorage.getItem(STORAGE_KEY);
      return THEMES.includes(value) ? value : null;
    } catch {
      return null;
    }
  }

  function detect() {
    const saved = stored();
    if (saved) return saved;
    // No saved choice: honour an explicit OS preference, otherwise stay dark.
    if (window.matchMedia && window.matchMedia("(prefers-color-scheme: light)").matches) return "light";
    return "dark";
  }

  let theme = detect();
  document.documentElement.setAttribute("data-theme", theme);

  // Canvas charts cannot use CSS variables, so they ask for resolved colours.
  function token(name, fallback) {
    const value = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
    return value || fallback;
  }

  function syncToggles() {
    const next = theme === "dark" ? "light" : "dark";
    const label = theme === "dark" ? "切换为浅色主题" : "切换为深色主题";
    for (const button of document.querySelectorAll("[data-theme-toggle]")) {
      button.dataset.nextTheme = next;
      button.title = label;
      button.setAttribute("aria-label", label);
      button.setAttribute("aria-pressed", String(theme === "light"));
      const icon = button.querySelector("[data-theme-icon]");
      if (icon) icon.textContent = theme === "dark" ? "☀" : "☾";
    }
  }

  function apply() {
    document.documentElement.setAttribute("data-theme", theme);
    syncToggles();
  }

  function setTheme(next) {
    if (!THEMES.includes(next) || next === theme) return;
    theme = next;
    try {
      localStorage.setItem(STORAGE_KEY, theme);
    } catch {
      /* storage unavailable — the theme still applies for this page load */
    }
    apply();
    document.dispatchEvent(new CustomEvent("claude2api:themechange", { detail: { theme } }));
  }

  window.theme = { getTheme: () => theme, setTheme, token };

  function init() {
    document.addEventListener("click", (event) => {
      const button = event.target.closest && event.target.closest("[data-theme-toggle]");
      if (button) setTheme(button.dataset.nextTheme === "light" ? "light" : "dark");
    });
    apply();
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", init);
  else init();
})();
