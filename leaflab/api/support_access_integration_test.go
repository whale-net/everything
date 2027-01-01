//go:build integration

package main

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/whagent"
)

const (
	supportAccessTestWebClientID   = "leaflab-ui"
	supportAccessTestGrantClientID = "leaflab-agent"
)

func supportAccessTestCtx(claims *grpcauth.Claims, accessID int64) context.Context {
	ctx := grpcauth.ContextWithClaims(context.Background(), claims)
	if accessID == 0 {
		return ctx
	}
	return metadata.NewIncomingContext(ctx, metadata.Pairs(
		SupportMetadataKey, strconv.FormatInt(accessID, 10)))
}

func supportAccessTestWebClaims() *grpcauth.Claims {
	return &grpcauth.Claims{
		Issuer:   "https://issuer.test",
		Subject:  "support-access-test-admin",
		ClientID: supportAccessTestWebClientID,
	}
}

func supportAccessTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GRPC_WEB_CLIENT_ID", supportAccessTestWebClientID)
	t.Setenv("GRPC_GRANT_CLIENT_ID", supportAccessTestGrantClientID)
}

func supportAccessSeedRegion(t *testing.T, pool *pgxpool.Pool, ownerID int64, name string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(), `
		INSERT INTO region (name, owner_leaflab_user_id) VALUES ($1, $2)
		RETURNING region_id`, name, ownerID).Scan(&id))
	return id
}

func TestSupportAccessRule_ActiveViewOnlyOnTargetOwnedContent(t *testing.T) {
	supportAccessTestEnv(t)
	repo, pool := newTestRepository(t)
	ctx := context.Background()

	admin := seedLeafLabUser(t, pool, "support-rule-active-admin")
	target := seedLeafLabUser(t, pool, "support-rule-active-target")
	other := seedLeafLabUser(t, pool, "support-rule-active-other")
	require.NoError(t, repo.GrantRole(ctx, admin, adminRole))

	t0 := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	ownStart := t0.Add(24 * time.Hour)

	board := seedBoard(t, pool, "support-rule-active-board")
	accessRuleSeedHistory(t, pool, board, target, ownStart, true)
	sensor := accessRuleSeedSensor(t, pool, board, "support-rule-active-sensor")
	retiredSensor := accessRuleSeedSensor(t, pool, board, "support-rule-active-retired")
	accessRuleRetire(t, pool, retiredSensor, t0)
	region := supportAccessSeedRegion(t, pool, target, "support-rule-active-region")

	neverOwned := seedBoard(t, pool, "support-rule-active-never-owned")
	otherBoard := seedBoard(t, pool, "support-rule-active-other-board")
	accessRuleSeedHistory(t, pool, otherBoard, other, t0, true)
	sharedBoard := seedBoard(t, pool, "support-rule-active-shared-board")
	sharedHistory := accessRuleSeedHistory(t, pool, sharedBoard, other, t0, true)
	accessRuleSeedShare(t, pool, sharedBoard, target, sharedHistory, other)

	access, err := repo.Create(ctx, admin, target, "diagnose sensor")
	require.NoError(t, err)
	reqCtx := supportAccessTestCtx(supportAccessTestWebClaims(), access.SupportAccessID)
	wantGrant := GrantRef{Kind: GrantSupport, ID: access.SupportAccessID}

	ans, err := repo.Access(reqCtx, admin, Thing{Kind: ThingBoard, ID: board})
	require.NoError(t, err)
	assert.True(t, ans.MaySee)
	assert.False(t, ans.MayChange)
	assert.Equal(t, AccessView, ans.Level)
	require.NotNil(t, ans.Grant)
	assert.Equal(t, wantGrant, *ans.Grant)
	assert.True(t, ans.Earliest.Equal(ownStart), "support view starts at the target's current ownership, not full history")
	require.NotNil(t, ans.ReadingLimit)
	assert.True(t, ans.ReadingLimit.From.Equal(ownStart))
	assert.True(t, ans.Discloses(FieldBoardName))
	assert.True(t, ans.Discloses(FieldReadings))
	assert.True(t, ans.Discloses(FieldLocation))
	assert.True(t, ans.Discloses(FieldConfig))
	assert.True(t, ans.Discloses(FieldWiring))
	assert.True(t, ans.Discloses(FieldChanges))
	assert.True(t, ans.Discloses(FieldFirmware))
	assert.False(t, ans.Discloses(FieldOwnerContact))
	assert.False(t, ans.Discloses(FieldEnrolment))

	sensorAns, err := repo.Access(reqCtx, admin, Thing{Kind: ThingSensor, ID: sensor})
	require.NoError(t, err)
	assert.True(t, sensorAns.MaySee)
	assert.False(t, sensorAns.MayChange)
	assert.Equal(t, AccessView, sensorAns.Level)
	require.NotNil(t, sensorAns.Grant)
	assert.Equal(t, wantGrant, *sensorAns.Grant)
	assert.True(t, sensorAns.Earliest.Equal(ownStart))

	retiredAns, err := repo.Access(reqCtx, admin, Thing{Kind: ThingSensor, ID: retiredSensor})
	require.NoError(t, err)
	assert.False(t, retiredAns.MaySee, "a sensor retired before the ownership window stays hidden")

	regionAns, err := repo.Access(reqCtx, admin, Thing{Kind: ThingRegion, ID: region})
	require.NoError(t, err)
	assert.True(t, regionAns.MaySee)
	assert.False(t, regionAns.MayChange)
	assert.Equal(t, AccessView, regionAns.Level)
	require.NotNil(t, regionAns.Grant)
	assert.Equal(t, wantGrant, *regionAns.Grant)

	for name, boardID := range map[string]int64{
		"never-claimed":      neverOwned,
		"third-party-owned":  otherBoard,
		"shared-with-target": sharedBoard,
	} {
		otherAns, err := repo.Access(reqCtx, admin, Thing{Kind: ThingBoard, ID: boardID})
		require.NoError(t, err)
		assert.False(t, otherAns.MaySee, name)
		assert.Equal(t, AccessNone, otherAns.Level, name)
		assert.Nil(t, otherAns.Grant, name)
	}

	targetShared, err := repo.Access(context.Background(), target, Thing{Kind: ThingBoard, ID: sharedBoard})
	require.NoError(t, err)
	assert.True(t, targetShared.MaySee, "target still sees a board shared with them outside support view")
	require.NotNil(t, targetShared.Grant)
	assert.Equal(t, GrantFriend, targetShared.Grant.Kind)

	visible, err := repo.ListVisibleBoards(reqCtx, admin)
	require.NoError(t, err)
	require.Len(t, visible, 1)
	visibleOwn, ok := visible[board]
	require.True(t, ok)
	assert.Equal(t, AccessView, visibleOwn.AccessLevel)
	assert.True(t, visibleOwn.HistoryFrom.Equal(ownStart))
}

