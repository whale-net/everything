# ManManV2 SPA wireframes (proposal)

Second UI proposal: a full-width workspace where Dashboard and Games merge
into one tree of game → config → deployment with a quick-look pane, plus
dedicated config and deployment pages, plus Activity, Servers, Backups, and
Workshop pages built from the manmanv2 krill capabilities. Every setting carries a source badge
(game default, config, deployment override) so it's clear where to edit it.
Start at the Brief screen.

```
bazel run //tools/wireframe -- --dir manmanv2/ui/design/wireframes-spa --title "ManMan SPA"
open manmanv2/ui/design/wireframes-spa/preview.html
```

Every editor follows one save model (draft, unsaved bar, version conflict,
history, soft delete); its implementation spec and test plan are in
[SAVE_SAFETY.md](SAVE_SAFETY.md).

`preview.html` is generated and gitignored. Workflow:
`.claude/skills/wireframe/SKILL.md`. The earlier console-layout proposal is in
`../wireframes/`.
