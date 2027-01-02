package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/csv"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const e2eBufSize = 1024 * 1024

// e2eExportColumns matches leaflab/api/export_writer.go's canonical column order.
var e2eExportColumns = []string{
	"recorded_at",
	"value",
	"unit",
	"sensor_type",
	"sensor_id",
	"sensor_name",
	"board_id",
	"board_name",
	"location_path",
	"placement_inferred",
	"owner_display_name",
	"is_invalid",
}

type e2eExportRow struct {
	recordedAt        time.Time
	value             float64
	unit              string
	sensorType        string
	sensorID          int64
	sensorName        string
	boardID           int64
	boardName         string
	locationPath      string
	placementInferred bool
	ownerDisplayName  string
	isInvalid         bool
}

// ---------------------------------------------------------------------------
// In-memory NamedCredentialStore mirroring leaflab_api_token semantics
// (stores SHA-256 hashes only, never raw tokens).
// ---------------------------------------------------------------------------

type memNamedCredStore struct {
	mu      sync.Mutex
	byHash  map[[32]byte]memCredRecord
	byID    map[uuid.UUID][32]byte
	lastErr error
}

type memCredRecord struct {
	identity string
	cred     auth.Credential
}

func newMemNamedCredStore() *memNamedCredStore {
	return &memNamedCredStore{
		byHash: make(map[[32]byte]memCredRecord),
		byID:   make(map[uuid.UUID][32]byte),
	}
}

func (s *memNamedCredStore) mint(identity, name, origin string) (string, auth.Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name != "" {
		for _, rec := range s.byHash {
			if rec.identity == identity && rec.cred.Origin == origin && rec.cred.Name == name && rec.cred.RevokedAt == nil {
				return "", auth.Credential{}, auth.ErrCredentialNameTaken
			}
		}
	}
	var buf [24]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", auth.Credential{}, err
	}
	raw := "llk_" + base64.RawURLEncoding.EncodeToString(buf[:])
	sum := sha256.Sum256([]byte(raw))
	cred := auth.Credential{
		ID:        uuid.New(),
		Name:      name,
		Origin:    origin,
		CreatedAt: time.Now().UTC(),
	}
	s.byHash[sum] = memCredRecord{identity: identity, cred: cred}
	s.byID[cred.ID] = sum
	return raw, cred, nil
}

func (s *memNamedCredStore) Mint(_ context.Context, identity string) (string, auth.Credential, error) {
	return s.mint(identity, "", apitoken.OriginSignIn)
}

func (s *memNamedCredStore) MintNamed(_ context.Context, identity, name string) (string, auth.Credential, error) {
	return s.mint(identity, name, apitoken.OriginNamed)
}

func (s *memNamedCredStore) Verify(_ context.Context, raw string) (string, auth.Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastErr != nil {
		return "", auth.Credential{}, s.lastErr
	}
	sum := sha256.Sum256([]byte(raw))
	rec, ok := s.byHash[sum]
	if !ok || rec.cred.RevokedAt != nil {
		return "", auth.Credential{}, errors.New("credential not found or revoked")
	}
	now := time.Now().UTC()
	rec.cred.LastUsedAt = &now
	s.byHash[sum] = rec
	return rec.identity, rec.cred, nil
}

func (s *memNamedCredStore) List(_ context.Context, identity string) ([]auth.Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []auth.Credential
	for _, rec := range s.byHash {
		if rec.identity == identity {
			out = append(out, rec.cred)
		}
	}
	return out, nil
}

func (s *memNamedCredStore) Revoke(_ context.Context, id uuid.UUID, owner string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sum, ok := s.byID[id]
	if !ok {
		return nil
	}
	rec := s.byHash[sum]
	if rec.identity != owner || rec.cred.RevokedAt != nil {
		return nil
	}
	now := time.Now().UTC()
	rec.cred.RevokedAt = &now
	s.byHash[sum] = rec
	return nil
}

func (s *memNamedCredStore) countByOrigin(origin string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, rec := range s.byHash {
		if rec.cred.Origin == origin {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------------------
// Thread-safe export audit recorder shared by UI refusals and backend RPC
// ---------------------------------------------------------------------------

type threadSafeExportAudit struct {
	mu      sync.Mutex
	entries []exportAuditEntry
}

func (a *threadSafeExportAudit) RecordExportAudit(_ context.Context, entry exportAuditEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, entry)
	return nil
}

func (a *threadSafeExportAudit) snapshot() []exportAuditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]exportAuditEntry, len(a.entries))
	copy(out, a.entries)
	return out
}

