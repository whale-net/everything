package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/csv"
	"errors"
	"io"
	"log/slog"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// Satisfy exportStore on *fakeRepository so existing tests compile unchanged.
func (f *fakeRepository) RecordExportAudit(context.Context, ExportAuditEntry) error { return nil }
func (f *fakeRepository) StreamExportReadings(context.Context, exportQueryParams, func(ExportRow) error) error {
	return nil
}

// ---------------------------------------------------------------------------
// Test fakes
// ---------------------------------------------------------------------------

type exportFakeRepo struct {
	*queryFakeRepo
	mu         sync.Mutex
	audits     []ExportAuditEntry
	rows       []ExportRow
	streamErr  error
	streamFn   func(ctx context.Context, params exportQueryParams, emit func(ExportRow) error) error
	lastParams exportQueryParams
}

// newExportFakeRepo gives user 1 (sub "user-sub-1") board 10, sensor 1 and region 100;
// board 10 and region 100 have no other owner, so user 1 sees everything the fixture holds.
func newExportFakeRepo() *exportFakeRepo {
	base := newFakeRepository()
	base.users = map[string]int64{"user-sub-1": 1, "user-sub-2": 2, "user-sub-3": 3}
	return &exportFakeRepo{
		queryFakeRepo: &queryFakeRepo{
			fakeRepository: base,
			sensors: map[int64]querySensor{
				1: {SensorID: 1, BoardID: 10, BoardName: "bench-board", Name: "Temp A", SensorType: "temperature", Unit: "C"},
			},
			knownRegions: map[int64]struct{}{100: {}},
			knownBoards:  map[int64]struct{}{10: {}},
			knownTypes:   map[string]struct{}{"temperature": {}},
			regionRows:   map[int64]ownedRegionRow{100: {RegionID: 100, Name: "Greenhouse"}},
		},
	}
}

func (e *exportFakeRepo) RecordExportAudit(_ context.Context, entry ExportAuditEntry) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.audits = append(e.audits, entry)
	return nil
}

func (e *exportFakeRepo) auditEntries() []ExportAuditEntry {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]ExportAuditEntry, len(e.audits))
	copy(out, e.audits)
	return out
}

func (e *exportFakeRepo) StreamExportReadings(ctx context.Context, params exportQueryParams, emit func(ExportRow) error) error {
	e.mu.Lock()
	e.lastParams = params
	fn := e.streamFn
	err := e.streamErr
	rows := append([]ExportRow(nil), e.rows...)
	e.mu.Unlock()

	if fn != nil {
		return fn(ctx, params, emit)
	}
	for _, r := range rows {
		if r.RecordedAt.Before(params.From) || !r.RecordedAt.Before(params.To) {
			continue
		}
		if !exportFakeRowVisible(params, r) {
			continue
		}
		if err := emit(r); err != nil {
			return err
		}
	}
	return err
}

type fakeExportStream struct {
	grpc.ServerStream
	ctx     context.Context
	mu      sync.Mutex
	chunks  []*pb.ExportReadingsChunk
	sendErr error
	sendAt  int
}

func newFakeExportStream(ctx context.Context) *fakeExportStream {
	return &fakeExportStream{ctx: ctx}
}

func (s *fakeExportStream) Context() context.Context { return s.ctx }

func (s *fakeExportStream) Send(chunk *pb.ExportReadingsChunk) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sendErr != nil && len(s.chunks) >= s.sendAt {
		return s.sendErr
	}
	s.chunks = append(s.chunks, proto.Clone(chunk).(*pb.ExportReadingsChunk))
	return nil
}

func (s *fakeExportStream) payloadBytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	var buf bytes.Buffer
	for _, c := range s.chunks {
		buf.Write(c.Payload)
	}
	return buf.Bytes()
}

func (s *fakeExportStream) totalRowCount() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var total int64
	for _, c := range s.chunks {
		total += c.RowCount
	}
	return total
}

func newExportTestServer(repo *exportFakeRepo, now time.Time) *LeafLabAPIServer {
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.now = func() time.Time { return now }
	return srv
}

func exportAuthCtx(sub string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:  "https://issuer.example",
		Subject: sub,
	})
}

