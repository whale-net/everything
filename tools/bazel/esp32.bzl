"""ESP32 firmware build macro.

Usage:
    load("//tools/bazel:esp32.bzl", "esp32_firmware")

    esp32_firmware(
        name = "blink",
        srcs = ["blink.cc"],
        deps = ["@pigweed//pw_log"],
        flash_config = ESP32_DIO_80M,  # optional; defaults to DIO 80 MHz
    )

This generates:
  {name}_lib  — cc_library with your sources + Arduino core + board_pins
  {name}_elf  — cc_binary (ELF, inspect with readelf / objdump)
  {name}_bin  — genrule → flashable .bin (via esptool elf2image)
  {name}_flash_set — directory target → bootloader.bin, partitions.bin, otadata.bin
                      and flash_set.json describing the complete USB flash set
  {name}_merged_bin — genrule → merged flashable .bin at 0x0 (via esptool merge_bin)
  {name}_provenance — genrule → {name}.provenance.json (hardware_target, build number,
                      trust-anchor marker, key slots) for CI; no signing
  flash       — sh_binary: bazel run //{pkg}:flash -- /dev/ttyUSB0
"""

load("@rules_cc//cc:defs.bzl", "cc_binary", "cc_library")
load("//tools/firmware:flash.bzl", "flash_firmware")
load("//tools/firmware/esp32:flash_config.bzl", "ESP32_DIO_80M")

ESP32_COMPAT = [
    "@platforms//os:none",
    "//tools/firmware:cpu_xtensa",
]

def firmware_change_detect_srcs(elf):
    """Edge from a host-built target to the ESP32 ELF so rdeps from firmware sources reaches it.

    Only active on the xtensa platform; host builds keep the ELF out of the graph.
    """
    return select({
        "//tools/firmware:cpu_xtensa": [elf],
        "//conditions:default": [],
    })

def _flash_set_impl(ctx):
    out_dir = ctx.actions.declare_directory(ctx.attr.name)
    if len(ctx.attr.part_names) != len(ctx.attr.parts) or len(ctx.attr.part_offsets) != len(ctx.attr.parts):
        fail("flash_set: part_names, part_offsets and parts must have equal length")

    args = ctx.actions.args()
    args.add("--out-dir", out_dir.path)
    args.add("--chip", ctx.attr.chip)
    args.add("--flash-size", ctx.attr.flash_size)
    inputs = []
    for i, dep in enumerate(ctx.attr.parts):
        files = dep[DefaultInfo].files.to_list()
        if len(files) != 1:
            fail("flash_set: part %s must produce exactly one file" % ctx.attr.part_names[i])
        inputs.append(files[0])
        args.add("--part", "%s=%s=%s" % (ctx.attr.part_names[i], ctx.attr.part_offsets[i], files[0].path))

    app = ctx.file.app
    inputs.append(app)
    args.add("--part", "app=%s=%s" % (ctx.attr.app_offset, app.path))

    ctx.actions.run(
        executable = ctx.executable.tool,
        arguments = [args],
        inputs = inputs,
        outputs = [out_dir],
        mnemonic = "GenerateFlashSet",
        progress_message = "Generating USB flash set %s" % ctx.attr.name,
    )
    return [DefaultInfo(files = depset([out_dir]))]

_flash_set = rule(
    implementation = _flash_set_impl,
    attrs = {
        "app": attr.label(allow_single_file = True, mandatory = True),
        "app_offset": attr.string(mandatory = True),
        "chip": attr.string(mandatory = True),
        "flash_size": attr.string(mandatory = True),
        "part_names": attr.string_list(mandatory = True),
        "part_offsets": attr.string_list(mandatory = True),
        "parts": attr.label_list(allow_files = True, mandatory = True),
        "tool": attr.label(executable = True, cfg = "exec", mandatory = True),
    },
)

