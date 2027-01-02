//go:build integration

// Real-Postgres coverage for TaskStore.RecordNote/ListNotesForTask/
// ListNotesForEntity (task_note.go, migration 015, issue #2727's Testing
// section, FR11/FR12): a task-targeted note and an entity-targeted note
// each persist against exactly the target named, both/neither-target and
// unknown-kind rejection at the Go layer (backstopped by task_note's own
// CHECK constraints at the DB layer), the scope-note kind round trip
// (FR11), a non-claimant and an unclaimed task both recording a note
// successfully (FR11's "any Agent, claimant or not"), FR12's "no
// update/delete path" structural guarantee, NFR1's cross-scope isolation,
// and the note round trip actually appearing in a real assembled GET
// /tasks/{id} payload (work.Assembler, FR4). Self-contained (its own
// store/scope/subject/world helpers) rather than sharing
// task_integration_test.go's, mirroring pointer_integration_test.go's own
// choice to duplicate a small fixture instead of widening this go_test
// target's srcs list. See store_integration_test.go's package doc for why
// this file only builds under the "integration" build tag.
//
// Run it explicitly (requires a working Docker daemon):
//
//	bazel test //krill/store:task_note_integration_test --test_output=all
package store_test

import (
	"context"
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/migrate/schema"
	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

func newTaskNoteTestStore(t *testing.T) (*store.Store, *dbtest.Postgres) {
	t.Helper()
	ctx := context.Background()

	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})

	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Up(), "apply every migration from the real embedded schema")

	return store.New(db.Pool), db
}

func newTaskNoteTestScope(t *testing.T, ctx context.Context, db *dbtest.Postgres) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, db.Pool.QueryRow(ctx, `
		INSERT INTO scope (repo_full_name, default_branch) VALUES ($1, 'main') RETURNING id
	`, "scope-task-note-"+uuid.NewString()).Scan(&id))
	return id
}

func taskNoteTestSubject(sub string) store.Subject {
	return store.Subject{Iss: "https://issuer.example.com", Sub: sub, Kind: store.SubjectKindService}
}

// seedTaskNoteWorld seeds a Product -> FeatureSet -> Feature -> Requirement
// chain, an uncut milestone, and one task scoped to that milestone
// directly (FR1's "milestone with no milepebble cut" allowed shape) --
// the minimum fixture every test below needs: a task to note against, and
// a spec-axis entity (the Requirement) to note against instead.
func seedTaskNoteWorld(t *testing.T, ctx context.Context, s *store.Store, scopeID uuid.UUID, self store.Subject) (taskID, requirementID uuid.UUID) {
	t.Helper()

	product, err := s.Products().Create(ctx, scopeID, "Krill", "spec-of-record")
	require.NoError(t, err)

	featureSet, err := s.FeatureSets().Create(ctx, scopeID, product.ID, "FS", nil)
	require.NoError(t, err)
	feature, err := s.Features().Create(ctx, scopeID, featureSet.ID, "F1", nil)
	require.NoError(t, err)
	requirement, err := s.Requirements().Create(ctx, scopeID, feature.ID, store.RequirementKindFR, "FR1", nil)
	require.NoError(t, err)

	milestone, err := s.MilestoneAuthoring().CreateMilestone(ctx, scopeID, product.ID, "M1", "ship it", nil, self, self)
	require.NoError(t, err)

	task, err := s.Tasks().CreateTask(ctx, store.CreateTaskParams{
		ScopeID:      scopeID,
		MilestoneID:  milestone.ID,
		Title:        "do the thing",
		LaneSequence: []store.Lane{store.LaneScaffold, store.LaneImplementation, store.LaneTesting, store.LaneValidation, store.LaneDone},
		StartingLane: store.LaneScaffold,
		Acting:       self,
		OnBehalfOf:   self,
	})
	require.NoError(t, err)

	return task.ID, requirement.ID
}