func sampleExportRows(base time.Time) []ExportRow {
	return []ExportRow{
		{
			RecordedAt:        base.Add(1 * time.Minute),
			Value:             21.5,
			Unit:              "C",
			SensorType:        "temperature",
			SensorID:          1,
			SensorName:        "Temp A",
			BoardID:           10,
			BoardName:         "bench-board",
			LocationPath:      "Lab / Shelf 1",
			PlacementInferred: false,
			OwnerDisplayName:  "Alice Gardener",
			IsInvalid:         false,
		},
		{
			RecordedAt:        base.Add(2 * time.Minute),
			Value:             -999.0,
			Unit:              "C",
			SensorType:        "temperature",
			SensorID:          1,
			SensorName:        "Temp A",
			BoardID:           10,
			BoardName:         "bench-board",
			LocationPath:      "Lab / Shelf 1",
			PlacementInferred: true,
			OwnerDisplayName:  "Alice Gardener",
			IsInvalid:         true,
		},
	}
}

// ---------------------------------------------------------------------------
// Minimal Thrift Compact Protocol decoder for verifying Parquet output
// ---------------------------------------------------------------------------

type thriftCompactReader struct {
	data    []byte
	pos     int
	lastID  int16
	idStack []int16
}

func (r *thriftCompactReader) readByte() (byte, error) {
	if r.pos >= len(r.data) {
		return 0, io.ErrUnexpectedEOF
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *thriftCompactReader) readUvarint() (uint64, error) {
	u, n := binary.Uvarint(r.data[r.pos:])
	if n <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	r.pos += n
	return u, nil
}

func (r *thriftCompactReader) readZigZag32() (int32, error) {
	u, err := r.readUvarint()
	if err != nil {
		return 0, err
	}
	v := uint32(u)
	return int32((v >> 1) ^ -(v & 1)), nil
}

func (r *thriftCompactReader) readZigZag64() (int64, error) {
	u, err := r.readUvarint()
	if err != nil {
		return 0, err
	}
	return int64((u >> 1) ^ -(u & 1)), nil
}

func (r *thriftCompactReader) readString() (string, error) {
	n, err := r.readUvarint()
	if err != nil {
		return "", err
	}
	if r.pos+int(n) > len(r.data) {
		return "", io.ErrUnexpectedEOF
	}
	s := string(r.data[r.pos : r.pos+int(n)])
	r.pos += int(n)
	return s, nil
}

func (r *thriftCompactReader) pushStruct() {
	r.idStack = append(r.idStack, r.lastID)
	r.lastID = 0
}

func (r *thriftCompactReader) popStruct() {
	if len(r.idStack) > 0 {
		r.lastID = r.idStack[len(r.idStack)-1]
		r.idStack = r.idStack[:len(r.idStack)-1]
	} else {
		r.lastID = 0
	}
}

func (r *thriftCompactReader) readFieldHeader() (fieldID int16, fieldType byte, stop bool, err error) {
	b, err := r.readByte()
	if err != nil {
		return 0, 0, false, err
	}
	if b == tcStop {
		r.popStruct()
		return 0, 0, true, nil
	}
	fieldType = b & 0x0F
	delta := int16((b >> 4) & 0x0F)
	if delta == 0 {
		zz, err := r.readZigZag32()
		if err != nil {
			return 0, 0, false, err
		}
		fieldID = int16(zz)
	} else {
		fieldID = r.lastID + delta
	}
	r.lastID = fieldID
	return fieldID, fieldType, false, nil
}

func (r *thriftCompactReader) readListHeader() (elemType byte, count int, err error) {
	b, err := r.readByte()
	if err != nil {
		return 0, 0, err
	}
	elemType = b & 0x0F
	sz := int((b >> 4) & 0x0F)
	if sz == 0x0F {
		u, err := r.readUvarint()
		if err != nil {
			return 0, 0, err
		}
		sz = int(u)
	}
	return elemType, sz, nil
}

func (r *thriftCompactReader) skipValue(fieldType byte) error {
	switch fieldType {
	case tcBoolTrue, tcBoolFalse:
		return nil
	case tcI32, tcI64:
		_, err := r.readUvarint()
		return err
	case tcBinary:
		_, err := r.readString()
		return err
	case tcList:
		et, cnt, err := r.readListHeader()
		if err != nil {
			return err
		}
		for i := 0; i < cnt; i++ {
			if err := r.skipValue(et); err != nil {
				return err
			}
		}
		return nil
	case tcStruct:
		r.pushStruct()
		for {
			_, ft, stop, err := r.readFieldHeader()
			if err != nil {
				return err
			}
			if stop {
				return nil
			}
			if err := r.skipValue(ft); err != nil {
				return err
			}
		}
	default:
		return errors.New("unsupported thrift compact type")
	}
}

type decodedParquetSchema struct {
	name             string
	physicalType     int32
	hasType          bool
	numChildren      int32
	convertedType    int32
	hasConvertedType bool
	isUTCTimestampNs bool
}

type decodedParquetColumnChunk struct {
	name           string
	physicalType   int32
	fileOffset     int64
	dataPageOffset int64
	numValues      int64
}

type decodedParquetRowGroup struct {
	numRows int64
	columns []decodedParquetColumnChunk
}

type decodedParquetFile struct {
	version   int32
	numRows   int64
	createdBy string
	schema    []decodedParquetSchema
	rowGroups []decodedParquetRowGroup
	raw       []byte
}

func decodeParquetFile(t *testing.T, data []byte) decodedParquetFile {
	t.Helper()
	require.GreaterOrEqual(t, len(data), 12)
	require.Equal(t, "PAR1", string(data[:4]))
	require.Equal(t, "PAR1", string(data[len(data)-4:]))

	footerLen := int(binary.LittleEndian.Uint32(data[len(data)-8 : len(data)-4]))
	footerStart := len(data) - 8 - footerLen
	require.GreaterOrEqual(t, footerStart, 4)

	r := &thriftCompactReader{data: data[footerStart : len(data)-8]}
	var out decodedParquetFile
	out.raw = data

	r.pushStruct()
	for {
		id, ft, stop, err := r.readFieldHeader()
		require.NoError(t, err)
		if stop {
			break
		}
		switch id {
		case 1: // version
			v, err := r.readZigZag32()
			require.NoError(t, err)
			out.version = v
		case 2: // schema
			_, cnt, err := r.readListHeader()
			require.NoError(t, err)
			for i := 0; i < cnt; i++ {
				var se decodedParquetSchema
				r.pushStruct()
				for {
					sid, sft, sstop, err := r.readFieldHeader()
					require.NoError(t, err)
					if sstop {
						break
					}
					switch sid {
					case 1:
						se.physicalType, err = r.readZigZag32()
						require.NoError(t, err)
						se.hasType = true
					case 4:
						se.name, err = r.readString()
						require.NoError(t, err)
					case 5:
						se.numChildren, err = r.readZigZag32()
						require.NoError(t, err)
					case 6:
						se.convertedType, err = r.readZigZag32()
						require.NoError(t, err)
						se.hasConvertedType = true
					case 10: // logicalType
						r.pushStruct()
						for {
							lid, lft, lstop, err := r.readFieldHeader()
							require.NoError(t, err)
							if lstop {
								break
							}
							if lid == 8 { // TIMESTAMP
								var utc bool
								var nanos bool
								r.pushStruct()
								for {
									tid, tft, tstop, err := r.readFieldHeader()
									require.NoError(t, err)
									if tstop {
										break
									}
									switch tid {
									case 1:
										utc = tft == tcBoolTrue
									case 2: // unit
										r.pushStruct()
										for {
											uid, uft, ustop, err := r.readFieldHeader()
											require.NoError(t, err)
											if ustop {
												break
											}
											if uid == 3 {
												nanos = true
											}
											require.NoError(t, r.skipValue(uft))
										}
									default:
										require.NoError(t, r.skipValue(tft))
									}
								}
								se.isUTCTimestampNs = utc && nanos
							} else {
								require.NoError(t, r.skipValue(lft))
							}
						}
					default:
						require.NoError(t, r.skipValue(sft))
					}
				}
				out.schema = append(out.schema, se)
			}
		case 3: // num_rows
			v, err := r.readZigZag64()
			require.NoError(t, err)
			out.numRows = v
		case 4: // row_groups
			_, rgCnt, err := r.readListHeader()
			require.NoError(t, err)
			for i := 0; i < rgCnt; i++ {
				var rg decodedParquetRowGroup
				r.pushStruct()
				for {
					rid, rft, rstop, err := r.readFieldHeader()
					require.NoError(t, err)
					if rstop {
						break
					}
					switch rid {
					case 1: // columns
						_, ccCnt, err := r.readListHeader()
						require.NoError(t, err)
						for j := 0; j < ccCnt; j++ {
							var cc decodedParquetColumnChunk
							r.pushStruct()
							for {
								cid, cft, cstop, err := r.readFieldHeader()
								require.NoError(t, err)
								if cstop {
									break
								}
								switch cid {
								case 2:
									cc.fileOffset, err = r.readZigZag64()
									require.NoError(t, err)
								case 3: // meta_data
									r.pushStruct()
									for {
										mid, mft, mstop, err := r.readFieldHeader()
										require.NoError(t, err)
										if mstop {
											break
										}
										switch mid {
										case 1:
											cc.physicalType, err = r.readZigZag32()
											require.NoError(t, err)
										case 3:
											_, pCnt, err := r.readListHeader()
											require.NoError(t, err)
											require.Equal(t, 1, pCnt)
											cc.name, err = r.readString()
											require.NoError(t, err)
										case 5:
											cc.numValues, err = r.readZigZag64()
											require.NoError(t, err)
										case 9:
											cc.dataPageOffset, err = r.readZigZag64()
											require.NoError(t, err)
										default:
											require.NoError(t, r.skipValue(mft))
										}
									}
								default:
									require.NoError(t, r.skipValue(cft))
								}
							}
							rg.columns = append(rg.columns, cc)
						}
					case 3:
						rg.numRows, err = r.readZigZag64()
						require.NoError(t, err)
					default:
						require.NoError(t, r.skipValue(rft))
					}
				}
				out.rowGroups = append(out.rowGroups, rg)
			}
		case 6:
			out.createdBy, err = r.readString()
			require.NoError(t, err)
		default:
			require.NoError(t, r.skipValue(ft))
		}
	}
	return out
}

func readPagePayload(t *testing.T, raw []byte, offset int64) (numValues int32, payload []byte) {
	t.Helper()
	r := &thriftCompactReader{data: raw[offset:]}
	var compSize int32
	r.pushStruct()
	for {
		id, ft, stop, err := r.readFieldHeader()
		require.NoError(t, err)
		if stop {
			break
		}
		switch id {
		case 3:
			compSize, err = r.readZigZag32()
			require.NoError(t, err)
		case 5: // data_page_header
			r.pushStruct()
			for {
				did, dft, dstop, err := r.readFieldHeader()
				require.NoError(t, err)
				if dstop {
					break
				}
				if did == 1 {
					numValues, err = r.readZigZag32()
					require.NoError(t, err)
				} else {
					require.NoError(t, r.skipValue(dft))
				}
			}
		default:
			require.NoError(t, r.skipValue(ft))
		}
	}
	start := int(offset) + r.pos
	return numValues, raw[start : start+int(compSize)]
}

// ---------------------------------------------------------------------------
// Auth & classification tests
// ---------------------------------------------------------------------------

func TestExportReadings_AuthClassification(t *testing.T) {
	const fullMethod = "/leaflab.api.v1.LeafLabAPI/ExportReadings"
	assert.Equal(t, accessRead, methodAccess[fullMethod])
	assert.False(t, isWriteMethod(fullMethod))
	assert.True(t, authenticatedMethods[fullMethod])
	assert.False(t, apiTokenMethods[fullMethod])

	// Opaque API tokens must be rejected on ExportReadings streaming RPC.
	interceptor := selectiveStreamInterceptor(
		func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
			return handler(srv, ss)
		},
		nil,
		"write-client-only",
	)
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer llk_deadbeef"))
	err := interceptor(nil, &fakeServerStream{ctx: ctx}, &grpc.StreamServerInfo{FullMethod: fullMethod}, func(interface{}, grpc.ServerStream) error {
		t.Fatal("handler must not run for opaque API token on streaming RPC")
		return nil
	})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

// ---------------------------------------------------------------------------
// Validation & snapshot tests
// ---------------------------------------------------------------------------

func TestExportReadings_ValidationRefusals(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	from := timestamppb.New(now.Add(-time.Hour))
	to := timestamppb.New(now)
	validFilter := &pb.ReadingFilter{SensorIds: []int64{1}}

	cases := []struct {
		name string
		req  *pb.ExportReadingsRequest
		code codes.Code
	}{
		{"nil request", nil, codes.InvalidArgument},
		{"missing format", &pb.ExportReadingsRequest{Filter: validFilter, From: from, To: to}, codes.InvalidArgument},
		{"unknown format", &pb.ExportReadingsRequest{Filter: validFilter, From: from, To: to, Format: pb.ExportFormat(99)}, codes.InvalidArgument},
		{"missing time range", &pb.ExportReadingsRequest{Filter: validFilter, Format: pb.ExportFormat_EXPORT_FORMAT_CSV}, codes.InvalidArgument},
		{"period with bounds", &pb.ExportReadingsRequest{Filter: validFilter, From: from, To: to, Period: pb.CalendarPeriod_CALENDAR_PERIOD_TODAY, Format: pb.ExportFormat_EXPORT_FORMAT_CSV}, codes.InvalidArgument},
		{"to before from", &pb.ExportReadingsRequest{Filter: validFilter, From: to, To: from, Format: pb.ExportFormat_EXPORT_FORMAT_CSV}, codes.InvalidArgument},
		{"empty filter", &pb.ExportReadingsRequest{From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV}, codes.InvalidArgument},
		{"invalid time zone", &pb.ExportReadingsRequest{Filter: validFilter, From: from, To: to, TimeZone: "Mars/Olympus", Format: pb.ExportFormat_EXPORT_FORMAT_CSV}, codes.InvalidArgument},
		{"future from clamped past end", &pb.ExportReadingsRequest{Filter: validFilter, From: timestamppb.New(now.Add(time.Minute)), To: timestamppb.New(now.Add(time.Hour)), Format: pb.ExportFormat_EXPORT_FORMAT_CSV}, codes.InvalidArgument},
		{"unknown sensor id", &pb.ExportReadingsRequest{Filter: &pb.ReadingFilter{SensorIds: []int64{999}}, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV}, codes.NotFound},
		{"unknown region id", &pb.ExportReadingsRequest{Filter: &pb.ReadingFilter{RegionIds: []int64{999}}, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV}, codes.NotFound},
		{"unknown board id", &pb.ExportReadingsRequest{Filter: &pb.ReadingFilter{BoardIds: []int64{999}}, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV}, codes.NotFound},
		{"unknown sensor type", &pb.ExportReadingsRequest{Filter: &pb.ReadingFilter{SensorTypes: []string{"radiation"}}, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV}, codes.NotFound},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newExportFakeRepo()
			srv := newExportTestServer(repo, now)
			stream := newFakeExportStream(exportAuthCtx("user-sub-1"))

			err := srv.ExportReadings(tc.req, stream)
			require.Error(t, err)
			assert.Equal(t, tc.code, status.Code(err))
			assert.Empty(t, stream.chunks, "refused request must emit zero chunks")

			audits := repo.auditEntries()
			require.Len(t, audits, 1, "refused request must record an audit entry")
			assert.Equal(t, "invalid", audits[0].Outcome)
			require.NotNil(t, audits[0].ErrorCode)
			assert.Equal(t, tc.code.String(), *audits[0].ErrorCode)
		})
	}
}

