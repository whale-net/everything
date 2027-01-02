"""Build-time Tailwind CSS for pages that cannot load Tailwind's browser runtime."""

def tailwind_css(name, srcs, out, **kwargs):
    """Compiles the Tailwind utilities used in srcs into one stylesheet.

    Args:
      name: target name.
      srcs: templ, Go and JS files whose double-quoted strings hold class names.
      out: generated CSS file name.
      **kwargs: passed to the underlying genrule.
    """
    native.genrule(
        name = name,
        srcs = srcs,
        outs = [out],
        cmd = "$(execpath //tools/openscad:node_bin) $(execpath //tools/tailwind:build_css.mjs) $(execpath @tailwindcss//:package.json) $@ $(SRCS)",
        tools = [
            "//tools/openscad:node_bin",
            "//tools/tailwind:build_css.mjs",
            "@tailwindcss//:package",
            "@tailwindcss//:package.json",
        ],
        **kwargs
    )
