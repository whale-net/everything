package main

import (
	"bytes"
	"encoding/binary"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"
)

// exportColumns defines the canonical column order shared identically by both
// CSV and Parquet exports.
var exportColumns = []string{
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

const (
	defaultParquetRowGroupSize = 4096
	csvFlushEveryRows          = 256
)

type exportRowWriter interface {
	WriteRow(row ExportRow) error
	Close() error
}

// ---------------------------------------------------------------------------
// CSV streaming writer
// ---------------------------------------------------------------------------

type csvExportWriter struct {
	w         *csv.Writer
	record    [12]string
	buffered  int
	closed    bool
	onRowDone func()
}

func newCSVExportWriter(out io.Writer, onRowDone func()) (*csvExportWriter, error) {
	cw := &csvExportWriter{
		w:         csv.NewWriter(out),
		onRowDone: onRowDone,
	}
	if err := cw.w.Write(exportColumns); err != nil {
		return nil, fmt.Errorf("write csv header: %w", err)
	}
	cw.w.Flush()
	if err := cw.w.Error(); err != nil {
		return nil, fmt.Errorf("flush csv header: %w", err)
	}
	return cw, nil
}

func (c *csvExportWriter) WriteRow(row ExportRow) error {
	c.record[0] = row.RecordedAt.UTC().Format(time.RFC3339Nano)
	c.record[1] = strconv.FormatFloat(row.Value, 'g', -1, 64)
	c.record[2] = row.Unit
	c.record[3] = row.SensorType
	c.record[4] = strconv.FormatInt(row.SensorID, 10)
	c.record[5] = row.SensorName
	c.record[6] = strconv.FormatInt(row.BoardID, 10)
	c.record[7] = row.BoardName
	c.record[8] = row.LocationPath
	c.record[9] = strconv.FormatBool(row.PlacementInferred)
	c.record[10] = row.OwnerDisplayName
	c.record[11] = strconv.FormatBool(row.IsInvalid)

	if err := c.w.Write(c.record[:]); err != nil {
		return fmt.Errorf("write csv row: %w", err)
	}
	if c.onRowDone != nil {
		c.onRowDone()
	}
	c.buffered++
	if c.buffered >= csvFlushEveryRows {
		c.w.Flush()
		if err := c.w.Error(); err != nil {
			return fmt.Errorf("flush csv rows: %w", err)
		}
		c.buffered = 0
	}
	return nil
}

func (c *csvExportWriter) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	c.w.Flush()
	if err := c.w.Error(); err != nil {
		return fmt.Errorf("flush csv footer: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Minimal pure-Go streaming Parquet writer (PLAIN, UNCOMPRESSED, v2 metadata)
// ---------------------------------------------------------------------------

// Parquet Thrift enum constants (apache/parquet-format).
const (
	pqTypeBoolean   = 0
	pqTypeInt64     = 2
	pqTypeDouble    = 5
	pqTypeByteArray = 6

	pqRepetitionRequired = 0
	pqConvertedUTF8      = 0
	pqEncodingPlain      = 0
	pqEncodingRLE        = 3
	pqCodecUncompressed  = 0
	pqPageTypeDataPage   = 0
)

// Thrift Compact Protocol type IDs.
const (
	tcStop      = 0
	tcBoolTrue  = 1
	tcBoolFalse = 2
	tcI32       = 5
	tcI64       = 6
	tcBinary    = 8
	tcList      = 9
	tcStruct    = 12
)

type pqColumnMeta struct {
	name             string
	physicalType     int32
	convertedType    int32
	hasConvertedType bool
	isTimestampNanos bool
}

var parquetSchema = [12]pqColumnMeta{
	{name: "recorded_at", physicalType: pqTypeInt64, isTimestampNanos: true},
	{name: "value", physicalType: pqTypeDouble},
	{name: "unit", physicalType: pqTypeByteArray, convertedType: pqConvertedUTF8, hasConvertedType: true},
	{name: "sensor_type", physicalType: pqTypeByteArray, convertedType: pqConvertedUTF8, hasConvertedType: true},
	{name: "sensor_id", physicalType: pqTypeInt64},
	{name: "sensor_name", physicalType: pqTypeByteArray, convertedType: pqConvertedUTF8, hasConvertedType: true},
	{name: "board_id", physicalType: pqTypeInt64},
	{name: "board_name", physicalType: pqTypeByteArray, convertedType: pqConvertedUTF8, hasConvertedType: true},
	{name: "location_path", physicalType: pqTypeByteArray, convertedType: pqConvertedUTF8, hasConvertedType: true},
	{name: "placement_inferred", physicalType: pqTypeBoolean},
	{name: "owner_display_name", physicalType: pqTypeByteArray, convertedType: pqConvertedUTF8, hasConvertedType: true},
	{name: "is_invalid", physicalType: pqTypeBoolean},
}

type pqColumnChunkMeta struct {
	physicalType          int32
	name                  string
	fileOffset            int64
	numValues             int64
	totalUncompressedSize int64
	totalCompressedSize   int64
	dataPageOffset        int64
}

type pqRowGroupMeta struct {
	columns       []pqColumnChunkMeta
	totalByteSize int64
	numRows       int64
}

type parquetExportWriter struct {
	out          io.Writer
	offset       int64
	rowGroupSize int
	totalRows    int64
	rowGroups    []pqRowGroupMeta
	closed       bool
	onRowDone    func()

	// Reusable per-row-group columnar buffers (bounded by rowGroupSize).
	recordedAt        []int64
	value             []float64
	unit              []string
	sensorType        []string
	sensorID          []int64
	sensorName        []string
	boardID           []int64
	boardName         []string
	locationPath      []string
	placementInferred []bool
	ownerDisplayName  []string
	isInvalid         []bool
}

func newParquetExportWriter(out io.Writer, rowGroupSize int, onRowDone func()) (*parquetExportWriter, error) {
	if rowGroupSize <= 0 {
		rowGroupSize = defaultParquetRowGroupSize
	}
	n, err := out.Write([]byte("PAR1"))
	if err != nil {
		return nil, fmt.Errorf("write parquet magic: %w", err)
	}
	return &parquetExportWriter{
		out:          out,
		offset:       int64(n),
		rowGroupSize: rowGroupSize,
		onRowDone:    onRowDone,
	}, nil
}

func (p *parquetExportWriter) WriteRow(row ExportRow) error {
	p.recordedAt = append(p.recordedAt, row.RecordedAt.UTC().UnixNano())
	p.value = append(p.value, row.Value)
	p.unit = append(p.unit, row.Unit)
	p.sensorType = append(p.sensorType, row.SensorType)
	p.sensorID = append(p.sensorID, row.SensorID)
	p.sensorName = append(p.sensorName, row.SensorName)
	p.boardID = append(p.boardID, row.BoardID)
	p.boardName = append(p.boardName, row.BoardName)
	p.locationPath = append(p.locationPath, row.LocationPath)
	p.placementInferred = append(p.placementInferred, row.PlacementInferred)
	p.ownerDisplayName = append(p.ownerDisplayName, row.OwnerDisplayName)
	p.isInvalid = append(p.isInvalid, row.IsInvalid)
	p.totalRows++
	if p.onRowDone != nil {
		p.onRowDone()
	}

	if len(p.recordedAt) >= p.rowGroupSize {
		return p.flushRowGroup()
	}
	return nil
}

func (p *parquetExportWriter) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true

	if len(p.recordedAt) > 0 {
		if err := p.flushRowGroup(); err != nil {
			return err
		}
	}

	footer := encodeParquetFileMetaData(p.totalRows, p.rowGroups)
	if _, err := p.out.Write(footer); err != nil {
		return fmt.Errorf("write parquet footer: %w", err)
	}
	var footerLen [4]byte
	binary.LittleEndian.PutUint32(footerLen[:], uint32(len(footer)))
	if _, err := p.out.Write(footerLen[:]); err != nil {
		return fmt.Errorf("write parquet footer length: %w", err)
	}
	if _, err := p.out.Write([]byte("PAR1")); err != nil {
		return fmt.Errorf("write parquet trailing magic: %w", err)
	}
	return nil
}

func (p *parquetExportWriter) flushRowGroup() error {
	n := len(p.recordedAt)
	if n == 0 {
		return nil
	}

	rg := pqRowGroupMeta{
		columns: make([]pqColumnChunkMeta, 0, len(parquetSchema)),
		numRows: int64(n),
	}

	colPayloads := [12][]byte{
		encodePlainInt64(p.recordedAt),
		encodePlainFloat64(p.value),
		encodePlainStrings(p.unit),
		encodePlainStrings(p.sensorType),
		encodePlainInt64(p.sensorID),
		encodePlainStrings(p.sensorName),
		encodePlainInt64(p.boardID),
		encodePlainStrings(p.boardName),
		encodePlainStrings(p.locationPath),
		encodePlainBools(p.placementInferred),
		encodePlainStrings(p.ownerDisplayName),
		encodePlainBools(p.isInvalid),
	}

	for i, schema := range parquetSchema {
		pageData := colPayloads[i]
		header := encodeDataPageHeader(int32(n), int32(len(pageData)))
		pageStart := p.offset

		if _, err := p.out.Write(header); err != nil {
			return fmt.Errorf("write parquet page header for %s: %w", schema.name, err)
		}
		if _, err := p.out.Write(pageData); err != nil {
			return fmt.Errorf("write parquet page data for %s: %w", schema.name, err)
		}
		chunkLen := int64(len(header) + len(pageData))
		p.offset += chunkLen
		rg.totalByteSize += chunkLen

		rg.columns = append(rg.columns, pqColumnChunkMeta{
			physicalType:          schema.physicalType,
			name:                  schema.name,
			fileOffset:            pageStart,
			numValues:             int64(n),
			totalUncompressedSize: chunkLen,
			totalCompressedSize:   chunkLen,
			dataPageOffset:        pageStart,
		})
	}

	p.rowGroups = append(p.rowGroups, rg)
	p.resetBuffers()
	return nil
}

func (p *parquetExportWriter) resetBuffers() {
	p.recordedAt = p.recordedAt[:0]
	p.value = p.value[:0]
	p.unit = p.unit[:0]
	p.sensorType = p.sensorType[:0]
	p.sensorID = p.sensorID[:0]
	p.sensorName = p.sensorName[:0]
	p.boardID = p.boardID[:0]
	p.boardName = p.boardName[:0]
	p.locationPath = p.locationPath[:0]
	p.placementInferred = p.placementInferred[:0]
	p.ownerDisplayName = p.ownerDisplayName[:0]
	p.isInvalid = p.isInvalid[:0]
}

// ---------------------------------------------------------------------------
// PLAIN value encoders
// ---------------------------------------------------------------------------

func encodePlainInt64(vals []int64) []byte {
	buf := make([]byte, len(vals)*8)
	for i, v := range vals {
		binary.LittleEndian.PutUint64(buf[i*8:], uint64(v))
	}
	return buf
}

func encodePlainFloat64(vals []float64) []byte {
	buf := make([]byte, len(vals)*8)
	for i, v := range vals {
		binary.LittleEndian.PutUint64(buf[i*8:], math.Float64bits(v))
	}
	return buf
}

func encodePlainStrings(vals []string) []byte {
	total := 0
	for _, s := range vals {
		total += 4 + len(s)
	}
	buf := make([]byte, 0, total)
	var lenBuf [4]byte
	for _, s := range vals {
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(s)))
		buf = append(buf, lenBuf[:]...)
		buf = append(buf, s...)
	}
	return buf
}

