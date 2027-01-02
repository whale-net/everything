# Tailwind at build time

Most UIs load Tailwind's browser runtime from a CDN. A page whose
Content-Security-Policy allows only its own origin cannot, so `tailwind_css`
compiles the utilities it uses into one static stylesheet.

```starlark
load("//tools/tailwind:tailwind.bzl", "tailwind_css")

tailwind_css(
    name = "tailwind_css",
    srcs = ["page.templ", "//libs/go/htmxui:class_sources"],
    out = "tailwind.css",
)
```

- `srcs` are scanned for class names in double-quoted strings. List every file
  that puts a class on the page, including shared chrome.
- Load order is `daisyui.css`, the generated file, then `themes.css`.
- The output includes Tailwind's base reset and MIT notice.
- `TAILWIND_VERSION` in `MODULE.bazel` pins the compiler. Keep it equal to
  `TailwindBrowserVersion` in `//libs/go/htmxbase`, and update its sha256 too.

First user: `//leaflab/ui/modelassets:tailwind_css`.