func assertNoRawTokenInAudit(t *testing.T, entries []exportAuditEntry, rawTokens ...string) {
	t.Helper()
	for i, e := range entries {
		for _, raw := range rawTokens {
			if raw == "" {
				continue
			}
			fields := []struct {
				name string
				val  string
			}{
				{"selection_json", string(e.SelectionJSON)},
				{"outcome", e.Outcome},
			}
			if e.ID != nil {
				fields = append(fields, struct{ name, val string }{"id", *e.ID})
			}
			if e.OIDCSub != nil {
				fields = append(fields, struct{ name, val string }{"oidc_sub", *e.OIDCSub})
			}
			if e.CredentialID != nil {
				fields = append(fields, struct{ name, val string }{"credential_id", *e.CredentialID})
			}
			if e.TimeZone != nil {
				fields = append(fields, struct{ name, val string }{"time_zone", *e.TimeZone})
			}
			if e.Format != nil {
				fields = append(fields, struct{ name, val string }{"format", *e.Format})
			}
			if e.ErrorCode != nil {
				fields = append(fields, struct{ name, val string }{"error_code", *e.ErrorCode})
			}
			for _, f := range fields {
				if strings.Contains(f.val, raw) {
					t.Fatalf("audit entry[%d].%s leaked raw credential", i, f.name)
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Minimal Parquet encoder/decoder matching leaflab/api/export_writer.go
// ---------------------------------------------------------------------------

const (
	e2ePQTypeBoolean   = 0
	e2ePQTypeInt64     = 2
	e2ePQTypeDouble    = 5
	e2ePQTypeByteArray = 6

	e2ePQRepRequired   = 0
	e2ePQConvertedUTF8 = 0
	e2ePQEncodingPlain = 0
	e2ePQEncodingRLE   = 3
	e2ePQCodecNone     = 0
	e2ePQDataPage      = 0

	e2eTCStop      = 0
	e2eTCBoolTrue  = 1
	e2eTCBoolFalse = 2
	e2eTCI32       = 5
	e2eTCI64       = 6
	e2eTCBinary    = 8
	e2eTCList      = 9
	e2eTCStruct    = 12
)

type e2eTCWriter struct {
	buf     bytes.Buffer
	lastID  int16
	idStack []int16
}

func (w *e2eTCWriter) pushStruct() {
	w.idStack = append(w.idStack, w.lastID)
	w.lastID = 0
}

func (w *e2eTCWriter) popStruct() {
	w.buf.WriteByte(e2eTCStop)
	if len(w.idStack) > 0 {
		w.lastID = w.idStack[len(w.idStack)-1]
		w.idStack = w.idStack[:len(w.idStack)-1]
	} else {
		w.lastID = 0
	}
}

func (w *e2eTCWriter) writeFieldHeader(id int16, typ byte) {
	delta := id - w.lastID
	if delta > 0 && delta <= 15 {
		w.buf.WriteByte(byte(delta<<4) | typ)
	} else {
		w.buf.WriteByte(typ)
		w.writeUvarint(uint64(uint16((id << 1) ^ (id >> 15))))
	}
	w.lastID = id
}

func (w *e2eTCWriter) writeUvarint(u uint64) {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], u)
	w.buf.Write(tmp[:n])
}

func (w *e2eTCWriter) writeI32(id int16, val int32) {
	w.writeFieldHeader(id, e2eTCI32)
	w.writeUvarint(uint64(uint32((val << 1) ^ (val >> 31))))
}

func (w *e2eTCWriter) writeI32Elem(val int32) {
	w.writeUvarint(uint64(uint32((val << 1) ^ (val >> 31))))
}

func (w *e2eTCWriter) writeI64(id int16, val int64) {
	w.writeFieldHeader(id, e2eTCI64)
	w.writeUvarint(uint64((val << 1) ^ (val >> 63)))
}

func (w *e2eTCWriter) writeString(id int16, s string) {
	w.writeFieldHeader(id, e2eTCBinary)
	w.writeUvarint(uint64(len(s)))
	w.buf.WriteString(s)
}

func (w *e2eTCWriter) writeStringElem(s string) {
	w.writeUvarint(uint64(len(s)))
	w.buf.WriteString(s)
}

func (w *e2eTCWriter) writeListHeader(id int16, elemType byte, count int) {
	w.writeFieldHeader(id, e2eTCList)
	if count < 15 {
		w.buf.WriteByte(byte(count<<4) | elemType)
	} else {
		w.buf.WriteByte(0xF0 | elemType)
		w.writeUvarint(uint64(count))
	}
}

func encodeE2ECSV(t *testing.T, rows []e2eExportRow) []byte {
	t.Helper()
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	if err := cw.Write(e2eExportColumns); err != nil {
		t.Fatalf("write csv header: %v", err)
	}
	for _, r := range rows {
		rec := []string{
			r.recordedAt.UTC().Format(time.RFC3339Nano),
			strconv.FormatFloat(r.value, 'g', -1, 64),
			r.unit,
			r.sensorType,
			strconv.FormatInt(r.sensorID, 10),
			r.sensorName,
			strconv.FormatInt(r.boardID, 10),
			r.boardName,
			r.locationPath,
			strconv.FormatBool(r.placementInferred),
			r.ownerDisplayName,
			strconv.FormatBool(r.isInvalid),
		}
		if err := cw.Write(rec); err != nil {
			t.Fatalf("write csv row: %v", err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		t.Fatalf("flush csv: %v", err)
	}
	return buf.Bytes()
}

func encodeE2EParquet(rows []e2eExportRow) []byte {
	type colSpec struct {
		name         string
		physicalType int32
		utf8         bool
		payload      []byte
	}
	encodeI64 := func(vals []int64) []byte {
		b := make([]byte, len(vals)*8)
		for i, v := range vals {
			binary.LittleEndian.PutUint64(b[i*8:], uint64(v))
		}
		return b
	}
	encodeF64 := func(vals []float64) []byte {
		b := make([]byte, len(vals)*8)
		for i, v := range vals {
			binary.LittleEndian.PutUint64(b[i*8:], math.Float64bits(v))
		}
		return b
	}
	encodeStr := func(vals []string) []byte {
		var b bytes.Buffer
		var l [4]byte
		for _, s := range vals {
			binary.LittleEndian.PutUint32(l[:], uint32(len(s)))
			b.Write(l[:])
			b.WriteString(s)
		}
		return b.Bytes()
	}
	encodeBool := func(vals []bool) []byte {
		b := make([]byte, (len(vals)+7)/8)
		for i, v := range vals {
			if v {
				b[i/8] |= 1 << (uint(i) % 8)
			}
		}
		return b
	}

	n := len(rows)
	ts := make([]int64, n)
	vals := make([]float64, n)
	units := make([]string, n)
	sTypes := make([]string, n)
	sIDs := make([]int64, n)
	sNames := make([]string, n)
	bIDs := make([]int64, n)
	bNames := make([]string, n)
	locs := make([]string, n)
	infs := make([]bool, n)
	owners := make([]string, n)
	invs := make([]bool, n)
	for i, r := range rows {
		ts[i] = r.recordedAt.UTC().UnixNano()
		vals[i] = r.value
		units[i] = r.unit
		sTypes[i] = r.sensorType
		sIDs[i] = r.sensorID
		sNames[i] = r.sensorName
		bIDs[i] = r.boardID
		bNames[i] = r.boardName
		locs[i] = r.locationPath
		infs[i] = r.placementInferred
		owners[i] = r.ownerDisplayName
		invs[i] = r.isInvalid
	}

	cols := []colSpec{
		{name: "recorded_at", physicalType: e2ePQTypeInt64, payload: encodeI64(ts)},
		{name: "value", physicalType: e2ePQTypeDouble, payload: encodeF64(vals)},
		{name: "unit", physicalType: e2ePQTypeByteArray, utf8: true, payload: encodeStr(units)},
		{name: "sensor_type", physicalType: e2ePQTypeByteArray, utf8: true, payload: encodeStr(sTypes)},
		{name: "sensor_id", physicalType: e2ePQTypeInt64, payload: encodeI64(sIDs)},
		{name: "sensor_name", physicalType: e2ePQTypeByteArray, utf8: true, payload: encodeStr(sNames)},
		{name: "board_id", physicalType: e2ePQTypeInt64, payload: encodeI64(bIDs)},
		{name: "board_name", physicalType: e2ePQTypeByteArray, utf8: true, payload: encodeStr(bNames)},
		{name: "location_path", physicalType: e2ePQTypeByteArray, utf8: true, payload: encodeStr(locs)},
		{name: "placement_inferred", physicalType: e2ePQTypeBoolean, payload: encodeBool(infs)},
		{name: "owner_display_name", physicalType: e2ePQTypeByteArray, utf8: true, payload: encodeStr(owners)},
		{name: "is_invalid", physicalType: e2ePQTypeBoolean, payload: encodeBool(invs)},
	}

	var out bytes.Buffer
	out.WriteString("PAR1")
	type colMeta struct {
		col        colSpec
		offset     int64
		totalBytes int64
	}
	metas := make([]colMeta, 0, len(cols))
	var totalBytes int64
	for _, c := range cols {
		var hdr e2eTCWriter
		hdr.pushStruct()
		hdr.writeI32(1, e2ePQDataPage)
		hdr.writeI32(2, int32(len(c.payload)))
		hdr.writeI32(3, int32(len(c.payload)))
		hdr.writeFieldHeader(5, e2eTCStruct)
		hdr.pushStruct()
		hdr.writeI32(1, int32(n))
		hdr.writeI32(2, e2ePQEncodingPlain)
		hdr.writeI32(3, e2ePQEncodingRLE)
		hdr.writeI32(4, e2ePQEncodingRLE)
		hdr.popStruct()
		hdr.popStruct()

		offset := int64(out.Len())
		out.Write(hdr.buf.Bytes())
		out.Write(c.payload)
		sz := int64(hdr.buf.Len() + len(c.payload))
		totalBytes += sz
		metas = append(metas, colMeta{col: c, offset: offset, totalBytes: sz})
	}

	var footer e2eTCWriter
	footer.pushStruct()
	footer.writeI32(1, 2)
	footer.writeListHeader(2, e2eTCStruct, 1+len(cols))
	footer.pushStruct()
	footer.writeString(4, "leaflab_export")
	footer.writeI32(5, int32(len(cols)))
	footer.popStruct()
	for _, c := range cols {
		footer.pushStruct()
		footer.writeI32(1, c.physicalType)
		footer.writeI32(3, e2ePQRepRequired)
		footer.writeString(4, c.name)
		if c.utf8 {
			footer.writeI32(6, e2ePQConvertedUTF8)
		}
		footer.popStruct()
	}
	footer.writeI64(3, int64(n))
	footer.writeListHeader(4, e2eTCStruct, 1)
	footer.pushStruct()
	footer.writeListHeader(1, e2eTCStruct, len(metas))
	for _, m := range metas {
		footer.pushStruct()
		footer.writeI64(2, m.offset)
		footer.writeFieldHeader(3, e2eTCStruct)
		footer.pushStruct()
		footer.writeI32(1, m.col.physicalType)
		footer.writeListHeader(2, e2eTCI32, 1)
		footer.writeI32Elem(e2ePQEncodingPlain)
		footer.writeListHeader(3, e2eTCBinary, 1)
		footer.writeStringElem(m.col.name)
		footer.writeI32(4, e2ePQCodecNone)
		footer.writeI64(5, int64(n))
		footer.writeI64(6, m.totalBytes)
		footer.writeI64(7, m.totalBytes)
		footer.writeI64(9, m.offset)
		footer.popStruct()
		footer.popStruct()
	}
	footer.writeI64(2, totalBytes)
	footer.writeI64(3, int64(n))
	footer.popStruct()
	footer.writeString(6, "leaflab-api")
	footer.popStruct()

	fb := footer.buf.Bytes()
	out.Write(fb)
	var flen [4]byte
	binary.LittleEndian.PutUint32(flen[:], uint32(len(fb)))
	out.Write(flen[:])
	out.WriteString("PAR1")
	return out.Bytes()
}

type e2eTCReader struct {
	data    []byte
	pos     int
	lastID  int16
	idStack []int16
}

func (r *e2eTCReader) readByte() (byte, error) {
	if r.pos >= len(r.data) {
		return 0, io.ErrUnexpectedEOF
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *e2eTCReader) readUvarint() (uint64, error) {
	u, n := binary.Uvarint(r.data[r.pos:])
	if n <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	r.pos += n
	return u, nil
}

func (r *e2eTCReader) readZigZag32() (int32, error) {
	u, err := r.readUvarint()
	if err != nil {
		return 0, err
	}
	v := uint32(u)
	return int32((v >> 1) ^ -(v & 1)), nil
}

func (r *e2eTCReader) readZigZag64() (int64, error) {
	u, err := r.readUvarint()
	if err != nil {
		return 0, err
	}
	return int64((u >> 1) ^ -(u & 1)), nil
}

func (r *e2eTCReader) readString() (string, error) {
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

func (r *e2eTCReader) pushStruct() {
	r.idStack = append(r.idStack, r.lastID)
	r.lastID = 0
}

func (r *e2eTCReader) popStruct() {
	if len(r.idStack) > 0 {
		r.lastID = r.idStack[len(r.idStack)-1]
		r.idStack = r.idStack[:len(r.idStack)-1]
	} else {
		r.lastID = 0
	}
}

func (r *e2eTCReader) readFieldHeader() (fieldID int16, fieldType byte, stop bool, err error) {
	b, err := r.readByte()
	if err != nil {
		return 0, 0, false, err
	}
	if b == e2eTCStop {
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

func (r *e2eTCReader) readListHeader() (elemType byte, count int, err error) {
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

func (r *e2eTCReader) skipValue(fieldType byte) error {
	switch fieldType {
	case e2eTCBoolTrue, e2eTCBoolFalse:
		return nil
	case e2eTCI32, e2eTCI64:
		_, err := r.readUvarint()
		return err
	case e2eTCBinary:
		_, err := r.readString()
		return err
	case e2eTCList:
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
	case e2eTCStruct:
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

type decodedE2EParquet struct {
	columns []string
	numRows int64
	offsets []int64
	raw     []byte
}

func decodeE2EParquet(t *testing.T, data []byte) decodedE2EParquet {
	t.Helper()
	if len(data) < 12 || string(data[:4]) != "PAR1" || string(data[len(data)-4:]) != "PAR1" {
		t.Fatalf("invalid parquet magic (len=%d)", len(data))
	}
	footerLen := int(binary.LittleEndian.Uint32(data[len(data)-8 : len(data)-4]))
	footerStart := len(data) - 8 - footerLen
	r := &e2eTCReader{data: data[footerStart : len(data)-8]}
	out := decodedE2EParquet{raw: data}

	r.pushStruct()
	for {
		id, ft, stop, err := r.readFieldHeader()
		if err != nil {
			t.Fatalf("decode parquet footer: %v", err)
		}
		if stop {
			break
		}
		switch id {
		case 2: // schema
			_, cnt, err := r.readListHeader()
			if err != nil {
				t.Fatalf("decode schema list: %v", err)
			}
			for i := 0; i < cnt; i++ {
				var name string
				r.pushStruct()
				for {
					sid, sft, sstop, err := r.readFieldHeader()
					if err != nil {
						t.Fatalf("decode schema elem: %v", err)
					}
					if sstop {
						break
					}
					if sid == 4 {
						name, err = r.readString()
						if err != nil {
							t.Fatalf("decode schema name: %v", err)
						}
					} else {
						if err := r.skipValue(sft); err != nil {
							t.Fatalf("skip schema field: %v", err)
						}
					}
				}
				if i > 0 {
					out.columns = append(out.columns, name)
				}
			}
		case 3: // num_rows
			v, err := r.readZigZag64()
			if err != nil {
				t.Fatalf("decode num_rows: %v", err)
			}
			out.numRows = v
		case 4: // row_groups
			_, rgCnt, err := r.readListHeader()
			if err != nil {
				t.Fatalf("decode row_groups: %v", err)
			}
			for i := 0; i < rgCnt; i++ {
				r.pushStruct()
				for {
					rid, rft, rstop, err := r.readFieldHeader()
					if err != nil {
						t.Fatalf("decode row_group: %v", err)
					}
					if rstop {
						break
					}
					if rid == 1 {
						_, ccCnt, err := r.readListHeader()
						if err != nil {
							t.Fatalf("decode columns: %v", err)
						}
						for j := 0; j < ccCnt; j++ {
							var off int64
							r.pushStruct()
							for {
								cid, cft, cstop, err := r.readFieldHeader()
								if err != nil {
									t.Fatalf("decode column chunk: %v", err)
								}
								if cstop {
									break
								}
								if cid == 2 {
									off, err = r.readZigZag64()
									if err != nil {
										t.Fatalf("decode file_offset: %v", err)
									}
								} else {
									if err := r.skipValue(cft); err != nil {
										t.Fatalf("skip column chunk field: %v", err)
									}
								}
							}
							out.offsets = append(out.offsets, off)
						}
					} else {
						if err := r.skipValue(rft); err != nil {
							t.Fatalf("skip row_group field: %v", err)
						}
					}
				}
			}
		default:
			if err := r.skipValue(ft); err != nil {
				t.Fatalf("skip footer field: %v", err)
			}
		}
	}
	return out
}

func decodeE2EPagePayload(t *testing.T, raw []byte, offset int64) (int32, []byte) {
	t.Helper()
	r := &e2eTCReader{data: raw[offset:]}
	var compSize, numVals int32
	r.pushStruct()
	for {
		id, ft, stop, err := r.readFieldHeader()
		if err != nil {
			t.Fatalf("decode page header: %v", err)
		}
		if stop {
			break
		}
		switch id {
		case 3:
			compSize, err = r.readZigZag32()
			if err != nil {
				t.Fatalf("decode compSize: %v", err)
			}
		case 5:
			r.pushStruct()
			for {
				did, dft, dstop, err := r.readFieldHeader()
				if err != nil {
					t.Fatalf("decode data_page_header: %v", err)
				}
				if dstop {
					break
				}
				if did == 1 {
					numVals, err = r.readZigZag32()
					if err != nil {
						t.Fatalf("decode numValues: %v", err)
					}
				} else {
					if err := r.skipValue(dft); err != nil {
						t.Fatalf("skip data_page field: %v", err)
					}
				}
			}
		default:
			if err := r.skipValue(ft); err != nil {
				t.Fatalf("skip page field: %v", err)
			}
		}
	}
	start := int(offset) + r.pos
	return numVals, raw[start : start+int(compSize)]
}

func decodePlainStrings(data []byte, count int) []string {
	out := make([]string, 0, count)
	pos := 0
	for i := 0; i < count; i++ {
		l := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
		pos += 4
		out = append(out, string(data[pos:pos+l]))
		pos += l
	}
	return out
}

// ---------------------------------------------------------------------------
// In-process gRPC ExportReadings backend over bufconn
// ---------------------------------------------------------------------------

type e2eLeafLabGRPCServer struct {
	leaflabapipb.UnimplementedLeafLabAPIServer
	t           *testing.T
	mu          sync.Mutex
	rows        []e2eExportRow
	audit       *threadSafeExportAudit
	calls       int
	lastAuthHdr string
	failMid     bool
	// sensorOwner, when set, models the API's ownership rule: a token minted by
	// scopedExportExchanger reads only its owner's sensors, and any other named
	// sensor is NotFound.
	sensorOwner map[int64]string
	// sharedBoards, when set, models view-only friend grants by recipient
	// subject: subject -> board id -> grant state. Shared rows keep only the
	// owner's name and drop their location, and are included on opt-in or when
	// the board (or one of its sensors) is named.
	sharedBoards map[string]map[int64]e2eSharedBoard
	// householdBoards models help-run household board shares: shared rows name
	// the owner and drop their location unless a household location grant also
	// covers the sensor.
	householdBoards map[string]map[int64]e2eSharedBoard
	// householdLocations models view-only household location shares by the
	// sensors currently placed in the shared location: those rows keep their
	// location_path and name the owner.
	householdLocations map[string]map[int64]e2eSharedBoard
	// revokeDuringStream ends the recipient's access after the first chunk.
	revokeDuringStream bool
}

// e2eSharedBoard is a recipient's view of one shared board.
type e2eSharedBoard struct {
	ownerDisplayName string
	active           bool
}

// scopedExportExchanger hands each subject a token that names it, so the backend
// can apply that subject's ownership.
type scopedExportExchanger struct{}

const scopedExportTokenPrefix = "scoped-token:"

func (scopedExportExchanger) Exchange(_ context.Context, subject string) (string, *grpcauth.Claims, error) {
	return scopedExportTokenPrefix + subject, &grpcauth.Claims{Subject: subject}, nil
}

// scopedExportSubject returns the subject named by an Authorization header
// minted by scopedExportExchanger, or "" when there is none.
func scopedExportSubject(header string) string {
	i := strings.Index(header, scopedExportTokenPrefix)
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(header[i+len(scopedExportTokenPrefix):])
}

func (s *e2eLeafLabGRPCServer) ExportReadings(req *leaflabapipb.ExportReadingsRequest, stream leaflabapipb.LeafLabAPI_ExportReadingsServer) error {
	s.mu.Lock()
	s.calls++
	failMid := s.failMid
	rows := append([]e2eExportRow(nil), s.rows...)
	if md, ok := metadata.FromIncomingContext(stream.Context()); ok {
		if vals := md.Get("authorization"); len(vals) > 0 {
			s.lastAuthHdr = vals[0]
		}
	}
	subject := scopedExportSubject(s.lastAuthHdr)
	sharedLeftOut := false
	if s.sensorOwner != nil {
		boardOf := make(map[int64]int64, len(rows))
		for _, row := range rows {
			boardOf[row.sensorID] = row.boardID
		}
		active := func(grants map[int64]e2eSharedBoard, id int64) (e2eSharedBoard, bool) {
			g, ok := grants[id]
			if !ok || !g.active {
				return e2eSharedBoard{}, false
			}
			return g, true
		}
		friendGranted := s.sharedBoards[subject]
		householdGranted := s.householdBoards[subject]
		locationGranted := s.householdLocations[subject]
		ownedBoard := func(boardID int64) bool {
			if subject == "" {
				return false
			}
			for _, row := range rows {
				if row.boardID == boardID && s.sensorOwner[row.sensorID] == subject {
					return true
				}
			}
			return false
		}
		ownedSensor := func(sensorID int64) bool { return subject != "" && s.sensorOwner[sensorID] == subject }
		boardGranted := func(boardID int64) (e2eSharedBoard, bool) {
			if g, ok := active(householdGranted, boardID); ok {
				return g, true
			}
			return active(friendGranted, boardID)
		}
		sensorGranted := func(sensorID int64) (e2eSharedBoard, bool) {
			if g, ok := active(locationGranted, sensorID); ok {
				return g, true
			}
			return boardGranted(boardOf[sensorID])
		}
		for _, id := range req.GetFilter().GetSensorIds() {
			if ownedSensor(id) {
				continue
			}
			if _, ok := sensorGranted(id); !ok {
				s.mu.Unlock()
				return status.Errorf(codes.NotFound, "sensor %d not found", id)
			}
		}
		namedBoards := map[int64]bool{}
		for _, id := range req.GetFilter().GetBoardIds() {
			namedBoards[id] = true
			if ownedBoard(id) {
				continue
			}
			if _, ok := boardGranted(id); !ok {
				s.mu.Unlock()
				return status.Errorf(codes.NotFound, "board %d not found", id)
			}
		}
		for _, id := range req.GetFilter().GetSensorIds() {
			namedBoards[boardOf[id]] = true
		}
		includeShared := req.GetIncludeShared()
		restrict := len(req.GetFilter().GetBoardIds()) > 0 || len(req.GetFilter().GetSensorIds()) > 0
		filtered := rows[:0:0]
		for _, row := range rows {
			if restrict && !namedBoards[row.boardID] {
				continue
			}
			if ownedSensor(row.sensorID) {
				filtered = append(filtered, row)
				continue
			}
			locGrant, onSharedLocation := active(locationGranted, row.sensorID)
			boardGrant, onSharedBoard := boardGranted(row.boardID)
			if onSharedLocation {
				if includeShared || namedBoards[row.boardID] {
					row.ownerDisplayName = locGrant.ownerDisplayName
					filtered = append(filtered, row)
					continue
				}
				sharedLeftOut = true
				continue
			}
			if !onSharedBoard {
				continue
			}
			if includeShared || namedBoards[row.boardID] {
				if _, ok := active(locationGranted, row.sensorID); !ok {
					row.locationPath = ""
				}
				row.ownerDisplayName = boardGrant.ownerDisplayName
				filtered = append(filtered, row)
				continue
			}
			sharedLeftOut = true
		}
		if restrict {
			sharedLeftOut = false
		}
		rows = filtered
	}
	revokeDuringStream := s.revokeDuringStream
	s.mu.Unlock()

	now := time.Now().UTC()
	var formatName string
	var payload []byte
	switch req.Format {
	case leaflabapipb.ExportFormat_EXPORT_FORMAT_CSV:
		formatName = "csv"
		payload = encodeE2ECSV(s.t, rows)
	case leaflabapipb.ExportFormat_EXPORT_FORMAT_PARQUET:
		formatName = "parquet"
		payload = encodeE2EParquet(rows)
	default:
		return status.Error(codes.InvalidArgument, "unsupported format")
	}

	start := req.From.AsTime().UTC()
	end := req.To.AsTime().UTC()
	if failMid {
		if err := stream.Send(&leaflabapipb.ExportReadingsChunk{
			Start:   timestamppb.New(start),
			End:     timestamppb.New(end),
			Zone:    "UTC",
			Payload: []byte("recorded_at,value\n"),
		}); err != nil {
			return err
		}
		return status.Error(codes.Internal, "simulated mid-stream backend failure")
	}

	// Send across two chunks to exercise streaming transfer over TLS.
	mid := len(payload) / 2
	if err := stream.Send(&leaflabapipb.ExportReadingsChunk{
		Start:         timestamppb.New(start),
		End:           timestamppb.New(end),
		Zone:          "UTC",
		Payload:       payload[:mid],
		RowCount:      int64(len(rows)),
		SharedLeftOut: sharedLeftOut,
	}); err != nil {
		return err
	}
	if revokeDuringStream {
		return status.Error(codes.PermissionDenied, "access to exported content ended")
	}
	if err := stream.Send(&leaflabapipb.ExportReadingsChunk{
		Payload: payload[mid:],
	}); err != nil {
		return err
	}

	rc := int64(len(rows))
	_ = s.audit.RecordExportAudit(stream.Context(), exportAuditEntry{
		RequestedAt: &now,
		RangeStart:  &start,
		RangeEnd:    &end,
		Format:      strPtr(formatName),
		RowCount:    &rc,
		Outcome:     "ok",
	})
	return nil
}

func (s *e2eLeafLabGRPCServer) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *e2eLeafLabGRPCServer) authHeader() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastAuthHdr
}

func (s *e2eLeafLabGRPCServer) setFailMid(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failMid = v
}

// ---------------------------------------------------------------------------
// E2E HTTPS export harness
// ---------------------------------------------------------------------------

type exportE2EEnv struct {
	tlsSrv    *httptest.Server
	client    *http.Client
	store     *memNamedCredStore
	audit     *threadSafeExportAudit
	backend   *e2eLeafLabGRPCServer
	exchanger *fakeExportExchanger
	rows      []e2eExportRow
}

func newExportE2EEnv(t *testing.T) *exportE2EEnv {
	t.Helper()
	return newExportE2EEnvWith(t, &fakeExportExchanger{token: "eyJhbGciOiJSUzI1NiJ9.e2e-grant-payload.sig"})
}

// newExportE2EEnvWith builds the HTTPS export stack with the given grant exchanger.
// env.exchanger is set only when it is the default fake.
func newExportE2EEnvWith(t *testing.T, exchanger exportTokenExchanger) *exportE2EEnv {
	t.Helper()

	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	rows := []e2eExportRow{
		{
			recordedAt:        base.Add(1 * time.Minute),
			value:             22.5,
			unit:              "C",
			sensorType:        "temperature",
			sensorID:          1,
			sensorName:        "Bench Temp",
			boardID:           10,
			boardName:         "bench-board",
			locationPath:      "Greenhouse / Shelf A",
			placementInferred: false,
			ownerDisplayName:  "Alice Owner",
			isInvalid:         false,
		},
		{
			recordedAt:        base.Add(2 * time.Minute),
			value:             -999.0,
			unit:              "C",
			sensorType:        "temperature",
			sensorID:          1,
			sensorName:        "Bench Temp",
			boardID:           10,
			boardName:         "bench-board",
			locationPath:      "Greenhouse / Shelf A",
			placementInferred: true,
			ownerDisplayName:  "Alice Owner",
			isInvalid:         true,
		},
	}

	audit := &threadSafeExportAudit{}
	backend := &e2eLeafLabGRPCServer{t: t, rows: rows, audit: audit}
	lis := bufconn.Listen(e2eBufSize)
	gs := grpc.NewServer()
	leaflabapipb.RegisterLeafLabAPIServer(gs, backend)
	go func() {
		_ = gs.Serve(lis)
	}()
	t.Cleanup(func() {
		gs.Stop()
		_ = lis.Close()
	})

	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return lis.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpcauth.NewUserTokenDialOption(grpcauth.AuthModeOIDC),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "e2e-test-secret",
		SessionName:   "leaflab-ui-e2e",
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}

	store := newMemNamedCredStore()
	app := &App{
		config:          &Config{AuthMode: "none"},
		auth:            authn,
		api:             &LeafLabClient{api: leaflabapipb.NewLeafLabAPIClient(conn)},
		apiTokens:       store,
		exportExchanger: exchanger,
		exportAudit:     audit,
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)

	tlsSrv := httptest.NewTLSServer(mux)
	t.Cleanup(tlsSrv.Close)

	fake, _ := exchanger.(*fakeExportExchanger)
	return &exportE2EEnv{
		tlsSrv:    tlsSrv,
		client:    tlsSrv.Client(),
		store:     store,
		audit:     audit,
		backend:   backend,
		exchanger: fake,
		rows:      rows,
	}
}

func (e *exportE2EEnv) exportURL(format string) string {
	q := url.Values{
		"format":    {format},
		"sensor_id": {"1"},
		"from":      {"2026-12-29T09:00:00Z"},
		"to":        {"2026-12-29T11:00:00Z"},
	}
	return e.tlsSrv.URL + "/api/v1/export?" + q.Encode()
}

func (e *exportE2EEnv) doExport(t *testing.T, target, bearer string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("HTTPS GET %s: %v", target, err)
	}
	return resp
}

// TestExportHTTPS_EndToEnd verifies the full /api/v1/export flow over HTTPS
// against an in-process gRPC backend: notebook credential first-use, CSV and
// Parquet parity, revocation, agent origin refusal, URL-carried token refusal,
// audit recording without raw credentials, and mid-stream abort semantics.
func TestExportHTTPS_EndToEnd(t *testing.T) {
	env := newExportE2EEnv(t)

	// 1. Minted notebook credential (OriginNamed) works on first use with zero
	//    prior agent (OriginSignIn) credentials.
	notebookToken, notebookCred, err := env.store.MintNamed(context.Background(), "dev-user", "analysis-nb")
	if err != nil {
		t.Fatalf("MintNamed: %v", err)
	}
	if env.store.countByOrigin(apitoken.OriginSignIn) != 0 {
		t.Fatalf("expected zero prior agent credentials")
	}

	csvResp := env.doExport(t, env.exportURL("csv"), notebookToken)
	csvBody, err := io.ReadAll(csvResp.Body)
	_ = csvResp.Body.Close()
	if err != nil {
		t.Fatalf("read CSV body: %v", err)
	}
	if csvResp.StatusCode != http.StatusOK {
		t.Fatalf("CSV status = %d, want 200; body=%q", csvResp.StatusCode, string(csvBody))
	}
	if got := csvResp.Header.Get("Content-Type"); got != "text/csv" {
		t.Errorf("CSV Content-Type = %q, want text/csv", got)
	}
	if got := env.backend.authHeader(); got != "Bearer "+env.exchanger.token {
		t.Errorf("gRPC authorization metadata = %q, want exchanged grant JWT", got)
	}

	csvRecords, err := csv.NewReader(bytes.NewReader(csvBody)).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(csvRecords) != 1+len(env.rows) {
		t.Fatalf("CSV rows = %d, want %d", len(csvRecords), 1+len(env.rows))
	}
	for i, col := range e2eExportColumns {
		if csvRecords[0][i] != col {
			t.Fatalf("CSV col[%d] = %q, want %q", i, csvRecords[0][i], col)
		}
	}

	// 2. Parquet response matches CSV columns and row values.
	pqResp := env.doExport(t, env.exportURL("parquet"), notebookToken)
	pqBody, err := io.ReadAll(pqResp.Body)
	_ = pqResp.Body.Close()
	if err != nil {
		t.Fatalf("read Parquet body: %v", err)
	}
	if pqResp.StatusCode != http.StatusOK {
		t.Fatalf("Parquet status = %d, want 200; body=%q", pqResp.StatusCode, string(pqBody))
	}
	if got := pqResp.Header.Get("Content-Type"); got != "application/vnd.apache.parquet" {
		t.Errorf("Parquet Content-Type = %q, want application/vnd.apache.parquet", got)
	}

	pq := decodeE2EParquet(t, pqBody)
	if len(pq.columns) != len(csvRecords[0]) {
		t.Fatalf("Parquet columns = %d, want %d", len(pq.columns), len(csvRecords[0]))
	}
	for i, col := range csvRecords[0] {
		if pq.columns[i] != col {
			t.Errorf("Parquet col[%d] = %q, want CSV col %q", i, pq.columns[i], col)
		}
	}
	if pq.numRows != int64(len(csvRecords)-1) {
		t.Fatalf("Parquet numRows = %d, want %d", pq.numRows, len(csvRecords)-1)
	}

	// Verify key decoded Parquet column values match CSV row-for-row.
	_, tsPayload := decodeE2EPagePayload(t, pq.raw, pq.offsets[0])
	_, valPayload := decodeE2EPagePayload(t, pq.raw, pq.offsets[1])
	_, unitPayload := decodeE2EPagePayload(t, pq.raw, pq.offsets[2])
	_, ownerPayload := decodeE2EPagePayload(t, pq.raw, pq.offsets[10])
	_, invPayload := decodeE2EPagePayload(t, pq.raw, pq.offsets[11])
	units := decodePlainStrings(unitPayload, int(pq.numRows))
	owners := decodePlainStrings(ownerPayload, int(pq.numRows))
	for i := 0; i < int(pq.numRows); i++ {
		row := csvRecords[i+1]
		pqTS := time.Unix(0, int64(binary.LittleEndian.Uint64(tsPayload[i*8:]))).UTC().Format(time.RFC3339Nano)
		if pqTS != row[0] {
			t.Errorf("row[%d] recorded_at parquet=%q csv=%q", i, pqTS, row[0])
		}
		pqVal := math.Float64frombits(binary.LittleEndian.Uint64(valPayload[i*8:]))
		csvVal, err := strconv.ParseFloat(row[1], 64)
		if err != nil || pqVal != csvVal {
			t.Errorf("row[%d] value parquet=%v csv=%q (err=%v)", i, pqVal, row[1], err)
		}
		if units[i] != row[2] {
			t.Errorf("row[%d] unit parquet=%q csv=%q", i, units[i], row[2])
		}
		if owners[i] != row[10] {
			t.Errorf("row[%d] owner_display_name parquet=%q csv=%q", i, owners[i], row[10])
		}
		pqInv := (invPayload[i/8] & (1 << (uint(i) % 8))) != 0
		if strconv.FormatBool(pqInv) != row[11] {
			t.Errorf("row[%d] is_invalid parquet=%v csv=%q", i, pqInv, row[11])
		}
	}

	callsAfterValid := env.backend.callCount()

	// 3. URL-carried credential is rejected with 401 and backend is not called.
	urlTokenTarget := env.exportURL("csv") + "&token=" + url.QueryEscape(notebookToken)
	urlResp := env.doExport(t, urlTokenTarget, notebookToken)
	urlBody, _ := io.ReadAll(urlResp.Body)
	_ = urlResp.Body.Close()
	if urlResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("URL token status = %d, want 401; body=%q", urlResp.StatusCode, string(urlBody))
	}
	if strings.Contains(string(urlBody), notebookToken) {
		t.Fatalf("URL token response leaked raw credential")
	}
	if env.backend.callCount() != callsAfterValid {
		t.Fatalf("backend must not be called for URL-carried credential")
	}

	// 4. Agent (OriginSignIn) credential is rejected with 403 and no data.
	agentToken, _, err := env.store.Mint(context.Background(), "dev-user")
	if err != nil {
		t.Fatalf("Mint agent credential: %v", err)
	}
	agentResp := env.doExport(t, env.exportURL("csv"), agentToken)
	agentBody, _ := io.ReadAll(agentResp.Body)
	_ = agentResp.Body.Close()
	if agentResp.StatusCode != http.StatusForbidden {
		t.Fatalf("agent token status = %d, want 403; body=%q", agentResp.StatusCode, string(agentBody))
	}
	if strings.Contains(string(agentBody), "recorded_at") || strings.Contains(string(agentBody), agentToken) {
		t.Fatalf("agent token response leaked data or raw credential: %q", string(agentBody))
	}
	if env.backend.callCount() != callsAfterValid {
		t.Fatalf("backend must not be called for agent sign_in credential")
	}

	// 5. Revoked notebook credential is rejected with 401.
	revReq, _ := http.NewRequest(http.MethodPost, env.tlsSrv.URL+"/notebooks/"+notebookCred.ID.String()+"/revoke", nil)
	noRedirect := *env.client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	revResp, err := noRedirect.Do(revReq)
	if err != nil {
		t.Fatalf("POST revoke: %v", err)
	}
	_ = revResp.Body.Close()
	if revResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("revoke status = %d, want 303", revResp.StatusCode)
	}

	revokedResp := env.doExport(t, env.exportURL("csv"), notebookToken)
	revokedBody, _ := io.ReadAll(revokedResp.Body)
	_ = revokedResp.Body.Close()
	if revokedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token status = %d, want 401; body=%q", revokedResp.StatusCode, string(revokedBody))
	}
	if strings.Contains(string(revokedBody), "recorded_at") || strings.Contains(string(revokedBody), notebookToken) {
		t.Fatalf("revoked token response leaked data or raw credential: %q", string(revokedBody))
	}
	if env.backend.callCount() != callsAfterValid {
		t.Fatalf("backend must not be called for revoked credential")
	}

	// 6. Audit rows recorded for both successful and refused requests with zero raw credentials.
	audits := env.audit.snapshot()
	// Expected: 2 ok (CSV + Parquet), 1 query_token_rejected, 1 wrong_origin, 1 invalid_credential.
	if len(audits) != 5 {
		t.Fatalf("audit entries = %d, want 5", len(audits))
	}
	assertNoRawTokenInAudit(t, audits, notebookToken, agentToken)

	var okCount, queryRejected, wrongOrigin, invalidCred int
	for _, a := range audits {
		switch {
		case a.Outcome == "ok":
			okCount++
		case a.ErrorCode != nil && *a.ErrorCode == "query_token_rejected":
			queryRejected++
		case a.ErrorCode != nil && *a.ErrorCode == "wrong_origin":
			wrongOrigin++
		case a.ErrorCode != nil && *a.ErrorCode == "invalid_credential":
			invalidCred++
		}
	}
	if okCount != 2 || queryRejected != 1 || wrongOrigin != 1 || invalidCred != 1 {
		t.Fatalf("unexpected audit breakdown: ok=%d query=%d wrong_origin=%d invalid_cred=%d",
			okCount, queryRejected, wrongOrigin, invalidCred)
	}

	// 7. Simulated mid-stream backend failure aborts the HTTPS response rather
	//    than returning a clean EOF to the client.
	freshToken, _, err := env.store.MintNamed(context.Background(), "dev-user", "abort-nb")
	if err != nil {
		t.Fatalf("MintNamed abort-nb: %v", err)
	}
	env.backend.setFailMid(true)
	abortResp := env.doExport(t, env.exportURL("csv"), freshToken)
	_, readErr := io.ReadAll(abortResp.Body)
	_ = abortResp.Body.Close()
	if abortResp.StatusCode != http.StatusOK {
		t.Fatalf("mid-stream abort initial status = %d, want 200", abortResp.StatusCode)
	}
	if readErr == nil {
		t.Fatalf("expected aborted HTTPS body read error on mid-stream failure, got clean EOF")
	}
}

// TestExportHTTPS_NotebookSeesOnlyOwnRows checks the notebook-credential route
// through /api/v1/export: each notebook sees only its owner's rows, another
// owner's sensor id is a 404, and an agent sign-in credential is still refused.
func TestExportHTTPS_NotebookSeesOnlyOwnRows(t *testing.T) {
	env := newExportE2EEnvWith(t, scopedExportExchanger{})
	env.backend.sensorOwner = map[int64]string{1: "alice-sub", 2: "bob-sub"}
	bobRow := env.rows[0]
	bobRow.sensorID = 2
	bobRow.sensorName = "Bob Temp"
	bobRow.boardID = 20
	bobRow.boardName = "bob-board"
	bobRow.locationPath = ""
	bobRow.ownerDisplayName = ""
	env.backend.rows = append(env.backend.rows, bobRow)

	ctx := context.Background()
	aliceToken, _, err := env.store.MintNamed(ctx, "alice-sub", "alice-nb")
	if err != nil {
		t.Fatalf("MintNamed alice: %v", err)
	}
	bobToken, _, err := env.store.MintNamed(ctx, "bob-sub", "bob-nb")
	if err != nil {
		t.Fatalf("MintNamed bob: %v", err)
	}

	exportFor := func(sensorIDs ...string) string {
		q := url.Values{
			"format":    {"csv"},
			"sensor_id": sensorIDs,
			"from":      {"2026-12-29T09:00:00Z"},
			"to":        {"2026-12-29T11:00:00Z"},
		}
		return env.tlsSrv.URL + "/api/v1/export?" + q.Encode()
	}
	readCSV := func(t *testing.T, resp *http.Response) [][]string {
		t.Helper()
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%q", resp.StatusCode, string(body))
		}
		records, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("parse CSV: %v", err)
		}
		return records
	}
	assertNotFound := func(t *testing.T, resp *http.Response) {
		t.Helper()
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%q", resp.StatusCode, string(body))
		}
		if strings.Contains(string(body), "recorded_at") {
			t.Fatalf("404 response carried data: %q", string(body))
		}
	}

	// Alice's own sensor: header plus her two rows, none of Bob's.
	records := readCSV(t, env.doExport(t, exportFor("1"), aliceToken))
	if len(records) != 3 {
		t.Fatalf("alice rows = %d, want header + 2", len(records)-1)
	}
	for _, rec := range records[1:] {
		if rec[4] != "1" {
			t.Fatalf("alice received sensor %s, want only sensor 1", rec[4])
		}
	}

	// Alice naming Bob's sensor, alone or with her own, is a 404.
	assertNotFound(t, env.doExport(t, exportFor("2"), aliceToken))
	assertNotFound(t, env.doExport(t, exportFor("1", "2"), aliceToken))

	// Bob sees only his sensor and is refused Alice's.
	bobRecords := readCSV(t, env.doExport(t, exportFor("2"), bobToken))
	if len(bobRecords) != 2 {
		t.Fatalf("bob rows = %d, want header + 1", len(bobRecords)-1)
	}
	assertNotFound(t, env.doExport(t, exportFor("1"), bobToken))

	// An agent sign-in credential is refused before the backend runs.
	agentToken, _, err := env.store.Mint(ctx, "alice-sub")
	if err != nil {
		t.Fatalf("Mint agent: %v", err)
	}
	calls := env.backend.callCount()
	agentResp := env.doExport(t, exportFor("1"), agentToken)
	_ = agentResp.Body.Close()
	if agentResp.StatusCode != http.StatusForbidden {
		t.Fatalf("agent status = %d, want 403", agentResp.StatusCode)
	}
	if env.backend.callCount() != calls {
		t.Fatalf("backend called for an agent credential")
	}
}

// TestExportHTTPS_NotebookSharedContentOptIn drives the notebook-credential
// export route as a recipient of a friend-shared board: own rows only by
// default with a notice, shared rows on include-shared or a named item, owner
// naming on every row, and visible failure once the share ends.
func TestExportHTTPS_NotebookSharedContentOptIn(t *testing.T) {
	env := newExportE2EEnvWith(t, scopedExportExchanger{})
	env.backend.sensorOwner = map[int64]string{1: "alice-sub", 2: "bob-sub"}
	bobRow := env.rows[0]
	bobRow.sensorID = 2
	bobRow.sensorName = "Bob Temp"
	bobRow.boardID = 20
	bobRow.boardName = "bob-board"
	bobRow.locationPath = "Bob's Shed / Shelf 1"
	bobRow.ownerDisplayName = "Bob Owner"
	env.backend.rows = append(env.backend.rows, bobRow)
	grant := e2eSharedBoard{ownerDisplayName: "Bob Owner", active: true}
	env.backend.sharedBoards = map[string]map[int64]e2eSharedBoard{
		"alice-sub": {20: grant},
	}

	ctx := context.Background()
	aliceToken, _, err := env.store.MintNamed(ctx, "alice-sub", "alice-nb")
	if err != nil {
		t.Fatalf("MintNamed alice: %v", err)
	}

	exportFor := func(params map[string][]string) string {
		q := url.Values{
			"format": {"csv"},
			"from":   {"2026-12-29T09:00:00Z"},
			"to":     {"2026-12-29T11:00:00Z"},
		}
		for k, v := range params {
			q[k] = v
		}
		return env.tlsSrv.URL + "/api/v1/export?" + q.Encode()
	}
	readCSV := func(t *testing.T, resp *http.Response) ([][]string, []byte) {
		t.Helper()
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%q", resp.StatusCode, string(body))
		}
		records, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("parse CSV: %v", err)
		}
		return records, body
	}

	// Default: own rows only, shared content left out and announced.
	defResp := env.doExport(t, exportFor(map[string][]string{"sensor_type": {"temperature"}}), aliceToken)
	defRecords, defBody := readCSV(t, defResp)
	if got := defResp.Header.Get("X-Export-Shared-Left-Out"); got != "true" {
		t.Fatalf("X-Export-Shared-Left-Out = %q, want true; body=%q", got, string(defBody))
	}
	if len(defRecords) != 3 {
		t.Fatalf("default rows = %d, want header + 2 own rows", len(defRecords)-1)
	}
	for _, rec := range defRecords[1:] {
		if rec[6] != "10" {
			t.Fatalf("default export carried board %s, want only own board 10", rec[6])
		}
		if rec[10] != "Alice Owner" {
			t.Fatalf("default row owner_display_name = %q, want Alice Owner", rec[10])
		}
	}

	// Opt-in: shared rows join, keep their owner's name and drop location, and
	// the notice goes away.
	optResp := env.doExport(t, exportFor(map[string][]string{
		"sensor_type":    {"temperature"},
		"include-shared": {"true"},
	}), aliceToken)
	optRecords, optBody := readCSV(t, optResp)
	if got := optResp.Header.Get("X-Export-Shared-Left-Out"); got != "" {
		t.Fatalf("X-Export-Shared-Left-Out = %q, want absent when included; body=%q", got, string(optBody))
	}
	if len(optRecords) != 4 {
		t.Fatalf("opt-in rows = %d, want header + 3 rows", len(optRecords)-1)
	}
	var sharedRow []string
	for _, rec := range optRecords[1:] {
		if rec[6] == "20" {
			sharedRow = rec
		}
	}
	if sharedRow == nil {
		t.Fatalf("opt-in export missing shared board 20 row; body=%q", string(optBody))
	}
	if sharedRow[10] != "Bob Owner" {
		t.Fatalf("shared row owner_display_name = %q, want Bob Owner", sharedRow[10])
	}
	if sharedRow[8] != "" {
		t.Fatalf("shared row location_path = %q, want empty", sharedRow[8])
	}

	// Named item: naming the shared board brings it in without include-shared.
	namedBoardResp := env.doExport(t, exportFor(map[string][]string{"board_id": {"20"}}), aliceToken)
	namedBoardRecords, _ := readCSV(t, namedBoardResp)
	if got := namedBoardResp.Header.Get("X-Export-Shared-Left-Out"); got != "" {
		t.Fatalf("named board notice = %q, want absent", got)
	}
	if len(namedBoardRecords) != 2 {
		t.Fatalf("named board rows = %d, want header + 1 shared row", len(namedBoardRecords)-1)
	}
	namedSensorResp := env.doExport(t, exportFor(map[string][]string{"sensor_id": {"2"}}), aliceToken)
	namedSensorRecords, _ := readCSV(t, namedSensorResp)
	if len(namedSensorRecords) != 2 {
		t.Fatalf("named sensor rows = %d, want header + 1 shared row", len(namedSensorRecords)-1)
	}

	// The audit selection records the include-shared choice on a refused
	// request (the backend owns success audit).
	badResp := env.doExport(t, exportFor(map[string][]string{
		"sensor_type":    {"temperature"},
		"include-shared": {"true"},
		"period":         {"today"},
	}), aliceToken)
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("include-shared with period+from status = %d, want 400", badResp.StatusCode)
	}
	var sawIncludeShared bool
	for _, entry := range env.audit.snapshot() {
		if strings.Contains(string(entry.SelectionJSON), `"include_shared":true`) {
			sawIncludeShared = true
		}
	}
	if !sawIncludeShared {
		t.Fatalf("audit selection never recorded include_shared=true")
	}

	// Access ends before the download: the named board is gone and a default
	// export silently drops to own rows with no stale notice.
	env.backend.sharedBoards["alice-sub"][20] = e2eSharedBoard{ownerDisplayName: "Bob Owner", active: false}
	endedResp := env.doExport(t, exportFor(map[string][]string{"board_id": {"20"}}), aliceToken)
	endedBody, _ := io.ReadAll(endedResp.Body)
	_ = endedResp.Body.Close()
	if endedResp.StatusCode != http.StatusNotFound {
		t.Fatalf("ended-share named board status = %d, want 404; body=%q", endedResp.StatusCode, string(endedBody))
	}
	if strings.Contains(string(endedBody), "recorded_at") {
		t.Fatalf("ended-share 404 carried data: %q", string(endedBody))
	}
	afterEndResp := env.doExport(t, exportFor(map[string][]string{"sensor_type": {"temperature"}}), aliceToken)
	afterEndRecords, _ := readCSV(t, afterEndResp)
	if len(afterEndRecords) != 3 {
		t.Fatalf("after-end rows = %d, want header + 2 own rows", len(afterEndRecords)-1)
	}
	if got := afterEndResp.Header.Get("X-Export-Shared-Left-Out"); got != "" {
		t.Fatalf("after-end notice = %q, want absent once no share remains", got)
	}

	// Access ends during the download: the response is aborted, never a clean
	// short file.
	env.backend.sharedBoards["alice-sub"][20] = grant
	env.backend.revokeDuringStream = true
	midResp := env.doExport(t, exportFor(map[string][]string{
		"sensor_type":    {"temperature"},
		"include-shared": {"true"},
	}), aliceToken)
	_, readErr := io.ReadAll(midResp.Body)
	_ = midResp.Body.Close()
	if midResp.StatusCode != http.StatusOK {
		t.Fatalf("mid-stream revoke initial status = %d, want 200", midResp.StatusCode)
	}
	if readErr == nil {
		t.Fatalf("expected aborted HTTPS body read error when share ended mid-stream, got clean EOF")
	}
}

