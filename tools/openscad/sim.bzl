"""Parametric simulation checks for OpenSCAD models.

`scad_sim_test` sweeps one or more OpenSCAD variables and asserts that the
scenario file renders empty geometry at every sample. The scenario is an
`intersection()` (or any other geometry expression) whose emptiness means the
constraint holds, e.g. a moving arm never intersects the base while a hinge
opens, or a gear never intersects its housing while rotating.

`scad_mesh_test` sweeps a printable part and checks the rendered mesh itself:
how many separate solids it holds and whether it sits flat on the print bed.
"""

def _rloc(file):
    if file.short_path.startswith("../"):
        return file.short_path[3:]
    return "_main/" + file.short_path

# Bash function resolving a runfiles path in directory and manifest layouts.
_RLOC_FN = [
    "",
    "rloc() {",
    "  local path=\"$1\"",
    "  if [ -n \"${RUNFILES_DIR:-}\" ] && [ -e \"$RUNFILES_DIR/$path\" ]; then",
    "    printf '%s\\n' \"$RUNFILES_DIR/$path\"",
    "    return",
    "  fi",
    "  if [ -n \"${RUNFILES_MANIFEST_FILE:-}\" ]; then",
    "    local found",
    "    found=\"$(awk -v p=\"$path\" 'index($0, p \" \") == 1 { print substr($0, length(p) + 2); exit }' \"$RUNFILES_MANIFEST_FILE\")\"",
    "    if [ -n \"$found\" ]; then",
    "      printf '%s\\n' \"$found\"",
    "      return",
    "    fi",
    "  fi",
    "  if [ -e \"${TEST_SRCDIR:-}/$path\" ]; then",
    "    printf '%s\\n' \"${TEST_SRCDIR}/$path\"",
    "    return",
    "  fi",
    "  echo \"ERROR: runfile not found: $path\" >&2",
    "  exit 1",
    "}",
    "",
]

def _expand_params(params):
    if not params:
        return [["default"]]

    cases = [[]]
    for name in sorted(params.keys()):
        values = params[name]
        if not values:
            fail("scad_sim_test param '{}' has no values".format(name))
        next_cases = []
        for case in cases:
            for value in values:
                next_cases.append(case + ["{}={}".format(name, value)])
        cases = next_cases
    return cases

def _sh_quote(value):
    return "'" + value.replace("'", "'\\''") + "'"

def _scad_sim_test_impl(ctx):
    if len(ctx.files.srcs) != 1:
        fail("scad_sim_test requires exactly one scenario .scad file in srcs")

    scenario = ctx.files.srcs[0]
    dep_files = depset(
        transitive = [dep[DefaultInfo].files for dep in ctx.attr.deps],
    )
    node_bin = ctx.file._node_bin
    openscad_js = ctx.file._openscad_js

    script = ctx.actions.declare_file(ctx.label.name + ".sh")

    lines = [
        "#!/bin/bash",
        "set -euo pipefail",
    ] + _RLOC_FN + [
        "NODE=\"$(rloc {})\"".format(_sh_quote(_rloc(node_bin))),
        "OPENSCAD_JS=\"$(rloc {})\"".format(_sh_quote(_rloc(openscad_js))),
        "SCENARIO=\"$(rloc {})\"".format(_sh_quote(_rloc(scenario))),
        "WORK=\"${TEST_TMPDIR:-$(mktemp -d)}\"",
        "mkdir -p \"$WORK/scad_sim\"",
        "WORK=\"$WORK/scad_sim\"",
        "trap 'rm -rf \"$WORK\"' EXIT",
        "",
        "run_case() {",
        "  local label=\"$1\"",
        "  shift || true",
        "  local out=\"$WORK/check.stl\"",
        "  local log=\"$WORK/check.log\"",
        "  rm -f \"$out\" \"$log\"",
        "  local args=()",
        "  for kv in \"$@\"; do",
        "    args+=(-D \"$kv\")",
        "  done",
        "  local status=0",
        "  \"$NODE\" \"$OPENSCAD_JS\" --export-format=stl \"${args[@]}\" -o \"$out\" \"$SCENARIO\" >\"$log\" 2>&1 || status=$?",
        "  if [ -e \"$out\" ] && grep -q \"facet normal\" \"$out\"; then",
        "    local facets",
        "    facets=\"$(grep -c \"facet normal\" \"$out\" || true)\"",
        "    echo \"FAIL [$label]: constraint violated (intersection has $facets facets)\" >&2",
        "    echo \"  scenario: $SCENARIO\" >&2",
        "    cat \"$log\" >&2",
        "    exit 1",
        "  fi",
        "  if grep -q \"WARNING: Ignoring unknown\" \"$log\"; then",
        "    echo \"FAIL [$label]: scenario uses an undefined name, so the check proves nothing\" >&2",
        "    cat \"$log\" >&2",
        "    exit 1",
        "  fi",
        "  if grep -q \"ERROR: Assertion\" \"$log\"; then",
        "    echo \"FAIL [$label]: scenario assertion failed\" >&2",
        "    cat \"$log\" >&2",
        "    exit 1",
        "  fi",
        "  if [ \"$status\" -ne 0 ] && ! grep -q \"Current top level object is empty.\" \"$log\"; then",
        "    echo \"FAIL [$label]: OpenSCAD failed\" >&2",
        "    cat \"$log\" >&2",
        "    exit 1",
        "  fi",
        "  echo \"ok [$label]\"",
        "}",
        "",
    ]

    for case in _expand_params(ctx.attr.params):
        quoted = [_sh_quote(kv) for kv in case]
        if case == ["default"]:
            lines.append("run_case default")
        else:
            label = " ".join(case)
            lines.append("run_case {} {}".format(_sh_quote(label), " ".join(quoted)))

    ctx.actions.write(script, "\n".join(lines) + "\n", is_executable = True)

    runfiles = ctx.runfiles(
        files = [scenario, node_bin, openscad_js] + dep_files.to_list(),
    )
    return [DefaultInfo(executable = script, runfiles = runfiles)]