// assertNoTaskNoteRows fails the test unless task_note carries zero rows
// for scopeID -- used after a rejected RecordNote call to prove the
// rejection happened before any write, not just that RecordNote returned
// an error.
func assertNoTaskNoteRows(t *testing.T, ctx context.Context, db *dbtest.Postgres, scopeID uuid.UUID) {
	t.Helper()
	var count int
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM task_note WHERE scope_id = $1`, scopeID).Scan(&count))
	assert.Equal(t, 0, count, "a rejected RecordNote call must insert no row")
}

// rawInsertTaskNote bypasses store.TaskStore.RecordNote entirely, issuing
// a direct INSERT against task_note -- used to prove migration 015's own
// CHECK constraints reject an invalid row even when nothing routes
// through the Go-layer validation RecordNote performs ahead of its own
// INSERT.
func rawInsertTaskNote(t *testing.T, ctx context.Context, db *dbtest.Postgres, scopeID uuid.UUID, taskID, entityID *uuid.UUID, entityKind *string, kind string) error {
	t.Helper()
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO task_note (
			scope_id, task_id, entity_kind, entity_id, kind, body,
			created_by_acting_iss, created_by_acting_sub, created_by_acting_kind,
			created_by_on_behalf_of_iss, created_by_on_behalf_of_sub, created_by_on_behalf_of_kind
		) VALUES ($1, $2, $3, $4, $5, 'raw body',
			'https://issuer.example.com', 'agent-1', 'service',
			'https://issuer.example.com', 'agent-1', 'service')
	`, scopeID, taskID, entityKind, entityID, kind)
	return err
}

// TestTaskNoteStore_RecordNote_AgainstTask_Persisted_AndAppearsInPayload
// is issue #2727's Testing section item 1: a task-targeted note persists
// with its kind, body, and both subject pairs, and appears in a real
// assembled GET /tasks/{id} payload (FR4) via work.Assembler -- the exact
// call GetTaskPayloadHandler wraps.
func TestTaskNoteStore_RecordNote_AgainstTask_Persisted_AndAppearsInPayload(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	acting := taskNoteTestSubject("agent-1")
	onBehalfOf := taskNoteTestSubject("human-1")
	taskID, _ := seedTaskNoteWorld(t, ctx, s, scopeID, acting)

	note, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, TaskID: &taskID,
		Kind: store.NoteKindComment, Body: "left a comment",
		Acting: acting, OnBehalfOf: onBehalfOf,
	})
	require.NoError(t, err)
	require.NotNil(t, note.TaskID)
	assert.Equal(t, taskID, *note.TaskID)
	assert.Nil(t, note.EntityKind)
	assert.Nil(t, note.EntityID)
	assert.Equal(t, store.NoteKindComment, note.Kind)
	assert.Equal(t, "left a comment", note.Body)
	assert.Equal(t, acting, note.CreatedByActing, "NFR3: the acting subject must be recorded")
	assert.Equal(t, onBehalfOf, note.CreatedByOnBehalfOf, "NFR3: the on-behalf-of subject must be recorded")

	notes, err := s.Tasks().ListNotesForTask(ctx, scopeID, taskID)
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.Equal(t, note.ID, notes[0].ID)

	assembler := work.NewAssembler(s.Tasks(), slice.NewQuerier(s))
	payload, err := assembler.Assemble(ctx, scopeID, taskID)
	require.NoError(t, err)
	require.Len(t, payload.Task.Notes, 1, "FR4: a recorded note must appear in GET /tasks/{id}'s payload")
	assert.Equal(t, note.ID, payload.Task.Notes[0].ID)
	assert.Equal(t, "comment", payload.Task.Notes[0].Kind)
	assert.Equal(t, "left a comment", payload.Task.Notes[0].Body)
}

// TestTaskNoteStore_RecordNote_AgainstEntity_Persisted_NotAgainstTask is
// issue #2727's Testing section item 2: a note targeting a spec-axis
// entity (a Requirement) persists against that entity, is returned by
// ListNotesForEntity, and never appears against the task via
// ListNotesForTask.
func TestTaskNoteStore_RecordNote_AgainstEntity_Persisted_NotAgainstTask(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, requirementID := seedTaskNoteWorld(t, ctx, s, scopeID, self)

	entityKind := store.NoteEntityKindRequirement
	note, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, EntityKind: &entityKind, EntityID: &requirementID,
		Kind: store.NoteKindComment, Body: "requirement drift", Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err)
	assert.Nil(t, note.TaskID)
	require.NotNil(t, note.EntityKind)
	assert.Equal(t, store.NoteEntityKindRequirement, *note.EntityKind)
	require.NotNil(t, note.EntityID)
	assert.Equal(t, requirementID, *note.EntityID)

	entityNotes, err := s.Tasks().ListNotesForEntity(ctx, scopeID, store.NoteEntityKindRequirement, requirementID)
	require.NoError(t, err)
	require.Len(t, entityNotes, 1)
	assert.Equal(t, note.ID, entityNotes[0].ID)

	taskNotes, err := s.Tasks().ListNotesForTask(ctx, scopeID, taskID)
	require.NoError(t, err)
	assert.Empty(t, taskNotes, "an entity-targeted note must never appear against the task")
}

