"""Simplified OCI container image rules with multiplatform support.

ARCHITECTURE: Single Binary → Platform Transitions → Single Push
==================================================================

1. SINGLE BINARY TARGET
   - One py_binary or go_binary (no platform-specific variants)
   - Cross-compilation handled by Bazel + rules_pycross
   - Built for different platforms using --platforms flag

2. OCI IMAGE INDEX with Platform Transitions
   - Single {name} target that builds for all platforms via Bazel transitions
   - oci_image_index automatically builds base image for each platform
   - Creates proper OCI index manifest with platform metadata
   - Used by oci_push to push multi-arch images

3. LOAD TARGET (Local Testing Only)
   - {name}_load: Load image to local Docker
   - Must specify --platforms flag (e.g., --platforms=//tools:linux_arm64)
   - Used only for local development/testing

4. PUSH TARGET (Production Release)
   - {name}_push: Pushes OCI image index (contains ALL platforms)
   - Single manifest automatically serves correct architecture
   - Users pull ONE tag that works on any platform
   - Release system ONLY uses this target

LAYER CACHING STRATEGY:
=======================
Python images use 4 separate layers with independent caching:

1. CA Certs Layer (//tools/cacerts:cacerts)
   - Bazel caches based on: Ubuntu ca-certificates package version
   - Invalidated when: Base certificate package is updated
   - Shared across: ALL apps via content-addressable storage
   
2. Python Interpreter Layer ({name}_python_layer)
   - Bazel caches based on: Python toolchain version (globally configured)
   - Invalidated when: Python version changes (e.g., 3.13.0 -> 3.13.1)
   - Location: /opt/python3.13/{arch}/ (universal across all apps)
   - Size: ~240-375MB (stripped)
   - **Universal Layer**: All apps produce IDENTICAL Python layer tars because
     Python is placed at /opt/python3.13/{arch}/ regardless of app name.
   - **Perfect Deduplication**: Content-addressable storage means this layer
     is built once and reused for all Python apps (same SHA256).
   - **Storage Optimization**: With --remote_download_minimal, even this
     universal layer isn't downloaded during CI - only metadata is fetched.
   
3. Dependencies Layer ({name}_deps_layer)
   - Bazel caches based on: uv.lock + resolved wheel hashes for target platform
   - Invalidated when: Dependencies added/updated in uv.lock
   - Shared across: Apps with identical dependencies (content-addressable)
   - Size: varies by app (10KB-100MB)
   
4. App Code Layer ({name}_app_layer)
   - Bazel caches based on: Source files in _main workspace + local libs
   - Invalidated when: App code or local library code changes
   - Unique per: Each app
   - Size: typically small (100KB-10MB)
   - **Includes Symlink**: Contains symlink from /app/{binary}.runfiles/rules_python++...
     to /opt/python3.13/{arch}/ so Python stub scripts find the interpreter

Each layer is a separate Bazel target, enabling:
- Independent action caching per layer
- Parallel layer building
- Minimal rebuilds (only changed layers)
- Efficient remote cache usage
- **Perfect Python runtime sharing**: All Python apps produce IDENTICAL
  Python layer tars (universal /opt/python3.13/{arch}/ location)

**Universal Python Architecture:**
The Python interpreter is placed at /opt/python3.13/{arch}/ in a dedicated layer.
Each app's layer contains a symlink from its expected runfiles location
(/app/{binary}.runfiles/rules_python++python+python_3_13_{arch}) to the universal
location. This achieves true layer sharing while maintaining compatibility with
Python's stub script expectations.

This is the idiomatic Bazel way to build multiplatform images.
"""

load("@rules_oci//oci:defs.bzl", "oci_image", "oci_image_index", "oci_load", "oci_push")
load("@rules_pkg//:pkg.bzl", "pkg_tar")
load("//tools/bazel:python_layers.bzl", "py_app_layer", "py_deps_layer")

def _get_binary_name(binary):
    """Extract binary name from label."""
    if ":" in binary:
        return binary.split(":")[-1]
    return binary.split("/")[-1]