func encodePlainBools(vals []bool) []byte {
	buf := make([]byte, (len(vals)+7)/8)
	for i, v := range vals {
		if v {
			buf[i/8] |= 1 << (uint(i) % 8)
		}
	}
	return buf
}

// ---------------------------------------------------------------------------
// Thrift Compact Protocol encoder (subset needed for Parquet v2 headers/footer)
// ---------------------------------------------------------------------------

type thriftCompactWriter struct {
	buf      bytes.Buffer
	lastID   int16
	idStack  []int16
}

func (t *thriftCompactWriter) pushStruct() {
	t.idStack = append(t.idStack, t.lastID)
	t.lastID = 0
}

func (t *thriftCompactWriter) popStruct() {
	t.buf.WriteByte(tcStop)
	if len(t.idStack) > 0 {
		t.lastID = t.idStack[len(t.idStack)-1]
		t.idStack = t.idStack[:len(t.idStack)-1]
	} else {
		t.lastID = 0
	}
}

func (t *thriftCompactWriter) writeFieldHeader(id int16, typ byte) {
	delta := id - t.lastID
	if delta > 0 && delta <= 15 {
		t.buf.WriteByte(byte(delta<<4) | typ)
	} else {
		t.buf.WriteByte(typ)
		t.writeI16ZigZag(id)
	}
	t.lastID = id
}