// TestTaskNoteStore_RecordNote_BothTargets_Rejected is issue #2727's
// Testing section item 3's first half (Go layer): a params naming both a
// task and an entity is rejected by ErrInvalidNoteTarget, inserting no
// row.
func TestTaskNoteStore_RecordNote_BothTargets_Rejected(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, requirementID := seedTaskNoteWorld(t, ctx, s, scopeID, self)

	entityKind := store.NoteEntityKindRequirement
	_, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, TaskID: &taskID, EntityKind: &entityKind, EntityID: &requirementID,
		Kind: store.NoteKindComment, Body: "x", Acting: self, OnBehalfOf: self,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, store.ErrInvalidNoteTarget)
	assertNoTaskNoteRows(t, ctx, db, scopeID)
}

// TestTaskNoteStore_RecordNote_NeitherTarget_Rejected is issue #2727's
// Testing section item 3's second half (Go layer): a params naming
// neither a task nor an entity is rejected by ErrInvalidNoteTarget,
// inserting no row.
func TestTaskNoteStore_RecordNote_NeitherTarget_Rejected(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	seedTaskNoteWorld(t, ctx, s, scopeID, self)

	_, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, Kind: store.NoteKindComment, Body: "x", Acting: self, OnBehalfOf: self,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, store.ErrInvalidNoteTarget)
	assertNoTaskNoteRows(t, ctx, db, scopeID)
}

// TestTaskNoteStore_RecordNote_CrossScopeTaskID_Rejected proves NFR1's
// cross-scope guard also applies to RecordNote's own target-existence
// check, mirroring task_dependency_integration_test.go's own cross-scope
// coverage of the same TaskStore-widening shape.
func TestTaskNoteStore_RecordNote_CrossScopeTaskID_Rejected(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeA := newTaskNoteTestScope(t, ctx, db)
	scopeB := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskInScopeB, _ := seedTaskNoteWorld(t, ctx, s, scopeB, self)

	_, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeA, TaskID: &taskInScopeB,
		Kind: store.NoteKindComment, Body: "x", Acting: self, OnBehalfOf: self,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, store.ErrNotFound, "a task id belonging to another scope must be rejected as not found in the caller's scope")
}

// TestTaskNoteStore_RecordNote_UnknownKind_Rejected is issue #2727's
// Testing section item 4's first half (Go layer): a Kind outside
// NoteKind's fixed enumeration is rejected by ErrUnknownNoteKind,
// inserting no row.
func TestTaskNoteStore_RecordNote_UnknownKind_Rejected(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, _ := seedTaskNoteWorld(t, ctx, s, scopeID, self)

	_, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, TaskID: &taskID,
		Kind: store.NoteKind("bogus-kind"), Body: "x", Acting: self, OnBehalfOf: self,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, store.ErrUnknownNoteKind)
	assertNoTaskNoteRows(t, ctx, db, scopeID)
}

// TestTaskNoteStore_DirectInsert_UnknownKind_RejectedByCheck is issue
// #2727's Testing section item 4's second half (DB layer): a direct
// INSERT of an unknown kind, bypassing RecordNote's own Go-layer
// validation entirely, is still rejected by migration 015's CHECK
// constraint.
func TestTaskNoteStore_DirectInsert_UnknownKind_RejectedByCheck(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, _ := seedTaskNoteWorld(t, ctx, s, scopeID, self)

	err := rawInsertTaskNote(t, ctx, db, scopeID, &taskID, nil, nil, "bogus-kind")
	require.Error(t, err, "a direct DB insert of an unknown note kind must be rejected by the CHECK constraint")
}