func TestExportReadings_RejectsUnknownProtoFields(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	repo := newExportFakeRepo()
	srv := newExportTestServer(repo, now)
	stream := newFakeExportStream(exportAuthCtx("user-sub-1"))

	req := &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   timestamppb.New(now.Add(-time.Hour)),
		To:     timestamppb.New(now),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}
	// Inject wire-format unknown field 99 (varint 1).
	req.ProtoReflect().SetUnknown([]byte{0xf8, 0x06, 0x01})

	err := srv.ExportReadings(req, stream)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Empty(t, stream.chunks)
	require.Len(t, repo.auditEntries(), 1)
}

func TestExportReadings_SnapshotBoundClampedToStartTime(t *testing.T) {
	startedAt := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	from := startedAt.Add(-time.Hour)
	futureEnd := startedAt.Add(time.Hour)

	repo := newExportFakeRepo()
	repo.rows = []ExportRow{
		{
			RecordedAt:       startedAt.Add(-5 * time.Minute),
			Value:            20.0,
			Unit:             "C",
			SensorType:       "temperature",
			SensorID:         1,
			SensorName:       "Temp A",
			BoardID:          10,
			BoardName:        "bench-board",
			OwnerDisplayName: "Alice Gardener",
		},
		{
			// Arrives after export start time — must be excluded.
			RecordedAt:       startedAt.Add(1 * time.Second),
			Value:            99.0,
			Unit:             "C",
			SensorType:       "temperature",
			SensorID:         1,
			SensorName:       "Temp A",
			BoardID:          10,
			BoardName:        "bench-board",
			OwnerDisplayName: "Alice Gardener",
		},
	}

	srv := newExportTestServer(repo, startedAt)
	stream := newFakeExportStream(exportAuthCtx("user-sub-1"))

	err := srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter:   &pb.ReadingFilter{SensorIds: []int64{1}},
		From:     timestamppb.New(from),
		To:       timestamppb.New(futureEnd),
		TimeZone: "America/New_York",
		Format:   pb.ExportFormat_EXPORT_FORMAT_CSV,
	}, stream)
	require.NoError(t, err)
	require.NotEmpty(t, stream.chunks)

	first := stream.chunks[0]
	assert.Equal(t, from, first.Start.AsTime())
	assert.Equal(t, startedAt, first.End.AsTime(), "end must be clamped to startedAt")
	assert.Equal(t, "America/New_York", first.Zone)
	assert.Equal(t, int64(1), stream.totalRowCount())

	records, err := csv.NewReader(bytes.NewReader(stream.payloadBytes())).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 2) // header + 1 row
	assert.Equal(t, exportColumns, records[0])
	assert.Equal(t, "20", records[1][1])

	audits := repo.auditEntries()
	require.Len(t, audits, 1)
	assert.Equal(t, "ok", audits[0].Outcome)
	require.NotNil(t, audits[0].RowCount)
	assert.Equal(t, int64(1), *audits[0].RowCount)
	assert.Equal(t, startedAt, *audits[0].RangeEnd)
}