def esp32_firmware(name, srcs, deps = [], copts = [], hardware_target = None, build_number = 0, flash_config = None, flash_name = "flash", reenrol_name = None, identity_generator = None, identity_data = [], **kwargs):
    """Creates {name}_lib, {name}_elf, {name}_bin, {name}_merged_bin, and :flash targets.

    Args:
        name:         Target name prefix.
        srcs:         Source files (.cc / .cpp) containing setup() and loop().
        deps:         Additional cc_library dependencies.
        copts:        Extra compiler options forwarded to cc_library.
        hardware_target: Static board name compiled into the image and reported
                      to the server; independent of Bazel target names.
        build_number: Build number compiled into the image (release overrides).
        flash_config: A flash config struct from tools/firmware/esp32/flash_config.bzl.
                      Defaults to ESP32_DIO_80M (DIO 80 MHz, 4 MB flash).
        reenrol_name: If set, also creates this full-erase re-enrol flash target
                      (requires identity_generator).
        identity_generator: Python file that writes the initial identity image.
        identity_data: Extra runfiles identity_generator needs.
        **kwargs:     Forwarded to cc_library (e.g. visibility, includes).
    """
    if flash_config == None:
        flash_config = ESP32_DIO_80M

    if hardware_target == None:
        hardware_target = "unspecified"

    cc_library(
        name = name + "_lib",
        srcs = srcs,
        copts = copts,
        local_defines = [
            'FIRMWARE_HARDWARE_TARGET=\\"%s\\"' % hardware_target,
            "FIRMWARE_BUILD_NUMBER=%d" % build_number,
        ],
        target_compatible_with = ESP32_COMPAT,
        deps = deps + [
            "@arduino_esp32//:core_lib",
            "//tools/firmware:board_pins",
        ],
        **kwargs
    )

    # Linker scripts define ESP32 memory layout (Arduino ESP32 3.x / ESP-IDF v5.5.2).
    # Must be in additional_linker_inputs so Bazel stages them in the sandbox
    # before the link action runs; the -T flags below reference them via $(execpath).
    # Order matches flags/ld_scripts in the esp32-libs archive.
    _ldscripts = [
        "@arduino_esp32_libs//:ld/esp32.rom.redefined.ld",
        "@arduino_esp32_libs//:ld/esp32.peripherals.ld",
        "@arduino_esp32_libs//:ld/esp32.rom.ld",
        "@arduino_esp32_libs//:ld/esp32.rom.api.ld",
        "@arduino_esp32_libs//:ld/esp32.rom.libgcc.ld",
        "@arduino_esp32_libs//:ld/esp32.rom.newlib-data.ld",
        "@arduino_esp32_libs//:ld/esp32.rom.syscalls.ld",
        "@arduino_esp32_libs//:ld/memory.ld",
        "@arduino_esp32_libs//:ld/sections.ld",
    ]

    cc_binary(
        name = name + "_elf",
        srcs = ["@arduino_esp32//:main_cpp"],
        additional_linker_inputs = _ldscripts,
        linkopts = (
            # -nostdlib / --gc-sections / -static / -EL are set by the toolchain's
            # default_link_flags_feature (cc_toolchain_config.bzl) — not repeated here.
            # Derive -T flags from _ldscripts to avoid maintaining a parallel list.
            [flag for ld in _ldscripts for flag in ["-T", "$(execpath {})".format(ld)]] + [
            # Linker defines and options — derived from flags/ld_flags in the esp32-libs archive.
            "-Wl,--defsym=IDF_TARGET_ESP32=0",
            "-Wl,--no-warn-rwx-segments",
            "-Wl,--orphan-handling=warn",
            "-Wl,--warn-common",
            "-Wl,--wrap=log_printf",
            "-Wl,--wrap=longjmp",
            # Force-include entry points — derived verbatim from flags/ld_flags.
            "-u", "nvs_sec_provider_include_impl",
            "-u", "ld_include_hli_vectors_bt",
            "-u", "_Z5setupv",       # setup() — Arduino entry point
            "-u", "_Z4loopv",        # loop()  — Arduino entry point
            "-u", "esp_app_desc",
            "-u", "esp_efuse_startup_include_func",
            "-u", "ld_include_highint_hdl",
            "-u", "start_app",
            "-u", "start_app_other_cores",
            "-u", "__ubsan_include",
            "-u", "esp_system_include_startup_funcs",
            "-u", "__assert_func",
            "-u", "esp_dport_access_reg_read",
            "-u", "esp_security_init_include_impl",
            "-Wl,--undefined=FreeRTOS_openocd_params",
            "-u", "app_main",
            "-u", "esp_libc_include_heap_impl",
            "-u", "esp_libc_include_reent_syscalls_impl",
            "-u", "esp_libc_include_syscalls_impl",
            "-u", "esp_libc_include_pthread_impl",
            "-u", "esp_libc_include_assert_impl",
            "-u", "esp_libc_include_getentropy_impl",
            "-u", "esp_libc_include_init_funcs",
            "-u", "esp_libc_init_funcs",
            "-u", "pthread_include_pthread_impl",
            "-u", "pthread_include_pthread_cond_var_impl",
            "-u", "pthread_include_pthread_local_storage_impl",
            "-u", "pthread_include_pthread_rwlock_impl",
            "-u", "pthread_include_pthread_semaphore_impl",
            "-u", "__cxa_guard_dummy",
            "-u", "__cxx_init_dummy",
            "-u", "esp_timer_init_include_func",
            "-u", "uart_vfs_include_dev_init",
            "-u", "include_esp_phy_override",
            "-u", "esp_vfs_include_console_register",
            "-u", "vfs_include_syscalls_impl",
            "-u", "esp_vfs_include_nullfs_register",
            "-u", "esp_system_include_coredump_init",
        ]),
        target_compatible_with = ESP32_COMPAT,
        deps = [
            ":" + name + "_lib",
            "@arduino_esp32//:core_lib",
            # Precompiled ESP-IDF SDK libs (inside --start-group via toolchain feature)
            "@arduino_esp32_libs//:sdk_lib",
            # GCC runtime + libstdc++ as deps so they're inside --start-group,
            # letting the linker resolve circular refs with SDK's libc/nvs_flash.
            "@xtensa_esp_elf_linux64//:esp32_cxx_runtime",
        ],
    )

    bin_cmd = [
        "$(location //tools/firmware/esp32:esptool_wrapper)",
        "--chip esp32 elf2image",
        flash_config.write_flash_args,
        "-o $@",
        "$<",
    ]
    bin_tools = ["//tools/firmware/esp32:esptool_wrapper"]
    app_max_size = getattr(flash_config, "app_max_size", None)
    if app_max_size:
        # An image larger than one OTA slot can never be installed; fail the build.
        bin_cmd += ["&& $(location //tools/firmware/esp32:check_image_size) $@", app_max_size]
        bin_tools.append("//tools/firmware/esp32:check_image_size")

    native.genrule(
        name = name + "_bin",
        srcs = [":" + name + "_elf"],
        outs = [name + ".bin"],
        cmd = " ".join(bin_cmd),
        target_compatible_with = ESP32_COMPAT,
        tools = bin_tools,
    )

    for seg in flash_config.pre_segments:
        if getattr(flash_config, "identity_offset", None) == seg.addr:
            fail("esp32_firmware(%s): flash set must never include the identity partition" % name)
    _flash_set(
        name = name + "_flash_set",
        app = ":" + name + "_bin",
        app_offset = flash_config.app_offset,
        chip = flash_config.chip,
        flash_size = flash_config.flash_size,
        part_names = [seg.name for seg in flash_config.pre_segments],
        part_offsets = [seg.addr for seg in flash_config.pre_segments],
        parts = [seg.label for seg in flash_config.pre_segments],
        tool = "//tools/firmware/esp32:flash_set",
        target_compatible_with = ESP32_COMPAT,
        visibility = ["//visibility:public"],
    )

    merged_cmd_parts = [
        "$(location //tools/firmware/esp32:esptool_wrapper)",
        "--chip esp32 merge_bin",
        flash_config.write_flash_args,
        "-o $@",
    ]
    for seg in flash_config.pre_segments:
        merged_cmd_parts.append("{} $(location {})".format(seg.addr, seg.label))
    merged_cmd_parts.append("{} $(location :{})".format(flash_config.app_offset, name + "_bin"))

    native.genrule(
        name = name + "_merged_bin",
        srcs = [seg.label for seg in flash_config.pre_segments] + [":" + name + "_bin"],
        outs = [name + "_merged.bin"],
        cmd = " ".join(merged_cmd_parts),
        target_compatible_with = ESP32_COMPAT,
        tools = ["//tools/firmware/esp32:esptool_wrapper"],
    )

    native.genrule(
        name = name + "_provenance",
        srcs = [
            "//firmware/network:trust_anchors.cc",
            "//firmware/network:signing_keys.cc",
        ] + firmware_change_detect_srcs(":" + name + "_elf"),
        outs = [name + ".provenance.json"],
        cmd = " ".join([
            "$(location //tools/firmware:provenance)",
            "--hardware-target=%s" % hardware_target,
            "--build-number=%d" % build_number,
            "--trust-anchors=$(location //firmware/network:trust_anchors.cc)",
            "--signing-keys=$(location //firmware/network:signing_keys.cc)",
            "--out=$@",
        ]),
        tools = ["//tools/firmware:provenance"],
        visibility = ["//visibility:public"],
    )

    flash_firmware(
        name = flash_name,
        firmware_name = name,
        board_config = flash_config,
    )

    if reenrol_name:
        flash_firmware(
            name = reenrol_name,
            firmware_name = name,
            board_config = flash_config,
            reenrol = True,
            identity_generator = identity_generator,
            identity_data = identity_data,
        )