// TestTaskNoteStore_DirectInsert_BothOrNeitherTarget_RejectedByCheck
// backstops TestTaskNoteStore_RecordNote_BothTargets_Rejected/
// NeitherTarget_Rejected at the DB layer: a direct INSERT naming both a
// task and an entity, or neither, is rejected by migration 015's own
// target CHECK even with no Go-layer validation in the way.
func TestTaskNoteStore_DirectInsert_BothOrNeitherTarget_RejectedByCheck(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, requirementID := seedTaskNoteWorld(t, ctx, s, scopeID, self)
	entityKind := string(store.NoteEntityKindRequirement)

	t.Run("both", func(t *testing.T) {
		err := rawInsertTaskNote(t, ctx, db, scopeID, &taskID, &requirementID, &entityKind, "comment")
		require.Error(t, err)
	})
	t.Run("neither", func(t *testing.T) {
		err := rawInsertTaskNote(t, ctx, db, scopeID, nil, nil, nil, "comment")
		require.Error(t, err)
	})
}

// TestTaskNoteStore_RecordNote_ScopeNoteKind_RoundTrips is issue #2727's
// Testing section item 5 (FR11): the named `scope-note` kind round-trips
// through RecordNote/ListNotesForTask unchanged.
func TestTaskNoteStore_RecordNote_ScopeNoteKind_RoundTrips(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, _ := seedTaskNoteWorld(t, ctx, s, scopeID, self)

	note, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, TaskID: &taskID,
		Kind: store.NoteKindScopeNote, Body: "noticed unrelated scope", Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err)
	assert.Equal(t, store.NoteKindScopeNote, note.Kind)

	notes, err := s.Tasks().ListNotesForTask(ctx, scopeID, taskID)
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.Equal(t, store.NoteKindScopeNote, notes[0].Kind)
}

// TestTaskNoteStore_RecordNote_NonClaimant_Succeeds is issue #2727's
// Testing section item 6 (FR11): an Agent that does not hold the task's
// current claim can still record a note successfully.
func TestTaskNoteStore_RecordNote_NonClaimant_Succeeds(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	claimant := taskNoteTestSubject("agent-claimant")
	noteRecorder := taskNoteTestSubject("agent-other")
	taskID, _ := seedTaskNoteWorld(t, ctx, s, scopeID, claimant)

	sessions := store.NewSessionStore(db.Pool)
	sessionID, err := sessions.InitSession(ctx, scopeID, claimant, claimant, nil)
	require.NoError(t, err)
	_, err = s.Tasks().ClaimTask(ctx, store.ClaimTaskParams{
		ScopeID: scopeID, TaskID: taskID, SessionID: sessionID, Acting: claimant, OnBehalfOf: claimant,
	})
	require.NoError(t, err, "fixture sanity: the claim itself must succeed")

	note, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, TaskID: &taskID,
		Kind: store.NoteKindComment, Body: "not the claimant but noting anyway",
		Acting: noteRecorder, OnBehalfOf: noteRecorder,
	})
	require.NoError(t, err, "FR11: any Agent, not only the task's current claimant, may record a note")
	assert.Equal(t, noteRecorder, note.CreatedByActing)
}

// TestTaskNoteStore_RecordNote_UnclaimedTask_Succeeds is issue #2727's
// Testing section item 7: a note recorded while the task is unclaimed
// succeeds.
func TestTaskNoteStore_RecordNote_UnclaimedTask_Succeeds(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, _ := seedTaskNoteWorld(t, ctx, s, scopeID, self)

	task, err := s.Tasks().GetTaskByID(ctx, taskID)
	require.NoError(t, err)
	require.Nil(t, task.CurrentClaimID, "fixture sanity: the task must start unclaimed")

	_, err = s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, TaskID: &taskID,
		Kind: store.NoteKindComment, Body: "noting an unclaimed task",
		Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err, "FR11: a note recorded while the task is unclaimed must succeed")
}

