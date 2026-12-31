//go:build integration

package main

// Two-owner cases for the "board-write" access group: changes to a board's
// config, sensors and placement, and to locations. Expectations follow the
// access inventory (NFR 7b8eb3b6).

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func init() {
	twoOwnerCases["PushDeviceConfig"] = twoOwnerBoardWritePushDeviceConfig
	twoOwnerCases["AddSensorChip"] = twoOwnerBoardWriteAddSensorChip
	twoOwnerCases["RewireChip"] = twoOwnerBoardWriteRewireChip
	twoOwnerCases["RenameSensor"] = twoOwnerBoardWriteRenameSensor
	twoOwnerCases["RetireSensor"] = twoOwnerBoardWriteRetireSensor
	twoOwnerCases["RenameBoard"] = twoOwnerBoardWriteRenameBoard
	twoOwnerCases["PlaceSensor"] = twoOwnerBoardWritePlaceSensor
	twoOwnerCases["SetBoardRegion"] = twoOwnerBoardWriteSetBoardRegion
	twoOwnerCases["CreateRegion"] = twoOwnerBoardWriteCreateRegion
	twoOwnerCases["RenameRegion"] = twoOwnerBoardWriteRenameRegion
	twoOwnerCases["ReparentRegion"] = twoOwnerBoardWriteReparentRegion
}

// twoOwnerBoardWriteTry is one caller expected to be refused with code.
type twoOwnerBoardWriteTry struct {
	who  string
	c    twoOwnerCaller
	code codes.Code
}

// twoOwnerBoardWriteBoardTries are the callers refused on a board owned by ownerA.
// The read-only token, the agent credential and the grant sign-in never write.
func twoOwnerBoardWriteBoardTries(f *twoOwnerFixture) []twoOwnerBoardWriteTry {
	return []twoOwnerBoardWriteTry{
		{"ownerB", f.ownerB, codes.PermissionDenied},
		{"admin", f.admin, codes.PermissionDenied},
		{"noRow", f.noRow, codes.PermissionDenied},
		{"grantA", f.grantA, codes.PermissionDenied},
		{"tokenRead", f.tokenReadA, codes.PermissionDenied},
		{"agentA", f.agentA, codes.PermissionDenied},
	}
}

// twoOwnerBoardWriteRegionTries are the callers refused on a location owned by
// ownerA. Another user's location is NotFound, even for an admin.
func twoOwnerBoardWriteRegionTries(f *twoOwnerFixture) []twoOwnerBoardWriteTry {
	return []twoOwnerBoardWriteTry{
		{"ownerB", f.ownerB, codes.NotFound},
		{"admin", f.admin, codes.NotFound},
		{"noRow", f.noRow, codes.PermissionDenied},
		{"grantA", f.grantA, codes.PermissionDenied},
		{"tokenRead", f.tokenReadA, codes.PermissionDenied},
		{"agentA", f.agentA, codes.PermissionDenied},
	}
}

// twoOwnerBoardWriteState is what a refused write must leave untouched.
type twoOwnerBoardWriteState struct {
	db   map[string]string
	sent credentialScopeEffects
}

func twoOwnerBoardWriteSnapshot(t *testing.T, f *twoOwnerFixture) twoOwnerBoardWriteState {
	t.Helper()
	return twoOwnerBoardWriteState{db: credentialScopeSnapshot(t, f.pool), sent: *f.effects}
}

// twoOwnerBoardWriteRefused sends call as c and requires code, with no change
// to the database and nothing published or presigned.
func twoOwnerBoardWriteRefused(t *testing.T, f *twoOwnerFixture, who string, c twoOwnerCaller,
	code codes.Code, call func(context.Context) error) {
	t.Helper()
	before := twoOwnerBoardWriteSnapshot(t, f)
	err := call(f.as(c))
	require.Equalf(t, code, status.Code(err), "%s: %v", who, err)
	after := twoOwnerBoardWriteSnapshot(t, f)
	require.Equalf(t, before.db, after.db, "%s changed the database on refusal", who)
	require.Equalf(t, before.sent, after.sent, "%s published or presigned on refusal", who)
}