// ---------------------------------------------------------------------------
// CSV & Parquet format tests
// ---------------------------------------------------------------------------

func TestExportReadings_CSV_IncludesInvalidAndEmptyHeaderOnly(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	base := now.Add(-10 * time.Minute)

	// Populated CSV with valid + invalid rows.
	repo := newExportFakeRepo()
	repo.rows = sampleExportRows(base)
	srv := newExportTestServer(repo, now)
	stream := newFakeExportStream(exportAuthCtx("user-sub-1"))

	err := srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   timestamppb.New(now.Add(-time.Hour)),
		To:     timestamppb.New(now),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}, stream)
	require.NoError(t, err)
	assert.Equal(t, int64(2), stream.totalRowCount())

	records, err := csv.NewReader(bytes.NewReader(stream.payloadBytes())).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 3)
	assert.Equal(t, exportColumns, records[0])
	assert.Equal(t, base.Add(1*time.Minute).UTC().Format(time.RFC3339Nano), records[1][0])
	assert.Equal(t, "false", records[1][9])  // placement_inferred
	assert.Equal(t, "Alice Gardener", records[1][10])
	assert.Equal(t, "false", records[1][11]) // is_invalid
	assert.Equal(t, "true", records[2][9])
	assert.Equal(t, "true", records[2][11])

	// Empty result -> header row only, row_count = 0.
	emptyRepo := newExportFakeRepo()
	emptySrv := newExportTestServer(emptyRepo, now)
	emptyStream := newFakeExportStream(exportAuthCtx("user-sub-1"))
	err = emptySrv.ExportReadings(&pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   timestamppb.New(now.Add(-time.Hour)),
		To:     timestamppb.New(now),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}, emptyStream)
	require.NoError(t, err)
	assert.Equal(t, int64(0), emptyStream.totalRowCount())
	emptyRecords, err := csv.NewReader(bytes.NewReader(emptyStream.payloadBytes())).ReadAll()
	require.NoError(t, err)
	require.Len(t, emptyRecords, 1)
	assert.Equal(t, exportColumns, emptyRecords[0])
}

