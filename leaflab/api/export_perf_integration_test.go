//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/csv"
	"io"
	"log/slog"
	"math"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// csvStreamingVerifier parses CSV export chunks incrementally without buffering
// the full payload in memory.
type csvStreamingVerifier struct {
	grpc.ServerStream
	ctx context.Context

	onFirstChunk func()
	release      <-chan struct{}
	once         sync.Once

	header     []string
	rowCount   int64
	chunkRows  int64
	totalBytes int64
	firstEnd   time.Time
	hasFirst   bool
	partial    []byte
	firstRow   []string
	lastRow    []string
	sawInvalid bool
	sawValid   bool
	leakedPII  bool
}

func (s *csvStreamingVerifier) Context() context.Context { return s.ctx }

func (s *csvStreamingVerifier) Send(chunk *pb.ExportReadingsChunk) error {
	if !s.hasFirst {
		s.hasFirst = true
		if chunk.End != nil {
			s.firstEnd = chunk.End.AsTime()
		}
	}
	s.chunkRows += chunk.RowCount
	s.totalBytes += int64(len(chunk.Payload))

	if bytes.Contains(chunk.Payload, []byte("perf-secret@example.com")) ||
		bytes.Contains(chunk.Payload, []byte("perf-secret-sub")) {
		s.leakedPII = true
	}

	s.partial = append(s.partial, chunk.Payload...)
	for {
		idx := bytes.IndexByte(s.partial, '\n')
		if idx < 0 {
			break
		}
		line := string(s.partial[:idx])
		s.partial = s.partial[idx+1:]
		if line == "" {
			continue
		}
		rec, err := csv.NewReader(bytes.NewBufferString(line)).Read()
		if err != nil {
			return err
		}
		if s.header == nil {
			s.header = rec
			continue
		}
		s.rowCount++
		if s.firstRow == nil {
			s.firstRow = rec
		}
		s.lastRow = rec
		if len(rec) == len(exportColumns) {
			if rec[11] == "true" {
				s.sawInvalid = true
			} else if rec[11] == "false" {
				s.sawValid = true
			}
		}
	}

	s.once.Do(func() {
		if s.onFirstChunk != nil {
			s.onFirstChunk()
		}
		if s.release != nil {
			<-s.release
		}
	})
	return nil
}

// parquetStreamingVerifier discards the Parquet body while keeping only the
// leading magic bytes and a bounded trailing ring buffer (256 KiB) to parse
// and verify the Parquet footer metadata at stream end.
type parquetStreamingVerifier struct {
	grpc.ServerStream
	ctx context.Context

	onFirstChunk func()
	release      <-chan struct{}
	once         sync.Once

	head       []byte
	tail       []byte
	maxTail    int
	chunkRows  int64
	totalBytes int64
	firstEnd   time.Time
	hasFirst   bool
}

func (s *parquetStreamingVerifier) Context() context.Context { return s.ctx }

func (s *parquetStreamingVerifier) Send(chunk *pb.ExportReadingsChunk) error {
	if !s.hasFirst {
		s.hasFirst = true
		if chunk.End != nil {
			s.firstEnd = chunk.End.AsTime()
		}
	}
	s.chunkRows += chunk.RowCount
	p := chunk.Payload
	s.totalBytes += int64(len(p))

	if len(s.head) < 4 {
		need := 4 - len(s.head)
		if need > len(p) {
			need = len(p)
		}
		s.head = append(s.head, p[:need]...)
	}

	if len(p) >= s.maxTail {
		s.tail = append(s.tail[:0], p[len(p)-s.maxTail:]...)
	} else {
		overflow := len(s.tail) + len(p) - s.maxTail
		if overflow > 0 {
			copy(s.tail, s.tail[overflow:])
			s.tail = s.tail[:len(s.tail)-overflow]
		}
		s.tail = append(s.tail, p...)
	}

	s.once.Do(func() {
		if s.onFirstChunk != nil {
			s.onFirstChunk()
		}
		if s.release != nil {
			<-s.release
		}
	})
	return nil
}