def _get_binary_path(binary):
    """Extract full binary path from label (including package path)."""
    # For //friendly_computing_machine/src:fcm_cli -> returns src/fcm_cli
    # For //demo/hello:hello -> returns hello
    # For //manman/src/worker:worker -> returns src/worker/worker
    # For :hello -> returns hello (relative label)
    if ":" in binary:
        binary_name = binary.split(":")[-1]
        if "//" in binary:
            package_path = binary.split("//")[1].split(":")[0]
            parts = package_path.split("/")
            
            # Only simplify if the package path is a single segment matching the binary name
            # //demo/hello:hello -> hello (not hello/hello)
            # But //manman/src/worker:worker -> src/worker/worker (has parent path)
            if len(parts) == 1 and parts[0] == binary_name:
                return binary_name
            
            # For multi-segment paths, include everything after the first segment
            # //friendly_computing_machine/src:fcm_cli -> src/fcm_cli
            # //manman/src/worker:worker -> src/worker/worker
            if "/" in package_path:
                return package_path.split("/", 1)[-1] + "/" + binary_name
            else:
                return binary_name
        else:
            # :hello -> hello (relative label in current package)
            return binary_name
    # //demo/hello -> hello
    return binary.split("/")[-1]

def go_entrypoint(binary, package):
    """Path of a Go binary inside its image.

    pkg_tar(strip_prefix = ".") keeps the binary's path relative to the package
    that declares the image, so a binary from a subpackage lands one or more
    directories below /app.

    Args:
        binary: Label string of the go_binary.
        package: Package declaring the image (native.package_name()).

    Returns:
        /app/[<subpackage>/]<name>_/<name>
    """
    binary_name = _get_binary_name(binary)
    subdir = ""
    if "//" in binary:
        binary_package = binary.split("//")[1].split(":")[0]
        if package and binary_package.startswith(package + "/"):
            subdir = binary_package[len(package) + 1:] + "/"
    return "/app/" + subdir + binary_name + "_/" + binary_name