// TestTaskNoteStore_NoUpdateOrDeletePath is issue #2727's Testing section
// item 8 (FR12), updated by issue #2874 (M5's C26, FR11) now that
// TransitionNoteLifecycle/ListOpenNotes exist: task_note's Body/Kind/target
// still have no update or delete path -- exactly RecordNote (the one
// append), its two scope-qualified reads, and the two lifecycle/console
// additions exist, and TransitionNoteLifecycle only ever mutates
// current_status, never body/kind/task_id/entity_kind/entity_id (see
// TestTaskNoteLifecycleStore_TransitionNoteLifecycle_NeverTouchesBodyOrKind,
// task_note_lifecycle_integration_test.go, for the row-level proof).
func TestTaskNoteStore_NoUpdateOrDeletePath(t *testing.T) {
	ifaceType := reflect.TypeOf((*store.TaskStore)(nil)).Elem()
	var noteMethods []string
	for i := 0; i < ifaceType.NumMethod(); i++ {
		name := ifaceType.Method(i).Name
		if strings.Contains(name, "Note") {
			noteMethods = append(noteMethods, name)
		}
	}
	assert.ElementsMatch(t, []string{"RecordNote", "ListNotesForTask", "ListNotesForEntity", "TransitionNoteLifecycle", "ListOpenNotes", "CountOpenNotes", "AmendNote"}, noteMethods,
		"FR12: task_note must have no update/delete method for body/kind/target -- only the one append, its two scope-qualified reads, and the lifecycle-transition/open-notes-query pair (M5's C26)")

	ctx := context.Background()
	_, db := newTaskNoteTestStore(t)
	rows, err := db.Pool.Query(ctx, `SELECT column_name FROM information_schema.columns WHERE table_name = 'task_note'`)
	require.NoError(t, err)
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var col string
		require.NoError(t, rows.Scan(&col))
		columns = append(columns, col)
	}
	require.NoError(t, rows.Err())
	assert.NotContains(t, columns, "status", "task_note's lifecycle column is named current_status, never a bare status/state")
	assert.NotContains(t, columns, "state", "task_note's lifecycle column is named current_status, never a bare status/state")
	assert.Contains(t, columns, "current_status", "M5's C26 (migration 016) must have added task_note.current_status")
}

// TestTaskNoteStore_ListNotesForTask_CrossScopeIsolation is issue #2727's
// Testing section item 9 (NFR1): a note recorded in one scope never
// appears when its owning task id is read back under a different scope
// id.
func TestTaskNoteStore_ListNotesForTask_CrossScopeIsolation(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeA := newTaskNoteTestScope(t, ctx, db)
	scopeB := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskA, _ := seedTaskNoteWorld(t, ctx, s, scopeA, self)

	_, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeA, TaskID: &taskA,
		Kind: store.NoteKindComment, Body: "scope A's own note", Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err)

	notesInOwnScope, err := s.Tasks().ListNotesForTask(ctx, scopeA, taskA)
	require.NoError(t, err)
	assert.Len(t, notesInOwnScope, 1)

	notesFromWrongScope, err := s.Tasks().ListNotesForTask(ctx, scopeB, taskA)
	require.NoError(t, err)
	assert.Empty(t, notesFromWrongScope, "NFR1: a task's notes must never appear when read under another scope's id")
}