func TestSupportAccessRule_InactiveAccessesIgnored(t *testing.T) {
	supportAccessTestEnv(t)
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	t0 := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)

	seedCase := func(suffix string) (admin, target, board int64) {
		t.Helper()
		admin = seedLeafLabUser(t, pool, "support-inactive-"+suffix+"-admin")
		target = seedLeafLabUser(t, pool, "support-inactive-"+suffix+"-target")
		board = seedBoard(t, pool, "support-inactive-"+suffix+"-board")
		accessRuleSeedHistory(t, pool, board, target, t0, true)
		require.NoError(t, repo.GrantRole(ctx, admin, adminRole))
		return admin, target, board
	}
	assertIgnored := func(t *testing.T, admin, board, accessID int64) {
		t.Helper()
		ans, err := repo.Access(supportAccessTestCtx(supportAccessTestWebClaims(), accessID),
			admin, Thing{Kind: ThingBoard, ID: board})
		require.NoError(t, err)
		baseline, err := repo.Access(supportAccessTestCtx(supportAccessTestWebClaims(), 0),
			admin, Thing{Kind: ThingBoard, ID: board})
		require.NoError(t, err)
		assert.Equal(t, baseline, ans, "ignored metadata leaves the answer identical to no support access")
		assert.False(t, ans.MaySee)
		assert.Equal(t, AccessNone, ans.Level)
		assert.Nil(t, ans.Grant)
	}

	t.Run("expired", func(t *testing.T) {
		admin, target, board := seedCase("expired")
		var expiredID int64
		require.NoError(t, pool.QueryRow(ctx, `
			INSERT INTO support_access
				(admin_leaflab_user_id, target_leaflab_user_id, reason, started_at)
			VALUES ($1, $2, 'expired', $3)
			RETURNING support_access_id`,
			admin, target, time.Now().Add(-2*time.Hour)).Scan(&expiredID))
		assertIgnored(t, admin, board, expiredID)
	})

	t.Run("ended", func(t *testing.T) {
		admin, target, board := seedCase("ended")
		access, err := repo.Create(ctx, admin, target, "ended")
		require.NoError(t, err)
		require.NoError(t, repo.End(ctx, access.SupportAccessID, admin))
		assertIgnored(t, admin, board, access.SupportAccessID)
	})

	t.Run("role lost", func(t *testing.T) {
		admin, target, board := seedCase("role-lost")
		access, err := repo.Create(ctx, admin, target, "role lost")
		require.NoError(t, err)
		require.NoError(t, repo.RevokeRole(ctx, admin, adminRole))
		assertIgnored(t, admin, board, access.SupportAccessID)
	})

	t.Run("ownership changed", func(t *testing.T) {
		admin, target, board := seedCase("ownership-changed")
		access, err := repo.Create(ctx, admin, target, "ownership changed")
		require.NoError(t, err)
		newOwner := seedLeafLabUser(t, pool, "support-inactive-new-owner")
		_, err = pool.Exec(ctx, `
			UPDATE board_owner_history SET valid_to = NOW()
			WHERE board_id = $1 AND valid_to IS NULL`, board)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `
			INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, full_history)
			VALUES ($1, $2, NOW(), TRUE)`, board, newOwner)
		require.NoError(t, err)
		assertIgnored(t, admin, board, access.SupportAccessID)
	})
}

