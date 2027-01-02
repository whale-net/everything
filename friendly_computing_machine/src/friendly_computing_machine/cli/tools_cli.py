import typer

app = typer.Typer(
    context_settings={"obj": {}},
)

shitposter_app = typer.Typer(help="Shitposter operator reads, paged for the shell.")
app.add_typer(shitposter_app, name="shitposter")

music_app = typer.Typer(help="Music poll / curator backfill commands.")
app.add_typer(music_app, name="music")

PageOption = typer.Option(1, "--page", min=1, help="1-based page number.")
PageSizeOption = typer.Option(20, "--page-size", min=1, max=100, help="Rows per page.")


@shitposter_app.command("history")
def shitposter_history(page: int = PageOption, page_size: int = PageSizeOption):
    """Attribute and lore changes with causes, newest first."""
    from friendly_computing_machine.src.friendly_computing_machine.bot.handlers.shitposter_operator import (
        page_history,
    )

    typer.echo(page_history(page, page_size))


@shitposter_app.command("runs")
def shitposter_runs(page: int = PageOption, page_size: int = PageSizeOption):
    """Reflector runs with rejection counts and reasons, newest first."""
    from friendly_computing_machine.src.friendly_computing_machine.bot.handlers.shitposter_operator import (
        page_runs,
    )

    typer.echo(page_runs(page, page_size))


@shitposter_app.command("lore")
def shitposter_lore(
    source: str = typer.Option(
        None, "--source", help="Only this source: hit, consolidated, theme or novel."
    ),
    page: int = PageOption,
    page_size: int = PageSizeOption,
):
    """Active lore with each entry's source."""
    from friendly_computing_machine.src.friendly_computing_machine.bot.handlers.shitposter_operator import (
        page_lore,
    )

    typer.echo(page_lore(source, page, page_size))


@shitposter_app.command("ideas")
def shitposter_ideas(page: int = PageOption, page_size: int = PageSizeOption):
    """Idea-generator runs with readings, entries and rejections, newest first."""
    from friendly_computing_machine.src.friendly_computing_machine.bot.handlers.shitposter_operator import (
        page_idea_runs,
    )

    typer.echo(page_idea_runs(page, page_size))


@shitposter_app.command("weights")
def shitposter_weights(page: int = PageOption, page_size: int = PageSizeOption):
    """Theme/novel source-weight revisions with their causes, newest first."""
    from friendly_computing_machine.src.friendly_computing_machine.bot.handlers.shitposter_operator import (
        page_weight_history,
    )

    typer.echo(page_weight_history(page, page_size))


@music_app.command("backfill")
def music_backfill(
    channel: str = typer.Option(
        None, "--channel", help="Slack channel ID; all music-poll channels when omitted."
    ),
    limit: int = typer.Option(
        None, "--limit", min=1, help="Maximum distinct songs to process this pass."
    ),
    force: bool = typer.Option(
        False, "--force", help="Re-fetch metadata and re-run research even when cached."
    ),
    process_messages: bool = typer.Option(
        True,
        "--process-messages/--no-process-messages",
        help="First turn pending closed-poll Slack messages into response rows.",
    ),
):
    """Backfill metadata + whagent research for tracks shared in closed polls."""
    from friendly_computing_machine.src.friendly_computing_machine.music_metadata.backfill import (
        backfill_closed_poll_tracks,
    )
    from friendly_computing_machine.src.friendly_computing_machine.whagent.client import (
        get_whagent_client,
    )

    if process_messages:
        from friendly_computing_machine.src.friendly_computing_machine.bot.task.musicpoll import (
            MusicPollProcessPoll,
        )

        status = MusicPollProcessPoll()._run()
        typer.echo(f"poll processing: {status}")

    outcome = backfill_closed_poll_tracks(
        channel_slack_id=channel,
        limit=limit,
        force=force,
        whagent_client=get_whagent_client(),
    )
    typer.echo(
        "backfill complete: "
        f"total={outcome.total} "
        f"metadata_ok={outcome.metadata_ok} "
        f"metadata_failed={outcome.metadata_failed} "
        f"researched_ok={outcome.researched_ok} "
        f"researched_failed={outcome.researched_failed}"
    )


# NO LONGER NEEDED
# BUT SOMETIMES IT IS, SO LEAVING IT FOR FUTURE USE
@app.command()
def update_helm_chart_version(ref: str, commit_count: int):
    # crude but it'll do

    if ref.startswith("refs/tags/v"):
        version = ref[len("refs/tags/v") :]
    else:
        version = f"v0.0.{commit_count}"

    file_lines: list[str] = []
    with open("./charts/friendly-computing-machine/Chart.yaml", "r") as chart:
        while True:
            line = chart.readline()
            if not line:
                break
            elif line.startswith("version:"):
                file_lines.append(f"version: {version}\n")
            else:
                file_lines.append(line)

    with open("./charts/friendly-computing-machine/Chart.yaml", "w") as chart:
        chart.writelines(file_lines)
