-- Adds 'deploy' to task_note.kind: a deployment need (a new deployable app,
-- environment variable or secret) recorded for the operator to act on.
ALTER TABLE task_note DROP CONSTRAINT IF EXISTS task_note_kind_check;
ALTER TABLE task_note ADD CONSTRAINT task_note_kind_check
    CHECK (kind IN ('scope-note', 'comment', 'cheap-expensive-later', 'deploy'));