func TestSupportAccessRule_NonWebCallersIgnored(t *testing.T) {
	supportAccessTestEnv(t)
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	t0 := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)

	admin := seedLeafLabUser(t, pool, "support-nonweb-admin")
	target := seedLeafLabUser(t, pool, "support-nonweb-target")
	board := seedBoard(t, pool, "support-nonweb-board")
	accessRuleSeedHistory(t, pool, board, target, t0, true)
	require.NoError(t, repo.GrantRole(ctx, admin, adminRole))
	access, err := repo.Create(ctx, admin, target, "non-web caller")
	require.NoError(t, err)

	control, err := repo.Access(supportAccessTestCtx(supportAccessTestWebClaims(), access.SupportAccessID),
		admin, Thing{Kind: ThingBoard, ID: board})
	require.NoError(t, err)
	assert.True(t, control.MaySee, "a human web sign-in is the control that gets the support view")

	cases := []struct {
		name   string
		web    string
		claims *grpcauth.Claims
		wrap   func(context.Context) context.Context
	}{
		{
			name: "other azp",
			web:  supportAccessTestWebClientID,
			claims: &grpcauth.Claims{
				Issuer: "https://issuer.test", Subject: "support-nonweb-admin", ClientID: "leaflab-mcp",
			},
		},
		{
			name: "grant client azp",
			web:  supportAccessTestWebClientID,
			claims: &grpcauth.Claims{
				Issuer: "https://issuer.test", Subject: "support-nonweb-admin", ClientID: supportAccessTestGrantClientID,
			},
		},
		{
			name: "api token",
			web:  supportAccessTestWebClientID,
			claims: &grpcauth.Claims{
				Issuer: apitoken.Issuer, Subject: "support-nonweb-admin", ClientID: supportAccessTestWebClientID,
			},
		},
		{
			name: "service account",
			web:  supportAccessTestWebClientID,
			claims: &grpcauth.Claims{
				Issuer: "https://issuer.test", Subject: "support-nonweb-admin",
				ClientID: supportAccessTestWebClientID, IsServiceAccount: true,
			},
		},
		{
			name: "no azp dev mode",
			web:  supportAccessTestWebClientID,
			claims: &grpcauth.Claims{
				Issuer: "https://issuer.test", Subject: "support-nonweb-admin",
			},
		},
		{
			name: "web client env unset",
			web:  "",
			claims: &grpcauth.Claims{
				Issuer: "https://issuer.test", Subject: "support-nonweb-admin",
				ClientID: supportAccessTestWebClientID,
			},
		},
		{
			name: "whagent claim caller",
			web:  supportAccessTestWebClientID,
			claims: &grpcauth.Claims{
				Issuer: "https://issuer.test", Subject: "support-nonweb-admin",
				ClientID: supportAccessTestWebClientID,
			},
			wrap: func(ctx context.Context) context.Context {
				return withClaimCaller(ctx, &whagent.Claim{})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GRPC_WEB_CLIENT_ID", tc.web)
			withMeta := supportAccessTestCtx(tc.claims, access.SupportAccessID)
			withoutMeta := supportAccessTestCtx(tc.claims, 0)
			if tc.wrap != nil {
				withMeta = tc.wrap(withMeta)
				withoutMeta = tc.wrap(withoutMeta)
			}
			ans, err := repo.Access(withMeta, admin, Thing{Kind: ThingBoard, ID: board})
			require.NoError(t, err)
			baseline, err := repo.Access(withoutMeta, admin, Thing{Kind: ThingBoard, ID: board})
			require.NoError(t, err)
			assert.Equal(t, baseline, ans)
			assert.False(t, ans.MaySee)
			assert.Equal(t, AccessNone, ans.Level)
			assert.Nil(t, ans.Grant)
		})
	}
}

