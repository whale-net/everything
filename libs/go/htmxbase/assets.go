package htmxbase

// Frontend CDN pins shared by every htmx app. Renovate bumps the versions via
// the annotation comments; keep each value a plain quoted string.
const (
	// renovate: datasource=npm depName=htmx.org
	HTMXVersion = "4.0.0"
	// renovate: datasource=npm depName=alpinejs
	AlpineVersion = "3.17.4"
	// renovate: datasource=npm depName=@tailwindcss/browser
	TailwindBrowserVersion = "4.3.3"
	// renovate: datasource=npm depName=daisyui
	DaisyUIVersion = "5.6.18"
)

// Full asset URLs built from the pins above.
const (
	HTMXScriptURL       = "https://unpkg.com/htmx.org@" + HTMXVersion + "/dist/htmx.min.js"
	HTMXSSEExtURL       = "https://cdn.jsdelivr.net/npm/htmx.org@" + HTMXVersion + "/dist/ext/hx-sse.min.js"
	HTMXAlpineCompatURL = "https://cdn.jsdelivr.net/npm/htmx.org@" + HTMXVersion + "/dist/ext/hx-alpine-compat.min.js"
	AlpineScriptURL     = "https://cdn.jsdelivr.net/npm/alpinejs@" + AlpineVersion + "/dist/cdn.min.js"
	TailwindBrowserURL  = "https://cdn.jsdelivr.net/npm/@tailwindcss/browser@" + TailwindBrowserVersion + "/dist/index.global.js"
	DaisyUICSSURL       = "https://cdn.jsdelivr.net/npm/daisyui@" + DaisyUIVersion + "/daisyui.css"
)
