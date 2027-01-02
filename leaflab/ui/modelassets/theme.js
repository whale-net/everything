// Applies and stores the models page theme under the storage key passed by
// the layout's data attribute.
(function () {
	var root = document.documentElement;
	var storageKey =
		root.getAttribute("data-htmxui-theme-storage-key") || "htmxui-theme";

	function applyTheme(theme, persist) {
		root.setAttribute("data-theme", theme);
		if (!persist) {
			return;
		}
		try {
			localStorage.setItem(storageKey, theme);
		} catch (e) {
			// localStorage unavailable; the theme still applies for this page.
		}
	}

	try {
		var stored = localStorage.getItem(storageKey);
		if (stored) {
			applyTheme(stored, false);
		}
	} catch (e) {
		// Storage blocked; keep the server-rendered theme.
	}

	// This script runs in <head>, before the switcher exists, so it listens on
	// the document.
	document.addEventListener("click", function (event) {
		var button = event.target.closest(
			"[data-htmxui-theme-switcher] [data-htmxui-theme-value]",
		);
		if (button) {
			applyTheme(button.getAttribute("data-htmxui-theme-value"), true);
		}
	});
})();