func TestExportReadings_CSV_NoTruncationAboveHistoryCap(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	const totalRows = 16000
	base := now.Add(-20000 * time.Second)

	repo := newExportFakeRepo()
	repo.streamFn = func(_ context.Context, _ exportQueryParams, emit func(ExportRow) error) error {
		for i := 0; i < totalRows; i++ {
			if err := emit(ExportRow{
				RecordedAt: base.Add(time.Duration(i) * time.Second),
				Value:      float64(i),
				Unit:       "C",
				SensorType: "temperature",
				SensorID:   1,
				SensorName: "Temp A",
				BoardID:    10,
				BoardName:  "bench-board",
			}); err != nil {
				return err
			}
		}
		return nil
	}

	srv := newExportTestServer(repo, now)
	stream := newFakeExportStream(exportAuthCtx("user-sub-1"))
	err := srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   timestamppb.New(base.Add(-time.Minute)),
		To:     timestamppb.New(now),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}, stream)
	require.NoError(t, err)
	assert.Equal(t, int64(totalRows), stream.totalRowCount())
	assert.Greater(t, len(stream.chunks), 1, "large export should stream across multiple chunks")

	lines := strings.Count(string(stream.payloadBytes()), "\n")
	assert.Equal(t, totalRows+1, lines)
}