// TestExportHTTPS_CallerMatrix drives both export formats through the caller
// matrix as the owner, an active friend, a former grantee and an unrelated
// user: own-only default with the left-out header, owner naming on shared
// rows, named-item opt-in and nonexistent items once access has ended.
func TestExportHTTPS_CallerMatrix(t *testing.T) {
	env := newExportE2EEnvWith(t, scopedExportExchanger{})
	env.backend.sensorOwner = map[int64]string{1: "alice-sub", 2: "bob-sub", 3: "bob-sub"}
	sharedRow := env.rows[0]
	sharedRow.sensorID = 2
	sharedRow.sensorName = "Bob Temp"
	sharedRow.boardID = 20
	sharedRow.boardName = "bob-board"
	sharedRow.locationPath = "Bob's Shed"
	sharedRow.ownerDisplayName = "Bob Owner"
	env.rows = append(env.rows, sharedRow)
	env.backend.rows = append(env.backend.rows, sharedRow)
	// Bob also shares a location with his household: sensor 3 sits there.
	locationRow := env.rows[0]
	locationRow.sensorID = 3
	locationRow.sensorName = "Greenhouse Temp"
	locationRow.boardID = 21
	locationRow.boardName = "bob-greenhouse-board"
	locationRow.locationPath = "Bob's Greenhouse"
	locationRow.ownerDisplayName = "Bob Owner"
	env.rows = append(env.rows, locationRow)
	env.backend.rows = append(env.backend.rows, locationRow)
	grant := e2eSharedBoard{ownerDisplayName: "Bob Owner", active: true}
	ended := e2eSharedBoard{ownerDisplayName: "Bob Owner", active: false}
	env.backend.sharedBoards = map[string]map[int64]e2eSharedBoard{
		"carol-sub": {20: grant},
		// dave is the former grantee: inactive grant row.
		"dave-sub": {20: ended},
	}
	env.backend.householdBoards = map[string]map[int64]e2eSharedBoard{
		// frank is a household member helping run board 20.
		"frank-sub": {20: grant},
		// hank is a former member: the ended grant stays inactive.
		"hank-sub": {20: ended},
	}
	env.backend.householdLocations = map[string]map[int64]e2eSharedBoard{
		// frank and gina reach the owner's sensor 3 through the shared location.
		"frank-sub": {3: grant},
		"gina-sub":  {3: grant},
		"hank-sub":  {3: ended},
	}

	ctx := context.Background()
	tokens := map[string]string{}
	for _, sub := range []string{"alice-sub", "carol-sub", "dave-sub", "erin-sub", "frank-sub", "gina-sub", "hank-sub"} {
		raw, _, err := env.store.MintNamed(ctx, sub, sub+"-nb")
		if err != nil {
			t.Fatalf("MintNamed %s: %v", sub, err)
		}
		tokens[sub] = raw
	}
	exportFor := func(format string, params map[string][]string) string {
		q := url.Values{
			"format": {format},
			"from":   {"2026-12-29T09:00:00Z"},
			"to":     {"2026-12-29T11:00:00Z"},
		}
		for k, v := range params {
			q[k] = v
		}
		return env.tlsSrv.URL + "/api/v1/export?" + q.Encode()
	}
	readRows := func(t *testing.T, resp *http.Response) [][]string {
		t.Helper()
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%q", resp.StatusCode, string(body))
		}
		rows, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("parse CSV: %v", err)
		}
		return rows
	}

	for _, format := range []string{"csv", "parquet"} {
		t.Run(format, func(t *testing.T) {
			// Owner: own rows only, no shared notice because no grant exists.
			ownResp := env.doExport(t, exportFor(format, map[string][]string{"sensor_type": {"temperature"}}), tokens["alice-sub"])
			if ownResp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(ownResp.Body)
				t.Fatalf("owner status = %d, want 200; body=%q", ownResp.StatusCode, string(body))
			}
			if got := ownResp.Header.Get("X-Export-Shared-Left-Out"); got != "" {
				t.Fatalf("owner without a grant notice = %q, want absent", got)
			}
			if format == "csv" {
				rows := readRows(t, ownResp)
				if len(rows) != 3 {
					t.Fatalf("owner rows = %d, want header + 2 own rows", len(rows)-1)
				}
				for _, rec := range rows[1:] {
					if rec[6] != "10" || rec[10] != "Alice Owner" {
						t.Fatalf("owner row = %v, want own board 10 owned by Alice Owner", rec)
					}
				}
			} else {
				_, _ = io.ReadAll(ownResp.Body)
				_ = ownResp.Body.Close()
			}

			// Friend: own-only default leaves the shared row out and says so.
			defResp := env.doExport(t, exportFor(format, map[string][]string{"sensor_type": {"temperature"}}), tokens["carol-sub"])
			if defResp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(defResp.Body)
				t.Fatalf("friend default status = %d, want 200; body=%q", defResp.StatusCode, string(body))
			}
			if got := defResp.Header.Get("X-Export-Shared-Left-Out"); got != "true" {
				t.Fatalf("friend default notice = %q, want true", got)
			}
			if format == "csv" {
				rows := readRows(t, defResp)
				if len(rows) != 1 {
					t.Fatalf("friend default rows = %d, want header only", len(rows)-1)
				}
			} else {
				_, _ = io.ReadAll(defResp.Body)
				_ = defResp.Body.Close()
			}

			// Friend opt-in: shared row joins and names its owner without location.
			optResp := env.doExport(t, exportFor(format, map[string][]string{
				"sensor_type": {"temperature"}, "include-shared": {"true"},
			}), tokens["carol-sub"])
			if optResp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(optResp.Body)
				t.Fatalf("friend opt-in status = %d, want 200; body=%q", optResp.StatusCode, string(body))
			}
			if got := optResp.Header.Get("X-Export-Shared-Left-Out"); got != "" {
				t.Fatalf("friend opt-in notice = %q, want absent", got)
			}
			if format == "csv" {
				rows := readRows(t, optResp)
				if len(rows) != 2 {
					t.Fatalf("friend opt-in rows = %d, want header + shared row", len(rows)-1)
				}
				rec := rows[1]
				if rec[6] != "20" || rec[10] != "Bob Owner" || rec[8] != "" {
					t.Fatalf("friend shared row = %v, want board 20, owner Bob Owner, empty location", rec)
				}
			} else {
				_, _ = io.ReadAll(optResp.Body)
				_ = optResp.Body.Close()
			}

			// Friend naming the shared board brings it in without include-shared.
			namedResp := env.doExport(t, exportFor(format, map[string][]string{"board_id": {"20"}}), tokens["carol-sub"])
			if namedResp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(namedResp.Body)
				t.Fatalf("friend named status = %d, want 200; body=%q", namedResp.StatusCode, string(body))
			}
			_, _ = io.ReadAll(namedResp.Body)
			_ = namedResp.Body.Close()

			// Former grantee and unrelated user get no shared row and no stale notice.
			for _, sub := range []string{"dave-sub", "erin-sub"} {
				resp := env.doExport(t, exportFor(format, map[string][]string{"sensor_type": {"temperature"}}), tokens[sub])
				if resp.StatusCode != http.StatusOK {
					body, _ := io.ReadAll(resp.Body)
					t.Fatalf("%s default status = %d, want 200; body=%q", sub, resp.StatusCode, string(body))
				}
				if got := resp.Header.Get("X-Export-Shared-Left-Out"); got != "" {
					t.Fatalf("%s default notice = %q, want absent", sub, got)
				}
				if format == "csv" {
					rows := readRows(t, resp)
					if len(rows) != 1 {
						t.Fatalf("%s default rows = %d, want header only", sub, len(rows)-1)
					}
				} else {
					_, _ = io.ReadAll(resp.Body)
					_ = resp.Body.Close()
				}
				named := env.doExport(t, exportFor(format, map[string][]string{"board_id": {"20"}}), tokens[sub])
				body, _ := io.ReadAll(named.Body)
				_ = named.Body.Close()
				if named.StatusCode != http.StatusNotFound {
					t.Fatalf("%s named shared board status = %d, want 404; body=%q", sub, named.StatusCode, string(body))
				}
				if strings.Contains(string(body), "recorded_at") || strings.Contains(string(body), "Bob Owner") {
					t.Fatalf("%s 404 carried data: %q", sub, string(body))
				}
			}

			readOwnerRow := func(t *testing.T, resp *http.Response, wantRows int) [][]string {
				t.Helper()
				if resp.StatusCode != http.StatusOK {
					body, _ := io.ReadAll(resp.Body)
					t.Fatalf("status = %d, want 200; body=%q", resp.StatusCode, string(body))
				}
				return readRows(t, resp)
			}
			drain := func(resp *http.Response) {
				_, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
			}

			// Household member: opt-in covers the shared board row (its
			// unshared location withheld) and the shared location row naming
			// the location and owner.
			frankDef := env.doExport(t, exportFor(format, map[string][]string{"sensor_type": {"temperature"}}), tokens["frank-sub"])
			if frankDef.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(frankDef.Body)
				t.Fatalf("household member default status = %d, want 200; body=%q", frankDef.StatusCode, string(body))
			}
			if got := frankDef.Header.Get("X-Export-Shared-Left-Out"); got != "true" {
				t.Fatalf("household member default notice = %q, want true", got)
			}
			if format == "csv" {
				if rows := readRows(t, frankDef); len(rows) != 1 {
					t.Fatalf("household member default rows = %d, want header only", len(rows)-1)
				}
			} else {
				drain(frankDef)
			}
			frankOpt := env.doExport(t, exportFor(format, map[string][]string{
				"sensor_type": {"temperature"}, "include-shared": {"true"},
			}), tokens["frank-sub"])
			if format == "csv" {
				rows := readOwnerRow(t, frankOpt, 2)
				if len(rows) != 3 {
					t.Fatalf("household member opt-in rows = %d, want header + board + location row", len(rows)-1)
				}
				bySensor := map[string][]string{}
				for _, rec := range rows[1:] {
					bySensor[rec[4]] = rec
				}
				if rec := bySensor["2"]; rec[10] != "Bob Owner" || rec[8] != "" {
					t.Fatalf("household member board row = %v, want Bob Owner and no unshared location", rec)
				}
				if rec := bySensor["3"]; rec[10] != "Bob Owner" || rec[8] != "Bob's Greenhouse" {
					t.Fatalf("household member location row = %v, want Bob Owner and Bob's Greenhouse", rec)
				}
			} else {
				drain(frankOpt)
			}
			frankNamed := env.doExport(t, exportFor(format, map[string][]string{"board_id": {"20"}}), tokens["frank-sub"])
			if format == "csv" {
				rows := readOwnerRow(t, frankNamed, 1)
				if len(rows) != 2 || rows[1][6] != "20" || rows[1][8] != "" {
					t.Fatalf("household member named board rows = %v, want the board 20 row with no location", rows)
				}
			} else if frankNamed.StatusCode != http.StatusOK {
				t.Fatalf("household member named board status = %d, want 200", frankNamed.StatusCode)
			} else {
				drain(frankNamed)
			}

			// Location viewer: opt-in rows come only from the shared location and
			// name it; the owner's other board stays out.
			ginaDef := env.doExport(t, exportFor(format, map[string][]string{"sensor_type": {"temperature"}}), tokens["gina-sub"])
			if got := ginaDef.Header.Get("X-Export-Shared-Left-Out"); got != "true" {
				t.Fatalf("location viewer default notice = %q, want true", got)
			}
			if format == "csv" {
				if rows := readRows(t, ginaDef); len(rows) != 1 {
					t.Fatalf("location viewer default rows = %d, want header only", len(rows)-1)
				}
			} else {
				drain(ginaDef)
			}
			ginaOpt := env.doExport(t, exportFor(format, map[string][]string{
				"sensor_type": {"temperature"}, "include-shared": {"true"},
			}), tokens["gina-sub"])
			if format == "csv" {
				rows := readOwnerRow(t, ginaOpt, 1)
				if len(rows) != 2 || rows[1][4] != "3" || rows[1][8] != "Bob's Greenhouse" || rows[1][10] != "Bob Owner" {
					t.Fatalf("location viewer opt-in rows = %v, want the shared location row naming location and owner", rows)
				}
			} else {
				drain(ginaOpt)
			}
			ginaNamed := env.doExport(t, exportFor(format, map[string][]string{"sensor_id": {"3"}}), tokens["gina-sub"])
			if format == "csv" {
				rows := readOwnerRow(t, ginaNamed, 1)
				if len(rows) != 2 || rows[1][4] != "3" || rows[1][8] != "Bob's Greenhouse" {
					t.Fatalf("location viewer named sensor rows = %v, want the shared location row", rows)
				}
			} else if ginaNamed.StatusCode != http.StatusOK {
				t.Fatalf("location viewer named sensor status = %d, want 200", ginaNamed.StatusCode)
			} else {
				drain(ginaNamed)
			}

			// Former member: an ended household grant gives no shared rows and no
			// stale notice, and naming the owner's item is NotFound.
			hankDef := env.doExport(t, exportFor(format, map[string][]string{"sensor_type": {"temperature"}}), tokens["hank-sub"])
			if got := hankDef.Header.Get("X-Export-Shared-Left-Out"); got != "" {
				t.Fatalf("former member default notice = %q, want absent", got)
			}
			if format == "csv" {
				if rows := readRows(t, hankDef); len(rows) != 1 {
					t.Fatalf("former member default rows = %d, want header only", len(rows)-1)
				}
			} else {
				drain(hankDef)
			}
			for _, named := range []string{"20", "3"} {
				param := "board_id"
				if named == "3" {
					param = "sensor_id"
				}
				resp := env.doExport(t, exportFor(format, map[string][]string{param: {named}}), tokens["hank-sub"])
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusNotFound {
					t.Fatalf("former member named %s %s status = %d, want 404; body=%q", param, named, resp.StatusCode, string(body))
				}
				if strings.Contains(string(body), "Bob Owner") || strings.Contains(string(body), "Bob's Greenhouse") {
					t.Fatalf("former member 404 carried data: %q", string(body))
				}
			}
		})
	}
}
