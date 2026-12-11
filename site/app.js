const root = document.documentElement;
const languageButtons = document.querySelectorAll("[data-language]");
const menuButton = document.querySelector(".menu-button");
const navigation = document.querySelector(".site-nav");
const languageKey = "ai-intune-language";
const titles = {
  en: document.title,
  zh: "AI-Intune · 確實知道哪些 AI 機器正常運作",
};

// Storage can throw when it is blocked (some private modes, sandboxed frames).
function readSavedLanguage() {
  try {
    return window.localStorage.getItem(languageKey);
  } catch {
    return null;
  }
}

function saveLanguage(language) {
  try {
    window.localStorage.setItem(languageKey, language);
  } catch {
    // The choice still applies to this page view.
  }
}

function setLanguage(language, remember) {
  const next = String(language || "").toLowerCase().startsWith("zh") ? "zh" : "en";
  root.dataset.lang = next;
  root.lang = next === "zh" ? "zh-Hant" : "en";
  if (document.querySelector("#top")) {
    document.title = titles[next];
  }
  languageButtons.forEach((button) => {
    button.setAttribute("aria-pressed", String(button.dataset.language === next));
  });
  if (remember) {
    saveLanguage(next);
  }
}

const requestedLanguage = new URLSearchParams(window.location.search).get("lang");
const browserLanguage = String(navigator.language || "").toLowerCase().startsWith("zh") ? "zh" : "en";
setLanguage(requestedLanguage || readSavedLanguage() || browserLanguage, false);

languageButtons.forEach((button) => {
  button.addEventListener("click", () => setLanguage(button.dataset.language, true));
});

menuButton?.addEventListener("click", () => {
  const open = menuButton.getAttribute("aria-expanded") !== "true";
  menuButton.setAttribute("aria-expanded", String(open));
  navigation?.classList.toggle("is-open", open);
});

document.addEventListener("keydown", (event) => {
  if (event.key === "Escape" && navigation?.classList.contains("is-open")) {
    menuButton?.setAttribute("aria-expanded", "false");
    navigation.classList.remove("is-open");
    menuButton?.focus();
  }
});

navigation?.querySelectorAll("a").forEach((link) => {
  link.addEventListener("click", () => {
    menuButton?.setAttribute("aria-expanded", "false");
    navigation.classList.remove("is-open");
  });
});

document.querySelectorAll("[data-year]").forEach((element) => {
  element.textContent = String(new Date().getFullYear());
});