func TestSupportAccessStore_RoundTrip(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	admin := seedLeafLabUser(t, pool, "support-store-admin")
	target := seedLeafLabUser(t, pool, "support-store-target")
	other := seedLeafLabUser(t, pool, "support-store-other")

	_, err := repo.Create(ctx, admin, target, "   ")
	assert.ErrorIs(t, err, ErrSupportAccessReasonRequired)

	access, err := repo.Create(ctx, admin, target, "  diagnose sensor  ")
	require.NoError(t, err)
	assert.NotZero(t, access.SupportAccessID)
	assert.Equal(t, admin, access.AdminUserID)
	assert.Equal(t, target, access.TargetUserID)
	assert.Equal(t, "diagnose sensor", access.Reason)
	assert.Nil(t, access.EndedAt)
	assert.Equal(t, 60*time.Minute, access.ExpiresAt.Sub(access.StartedAt))

	got, found, err := repo.Get(ctx, access.SupportAccessID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, access, got)

	active, found, err := repo.Active(ctx, admin, access.StartedAt.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, access.SupportAccessID, active.SupportAccessID)
	_, found, err = repo.Active(ctx, admin, access.ExpiresAt)
	require.NoError(t, err)
	assert.False(t, found, "expiry instant is no longer active")

	assert.ErrorIs(t, repo.End(ctx, access.SupportAccessID, other), ErrSupportAccessNotFound)
	require.NoError(t, repo.End(ctx, access.SupportAccessID, admin))
	ended, found, err := repo.Get(ctx, access.SupportAccessID)
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, ended.EndedAt)
	_, found, err = repo.Active(ctx, admin, access.StartedAt.Add(time.Minute))
	require.NoError(t, err)
	assert.False(t, found)
	assert.ErrorIs(t, repo.End(ctx, access.SupportAccessID, admin), ErrSupportAccessNotFound)

	assert.Error(t, repo.RecordView(ctx, access.SupportAccessID, SupportViewKind("unknown"), 1, "bad"))
	require.NoError(t, repo.RecordView(ctx, access.SupportAccessID, SupportViewBoard, 10, "First Name"))
	require.NoError(t, repo.RecordView(ctx, access.SupportAccessID, SupportViewBoard, 10, "Renamed Board"))
	require.NoError(t, repo.RecordView(ctx, access.SupportAccessID, SupportViewSensor, 20, "Temperature"))

	second, err := repo.Create(ctx, admin, target, "follow-up")
	require.NoError(t, err)
	require.NoError(t, repo.RecordView(ctx, second.SupportAccessID, SupportViewLocation, 30, "Shed"))

	trail, err := repo.ListTrail(ctx, target)
	require.NoError(t, err)
	require.Len(t, trail, 2)
	assert.Equal(t, second.SupportAccessID, trail[0].Access.SupportAccessID, "trail is newest first")
	require.Len(t, trail[0].Views, 1)
	assert.Equal(t, SupportAccessView{
		Kind: SupportViewLocation, ItemID: 30, Name: "Shed", ViewedAt: trail[0].Views[0].ViewedAt,
	}, trail[0].Views[0])
	assert.Equal(t, access.SupportAccessID, trail[1].Access.SupportAccessID)
	require.Len(t, trail[1].Views, 2)
	assert.Equal(t, SupportViewBoard, trail[1].Views[0].Kind)
	assert.Equal(t, "First Name", trail[1].Views[0].Name, "repeat view keeps the name from the first view")
	assert.Equal(t, SupportViewSensor, trail[1].Views[1].Kind)

	otherTrail, err := repo.ListTrail(ctx, other)
	require.NoError(t, err)
	assert.Empty(t, otherTrail)

	_, found, err = repo.LastOpened(ctx, target)
	require.NoError(t, err)
	assert.False(t, found)
	firstOpen := time.Date(2026, 4, 2, 8, 0, 0, 0, time.UTC)
	require.NoError(t, repo.MarkOpened(ctx, target, firstOpen))
	openedAt, found, err := repo.LastOpened(ctx, target)
	require.NoError(t, err)
	require.True(t, found)
	assert.True(t, openedAt.Equal(firstOpen))
	secondOpen := firstOpen.Add(time.Hour)
	require.NoError(t, repo.MarkOpened(ctx, target, secondOpen))
	openedAt, found, err = repo.LastOpened(ctx, target)
	require.NoError(t, err)
	require.True(t, found)
	assert.True(t, openedAt.Equal(secondOpen))
}