// minimalParquetFooterReader reads version, schema leaf names, num_rows, and
// row group count from a Thrift Compact Protocol Parquet FileMetaData struct.
type minimalParquetFooterReader struct {
	data    []byte
	pos     int
	lastID  int16
	idStack []int16
}

func (r *minimalParquetFooterReader) readByte() (byte, error) {
	if r.pos >= len(r.data) {
		return 0, io.ErrUnexpectedEOF
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *minimalParquetFooterReader) readUvarint() (uint64, error) {
	u, n := binary.Uvarint(r.data[r.pos:])
	if n <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	r.pos += n
	return u, nil
}

func (r *minimalParquetFooterReader) readZigZag32() (int32, error) {
	u, err := r.readUvarint()
	if err != nil {
		return 0, err
	}
	v := uint32(u)
	return int32((v >> 1) ^ -(v & 1)), nil
}

func (r *minimalParquetFooterReader) readZigZag64() (int64, error) {
	u, err := r.readUvarint()
	if err != nil {
		return 0, err
	}
	return int64((u >> 1) ^ -(u & 1)), nil
}

func (r *minimalParquetFooterReader) readString() (string, error) {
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

func (r *minimalParquetFooterReader) readFieldHeader() (int16, byte, error) {
	b, err := r.readByte()
	if err != nil {
		return 0, 0, err
	}
	if b == tcStop {
		return 0, tcStop, nil
	}
	typ := b & 0x0F
	delta := int16((b >> 4) & 0x0F)
	var id int16
	if delta == 0 {
		u, err := r.readUvarint()
		if err != nil {
			return 0, 0, err
		}
		v := uint16(u)
		id = int16((v >> 1) ^ -(v & 1))
	} else {
		id = r.lastID + delta
	}
	r.lastID = id
	return id, typ, nil
}

func (r *minimalParquetFooterReader) readListHeader() (byte, int, error) {
	b, err := r.readByte()
	if err != nil {
		return 0, 0, err
	}
	elemType := b & 0x0F
	count := int((b >> 4) & 0x0F)
	if count == 0x0F {
		u, err := r.readUvarint()
		if err != nil {
			return 0, 0, err
		}
		count = int(u)
	}
	return elemType, count, nil
}

func (r *minimalParquetFooterReader) pushStruct() {
	r.idStack = append(r.idStack, r.lastID)
	r.lastID = 0
}

func (r *minimalParquetFooterReader) popStruct() {
	if len(r.idStack) > 0 {
		r.lastID = r.idStack[len(r.idStack)-1]
		r.idStack = r.idStack[:len(r.idStack)-1]
	} else {
		r.lastID = 0
	}
}

func (r *minimalParquetFooterReader) skip(typ byte) error {
	switch typ {
	case tcBoolTrue, tcBoolFalse:
		return nil
	case tcI32:
		_, err := r.readZigZag32()
		return err
	case tcI64:
		_, err := r.readZigZag64()
		return err
	case tcBinary:
		_, err := r.readString()
		return err
	case tcStruct:
		r.pushStruct()
		for {
			_, ft, err := r.readFieldHeader()
			if err != nil {
				return err
			}
			if ft == tcStop {
				break
			}
			if err := r.skip(ft); err != nil {
				return err
			}
		}
		r.popStruct()
		return nil
	case tcList:
		et, n, err := r.readListHeader()
		if err != nil {
			return err
		}
		for i := 0; i < n; i++ {
			if err := r.skip(et); err != nil {
				return err
			}
		}
		return nil
	default:
		return io.ErrUnexpectedEOF
	}
}

type parquetFooterSummary struct {
	version    int32
	columns    []string
	numRows    int64
	rowGroups  int
}

func parseParquetFooterFromTail(t *testing.T, head, tail []byte) parquetFooterSummary {
	t.Helper()
	require.Equal(t, "PAR1", string(head), "parquet leading magic")
	require.GreaterOrEqual(t, len(tail), 8, "parquet tail too short")
	require.Equal(t, "PAR1", string(tail[len(tail)-4:]), "parquet trailing magic")

	footerLen := int(binary.LittleEndian.Uint32(tail[len(tail)-8 : len(tail)-4]))
	require.Greater(t, footerLen, 0)
	require.LessOrEqual(t, footerLen+8, len(tail), "tail buffer (%d) smaller than footer (%d)+8", len(tail), footerLen)

	footer := tail[len(tail)-8-footerLen : len(tail)-8]
	r := &minimalParquetFooterReader{data: footer}
	var out parquetFooterSummary
	r.pushStruct()
	for {
		id, typ, err := r.readFieldHeader()
		require.NoError(t, err)
		if typ == tcStop {
			break
		}
		switch id {
		case 1: // version
			v, err := r.readZigZag32()
			require.NoError(t, err)
			out.version = v
		case 2: // schema
			_, n, err := r.readListHeader()
			require.NoError(t, err)
			for i := 0; i < n; i++ {
				r.pushStruct()
				var name string
				for {
					fid, ftyp, err := r.readFieldHeader()
					require.NoError(t, err)
					if ftyp == tcStop {
						break
					}
					if fid == 4 && ftyp == tcBinary {
						name, err = r.readString()
						require.NoError(t, err)
					} else {
						require.NoError(t, r.skip(ftyp))
					}
				}
				r.popStruct()
				if i > 0 { // skip root element
					out.columns = append(out.columns, name)
				}
			}
		case 3: // num_rows
			nr, err := r.readZigZag64()
			require.NoError(t, err)
			out.numRows = nr
		case 4: // row_groups
			et, n, err := r.readListHeader()
			require.NoError(t, err)
			out.rowGroups = n
			for i := 0; i < n; i++ {
				require.NoError(t, r.skip(et))
			}
		default:
			require.NoError(t, r.skip(typ))
		}
	}
	r.popStruct()
	return out
}

func TestExportReadings_LoadConcurrencyAndMemory(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	const totalRows = 365 * 24 * 60 // 525,600: one reading per minute for a year
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(365 * 24 * time.Hour)
	startedAt := to.Add(time.Hour)

	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.now = func() time.Time { return startedAt }

	// Seed owner, region, board, sensor_type (with default_unit), sensor.
	var userID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO leaflab_user (oidc_sub, display_name, email)
		VALUES ('perf-secret-sub', 'Perf Owner', 'perf-secret@example.com')
		RETURNING leaflab_user_id
	`).Scan(&userID))

	var regionID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO region (name, owner_leaflab_user_id)
		VALUES ('Perf Greenhouse', $1)
		RETURNING region_id
	`, userID).Scan(&regionID))
	_, err := pool.Exec(ctx, `
		INSERT INTO region_parent_history (region_id, parent_region_id, valid_from)
		VALUES ($1, NULL, $2)
	`, regionID, from.Add(-24*time.Hour))
	require.NoError(t, err)

	var boardID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO board (device_id, name)
		VALUES ('exp-perf-board-1', 'Perf Bench')
		RETURNING board_id
	`).Scan(&boardID))
	_, err = pool.Exec(ctx, `
		INSERT INTO board_owner_history (board_id, leaflab_user_id, full_history)
		VALUES ($1, $2, TRUE)
	`, boardID, userID)
	require.NoError(t, err, "own perf board")

	var typeID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO sensor_type (name, default_unit)
		VALUES ('temperature', 'degC')
		ON CONFLICT (name) DO UPDATE SET default_unit = EXCLUDED.default_unit
		RETURNING sensor_type_id
	`).Scan(&typeID))

	var sensorID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO sensor (board_id, sensor_type_id, name, unit, region_id)
		VALUES ($1, $2, 'Perf Temp', 'degC', $3)
		RETURNING sensor_id
	`, boardID, typeID, regionID).Scan(&sensorID))

	// Seed 1 year of 60s readings (525,600 rows) with uptime_s and a few invalid rows.
	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_reading (sensor_id, region_id, recorded_at, value, valid, uptime_s)
		SELECT
			$1,
			$2,
			$3::timestamptz + (i * interval '60 seconds'),
			20.0 + (i % 100) * 0.1,
			(i % 1000 <> 0),
			i
		FROM generate_series(0, $4::int - 1) AS g(i)
	`, sensorID, regionID, from, totalRows)
	require.NoError(t, err, "bulk insert year of readings")

	_, err = pool.Exec(ctx, `ANALYZE sensor_reading`)
	require.NoError(t, err, "analyze sensor_reading")

	authCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{
		Issuer:  "https://issuer.example",
		Subject: "perf-secret-sub",
	})

	// Baseline memory after GC.
	runtime.GC()
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	// Start 2 concurrent exports (1 CSV, 1 Parquet) with a barrier on their
	// first sent chunk so both deterministically hold the 2 semaphore slots.
	started := make(chan struct{}, 2)
	release := make(chan struct{})

	csvStream := &csvStreamingVerifier{
		ctx:          authCtx,
		onFirstChunk: func() { started <- struct{}{} },
		release:      release,
	}
	pqStream := &parquetStreamingVerifier{
		ctx:          authCtx,
		maxTail:      256 * 1024,
		onFirstChunk: func() { started <- struct{}{} },
		release:      release,
	}

	var exportsDone atomic.Bool
	var exportWG sync.WaitGroup
	var csvErr, pqErr error

	exportWG.Add(2)
	go func() {
		defer exportWG.Done()
		csvErr = srv.ExportReadings(&pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{sensorID}},
			From:   timestamppb.New(from),
			To:     timestamppb.New(to),
			Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
		}, csvStream)
	}()
	go func() {
		defer exportWG.Done()
		pqErr = srv.ExportReadings(&pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{sensorID}},
			From:   timestamppb.New(from),
			To:     timestamppb.New(to),
			Format: pb.ExportFormat_EXPORT_FORMAT_PARQUET,
		}, pqStream)
	}()

	// Wait until both exports are actively streaming and hold both slots.
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(30 * time.Second):
			close(release)
			t.Fatal("timed out waiting for both exports to start streaming")
		}
	}

	// Verify a 3rd concurrent export fails immediately with ResourceExhausted
	// without disturbing either running export.
	thirdStream := &parquetStreamingVerifier{ctx: authCtx, maxTail: 64}
	thirdErr := srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{sensorID}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}, thirdStream)
	require.Error(t, thirdErr)
	assert.Equal(t, codes.ResourceExhausted, status.Code(thirdErr), "expected ResourceExhausted for 3rd concurrent export")

	// Track peak heap usage while both exports stream unblocked.
	var peakHeap atomic.Uint64
	peakHeap.Store(memBefore.HeapAlloc)
	stopMem := make(chan struct{})
	var memWG sync.WaitGroup
	memWG.Add(1)
	go func() {
		defer memWG.Done()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		var ms runtime.MemStats
		for {
			select {
			case <-stopMem:
				return
			case <-ticker.C:
				runtime.ReadMemStats(&ms)
				for {
					prev := peakHeap.Load()
					if ms.HeapAlloc <= prev || peakHeap.CompareAndSwap(prev, ms.HeapAlloc) {
						break
					}
				}
			}
		}
	}()

	// Release both running exports and run concurrent 1-year QueryReadings calls.
	close(release)
	go func() {
		exportWG.Wait()
		exportsDone.Store(true)
	}()

	queryReq := &pb.QueryReadingsRequest{
		Filter:    &pb.ReadingFilter{SensorIds: []int64{sensorID}},
		From:      timestamppb.New(from),
		To:        timestamppb.New(to),
		MaxPoints: 2000,
	}

	var durations []time.Duration
	for i := 0; i < 20; i++ {
		if i >= 5 && exportsDone.Load() {
			break
		}
		qStart := time.Now()
		resp, err := srv.QueryReadings(authCtx, queryReq)
		durations = append(durations, time.Since(qStart))
		require.NoError(t, err, "concurrent QueryReadings run %d", i+1)
		require.Len(t, resp.Series, 1)
		assert.NotEmpty(t, resp.Series[0].Points)
	}

	exportWG.Wait()
	close(stopMem)
	memWG.Wait()

	require.NoError(t, csvErr, "CSV export failed")
	require.NoError(t, pqErr, "Parquet export failed")

	// Measure retained heap after GC.
	runtime.GC()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)

	// Verify CSV output completeness, schema, values, and no PII leak.
	assert.False(t, csvStream.leakedPII, "CSV export must not contain email or oidc_sub")
	assert.Equal(t, to, csvStream.firstEnd)
	assert.Equal(t, exportColumns, csvStream.header)
	assert.Equal(t, int64(totalRows), csvStream.rowCount)
	assert.Equal(t, int64(totalRows), csvStream.chunkRows)
	assert.True(t, csvStream.sawValid)
	assert.True(t, csvStream.sawInvalid)
	require.Len(t, csvStream.firstRow, len(exportColumns))
	assert.Equal(t, from.Format(time.RFC3339Nano), csvStream.firstRow[0])
	assert.Equal(t, "20", csvStream.firstRow[1])
	assert.Equal(t, "degC", csvStream.firstRow[2])
	assert.Equal(t, "temperature", csvStream.firstRow[3])
	assert.Equal(t, strconv.FormatInt(sensorID, 10), csvStream.firstRow[4])
	assert.Equal(t, "Perf Temp", csvStream.firstRow[5])
	assert.Equal(t, strconv.FormatInt(boardID, 10), csvStream.firstRow[6])
	assert.Equal(t, "Perf Bench", csvStream.firstRow[7])
	assert.Equal(t, "Perf Greenhouse", csvStream.firstRow[8])
	assert.Equal(t, "false", csvStream.firstRow[9])
	assert.Equal(t, "Perf Owner", csvStream.firstRow[10])
	assert.Equal(t, "true", csvStream.firstRow[11]) // i=0 => 0 % 1000 == 0 => invalid
	require.Len(t, csvStream.lastRow, len(exportColumns))
	assert.Equal(t, to.Add(-60*time.Second).Format(time.RFC3339Nano), csvStream.lastRow[0])

	// Verify Parquet footer completeness and matching columns/row count.
	assert.Equal(t, to, pqStream.firstEnd)
	assert.Equal(t, int64(totalRows), pqStream.chunkRows)
	footer := parseParquetFooterFromTail(t, pqStream.head, pqStream.tail)
	assert.Equal(t, int32(2), footer.version)
	assert.Equal(t, exportColumns, footer.columns)
	assert.Equal(t, int64(totalRows), footer.numRows)
	assert.Equal(t, (totalRows+defaultParquetRowGroupSize-1)/defaultParquetRowGroupSize, footer.rowGroups)

	// Verify concurrent QueryReadings latency.
	require.NotEmpty(t, durations)
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p95Idx := int(math.Ceil(0.95*float64(len(durations)))) - 1
	p95 := durations[p95Idx]
	t.Logf("Concurrent QueryReadings during exports (%d runs): p95=%s min=%s max=%s",
		len(durations), p95, durations[0], durations[len(durations)-1])
	assert.LessOrEqual(t, p95, 2*time.Second, "concurrent QueryReadings p95 %s must be <= 2s", p95)

	// Verify bounded heap growth (must not buffer 525,600 rows or full output).
	totalPayload := csvStream.totalBytes + pqStream.totalBytes
	var retainedDelta uint64
	if memAfter.HeapAlloc > memBefore.HeapAlloc {
		retainedDelta = memAfter.HeapAlloc - memBefore.HeapAlloc
	}
	var peakDelta uint64
	if peak := peakHeap.Load(); peak > memBefore.HeapAlloc {
		peakDelta = peak - memBefore.HeapAlloc
	}
	t.Logf("Export memory: csv_bytes=%d parquet_bytes=%d total_bytes=%d heap_before=%d heap_peak=%d peak_delta=%d heap_after=%d retained_delta=%d",
		csvStream.totalBytes, pqStream.totalBytes, totalPayload,
		memBefore.HeapAlloc, peakHeap.Load(), peakDelta, memAfter.HeapAlloc, retainedDelta)

	const maxRetainedDelta = 32 * 1024 * 1024 // 32 MiB
	assert.Less(t, retainedDelta, uint64(maxRetainedDelta), "retained heap delta %d exceeded %d bytes", retainedDelta, maxRetainedDelta)
	assert.Less(t, peakDelta, uint64(totalPayload), "peak heap delta %d must remain smaller than total exported payload %d", peakDelta, totalPayload)
}