// TestTaskNoteStore_ListNotesForEntity_OrderingStatusAndKind covers the
// entity read-back path list_entity_notes exposes: every note on the
// entity oldest-first regardless of lifecycle status, an entity with no
// notes lists empty, and a note on one kind never leaks to another.
func TestTaskNoteStore_ListNotesForEntity_OrderingStatusAndKind(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")

	product, err := s.Products().Create(ctx, scopeID, "Notes", "read-back")
	require.NoError(t, err)
	featureSet, err := s.FeatureSets().Create(ctx, scopeID, product.ID, "FS", nil)
	require.NoError(t, err)
	feature, err := s.Features().Create(ctx, scopeID, featureSet.ID, "F", nil)
	require.NoError(t, err)

	fsKind, productKind := store.NoteEntityKindFeatureSet, store.NoteEntityKindProduct
	record := func(kind *store.NoteEntityKind, id uuid.UUID, body string) store.Note {
		t.Helper()
		n, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
			ScopeID: scopeID, EntityKind: kind, EntityID: &id,
			Kind: store.NoteKindComment, Body: body, Acting: self, OnBehalfOf: self,
		})
		require.NoError(t, err)
		return n
	}
	round1 := record(&fsKind, featureSet.ID, "round 1")
	round2 := record(&fsKind, featureSet.ID, "round 2")
	productNote := record(&productKind, product.ID, "product note")

	_, err = s.Tasks().TransitionNoteLifecycle(ctx, store.TransitionNoteLifecycleParams{
		ScopeID: scopeID, NoteID: round1.ID, Status: store.NoteLifecycleStatusClosed, Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err)

	fsNotes, err := s.Tasks().ListNotesForEntity(ctx, scopeID, store.NoteEntityKindFeatureSet, featureSet.ID)
	require.NoError(t, err)
	require.Len(t, fsNotes, 2, "a closed note must still be listed")
	assert.Equal(t, round1.ID, fsNotes[0].ID)
	assert.Equal(t, store.NoteLifecycleStatusClosed, fsNotes[0].CurrentStatus)
	assert.Equal(t, round2.ID, fsNotes[1].ID)
	assert.Equal(t, store.NoteLifecycleStatusNoted, fsNotes[1].CurrentStatus)

	productNotes, err := s.Tasks().ListNotesForEntity(ctx, scopeID, store.NoteEntityKindProduct, product.ID)
	require.NoError(t, err)
	require.Len(t, productNotes, 1)
	assert.Equal(t, productNote.ID, productNotes[0].ID)

	featureNotes, err := s.Tasks().ListNotesForEntity(ctx, scopeID, store.NoteEntityKindFeature, feature.ID)
	require.NoError(t, err)
	assert.Empty(t, featureNotes)

	mismatched, err := s.Tasks().ListNotesForEntity(ctx, scopeID, store.NoteEntityKindProduct, featureSet.ID)
	require.NoError(t, err)
	assert.Empty(t, mismatched, "a feature_set's notes must never list under the product kind")
}

// TestTaskNoteStore_AmendNote_AppendsSupersedingRow_OldRowRetained proves
// amend_note: a new row carrying kind, target and lifecycle status, the old
// row retained, and a second amend of the superseded row refused.
func TestTaskNoteStore_AmendNote_AppendsSupersedingRow_OldRowRetained(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, _ := seedTaskNoteWorld(t, ctx, s, scopeID, self)

	old, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, TaskID: &taskID, Kind: store.NoteKindScopeNote, Body: "typo here", Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err)
	_, err = s.Tasks().TransitionNoteLifecycle(ctx, store.TransitionNoteLifecycleParams{
		ScopeID: scopeID, NoteID: old.ID, Status: store.NoteLifecycleStatusDeferred, Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err)

	amended, err := s.Tasks().AmendNote(ctx, store.AmendNoteParams{
		ScopeID: scopeID, NoteID: old.ID, Body: "typo fixed", Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err)
	assert.NotEqual(t, old.ID, amended.ID)
	assert.Equal(t, "typo fixed", amended.Body)
	assert.Equal(t, store.NoteKindScopeNote, amended.Kind)
	assert.Equal(t, store.NoteLifecycleStatusDeferred, amended.CurrentStatus)
	require.NotNil(t, amended.TaskID)
	assert.Equal(t, taskID, *amended.TaskID)
	require.NotNil(t, amended.SupersedesNoteID)
	assert.Equal(t, old.ID, *amended.SupersedesNoteID)

	notes, err := s.Tasks().ListNotesForTask(ctx, scopeID, taskID)
	require.NoError(t, err)
	require.Len(t, notes, 2, "the old row is retained")
	byID := map[uuid.UUID]store.Note{}
	for _, n := range notes {
		byID[n.ID] = n
	}
	assert.Equal(t, "typo here", byID[old.ID].Body, "old row body is unchanged")

	_, err = s.Tasks().AmendNote(ctx, store.AmendNoteParams{
		ScopeID: scopeID, NoteID: old.ID, Body: "again", Acting: self, OnBehalfOf: self,
	})
	require.ErrorIs(t, err, store.ErrNoteAlreadySuperseded)

	_, err = s.Tasks().AmendNote(ctx, store.AmendNoteParams{
		ScopeID: scopeID, NoteID: amended.ID, Body: "", Acting: self, OnBehalfOf: self,
	})
	require.ErrorIs(t, err, store.ErrEmptyNoteBody)

	_, err = s.Tasks().AmendNote(ctx, store.AmendNoteParams{
		ScopeID: uuid.New(), NoteID: amended.ID, Body: "x", Acting: self, OnBehalfOf: self,
	})
	require.Error(t, err, "cross-scope amend is refused")
}

// The cheap-expensive-later kind persists (the DB CHECK admits it, 036).
func TestTaskNoteStore_RecordNote_CheapExpensiveLaterKind_Persisted(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, _ := seedTaskNoteWorld(t, ctx, s, scopeID, self)

	note, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, TaskID: &taskID,
		Kind: store.NoteKindCheapExpensiveLater, Body: "cheap now", Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err)
	assert.Equal(t, store.NoteKindCheapExpensiveLater, note.Kind)
}