// twoOwnerBoardWriteRefuseAll applies twoOwnerBoardWriteRefused to every try.
func twoOwnerBoardWriteRefuseAll(t *testing.T, f *twoOwnerFixture, tries []twoOwnerBoardWriteTry,
	call func(context.Context) error) {
	t.Helper()
	for _, try := range tries {
		twoOwnerBoardWriteRefused(t, f, try.who, try.c, try.code, call)
	}
}

// twoOwnerBoardWriteAllowed sends call as c and requires that it changed the
// database or published something.
func twoOwnerBoardWriteAllowed(t *testing.T, f *twoOwnerFixture, who string, c twoOwnerCaller,
	call func(context.Context) error) {
	t.Helper()
	before := twoOwnerBoardWriteSnapshot(t, f)
	require.NoErrorf(t, call(f.as(c)), "%s", who)
	after := twoOwnerBoardWriteSnapshot(t, f)
	changed := before.sent != after.sent || !assert.ObjectsAreEqual(before.db, after.db)
	require.Truef(t, changed, "%s: allowed write had no effect", who)
}

// twoOwnerBoardWriteCrossRefused requires ownerA, signed in and by token, to be
// refused with code on another owner's item.
func twoOwnerBoardWriteCrossRefused(t *testing.T, f *twoOwnerFixture, code codes.Code,
	call func(context.Context) error) {
	t.Helper()
	twoOwnerBoardWriteRefused(t, f, "ownerA on ownerB's item", f.ownerA, code, call)
	twoOwnerBoardWriteRefused(t, f, "tokenChange on ownerB's item", f.tokenChangeA, code, call)
}

// twoOwnerBoardWriteCatalog seeds a BH1750 chip measuring illuminance, at
// 0x23 (default) and 0x5c.
func twoOwnerBoardWriteCatalog(t *testing.T, f *twoOwnerFixture) {
	t.Helper()
	seedSensorType(t, f.pool, "illuminance")
	_, err := f.pool.Exec(f.ctx, `INSERT INTO sensor_chip (name) VALUES ('BH1750') ON CONFLICT (name) DO NOTHING`)
	require.NoError(t, err)
	_, err = f.pool.Exec(f.ctx, `INSERT INTO sensor_chip_type (sensor_chip_id, sensor_type_id)
		SELECT c.sensor_chip_id, st.sensor_type_id FROM sensor_chip c, sensor_type st
		WHERE c.name = 'BH1750' AND st.name = 'illuminance' ON CONFLICT DO NOTHING`)
	require.NoError(t, err)
	_, err = f.pool.Exec(f.ctx, `INSERT INTO sensor_chip_address (sensor_chip_id, i2c_address, is_default)
		SELECT c.sensor_chip_id, v.a, v.d FROM sensor_chip c, (VALUES (35, TRUE), (92, FALSE)) AS v(a, d)
		WHERE c.name = 'BH1750' ON CONFLICT DO NOTHING`)
	require.NoError(t, err)
}

// twoOwnerBoardWriteChipSensor seeds a sensor on boardID wired to the BH1750 at address.
func twoOwnerBoardWriteChipSensor(t *testing.T, f *twoOwnerFixture, boardID int64, name string, address int) int64 {
	t.Helper()
	id := seedSensor(t, f.pool, boardID, seedSensorType(t, f.pool, "illuminance"), name)
	_, err := f.pool.Exec(f.ctx, `UPDATE sensor SET i2c_address = $2,
		sensor_chip_id = (SELECT sensor_chip_id FROM sensor_chip WHERE name = 'BH1750') WHERE sensor_id = $1`,
		id, address)
	require.NoError(t, err)
	seedReading(t, f.pool, id, time.Now().Add(-time.Hour), true)
	return id
}

func twoOwnerBoardWritePushDeviceConfig(t *testing.T, f *twoOwnerFixture) {
	push := func(device string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.PushDeviceConfig(ctx, &pb.PushDeviceConfigRequest{DeviceId: device})
			return err
		}
	}
	const deviceA, deviceB = "two-owner-a-board", "two-owner-b-board"

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), push(deviceA))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, push(deviceB))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, push(deviceA))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, push(deviceA))
}