func TestExportReadings_Parquet_RoundTripSchemaAndValues(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	base := now.Add(-10 * time.Minute)
	input := sampleExportRows(base)

	repo := newExportFakeRepo()
	repo.rows = input
	srv := newExportTestServer(repo, now)
	stream := newFakeExportStream(exportAuthCtx("user-sub-1"))

	err := srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   timestamppb.New(now.Add(-time.Hour)),
		To:     timestamppb.New(now),
		Format: pb.ExportFormat_EXPORT_FORMAT_PARQUET,
	}, stream)
	require.NoError(t, err)
	assert.Equal(t, int64(2), stream.totalRowCount())

	pq := decodeParquetFile(t, stream.payloadBytes())
	assert.Equal(t, int32(2), pq.version)
	assert.Equal(t, int64(2), pq.numRows)
	assert.Equal(t, "leaflab-api", pq.createdBy)

	// Root + 12 leaf columns in identical order to CSV.
	require.Len(t, pq.schema, 1+len(exportColumns))
	assert.Equal(t, int32(len(exportColumns)), pq.schema[0].numChildren)
	for i, name := range exportColumns {
		assert.Equal(t, name, pq.schema[i+1].name)
	}
	assert.Equal(t, int32(pqTypeInt64), pq.schema[1].physicalType)
	assert.True(t, pq.schema[1].isUTCTimestampNs)
	assert.Equal(t, int32(pqTypeDouble), pq.schema[2].physicalType)
	assert.Equal(t, int32(pqTypeByteArray), pq.schema[3].physicalType)
	assert.Equal(t, int32(pqTypeBoolean), pq.schema[10].physicalType)
	assert.Equal(t, int32(pqTypeBoolean), pq.schema[12].physicalType)

	// Verify decoded values from the single row group.
	require.Len(t, pq.rowGroups, 1)
	rg := pq.rowGroups[0]
	assert.Equal(t, int64(2), rg.numRows)
	require.Len(t, rg.columns, len(exportColumns))

	// recorded_at
	nv, tsData := readPagePayload(t, pq.raw, rg.columns[0].dataPageOffset)
	assert.Equal(t, int32(2), nv)
	assert.Equal(t, input[0].RecordedAt.UTC().UnixNano(), int64(binary.LittleEndian.Uint64(tsData[0:8])))
	assert.Equal(t, input[1].RecordedAt.UTC().UnixNano(), int64(binary.LittleEndian.Uint64(tsData[8:16])))

	// value
	nv, valData := readPagePayload(t, pq.raw, rg.columns[1].dataPageOffset)
	assert.Equal(t, int32(2), nv)
	assert.Equal(t, input[0].Value, math.Float64frombits(binary.LittleEndian.Uint64(valData[0:8])))
	assert.Equal(t, input[1].Value, math.Float64frombits(binary.LittleEndian.Uint64(valData[8:16])))

	// owner_display_name (col 10)
	nv, ownerData := readPagePayload(t, pq.raw, rg.columns[10].dataPageOffset)
	assert.Equal(t, int32(2), nv)
	ownerLen := int(binary.LittleEndian.Uint32(ownerData[0:4]))
	assert.Equal(t, "Alice Gardener", string(ownerData[4:4+ownerLen]))

	// is_invalid (col 11): bit 0 = false, bit 1 = true => 0b10 = 2
	nv, invData := readPagePayload(t, pq.raw, rg.columns[11].dataPageOffset)
	assert.Equal(t, int32(2), nv)
	assert.Equal(t, []byte{0x02}, invData)
}

