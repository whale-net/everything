"""Analysis tests for container_image.bzl helpers."""

load("@bazel_skylib//lib:unittest.bzl", "asserts", "unittest")
load(":container_image.bzl", "go_entrypoint")

def _go_entrypoint_test_impl(ctx):
    env = unittest.begin(ctx)

    # Binary declared in the same package as the image.
    asserts.equals(env, "/app/mcp_/mcp", go_entrypoint("//manmanv2/mcp:mcp", "manmanv2/mcp"))
    asserts.equals(env, "/app/hello_/hello", go_entrypoint(":hello", "demo/hello"))

    # Binary from a subpackage keeps its relative directory in the layer.
    asserts.equals(
        env,
        "/app/mcp/queue_mcp_/queue_mcp",
        go_entrypoint("//friendly_computing_machine/mcp:queue_mcp", "friendly_computing_machine"),
    )
    asserts.equals(env, "/app/a/b/c_/c", go_entrypoint("@@//x/a/b:c", "x"))

    # A sibling package sharing a name prefix is not a subpackage.
    asserts.equals(env, "/app/c_/c", go_entrypoint("//xy:c", "x"))

    return unittest.end(env)

_go_entrypoint_test = unittest.make(_go_entrypoint_test_impl)

def container_image_test_suite(name):
    unittest.suite(name, _go_entrypoint_test)