scad_sim_test = rule(
    implementation = _scad_sim_test_impl,
    test = True,
    attrs = {
        "deps": attr.label_list(),
        "params": attr.string_list_dict(
            doc = "OpenSCAD variable name -> list of values to sweep (raw OpenSCAD expressions).",
        ),
        "srcs": attr.label_list(
            allow_files = [".scad"],
            mandatory = True,
            allow_empty = False,
            doc = "Exactly one scenario .scad file. It must render empty geometry when the constraint holds.",
        ),
        "_node_bin": attr.label(
            default = Label("//tools/openscad:node_bin"),
            allow_single_file = True,
            cfg = "exec",
        ),
        "_openscad_js": attr.label(
            default = Label("//tools/openscad:openscad_js"),
            allow_single_file = True,
            cfg = "exec",
        ),
    },
    doc = "Sweep OpenSCAD parameters and fail if the scenario's geometry is non-empty at any sample.",
)

def _scad_mesh_test_impl(ctx):
    scad = ctx.file.src
    dep_files = depset(
        transitive = [dep[DefaultInfo].files for dep in ctx.attr.deps],
    )
    config = json.encode({
        "cases": [
            [] if case == ["default"] else case
            for case in _expand_params(ctx.attr.params)
        ],
        "expectSolids": ctx.attr.solids,
        "onBed": ctx.attr.on_bed,
    })

    script = ctx.actions.declare_file(ctx.label.name + ".sh")
    node, mesh_check, openscad_js, part = [
        "\"$(rloc {})\"".format(_sh_quote(_rloc(f)))
        for f in [ctx.file._node_bin, ctx.file._mesh_check, ctx.file._openscad_js, scad]
    ]
    ctx.actions.write(
        script,
        "\n".join(
            ["#!/bin/bash", "set -euo pipefail"] + _RLOC_FN +
            ["exec {} {} --run {} {} {}".format(node, mesh_check, openscad_js, part, _sh_quote(config))],
        ) + "\n",
        is_executable = True,
    )

    runfiles = ctx.runfiles(
        files = [scad, ctx.file._node_bin, ctx.file._mesh_check, ctx.file._openscad_js] + dep_files.to_list(),
    )
    return [DefaultInfo(executable = script, runfiles = runfiles)]

scad_mesh_test = rule(
    implementation = _scad_mesh_test_impl,
    test = True,
    attrs = {
        "deps": attr.label_list(),
        "on_bed": attr.bool(
            default = True,
            doc = "Require the lowest point of the part to be z = 0.",
        ),
        "params": attr.string_list_dict(
            doc = "OpenSCAD variable name -> list of values to sweep (raw OpenSCAD expressions).",
        ),
        "solids": attr.int(
            default = 1,
            doc = "Exact number of separate solids. Fewer means parts merged; more means a loose piece or sealed void.",
        ),
        "src": attr.label(
            allow_single_file = [".scad"],
            mandatory = True,
            doc = "The printable .scad file to render.",
        ),
        "_mesh_check": attr.label(
            default = Label("//tools/openscad:mesh_check.mjs"),
            allow_single_file = True,
        ),
        "_node_bin": attr.label(
            default = Label("//tools/openscad:node_bin"),
            allow_single_file = True,
            cfg = "exec",
        ),
        "_openscad_js": attr.label(
            default = Label("//tools/openscad:openscad_js"),
            allow_single_file = True,
            cfg = "exec",
        ),
    },
    doc = "Sweep OpenSCAD parameters and fail if the part has the wrong number of solids or does not sit on the bed.",
)