func (t *thriftCompactWriter) writeUvarint(u uint64) {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], u)
	t.buf.Write(tmp[:n])
}

func (t *thriftCompactWriter) writeI16ZigZag(v int16) {
	t.writeUvarint(uint64(uint16((v << 1) ^ (v >> 15))))
}

func (t *thriftCompactWriter) writeI32(id int16, val int32) {
	t.writeFieldHeader(id, tcI32)
	t.writeUvarint(uint64(uint32((val << 1) ^ (val >> 31))))
}

func (t *thriftCompactWriter) writeI32Elem(val int32) {
	t.writeUvarint(uint64(uint32((val << 1) ^ (val >> 31))))
}

func (t *thriftCompactWriter) writeI64(id int16, val int64) {
	t.writeFieldHeader(id, tcI64)
	t.writeUvarint(uint64((val << 1) ^ (val >> 63)))
}

func (t *thriftCompactWriter) writeBool(id int16, val bool) {
	if val {
		t.writeFieldHeader(id, tcBoolTrue)
	} else {
		t.writeFieldHeader(id, tcBoolFalse)
	}
}

func (t *thriftCompactWriter) writeString(id int16, s string) {
	t.writeFieldHeader(id, tcBinary)
	t.writeUvarint(uint64(len(s)))
	t.buf.WriteString(s)
}