func TestExportReadings_Parquet_ZeroRowAndMultiRowGroup(t *testing.T) {
	// Zero-row typed Parquet file.
	var emptyBuf bytes.Buffer
	pw, err := newParquetExportWriter(&emptyBuf, 2, nil)
	require.NoError(t, err)
	require.NoError(t, pw.Close())

	emptyPQ := decodeParquetFile(t, emptyBuf.Bytes())
	assert.Equal(t, int64(0), emptyPQ.numRows)
	assert.Empty(t, emptyPQ.rowGroups)
	require.Len(t, emptyPQ.schema, 1+len(exportColumns))
	for i, name := range exportColumns {
		assert.Equal(t, name, emptyPQ.schema[i+1].name)
	}

	// Multi-row-group Parquet file (3 rows with rowGroupSize=2 => 2 row groups).
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	var multiBuf bytes.Buffer
	pw2, err := newParquetExportWriter(&multiBuf, 2, nil)
	require.NoError(t, err)
	for _, r := range sampleExportRows(base) {
		require.NoError(t, pw2.WriteRow(r))
	}
	third := sampleExportRows(base)[0]
	third.RecordedAt = base.Add(3 * time.Minute)
	third.Value = 25.25
	require.NoError(t, pw2.WriteRow(third))
	require.NoError(t, pw2.Close())

	multiPQ := decodeParquetFile(t, multiBuf.Bytes())
	assert.Equal(t, int64(3), multiPQ.numRows)
	require.Len(t, multiPQ.rowGroups, 2)
	assert.Equal(t, int64(2), multiPQ.rowGroups[0].numRows)
	assert.Equal(t, int64(1), multiPQ.rowGroups[1].numRows)
}

