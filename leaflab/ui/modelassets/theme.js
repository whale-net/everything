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

	document
		.querySelectorAll(
			"[data-htmxui-theme-switcher] [data-htmxui-theme-value]",
		)
		.forEach(function (btn) {
			btn.addEventListener("click", function () {
				applyTheme(btn.getAttribute("data-htmxui-theme-value"), true);
			});
		});
})();