// The deploy kind persists (the DB CHECK admits it, 043) and reads back
// with its kind on the task's notes, stored as noted.
func TestTaskNoteStore_RecordNote_DeployKind_PersistedAndReadBack(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, _ := seedTaskNoteWorld(t, ctx, s, scopeID, self)

	note, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, TaskID: &taskID,
		Kind: store.NoteKindDeploy, Body: "new env var PAYMENTS_URL (prod, before rollout)",
		Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err)
	assert.Equal(t, store.NoteKindDeploy, note.Kind)
	assert.Equal(t, store.NoteLifecycleStatusNoted, note.CurrentStatus)

	notes, err := s.Tasks().ListNotesForTask(ctx, scopeID, taskID)
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.Equal(t, store.NoteKindDeploy, notes[0].Kind)
}

// An open deploy note gates nothing (FR "An open deploy note never holds
// up delivery"): the task is still claimed and passed through every lane
// to Done, and its milestone still moves to in progress.
func TestTaskNoteStore_DeployNote_GatesNothing(t *testing.T) {
	ctx := context.Background()
	s, db := newTaskNoteTestStore(t)
	scopeID := newTaskNoteTestScope(t, ctx, db)
	self := taskNoteTestSubject("agent-1")
	taskID, _ := seedTaskNoteWorld(t, ctx, s, scopeID, self)

	_, err := s.Tasks().RecordNote(ctx, store.RecordNoteParams{
		ScopeID: scopeID, TaskID: &taskID,
		Kind: store.NoteKindDeploy, Body: "new secret PAYMENTS_KEY (prod, after rollout)",
		Acting: self, OnBehalfOf: self,
	})
	require.NoError(t, err)

	sessions := store.NewSessionStore(db.Pool)
	nextLanes := []store.Lane{store.LaneImplementation, store.LaneTesting, store.LaneValidation, store.LaneDone}
	for i, want := range nextLanes {
		sessionID, err := sessions.InitSession(ctx, scopeID, self, self, nil)
		require.NoError(t, err)
		claim, err := s.Tasks().ClaimTask(ctx, store.ClaimTaskParams{
			ScopeID: scopeID, TaskID: taskID, SessionID: sessionID, Acting: self, OnBehalfOf: self,
		})
		require.NoError(t, err, "an open deploy note must not stop the claim at step %d", i)
		result, err := s.Tasks().CompleteTask(ctx, store.CompleteTaskParams{
			ScopeID: scopeID, TaskID: taskID, ClaimID: claim.ID, Verdict: store.VerdictPass,
			Acting: self, OnBehalfOf: self,
		})
		require.NoError(t, err, "an open deploy note must not stop a pass verdict at step %d", i)
		assert.Equal(t, want, result.ToLane)
	}

	task, err := s.Tasks().GetTaskByID(ctx, taskID)
	require.NoError(t, err)
	assert.Equal(t, store.LaneDone, task.CurrentLane)

	_, err = s.MilestoneStatus().RecordTransition(ctx, scopeID, task.MilestoneID, store.MilestoneStatusInProgress, nil, self, self)
	require.NoError(t, err, "an open deploy note must not hold up a milestone status change")

	notes, err := s.Tasks().ListNotesForTask(ctx, scopeID, taskID)
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.Equal(t, store.NoteLifecycleStatusNoted, notes[0].CurrentStatus, "the deploy note stays open")
}