func twoOwnerBoardWriteAddSensorChip(t *testing.T, f *twoOwnerFixture) {
	twoOwnerBoardWriteCatalog(t, f)
	add := func(boardID int64, name string, address uint32) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.AddSensorChip(ctx, &pb.AddSensorChipRequest{
				BoardId:    boardID,
				ChipType:   configpb.ChipType_CHIP_TYPE_BH1750,
				I2CAddress: address,
				Sensors: []*pb.ChipSensorName{{
					Name:       name,
					SensorType: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE,
				}},
			})
			return err
		}
	}

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), add(f.boardA, "lux-refused", 35))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, add(f.boardB, "lux-other", 35))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, add(f.boardA, "lux-a", 35))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, add(f.boardA, "lux-b", 92))
}

func twoOwnerBoardWriteRewireChip(t *testing.T, f *twoOwnerFixture) {
	twoOwnerBoardWriteCatalog(t, f)
	chip := twoOwnerBoardWriteChipSensor(t, f, f.boardA, "lux-chip", 35)
	rewire := func(sensorID int64, address uint32) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.RewireChip(ctx, &pb.RewireChipRequest{SensorId: sensorID, I2CAddress: address})
			return err
		}
	}

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), rewire(chip, 92))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, rewire(f.sensorB, 92))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, rewire(chip, 92))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, rewire(chip, 35))
}

func twoOwnerBoardWriteRenameSensor(t *testing.T, f *twoOwnerFixture) {
	rename := func(sensorID int64, name string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.RenameSensor(ctx, &pb.RenameSensorRequest{SensorId: sensorID, Name: name})
			return err
		}
	}
	sensorA2 := seedSensor(t, f.pool, f.boardA, seedSensorType(t, f.pool, "temperature"), "a-probe-2")

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), rename(f.sensorA, "a-hijacked"))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, rename(f.sensorB, "b-renamed-by-a"))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, rename(f.sensorA, "a-probe-owner"))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, rename(sensorA2, "a-probe-token"))
}

func twoOwnerBoardWriteRetireSensor(t *testing.T, f *twoOwnerFixture) {
	retire := func(sensorID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.RetireSensor(ctx, &pb.RetireSensorRequest{SensorId: sensorID})
			return err
		}
	}
	sensorA2 := seedSensor(t, f.pool, f.boardA, seedSensorType(t, f.pool, "temperature"), "a-probe-2")

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), retire(f.sensorA))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, retire(f.sensorB))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, retire(f.sensorA))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, retire(sensorA2))
}

func twoOwnerBoardWriteRenameBoard(t *testing.T, f *twoOwnerFixture) {
	rename := func(boardID int64, name string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: boardID, Name: name})
			return err
		}
	}

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), rename(f.boardA, "two-owner-hijacked"))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, rename(f.boardB, "two-owner-b-by-a"))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, rename(f.boardA, "two-owner-a-renamed"))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, rename(f.boardA, "two-owner-a-token"))
}

func twoOwnerBoardWritePlaceSensor(t *testing.T, f *twoOwnerFixture) {
	place := func(sensorID, regionID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.PlaceSensor(ctx, &pb.PlaceSensorRequest{SensorId: sensorID, RegionId: regionID})
			return err
		}
	}
	sensorA2 := seedSensor(t, f.pool, f.boardA, seedSensorType(t, f.pool, "temperature"), "a-probe-2")

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), place(f.sensorA, f.regionA))
	// Another owner's location is NotFound, and the board check runs first.
	twoOwnerBoardWriteRefused(t, f, "ownerA into ownerB's location", f.ownerA, codes.NotFound,
		place(f.sensorA, f.regionB))
	twoOwnerBoardWriteRefused(t, f, "tokenChange into ownerB's location", f.tokenChangeA, codes.NotFound,
		place(sensorA2, f.regionB))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, place(f.sensorB, f.regionA))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, place(f.sensorA, f.regionA))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, place(sensorA2, f.regionA))
}