def container_image(
    name,
    binary,
    base = "@ubuntu_base",
    env = None,
    entrypoint = None,
    language = None,
    python_version = "3.13",
    additional_tars = None,
    **kwargs):
    """Build a single-platform OCI container image.
    
    Simple, clean wrapper around oci_image that uses hermetic toolchains.
    The same binary target will be built for different platforms when invoked
    with different --platforms flags.
    
    LAYERING STRATEGY - Optimized for Cache Efficiency:
    ====================================================
    Uses 5 layers for optimal caching (when additional_tars provided):
    1. CA certificates (//tools/cacerts:cacerts) - shared across ALL apps
    2. Python interpreter (/opt/python3.13/{arch}/) - universal location, shared across ALL Python apps
    3. Additional tools (e.g., //tools/steamcmd:steamcmd_layers) - shared when same tools used
    4. Third-party dependencies (rules_pycross pypi packages) - per-app or shared if deps match
    5. Application code (_main/ workspace) - unique per app, includes symlink to universal Python
    
    This layering strategy ensures:
    - Base layers (certs, interpreter, tools) are cached and shared across apps
    - Tools with system libraries (like 32-bit libs for SteamCMD) are installed before app dependencies
    - Dependencies layer is shared when apps have identical deps
    - Only app code layer is rebuilt during typical development
    - Registry pushes only upload changed layers (reduces bandwidth)
    - Container pulls only download changed layers (faster deployments)
    - Maximum cache efficiency: all Python apps produce identical Python layer (same content hash)
    
    Args:
        name: Image name
        binary: Binary target to containerize (single target, built for current platform)
        base: Base image (defaults to ubuntu:24.04)
        env: Environment variables dict
        entrypoint: Override entrypoint (auto-detected from language)
        language: Language of the binary ("python" or "go") - REQUIRED
        python_version: Python version for path construction (default: "3.13")
        additional_tars: Additional tar layers to include (e.g., ["//tools/steamcmd:steamcmd"])
        **kwargs: Additional oci_image arguments
    """
    if not language:
        fail("language parameter is required for container_image")
    
    # For Python apps, create optimized layers
    binary_name = _get_binary_name(binary)
    binary_path = _get_binary_path(binary)

    if language == "python":
        # Split runfiles directly from Bazel providers into independent deps and
        # app tar layers, sharing a single stripped Python interpreter layer
        # across all Python apps. Editing app code does not invalidate deps_layer.
        py_deps_layer(
            name = name + "_deps_layer",
            binary = binary,
            binary_path = binary_path,
            tags = ["manual"],
        )

        py_app_layer(
            name = name + "_app_layer",
            binary = binary,
            binary_path = binary_path,
            python_version = python_version,
            tags = ["manual"],
        )

        # Build list of base layers (CA certs + shared Python + deps)
        base_layers = [
            "//tools/cacerts:cacerts",
            "//tools/bazel:python_layer",
            ":" + name + "_deps_layer",
        ]

        # Add additional layers (e.g., steamcmd, tools)
        if additional_tars:
            base_layers = base_layers + additional_tars

        # App code layer on top so frequent edits only touch the top layer
        layer_targets = base_layers + [
            ":" + name + "_app_layer",
        ]
    else:
        # For non-Python (Go), use single layer as before
        pkg_tar(
            name = name + "_layer",
            srcs = [binary],
            package_dir = "/app",
            include_runfiles = True,
            strip_prefix = ".",
            portable_mtime = True,  # Use fixed timestamp for reproducible builds
            tags = ["manual"],
        )
        
        # Build list: CA certs, then additional layers (if any), then app layer
        layer_targets = ["//tools/cacerts:cacerts"]
        if additional_tars:
            layer_targets = layer_targets + additional_tars
        layer_targets = layer_targets + [":" + name + "_layer"]

    
    image_env = env or {}
    
    # Add SSL_CERT_FILE environment variable for Python's SSL module
    # This points to the CA certificates bundle from rules_distroless
    if "SSL_CERT_FILE" not in image_env:
        image_env["SSL_CERT_FILE"] = "/etc/ssl/certs/ca-certificates.crt"
    
    # Determine entrypoint based on language
    if not entrypoint:
        if language == "python":
            # With bootstrap_impl=script, the Bazel py_binary wrapper is a bash
            # launcher that invokes the symlinked stripped Python directly once.
            entrypoint = ["/app/" + binary_path]
        else:
            # Go binaries are packaged by Bazel in a directory with underscore suffix
            # For //manman/api:manmanv2-api declared in manman/api -> /app/manmanv2-api_/manmanv2-api
            # For //demo/hello/cmd:hello declared in demo/hello -> /app/cmd/hello_/hello
            entrypoint = [go_entrypoint(binary, native.package_name())]
    
    # layer_targets is already built with correct ordering in the language-specific sections above
    # For Python: CA certs → Python → additional_tars → deps → app
    # For Go: CA certs → additional_tars → app
    oci_image(
        name = name,
        base = base,
        tars = layer_targets,
        entrypoint = entrypoint,
        workdir = "/app",
        env = image_env,
        tags = ["manual"],
        **kwargs
    )