func (t *thriftCompactWriter) writeStringElem(s string) {
	t.writeUvarint(uint64(len(s)))
	t.buf.WriteString(s)
}

func (t *thriftCompactWriter) writeListHeader(id int16, elemType byte, count int) {
	t.writeFieldHeader(id, tcList)
	if count < 15 {
		t.buf.WriteByte(byte(count<<4) | elemType)
	} else {
		t.buf.WriteByte(0xF0 | elemType)
		t.writeUvarint(uint64(count))
	}
}

func encodeDataPageHeader(numValues, pageByteLen int32) []byte {
	var t thriftCompactWriter
	t.pushStruct()
	t.writeI32(1, pqPageTypeDataPage)
	t.writeI32(2, pageByteLen) // uncompressed_page_size
	t.writeI32(3, pageByteLen) // compressed_page_size

	t.writeFieldHeader(5, tcStruct) // data_page_header
	t.pushStruct()
	t.writeI32(1, numValues)
	t.writeI32(2, pqEncodingPlain)
	t.writeI32(3, pqEncodingRLE)
	t.writeI32(4, pqEncodingRLE)
	t.popStruct()

	t.popStruct()
	return t.buf.Bytes()
}

func encodeParquetFileMetaData(numRows int64, rowGroups []pqRowGroupMeta) []byte {
	var t thriftCompactWriter
	t.pushStruct()

	// 1: version = 2
	t.writeI32(1, 2)

	// 2: schema (root + 12 required columns)
	t.writeListHeader(2, tcStruct, 1+len(parquetSchema))
	// Root element
	t.pushStruct()
	t.writeString(4, "leaflab_export")
	t.writeI32(5, int32(len(parquetSchema)))
	t.popStruct()

	// Leaf elements
	for _, col := range parquetSchema {
		t.pushStruct()
		t.writeI32(1, col.physicalType)
		t.writeI32(3, pqRepetitionRequired)
		t.writeString(4, col.name)
		if col.hasConvertedType {
			t.writeI32(6, col.convertedType)
			t.writeFieldHeader(10, tcStruct) // logicalType
			t.pushStruct()
			t.writeFieldHeader(1, tcStruct) // STRING
			t.pushStruct()
			t.popStruct()
			t.popStruct()
		} else if col.isTimestampNanos {
			t.writeFieldHeader(10, tcStruct) // logicalType
			t.pushStruct()
			t.writeFieldHeader(8, tcStruct) // TIMESTAMP
			t.pushStruct()
			t.writeBool(1, true) // isAdjustedToUTC
			t.writeFieldHeader(2, tcStruct) // unit
			t.pushStruct()
			t.writeFieldHeader(3, tcStruct) // NANOS
			t.pushStruct()
			t.popStruct()
			t.popStruct()
			t.popStruct()
			t.popStruct()
		}
		t.popStruct()
	}

	// 3: num_rows
	t.writeI64(3, numRows)

	// 4: row_groups
	t.writeListHeader(4, tcStruct, len(rowGroups))
	for _, rg := range rowGroups {
		t.pushStruct()
		t.writeListHeader(1, tcStruct, len(rg.columns))
		for _, cc := range rg.columns {
			t.pushStruct()
			t.writeI64(2, cc.fileOffset)
			t.writeFieldHeader(3, tcStruct) // meta_data
			t.pushStruct()
			t.writeI32(1, cc.physicalType)
			t.writeListHeader(2, tcI32, 1)
			t.writeI32Elem(pqEncodingPlain)
			t.writeListHeader(3, tcBinary, 1)
			t.writeStringElem(cc.name)
			t.writeI32(4, pqCodecUncompressed)
			t.writeI64(5, cc.numValues)
			t.writeI64(6, cc.totalUncompressedSize)
			t.writeI64(7, cc.totalCompressedSize)
			t.writeI64(9, cc.dataPageOffset)
			t.popStruct()
			t.popStruct()
		}
		t.writeI64(2, rg.totalByteSize)
		t.writeI64(3, rg.numRows)
		t.popStruct()
	}

	// 6: created_by
	t.writeString(6, "leaflab-api")

	t.popStruct()
	return t.buf.Bytes()
}