func twoOwnerBoardWriteSetBoardRegion(t *testing.T, f *twoOwnerFixture) {
	setRegion := func(boardID int64, regionID *int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: boardID, RegionId: regionID})
			return err
		}
	}
	regionA, regionB := f.regionA, f.regionB

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteBoardTries(f), setRegion(f.boardA, &regionA))
	twoOwnerBoardWriteRefused(t, f, "ownerA into ownerB's location", f.ownerA, codes.NotFound,
		setRegion(f.boardA, &regionB))
	twoOwnerBoardWriteCrossRefused(t, f, codes.PermissionDenied, setRegion(f.boardB, &regionA))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, setRegion(f.boardA, &regionA))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, setRegion(f.boardA, nil))
}

func twoOwnerBoardWriteCreateRegion(t *testing.T, f *twoOwnerFixture) {
	create := func(parentID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.CreateRegion(ctx, &pb.CreateRegionRequest{Name: "two-owner-new", ParentRegionId: parentID})
			return err
		}
	}

	// Anyone signed in with a user row may create a top-level location.
	twoOwnerBoardWriteRefused(t, f, "noRow", f.noRow, codes.PermissionDenied, create(0))
	twoOwnerBoardWriteRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, create(0))
	twoOwnerBoardWriteRefused(t, f, "tokenRead", f.tokenReadA, codes.PermissionDenied, create(0))
	twoOwnerBoardWriteRefused(t, f, "agentA", f.agentA, codes.PermissionDenied, create(0))
	twoOwnerBoardWriteAllowed(t, f, "ownerB top-level", f.ownerB, create(0))
	twoOwnerBoardWriteAllowed(t, f, "admin top-level", f.admin, create(0))

	// Under another owner's location is NotFound, the same as an unknown id.
	twoOwnerBoardWriteRefused(t, f, "ownerB under ownerA's location", f.ownerB, codes.NotFound, create(f.regionA))
	twoOwnerBoardWriteRefused(t, f, "admin under ownerA's location", f.admin, codes.NotFound, create(f.regionA))
	twoOwnerBoardWriteRefused(t, f, "ownerA under ownerB's location", f.ownerA, codes.NotFound, create(f.regionB))
	twoOwnerBoardWriteRefused(t, f, "tokenChange under ownerB's location", f.tokenChangeA, codes.NotFound,
		create(f.regionB))
	twoOwnerBoardWriteAllowed(t, f, "ownerA under own location", f.ownerA, create(f.regionA))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange under own location", f.tokenChangeA, create(f.regionA))
}

func twoOwnerBoardWriteRenameRegion(t *testing.T, f *twoOwnerFixture) {
	rename := func(regionID int64, name string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.RenameRegion(ctx, &pb.RenameRegionRequest{RegionId: regionID, Name: name})
			return err
		}
	}

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteRegionTries(f), rename(f.regionA, "two-owner-hijacked"))
	twoOwnerBoardWriteCrossRefused(t, f, codes.NotFound, rename(f.regionB, "two-owner-b-by-a"))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, rename(f.regionA, "two-owner-a-room-renamed"))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, rename(f.regionA, "two-owner-a-room-token"))
}

func twoOwnerBoardWriteReparentRegion(t *testing.T, f *twoOwnerFixture) {
	reparent := func(regionID, parentID int64) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.ReparentRegion(ctx, &pb.ReparentRegionRequest{RegionId: regionID, ParentRegionId: parentID})
			return err
		}
	}
	parentA, err := f.repo.CreateRegion(f.ctx, "two-owner-a-parent", nil, f.ownerAID)
	require.NoError(t, err)

	twoOwnerBoardWriteRefuseAll(t, f, twoOwnerBoardWriteRegionTries(f), reparent(f.regionA, parentA))
	// Moving a location under another owner's location is NotFound.
	twoOwnerBoardWriteRefused(t, f, "ownerA under ownerB's location", f.ownerA, codes.NotFound,
		reparent(f.regionA, f.regionB))
	twoOwnerBoardWriteRefused(t, f, "tokenChange under ownerB's location", f.tokenChangeA, codes.NotFound,
		reparent(f.regionA, f.regionB))
	twoOwnerBoardWriteCrossRefused(t, f, codes.NotFound, reparent(f.regionB, parentA))
	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, reparent(f.regionA, parentA))
	twoOwnerBoardWriteAllowed(t, f, "tokenChange", f.tokenChangeA, reparent(f.regionA, 0))
}