def multiplatform_image(
    name,
    binary,
    base = "@ubuntu_base",
    registry = "ghcr.io",
    repository = None,
    image_name = None,
    language = None,
    env = None,
    additional_tars = None,
    **kwargs):
    """Build multiplatform OCI images using platform transitions.
    
    ARCHITECTURE: 1 Binary → Platform Transitions → 1 Index → 1 Push
    ==================================================================
    
    Generated Targets:
    
    BUILD TARGETS:
        {name}_base: Base oci_image (built per-platform via transitions)
        {name}: oci_image_index with platform transitions
            → Automatically builds {name}_base for each platform
            → Creates proper OCI index manifest with platform metadata
    
    LOAD TARGET (local testing - must specify platform):
        {name}_load: Load image to local Docker
            → Must use --platforms flag (e.g., --platforms=//tools:linux_arm64)
            → Creates: {image_name}:latest
            → Usage: bazel run //app:my_app_image_load --platforms=//tools:linux_arm64
        
    PUSH TARGET (production release - SINGLE TAG):
        {name}_push: Push OCI image index with ALL platforms
            → Publishes ONE tag containing both amd64 and arm64
            → Docker automatically serves correct architecture
            → Used by: bazel run //tools:release -- release my_app
            → Result: Users pull ONE tag, works on any platform
    
    Platform transitions handle cross-compilation automatically via Bazel's
    configuration system. No platform-specific targets needed!
    
    Usage Example:
        multiplatform_image(
            name = "my_app_image",
            binary = ":my_app",  # Single binary target
            image_name = "demo-my_app",
            language = "python",  # or "go"
            env = {"APP_NAME": "my_app"},  # Default env vars
            additional_tars = ["//tools/steamcmd:steamcmd"],  # Optional additional layers
        )
    
    Args:
        name: Base name for all generated targets
        binary: Single binary target (built for different platforms via --platforms flag)
        base: Base image (defaults to ubuntu:24.04)
        registry: Container registry (defaults to ghcr.io)
        repository: Organization/namespace (e.g., "whale-net")
        image_name: Image name in domain-app format (e.g., "demo-my_app") - REQUIRED
        language: Language of binary ("python" or "go") - REQUIRED
        env: Default environment variables to bake into the image
        additional_tars: Additional tar layers to include (e.g., ["//tools/steamcmd:steamcmd"])
        **kwargs: Additional arguments passed to container_image
    """
    if not binary:
        fail("binary parameter is required")
    if not language:
        fail("language parameter is required")
    if not image_name:
        fail("image_name parameter is required for multiplatform_image")
    
    # Build platform-specific images using the SAME binary target
    # Platform transitions: Bazel builds the base image once per platform
    container_image(
        name = name + "_base",
        binary = binary,
        base = base,
        language = language,
        env = env,
        additional_tars = additional_tars,
        **kwargs
    )
    
    # Create multiplatform manifest list using platform transitions
    # The platforms parameter triggers Bazel's configuration transition:
    # - Builds _base image for each platform automatically
    # - Creates proper OCI index with platform metadata
    # 
    # NOTE ON STRUCTURE: This creates a nested index (outer index -> inner index)
    # - Outer index: Points to the inner index blob
    # - Inner index: Contains platform-specific manifests with proper metadata
    # - This is valid per OCI spec and supported by Docker/container registries
    # - When pushed, Docker resolves through the nesting to get the right platform
    #
    # This nested structure is the expected behavior when using platform transitions
    # and is more maintainable than manually creating platform-specific image targets.
    oci_image_index(
        name = name,
        images = [
            ":" + name + "_base",
        ],
        platforms = [
            "//tools:linux_x86_64",
            "//tools:linux_arm64",
        ],
        tags = ["manual"],
        visibility = ["//visibility:public"],  # Allow cross-compilation test to access
    )
    
    # =======================================================================
    # LOAD TARGET: Local testing with explicit platform
    # =======================================================================
    # NOTE: oci_load doesn't support loading image indexes directly.
    # You must specify which Linux platform to load using --platforms flag.
    #
    # Usage:
    #   # On M1/M2 Macs (load Linux ARM64 image):
    #   bazel run //app:app_image_load --platforms=//tools:linux_arm64
    #
    #   # On Intel Macs/PCs (load Linux AMD64 image):
    #   bazel run //app:app_image_load --platforms=//tools:linux_x86_64
    #
    # Without the --platforms flag, you may get macOS binaries which won't run in Docker.
    # The platform flag ensures the image contains Linux binaries for Docker.
    #
    # Example test:
    #   bazel run //demo/hello_fastapi:hello-fastapi_image_load --platforms=//tools:linux_arm64
    #   docker run --rm -p 8000:8000 demo-hello-fastapi:latest
    #   curl http://localhost:8000/
    
    oci_load(
        name = name + "_load",
        image = ":" + name + "_base",
        repo_tags = [image_name + ":latest"],
        tags = ["manual"],
    )
    
    # =======================================================================
    # PUSH TARGET: Production releases (SINGLE TAG with both platforms)
    # =======================================================================
    # Pushes the OCI image index which contains BOTH amd64 and arm64 images.
    # Docker automatically serves the correct architecture when users pull.
    #
    # Usage (via release tool):
    #   bazel run //tools:release -- release-multiarch my_app --version v1.0.0
    #
    # Result: ONE tag published (e.g., ghcr.io/owner/app:v1.0.0)
    #         Manifest contains both platforms, Docker auto-selects correct one
    if repository and image_name:
        repo_path = registry + "/" + repository + "/" + image_name
        
        oci_push(
            name = name + "_push",
            image = ":" + name,
            repository = repo_path,
            remote_tags = [],
            tags = ["manual"],
        )