// ---------------------------------------------------------------------------
// Concurrency cap & error abort tests
// ---------------------------------------------------------------------------

func TestExportReadings_ConcurrencyCapTwoPerReplica(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	started := make(chan struct{}, 4)
	release := make(chan struct{})

	repo := newExportFakeRepo()
	repo.streamFn = func(_ context.Context, _ exportQueryParams, emit func(ExportRow) error) error {
		started <- struct{}{}
		<-release
		return emit(sampleExportRows(now.Add(-10 * time.Minute))[0])
	}
	srv := newExportTestServer(repo, now)

	req := &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   timestamppb.New(now.Add(-time.Hour)),
		To:     timestamppb.New(now),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}

	errCh := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			errCh <- srv.ExportReadings(req, newFakeExportStream(exportAuthCtx("user-sub-1")))
		}()
	}

	<-started
	<-started

	// 3rd concurrent export must return ResourceExhausted without affecting the first two.
	thirdStream := newFakeExportStream(exportAuthCtx("user-sub-1"))
	thirdErr := srv.ExportReadings(req, thirdStream)
	require.Error(t, thirdErr)
	assert.Equal(t, codes.ResourceExhausted, status.Code(thirdErr))
	assert.Contains(t, strings.ToLower(thirdErr.Error()), "retry")
	assert.Empty(t, thirdStream.chunks)

	close(release)
	assert.NoError(t, <-errCh)
	assert.NoError(t, <-errCh)

	// After both finish, a new export succeeds.
	afterStream := newFakeExportStream(exportAuthCtx("user-sub-1"))
	require.NoError(t, srv.ExportReadings(req, afterStream))
	assert.Equal(t, int64(1), afterStream.totalRowCount())

	// All 4 requests audited (2 ok + 1 resource_exhausted + 1 ok).
	audits := repo.auditEntries()
	require.Len(t, audits, 4)
	var okCount, exhaustedCount int
	for _, a := range audits {
		switch a.Outcome {
		case "ok":
			okCount++
		case "resource_exhausted":
			exhaustedCount++
		}
	}
	assert.Equal(t, 3, okCount)
	assert.Equal(t, 1, exhaustedCount)
}

func TestExportReadings_MidExportErrorsAbortStream(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	req := &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{1}},
		From:   timestamppb.New(now.Add(-time.Hour)),
		To:     timestamppb.New(now),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}

	t.Run("mid-export DB error", func(t *testing.T) {
		repo := newExportFakeRepo()
		repo.rows = sampleExportRows(now.Add(-10 * time.Minute))
		repo.streamErr = errors.New("connection reset by peer")
		srv := newExportTestServer(repo, now)
		stream := newFakeExportStream(exportAuthCtx("user-sub-1"))

		err := srv.ExportReadings(req, stream)
		require.Error(t, err)
		assert.Equal(t, codes.Internal, status.Code(err))
		require.Len(t, repo.auditEntries(), 1)
		assert.Equal(t, "error", repo.auditEntries()[0].Outcome)
	})

	t.Run("mid-export stream send error", func(t *testing.T) {
		repo := newExportFakeRepo()
		repo.rows = sampleExportRows(now.Add(-10 * time.Minute))
		srv := newExportTestServer(repo, now)
		stream := newFakeExportStream(exportAuthCtx("user-sub-1"))
		stream.sendErr = status.Error(codes.Canceled, "client disconnected")

		err := srv.ExportReadings(req, stream)
		require.Error(t, err)
		assert.Equal(t, codes.Canceled, status.Code(err))
		require.Len(t, repo.auditEntries(), 1)
		assert.Equal(t, "error", repo.auditEntries()[0].Outcome)
	})
}
