DELETE FROM task_note WHERE kind = 'deploy';
ALTER TABLE task_note DROP CONSTRAINT IF EXISTS task_note_kind_check;
ALTER TABLE task_note ADD CONSTRAINT task_note_kind_check
    CHECK (kind IN ('scope-note', 'comment', 'cheap-expensive-later'));
