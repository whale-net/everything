import importlib
import logging
from typing import Optional

import click
import typer
from typer.core import TyperGroup

logger = logging.getLogger(__name__)

# Subcommands are imported on demand so starting one service (e.g. migration or
# web) does not pay the import cost of unrelated subcommands' dependencies.
_LAZY_SUBCOMMANDS: dict[str, tuple[str, str, str]] = {
    "bot": (
        "friendly_computing_machine.src.friendly_computing_machine.cli.bot_cli",
        "app",
        "Slack bot and background task pool commands.",
    ),
    "migration": (
        "friendly_computing_machine.src.friendly_computing_machine.cli.migration_cli",
        "migration_app",
        "Database migration commands.",
    ),
    "tools": (
        "friendly_computing_machine.src.friendly_computing_machine.cli.tools_cli",
        "app",
        "Operator and maintenance utility commands.",
    ),
    "workflow": (
        "friendly_computing_machine.src.friendly_computing_machine.cli.workflow_cli",
        "app",
        "Temporal workflow worker and trigger commands.",
    ),
    "web": (
        "friendly_computing_machine.src.friendly_computing_machine.cli.web_cli",
        "app",
        "OIDC identity-link web server commands.",
    ),
}


class LazyTyperGroup(TyperGroup):
    """Typer/Click group that imports subcommand modules only when invoked."""

    def list_commands(self, ctx: click.Context) -> list[str]:
        base = super().list_commands(ctx)
        return sorted(set(base) | set(_LAZY_SUBCOMMANDS))

    def get_command(self, ctx: click.Context, cmd_name: str) -> Optional[click.Command]:
        if cmd_name in _LAZY_SUBCOMMANDS:
            module_path, attr_name, _ = _LAZY_SUBCOMMANDS[cmd_name]
            module = importlib.import_module(module_path)
            sub_typer = getattr(module, attr_name)
            cmd = typer.main.get_command(sub_typer)
            cmd.name = cmd_name
            return cmd
        return super().get_command(ctx, cmd_name)

    def format_commands(
        self, ctx: click.Context, formatter: click.HelpFormatter
    ) -> None:
        rows = [
            (name, help_text)
            for name, (_, _, help_text) in sorted(_LAZY_SUBCOMMANDS.items())
        ]
        if rows:
            with formatter.section("Commands"):
                formatter.write_dl(rows)


app = typer.Typer(cls=LazyTyperGroup, no_args_is_help=True)


@app.callback()
def _root_callback() -> None:
    """Friendly Computing Machine CLI."""
